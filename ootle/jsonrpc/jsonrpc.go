// Package jsonrpc is the JSON-RPC 2.0 over HTTP transport shared by the Tari
// Ootle daemon clients in this module (tari_ootle_walletd and
// tari_validator_node). It sends one request per HTTP POST and is hardened for
// talking to a daemon that may be reachable by others:
//
//   - Redirects are never followed: a 3xx is the answer, not a pointer to
//     somewhere else to send the request (and, for 307/308, its body).
//   - The endpoint URL never appears in an error: it may carry credentials
//     (userinfo, a token in the query) that must not reach logs. A transport
//     error keeps Go's own text, which can name the host and port dialled
//     ("dial tcp 10.0.0.5:18000: connect: connection refused") or the host
//     name looked up, but never the URL's userinfo, path or query: where
//     Go's text quotes one (a server that echoes the request line back makes
//     it quote the request target), it is replaced by "[redacted]", as in
//     the text of a read that failed.
//   - A response is read whole only up to a limit (DefaultMaxResponseBytes);
//     past it the call fails with ErrResponseTooLarge rather than returning a
//     truncated document. CallStream decodes an unbounded result one value at a
//     time for methods whose answers others can make arbitrarily long; each
//     value is still held to the limit, and nesting to jsonstream.MaxDepth.
//   - An answer whose HTTP status is not 2xx is never a success, whatever its
//     body says.
//   - A call whose context has no deadline gets DefaultTimeout, so a hung
//     daemon cannot stall a caller that passed context.Background(). A deadline
//     the caller sets is never shortened, so long-polling methods work.
//
// Errors are typed: a JSON-RPC error object is an *Error (Error.Relayed tells
// one the daemon sent from one a proxy wrote or relayed), an
// HTTP response that is not a JSON-RPC answer (or not a 2xx one) is an
// *HTTPError, an oversize answer wraps ErrResponseTooLarge, and anything else
// is a transport or decoding failure. A failure that provably happened before
// any of the request was sent wraps ErrNotSent; every other failure leaves
// open whether the daemon acted on the request.
package jsonrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/jsonstream"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/redact"
)

const (
	// DefaultTimeout bounds a call whose context has no deadline.
	DefaultTimeout = 60 * time.Second

	// DefaultMaxResponseBytes is the most a Call reads of one response, and
	// the most CallStream holds of one value in it.
	DefaultMaxResponseBytes = 64 << 20

	// DefaultPath is the path the Ootle daemons serve JSON-RPC on. New appends
	// it to an endpoint given without a path.
	DefaultPath = "/json_rpc"

	// maxErrorBodyBytes is how much of a non-JSON-RPC response body an
	// *HTTPError keeps.
	maxErrorBodyBytes = 512

	// maxErrorScanBytes is the longest body an *HTTPError keeps an excerpt
	// of. httpError looks through the whole of such a body for JSON-RPC (see
	// readsLikeJSONRPC), and through none of a longer one, so that the work a
	// failed call costs does not grow with what the server sends.
	maxErrorScanBytes = 64 << 10

	// minHexRunDigits is the shortest run of hex digits an *HTTPError
	// excerpt replaces: the wallet daemon's secret keys are 32 bytes, which
	// it reads and writes in hex.
	minHexRunDigits = 64

	// maxDecodeErrorBytes bounds the text of an error decoding a result,
	// which may quote the daemon's answer.
	maxDecodeErrorBytes = 1024
)

// ErrResponseTooLarge is wrapped into the error of a call whose response is
// larger than the client's limit (see WithMaxResponseBytes), or, for
// CallStream, holds one value larger than it.
var ErrResponseTooLarge = errors.New("jsonrpc: response is larger than the client reads")

// ErrNotSent is wrapped into the error of a call that failed before any of the
// request could be sent: it could not be encoded, or no connection to the
// daemon could be made. The daemon cannot have acted on such a request, so even
// a call that changes state may be retried.
//
// Its absence proves nothing: an error without it may come from a request the
// daemon received and acted on. A failed connection is only recognised when the
// HTTP transport reports its progress through net/http/httptrace, as
// http.Transport does; with a RoundTripper that does not, no transport failure
// wraps ErrNotSent.
var ErrNotSent = errors.New("request was not sent")

// Error is a JSON-RPC error object in an answer to a call. When it comes with
// HTTP status 200 (HTTPStatus), as the Ootle daemons send every JSON-RPC
// answer, it is the daemon refusing (or failing) the call. The call's
// credentials, and anything shaped like a token the wallet daemon issues, are
// replaced by "[redacted]" in Message and Data, as in HTTPError.Body (Data
// becomes the JSON string "[redacted]" if replacing them would leave it
// invalid).
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
	// HTTPStatus is the HTTP status of the answer that carried the error
	// object (0 for an Error not read from an answer). The Ootle daemons
	// answer every JSON-RPC call with 200, so an error object that came with
	// any other status was written or relayed by something in between, such
	// as a proxy, and its Code says nothing about whether the daemon acted
	// on the call: see Relayed.
	HTTPStatus int `json:"-"`
}

// Relayed reports whether e came with an HTTP status other than 200, so is
// not the daemon's own answer (see HTTPStatus). Classify such an error by its
// HTTP status, never by its Code.
func (e *Error) Relayed() bool { return e.HTTPStatus != 0 && e.HTTPStatus != http.StatusOK }

func (e *Error) Error() string {
	return fmt.Sprintf("daemon error %d: %s", e.Code, e.Message)
}

// ErrorCode returns the code of the JSON-RPC error object err wraps, if any,
// relayed or not (see Error.Relayed).
func ErrorCode(err error) (code int, ok bool) {
	var rpcErr *Error
	if errors.As(err, &rpcErr) {
		return rpcErr.Code, true
	}
	return 0, false
}

// HTTPError is returned when the daemon answers with something that is not a
// JSON-RPC response, for example a 401 from an authenticating proxy, a
// proxy's 404, or the HTML page (HTTP 200) a daemon's web UI answers a wrong
// path with, and when an answer whose status is not 2xx carries no
// JSON-RPC error object (whatever result it carries is not trusted). Its text
// says which: "HTTP <status>, response is not JSON-RPC", or, for a JSON-RPC
// answer with a result, "HTTP <status>, JSON-RPC result with a non-2xx status
// (not trusted)".
type HTTPError struct {
	StatusCode int
	// Body is the start of the response body, at most 512 bytes of it, with
	// control characters and invalid UTF-8 removed. A proxy's error page may
	// echo the request, so the call's credentials (its bearer token, and the
	// endpoint's userinfo, path and query), anything shaped like a token the
	// wallet daemon issues (a JSON Web Token, or a tw_ or tc_ token) and any
	// run of 64 or more hex digits (how the wallet daemon's secret keys are
	// written) are replaced by "[redacted]", in the whole body before it is
	// cut, so that none is cut in two.
	//
	// Body is empty for a JSON-RPC answer, and for a body that reads like
	// JSON-RPC, as received or once control characters and invalid UTF-8 are
	// removed (which joins up a request echoed in UTF-16, or with a line break
	// every few characters), however a proxy that embeds it has escaped its
	// quotes (as a JSON string, as HTML, or percent-encoded): one that
	// contains the word jsonrpc, in any case, or a result or params member
	// name right after a quote. That is the daemon's output or the client's
	// request, which can carry credentials the client cannot know, such as
	// the token auth.request answers with or the key in hex that keys.import
	// sends; no such check sees every form a proxy may echo the request in,
	// hence the hex digits above. Body is empty too for a body over 64 KiB, or
	// one that could not be read to its end: the client does not look through
	// such a body for JSON-RPC.
	Body string
	// result reports that the response was a JSON-RPC answer with a result,
	// refused only because its status is not 2xx.
	result bool
}

func (e *HTTPError) Error() string {
	what := "response is not JSON-RPC"
	if e.result {
		what = "JSON-RPC result with a non-2xx status (not trusted)"
	}
	if e.Body == "" {
		return fmt.Sprintf("HTTP %d, %s", e.StatusCode, what)
	}
	return fmt.Sprintf("HTTP %d, %s: %q", e.StatusCode, what, e.Body)
}

// Client is a JSON-RPC client for one daemon endpoint. It is safe for concurrent
// use and holds no per-call state.
type Client struct {
	endpoint         string
	http             *http.Client
	maxResponseBytes int64
	defaultTimeout   time.Duration
	nextID           atomic.Uint64
	// secrets are the endpoint's credentials, scrubbed from server text.
	secrets *redact.Secrets
}

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient makes the Client send requests with a copy of hc. The copy's
// CheckRedirect is replaced so that redirects are still never followed; hc
// itself is not modified.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc == nil {
			return
		}
		cp := *hc
		cp.CheckRedirect = refuseRedirect
		c.http = &cp
	}
}

// WithMaxResponseBytes sets the most a Call reads of one response, and the
// most CallStream holds of one value in it (a string, a number, or what the
// StreamFunc decodes in one go). n <= 0 restores DefaultMaxResponseBytes.
func WithMaxResponseBytes(n int64) Option {
	return func(c *Client) {
		if n <= 0 {
			n = DefaultMaxResponseBytes
		}
		// The client reads one byte past the limit to tell a response at the
		// limit from a longer one, which math.MaxInt64 would overflow.
		c.maxResponseBytes = min(n, math.MaxInt64-1)
	}
}

// WithDefaultTimeout sets the deadline given to calls whose context has none.
// d <= 0 restores DefaultTimeout.
func WithDefaultTimeout(d time.Duration) Option {
	return func(c *Client) {
		if d <= 0 {
			d = DefaultTimeout
		}
		c.defaultTimeout = d
	}
}

func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// New returns a Client for the JSON-RPC endpoint at rawURL, for example
// "http://127.0.0.1:5100/json_rpc". An endpoint given without a path (or with
// only "/") gets DefaultPath appended, so a daemon's base URL also works. The
// scheme must be http or https.
func New(rawURL string, opts ...Option) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		// Not err: url.Parse quotes the input, which may hold credentials.
		return nil, errors.New("jsonrpc: endpoint is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("jsonrpc: endpoint scheme must be http or https")
	}
	if u.Host == "" {
		return nil, errors.New("jsonrpc: endpoint has no host")
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = DefaultPath
	}
	u.Fragment = ""
	c := &Client{
		endpoint:         u.String(),
		http:             &http.Client{CheckRedirect: refuseRedirect},
		maxResponseBytes: DefaultMaxResponseBytes,
		defaultTimeout:   DefaultTimeout,
		secrets:          redact.FromURL(u),
	}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// CallOption configures one call.
type CallOption func(*callConfig)

type callConfig struct {
	token string
}

func newCallConfig(opts []CallOption) callConfig {
	var cc callConfig
	for _, opt := range opts {
		opt(&cc)
	}
	return cc
}

// secretsFor returns the credentials a call sends: the endpoint's and its
// bearer token.
func (c *Client) secretsFor(cc callConfig) *redact.Secrets {
	if cc.token == "" {
		return c.secrets
	}
	return c.secrets.With(cc.token)
}

// WithBearerToken sends token as "Authorization: Bearer <token>". An empty
// token sends no Authorization header.
func WithBearerToken(token string) CallOption {
	return func(cc *callConfig) { cc.token = token }
}

type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type response struct {
	Result json.RawMessage `json:"result"`
	Error  *Error          `json:"error"`
}

// Call sends method with params and decodes the result into result (skipped
// when result is nil). params is marshalled with encoding/json; nil is sent as
// JSON null, which the Ootle daemons accept for methods without parameters only
// when they declare their params optional, so prefer struct{}{}.
//
// A nil error means the daemon returned a result with a 2xx status. Otherwise
// the error wraps an *Error (the daemon answered with a JSON-RPC error,
// whatever the status), an *HTTPError, or ErrResponseTooLarge, or is a
// transport/decoding failure; the method name prefixes the message.
func (c *Client) Call(ctx context.Context, method string, params, result any, opts ...CallOption) error {
	cc := newCallConfig(opts)
	resp, cancel, err := c.post(ctx, method, params, cc)
	if err != nil {
		return err
	}
	secrets := c.secretsFor(cc)
	defer cancel()
	defer func() { _ = resp.Body.Close() }()

	raw, err := readLimited(resp.Body, c.maxResponseBytes)
	if err != nil {
		return fmt.Errorf("%s: read response: %w", method, transportError(err, secrets))
	}
	var decoded response
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return fmt.Errorf("%s: %w", method, httpError(resp.StatusCode, raw, false, false, secrets))
	}
	if decoded.Error != nil {
		return fmt.Errorf("%s: %w", method, decoded.Error.received(resp.StatusCode, secrets))
	}
	if !is2xx(resp.StatusCode) || len(decoded.Result) == 0 {
		return fmt.Errorf("%s: %w", method, httpError(resp.StatusCode, raw, false, len(decoded.Result) > 0, secrets))
	}
	if result != nil {
		if err := json.Unmarshal(decoded.Result, result); err != nil {
			return fmt.Errorf("%s: decode result: %w", method, decodeError(err, secrets))
		}
	}
	return nil
}

// StreamFunc decodes a streamed result. CallStream calls it with the decoder
// just past the opening delimiter of the result: '{' for an object, '[' for an
// array. It must read every member or element, stopping when dec.More()
// reports false, and leave the closing delimiter, which CallStream reads (so
// for an object, loop over ObjectKey and a value per key rather than calling a
// helper that also reads the closing '}').
type StreamFunc func(dec *json.Decoder, open json.Delim) error

// CallStream sends method with params and decodes the response's result with
// decodeResult as it arrives, instead of reading the whole response first. The
// envelope's members may come in any order; an "error" member is returned as an
// *Error, and a result that is not an object or array is refused. The result
// of an answer whose status is not 2xx is never passed to decodeResult: the
// call fails as Call does.
//
// Unlike Call, CallStream applies no limit to the response as a whole, so a
// list in it may be of any length. What the caller keeps of it is decided by
// decodeResult. One value is still held to the client's limit (see
// WithMaxResponseBytes): a string, a number, or whatever decodeResult decodes
// in one go, such as one element of the list, fails with ErrResponseTooLarge
// past it. jsonstream.SkipValue refuses nesting deeper than
// jsonstream.MaxDepth. The context bounds how long the daemon may take to send
// the answer. Use CallStream for results others can make arbitrarily long,
// such as the list of every output an account has received.
func (c *Client) CallStream(ctx context.Context, method string, params any, decodeResult StreamFunc, opts ...CallOption) error {
	cc := newCallConfig(opts)
	resp, cancel, err := c.post(ctx, method, params, cc)
	if err != nil {
		return err
	}
	secrets := c.secretsFor(cc)
	defer cancel()
	defer func() { _ = resp.Body.Close() }()

	// Keep the start of the body so a response that is not JSON-RPC can be
	// reported as an *HTTPError, as Call does: as much as httpError looks
	// through, and a byte more, which tells it the body is longer.
	head := &prefixRecorder{limit: maxErrorScanBytes + 1}
	body := &valueLimiter{r: io.TeeReader(resp.Body, head), max: c.maxResponseBytes}
	dec := json.NewDecoder(body)
	body.dec = dec
	// notJSONRPC reports the response as an *HTTPError; result reports that
	// it was a JSON-RPC answer with a result, refused for its status. The
	// decoder stops reading where the document went wrong (or ended), which
	// may come before a JSON-RPC member, or inside a secret the body echoes:
	// read the rest of what httpError looks through first, so that it sees
	// the body whole, or learns that it is longer or was cut.
	notJSONRPC := func(result bool) error {
		_, err := io.CopyN(head, resp.Body, int64(head.limit-head.buf.Len()))
		return fmt.Errorf("%s: %w", method, httpError(resp.StatusCode, head.buf.Bytes(), err != io.EOF, result, secrets))
	}
	// fail classifies a decoding failure: a document that is not a JSON-RPC
	// response is an *HTTPError; a read that failed part way (a timeout, a
	// dropped connection, a value over the limit) is reported as itself.
	fail := func(err error) error {
		if isStructural(err) {
			return notJSONRPC(false)
		}
		return fmt.Errorf("%s: read response: %w", method, transportError(err, secrets))
	}
	ok := is2xx(resp.StatusCode)

	if err := jsonstream.ExpectDelim(dec, '{'); err != nil {
		return fail(err)
	}
	var (
		sawResult bool
		// refusedResult: a result came with a status that is not 2xx.
		refusedResult bool
		rpcErr        *Error
	)
	for dec.More() {
		key, err := jsonstream.ObjectKey(dec)
		if err != nil {
			return fail(err)
		}
		switch key {
		case "error":
			if err := dec.Decode(&rpcErr); err != nil {
				return fail(err)
			}
		case "result":
			if !ok {
				// Not a success, whatever it holds: never passed on.
				if err := jsonstream.SkipValue(dec); err != nil {
					return fail(err)
				}
				refusedResult = true
				continue
			}
			tok, err := dec.Token()
			if err != nil {
				return fail(err)
			}
			if tok == nil {
				// A null result: whether an error member is present decides.
				continue
			}
			open, isDelim := tok.(json.Delim)
			if !isDelim || (open != '{' && open != '[') {
				return fmt.Errorf("%s: decode result: result is %s, not an object or array", method, jsonstream.Describe(tok))
			}
			if err := decodeResult(dec, open); err != nil {
				return fmt.Errorf("%s: decode result: %w", method, decodeError(withoutURL(err), secrets))
			}
			closing := json.Delim('}')
			if open == '[' {
				closing = ']'
			}
			if err := jsonstream.ExpectDelim(dec, closing); err != nil {
				return fmt.Errorf("%s: decode result: %w", method, decodeError(withoutURL(err), secrets))
			}
			sawResult = true
		default:
			if err := jsonstream.SkipValue(dec); err != nil {
				return fail(err)
			}
		}
	}
	if err := jsonstream.ExpectDelim(dec, '}'); err != nil {
		return fail(err)
	}
	switch {
	case rpcErr != nil:
		return fmt.Errorf("%s: %w", method, rpcErr.received(resp.StatusCode, secrets))
	case !ok || !sawResult:
		return notJSONRPC(refusedResult)
	}
	return nil
}

func is2xx(status int) bool { return status >= 200 && status <= 299 }

// valueLimiter is the reader CallStream decodes from. It fails with
// ErrResponseTooLarge once the decoder would hold more than max bytes it has
// not consumed yet: the value it is reading (or the whitespace before one) is
// larger than the client's limit. A stream of values each within the limit
// is read to its end.
type valueLimiter struct {
	r    io.Reader
	dec  *json.Decoder
	max  int64
	read int64
}

func (l *valueLimiter) Read(p []byte) (int, error) {
	// The decoder holds what it has read from its InputOffset on.
	room := l.max + 1 - (l.read - l.dec.InputOffset())
	if room <= 0 {
		return 0, fmt.Errorf("%w (one value over %d bytes)", ErrResponseTooLarge, l.max)
	}
	if int64(len(p)) > room {
		p = p[:room]
	}
	n, err := l.r.Read(p)
	l.read += int64(n)
	return n, err
}

// isStructural reports whether err means the bytes read so far are not the
// expected JSON, as opposed to the read itself failing.
func isStructural(err error) bool {
	var (
		syntaxErr *json.SyntaxError
		typeErr   *json.UnmarshalTypeError
		tokenErr  *jsonstream.UnexpectedTokenError
	)
	return errors.Is(err, io.EOF) || errors.Is(err, jsonstream.ErrTooDeep) ||
		errors.As(err, &syntaxErr) || errors.As(err, &typeErr) || errors.As(err, &tokenErr)
}

// post sends one request. On success the caller must close the response body
// and then call the returned cancel func.
func (c *Client) post(ctx context.Context, method string, params any, cc callConfig) (*http.Response, context.CancelFunc, error) {
	body, err := json.Marshal(request{JSONRPC: "2.0", ID: c.nextID.Add(1), Method: method, Params: params})
	if err != nil {
		return nil, nil, fmt.Errorf("%s: encode request: %w: %w", method, ErrNotSent, err)
	}

	cancel := context.CancelFunc(func() {})
	if _, ok := ctx.Deadline(); !ok {
		ctx, cancel = context.WithTimeout(ctx, c.defaultTimeout)
	}
	var progress sendProgress
	ctx = httptrace.WithClientTrace(ctx, progress.trace())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("%s: build request: %w: %w", method, ErrNotSent, transportError(err, c.secretsFor(cc)))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if cc.token != "" {
		req.Header.Set("Authorization", "Bearer "+cc.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		cancel()
		// Go's text can quote what the server sent back (see transportError).
		err = transportError(err, c.secretsFor(cc))
		if progress.provablyNotSent() {
			return nil, nil, fmt.Errorf("%s: %w: %w", method, ErrNotSent, err)
		}
		return nil, nil, fmt.Errorf("%s: %w", method, err)
	}
	return resp, cancel, nil
}

// sendProgress records, through httptrace, how far http.Transport got with a
// request.
type sendProgress struct {
	// started is set when the transport begins looking for a connection. It
	// shows the transport reports progress at all: a RoundTripper that does
	// not may have sent the request without saying so.
	started atomic.Bool
	// connected is set when the transport has a connection to write the
	// request on. From then on part or all of the request may have reached the
	// daemon. (Knowing that the write completed would not be enough to say
	// the opposite: the transport reports a finished write only after the
	// bytes are on their way, and a failure seen by the caller can overtake
	// that report.)
	connected atomic.Bool
}

func (p *sendProgress) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		GetConn: func(string) { p.started.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { p.connected.Store(true) },
	}
}

// provablyNotSent reports whether the transport never had a connection for the
// request, so no byte of it can have been sent: resolving, dialling or the TLS
// handshake failed, or the context ended first.
func (p *sendProgress) provablyNotSent() bool {
	return p.started.Load() && !p.connected.Load()
}

// withoutURL drops the request URL net/http puts in front of its errors
// (`Post "http://...": dial tcp ...`): the endpoint may carry credentials.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// transportError returns err, a failure to send a request or to read its
// answer, without the URL net/http puts in front of it and with the call's
// credentials replaced in its text: Go's own text can quote what the server
// sent back, and a server that echoes the request line makes net/http quote
// the request target (`malformed HTTP status code "/json_rpc?token=..."`).
// errors.Is and errors.As still see err (see redact.Reword).
func transportError(err error, secrets *redact.Secrets) error {
	return secrets.ScrubError(withoutURL(err))
}

// readLimited reads all of r, failing with ErrResponseTooLarge rather than
// returning a truncated body when r holds more than limit bytes.
func readLimited(r io.Reader, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("%w (limit %d bytes)", ErrResponseTooLarge, limit)
	}
	return raw, nil
}

// httpError builds the *HTTPError of a response that is not a JSON-RPC answer,
// or (result) of a JSON-RPC answer with a result refused for its status. body
// is the start of the response, and more reports whether the response goes on
// (or may go on) past it.
//
// It keeps no excerpt of a JSON-RPC answer, nor of a body that reads like one
// as received or once cleaned of control characters and invalid UTF-8 (a
// JSON-RPC document cut short or garbled, or a proxy echoing the request,
// plain, escaped in a JSON string or an HTML page, in UTF-16, or split by
// line breaks; see readsLikeJSONRPC): such a body is the daemon's output or
// the client's request, and can carry credentials the client cannot know to
// redact, such as the token auth.request answers with or the key in hex that
// keys.import sends. Its status says enough. A JSON-RPC member can come after
// such a credential, so httpError looks through the whole body, not only what
// an excerpt keeps. So that a server cannot make that cost seconds of CPU per
// call, a body longer than maxErrorScanBytes, or not read to its end, is not
// looked through, and keeps no excerpt.
//
// In the excerpt it keeps, every run of minHexRunDigits or more hex digits is
// replaced too: that is how the wallet daemon's secret keys are written, and
// no check for JSON-RPC sees every form a proxy may echo the request in (a
// member name broken by a character cleaning keeps, base64).
func httpError(status int, body []byte, more, result bool, secrets *redact.Secrets) *HTTPError {
	if result || more || len(body) > maxErrorScanBytes {
		return &HTTPError{StatusCode: status, result: result}
	}
	// The excerpt is cleaned text, which joins up what the body splits with
	// characters cleanText removes (the NULs of UTF-16, a CR LF every few
	// characters), so look through the body both as received and cleaned.
	raw := string(body)
	if readsLikeJSONRPC(body) || readsLikeJSONRPC([]byte(cleanText(raw))) {
		return &HTTPError{StatusCode: status}
	}
	// The whole body is scrubbed, and only then cut, so that no secret or
	// run of hex digits is cut in two; scrubbed before and after removing
	// control characters, since a secret the server split with one would
	// otherwise be joined up again.
	text := redactHexRuns(secrets.Scrub(cleanText(secrets.Scrub(raw))))
	if len(text) > maxErrorBodyBytes {
		text = strings.ToValidUTF8(text[:maxErrorBodyBytes], "")
	}
	return &HTTPError{StatusCode: status, Body: strings.TrimSpace(text)}
}

// redactHexRuns returns s with every run of minHexRunDigits or more hex
// digits replaced by redact.Replacement.
func redactHexRuns(s string) string {
	var b strings.Builder
	done, run := 0, 0 // s[:done] is in b; s[i-run:i] are hex digits
	for i := 0; i <= len(s); i++ {
		if i < len(s) && isHexDigit(s[i]) {
			run++
			continue
		}
		if run >= minHexRunDigits {
			b.WriteString(s[done : i-run])
			b.WriteString(redact.Replacement)
			done = i
		}
		run = 0
	}
	if done == 0 {
		return s
	}
	b.WriteString(s[done:])
	return b.String()
}

func isHexDigit(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// readsLikeJSONRPC reports whether body may hold a JSON-RPC answer or
// request, whole or not, however a proxy that embeds it has escaped it (as a
// JSON string, at any depth, as HTML, or percent-encoded): whether it contains
// the word jsonrpc, in any case, or a result or params member name right
// after a quote (quotedMember).
func readsLikeJSONRPC(body []byte) bool {
	lower := bytes.ToLower(body)
	return bytes.Contains(lower, []byte("jsonrpc")) || quotedMember.Match(lower)
}

// quotedMember matches, in lower-case text, a result or params member name
// right after a double or single quote in any of these forms: the character
// itself (which also ends a backslash escape of it, \" or \\\", at any depth),
// a JSON or JavaScript escape (\u0022, \x22), an HTML character reference
// (&quot;, &#34;, &#x22;, with or without leading zeros), or percent-encoding
// (%22).
var quotedMember = regexp.MustCompile(`(?:["']|\\u00(?:22|27)|\\x(?:22|27)|&(?:quot|apos);|&#0*(?:34|39);|&#x0*(?:22|27);|%(?:22|27))(?:result|params)`)

// decodeError returns err, a failure to decode a result, with the call's
// credentials replaced in its text and the text cut to maxDecodeErrorBytes: a
// decoder may quote the daemon's answer. errors.Is and errors.As still see
// err, but where its text was changed errors.Unwrap does not return it: an
// error reporter that records the text of every error in a chain (as
// sentry-go does) would record the text that was replaced.
func decodeError(err error, secrets *redact.Secrets) error {
	text := err.Error()
	msg := secrets.Scrub(text)
	if len(msg) > maxDecodeErrorBytes {
		msg = strings.ToValidUTF8(msg[:maxDecodeErrorBytes], "") + "..."
	}
	if msg == text {
		return err
	}
	return redact.Reword(err, msg)
}

// cleanText removes control characters and invalid UTF-8 from server text,
// one rune at a time (see redact.Secrets.ScrubPrefix).
func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == unicode.ReplacementChar || (unicode.IsControl(r) && r != ' ') {
			return -1
		}
		return r
	}, s)
}

// received returns e as read from an answer with HTTP status status: with
// HTTPStatus set and the call's credentials replaced in Message and Data.
func (e *Error) received(status int, secrets *redact.Secrets) *Error {
	out := *e
	out.HTTPStatus = status
	out.Message = secrets.Scrub(e.Message)
	if len(e.Data) > 0 {
		if data := secrets.Scrub(string(e.Data)); data != string(e.Data) {
			out.Data = json.RawMessage(data)
			if !json.Valid(out.Data) {
				out.Data = json.RawMessage(`"` + redact.Replacement + `"`)
			}
		}
	}
	return &out
}

// prefixRecorder keeps the first limit bytes written to it.
type prefixRecorder struct {
	buf   bytes.Buffer
	limit int
}

func (p *prefixRecorder) Write(b []byte) (int, error) {
	if room := p.limit - p.buf.Len(); room > 0 {
		if len(b) > room {
			p.buf.Write(b[:room])
		} else {
			p.buf.Write(b)
		}
	}
	return len(b), nil
}
