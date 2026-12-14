package indexer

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
	"strings"
	"sync/atomic"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/redact"
)

const (
	// DefaultTimeout bounds a call whose context has no deadline. Event
	// streams get no overall deadline; see WithStreamIdleTimeout.
	DefaultTimeout = 60 * time.Second

	// DefaultMaxResponseBytes is the most the client reads of one response:
	// upstream's DEFAULT_MAX_RESPONSE_BYTES (64 MiB).
	DefaultMaxResponseBytes = 64 << 20

	// DefaultStreamIdleTimeout is how long an event stream may go without
	// receiving any bytes. The indexer sends a keep-alive comment every 15 s.
	DefaultStreamIdleTimeout = 60 * time.Second
)

// Client is a client for one tari_indexer REST API. It is safe for concurrent
// use and holds no per-call state.
type Client struct {
	scheme, host     string
	user             *url.Userinfo
	basePath         string // escaped, no trailing "/"
	baseQuery        string // raw, as given
	http             *http.Client
	maxResponseBytes int64
	defaultTimeout   time.Duration
	streamIdle       time.Duration
	secrets          *redact.Secrets
}

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient makes the Client send requests with a copy of hc. The copy's
// CheckRedirect is replaced so that redirects are still never followed; hc
// itself is not modified. hc's own Timeout, if any, applies to event streams
// too, ending them.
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

// WithMaxResponseBytes sets the most the client reads of one response. n <= 0
// restores DefaultMaxResponseBytes. Streams are not bounded as a whole; each
// of their lines is (see MaxStreamLineBytes).
func WithMaxResponseBytes(n int64) Option {
	return func(c *Client) {
		if n <= 0 {
			n = DefaultMaxResponseBytes
		}
		// readBody reads one byte past the limit to detect an oversize body;
		// keep room for it.
		c.maxResponseBytes = min(n, math.MaxInt64-1)
	}
}

// WithDefaultTimeout sets the deadline given to calls whose context has none.
// d <= 0 restores DefaultTimeout. A deadline the caller sets is never
// shortened.
func WithDefaultTimeout(d time.Duration) Option {
	return func(c *Client) {
		if d <= 0 {
			d = DefaultTimeout
		}
		c.defaultTimeout = d
	}
}

// WithStreamIdleTimeout sets how long an event stream (SubscribeEvents,
// StreamTransactionEvents) may receive nothing before it fails with
// ErrStreamIdle. Time spent in the caller's callback does not count: the
// timer is paused while it runs. d <= 0 restores DefaultStreamIdleTimeout.
func WithStreamIdleTimeout(d time.Duration) Option {
	return func(c *Client) {
		if d <= 0 {
			d = DefaultStreamIdleTimeout
		}
		c.streamIdle = d
	}
}

func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// New returns a Client for the indexer REST API at baseURL, for example
// "http://127.0.0.1:18300". The scheme must be http or https and a host is
// required. A base path is kept (an API behind a reverse proxy at
// "https://host/indexer" works) with any trailing "/" trimmed; a query is
// kept and sent with every request; a fragment is dropped. Userinfo is sent
// as HTTP basic authentication by net/http.
//
// The base URL never appears in an error: it may carry credentials.
func New(baseURL string, opts ...Option) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		// Not err: url.Parse quotes the input, which may hold credentials.
		return nil, errors.New("indexer: base URL is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("indexer: base URL scheme must be http or https")
	}
	if u.Host == "" || u.Opaque != "" {
		return nil, errors.New("indexer: base URL has no host")
	}
	c := &Client{
		scheme:           u.Scheme,
		host:             u.Host,
		user:             u.User,
		basePath:         strings.TrimRight(u.EscapedPath(), "/"),
		baseQuery:        u.RawQuery,
		http:             &http.Client{CheckRedirect: refuseRedirect},
		maxResponseBytes: DefaultMaxResponseBytes,
		defaultTimeout:   DefaultTimeout,
		streamIdle:       DefaultStreamIdleTimeout,
	}
	c.secrets = redact.FromURL(u)
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// endpoint builds the URL of a route. escapedPath starts with "/" and has its
// parameters already escaped with url.PathEscape.
func (c *Client) endpoint(escapedPath string, query url.Values) (*url.URL, error) {
	raw := c.basePath + escapedPath
	path, err := url.PathUnescape(raw)
	if err != nil {
		return nil, err
	}
	rawQuery := c.baseQuery
	if len(query) > 0 {
		if rawQuery != "" {
			rawQuery += "&"
		}
		rawQuery += query.Encode()
	}
	return &url.URL{Scheme: c.scheme, Host: c.host, User: c.user, Path: path, RawPath: raw, RawQuery: rawQuery}, nil
}

// request describes one call.
type request struct {
	op     string // route pattern, for error messages ("GET /substates/{substate_id}")
	method string
	path   string // escaped path
	query  url.Values
	body   any    // JSON-encoded when non-nil
	accept string // Accept header; application/json when empty
	stream bool   // no default deadline (event streams)
}

// response is an open 2xx response. Close must be called.
type response struct {
	*http.Response
	cancel context.CancelFunc
}

func (r *response) Close() {
	_ = r.Body.Close()
	r.cancel()
}

// send performs req and returns the open response when its status is 2xx.
// Any other status is read (bounded) into a *StatusError. Every error is
// prefixed with "indexer: <op>: ".
func (c *Client) send(ctx context.Context, req request) (*response, error) {
	return c.sendAccepting(ctx, req)
}

// sendAccepting is send that also returns a response with one of the extra
// statuses open, for the caller to read.
func (c *Client) sendAccepting(ctx context.Context, req request, extra ...int) (*response, error) {
	fail := func(err error) error { return opErrorf(req.op, "%w", err) }
	u, err := c.endpoint(req.path, req.query)
	if err != nil {
		return nil, fail(fmt.Errorf("%w: invalid path", ErrNotSent))
	}
	var body io.Reader
	if req.body != nil {
		b, err := json.Marshal(req.body)
		if err != nil {
			return nil, fail(fmt.Errorf("%w: encode request: %w", ErrNotSent, err))
		}
		body = bytes.NewReader(b)
	}

	cancel := context.CancelFunc(func() {})
	if _, ok := ctx.Deadline(); !ok && !req.stream {
		ctx, cancel = context.WithTimeout(ctx, c.defaultTimeout)
	}
	var progress sendProgress
	ctx = httptrace.WithClientTrace(ctx, progress.trace())
	hreq, err := http.NewRequestWithContext(ctx, req.method, u.String(), body)
	if err != nil {
		cancel()
		return nil, fail(fmt.Errorf("%w: build request: %w", ErrNotSent, c.transportError(err)))
	}
	accept := req.accept
	if accept == "" {
		accept = "application/json"
	}
	hreq.Header.Set("Accept", accept)
	if body != nil {
		hreq.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(hreq)
	if err != nil {
		cancel()
		// Go's text can quote what the server sent back (see transportError).
		err = c.transportError(err)
		if progress.provablyNotSent() {
			return nil, fail(fmt.Errorf("%w: %w", ErrNotSent, err))
		}
		return nil, fail(err)
	}
	if (resp.StatusCode < 200 || resp.StatusCode > 299) && !containsInt(extra, resp.StatusCode) {
		se := c.statusError(resp)
		_ = resp.Body.Close()
		cancel()
		return nil, fail(se)
	}
	return &response{Response: resp, cancel: cancel}, nil
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// statusError reads a non-2xx response into a StatusError.
func (c *Client) statusError(resp *http.Response) *StatusError {
	// One byte more than is kept, so that newStatusError can tell a body that
	// went on past the limit. A read that failed (the connection dropped, the
	// deadline passed) leaves only the start of the body, cut as surely as
	// one past the limit.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes+1))
	return c.newStatusError(resp, raw, err != nil)
}

// newStatusError builds the StatusError of a response whose body (or its
// start) is raw. more reports that the body went on past raw: reading it
// stopped before its end.
func (c *Client) newStatusError(resp *http.Response, raw []byte, more bool) *StatusError {
	cut := more || len(raw) > maxErrorBodyBytes
	if len(raw) > maxErrorBodyBytes {
		raw = raw[:maxErrorBodyBytes]
	}
	se := &StatusError{
		StatusCode: resp.StatusCode,
		RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
	}
	msg := string(raw)
	if m, ok := indexerErrorMessage(raw); ok {
		msg = m
		se.FromIndexer = true
	}
	// Scrub before and after removing control characters, which could
	// otherwise split a secret for the first pass and join it for the reader.
	// A body cut at maxErrorBodyBytes, or where reading it failed, may end
	// inside a secret, which no scrub recognises: ScrubPrefix drops that end.
	// Truncate last, so that no secret is cut into a part the scrub misses.
	// (A body cut at the limit is never the indexer's own JSON error; one
	// whose read failed after a whole JSON error loses the end of its
	// message, which is the safe way to err.) Unlike an ootle/jsonrpc
	// *HTTPError, the message keeps runs of hex digits: the indexer names
	// transactions, substates and templates by 64 of them, and no request of
	// this client carries a secret key.
	se.Message = truncateText(c.secrets.ScrubPrefix(msg, cut, cleanText), maxErrorMessageBytes)
	return se
}

// indexerErrorMessage reads upstream's error body, {"error":"<message>"}: a
// JSON object with an "error" member, matched exactly, that is a string.
func indexerErrorMessage(raw []byte) (string, bool) {
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil {
		return "", false
	}
	v, ok := body["error"]
	if !ok {
		return "", false
	}
	var msg *string
	if json.Unmarshal(v, &msg) != nil || msg == nil {
		return "", false
	}
	return *msg, true
}

// readBody reads a 2xx response body whole, refusing one over the client's
// limit (early on its Content-Length, or once the limit is passed).
func (c *Client) readBody(resp *response) ([]byte, error) {
	if resp.ContentLength > c.maxResponseBytes {
		return nil, fmt.Errorf("%w (limit %d bytes)", ErrResponseTooLarge, c.maxResponseBytes)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, c.maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", c.transportError(err))
	}
	if int64(len(raw)) > c.maxResponseBytes {
		return nil, fmt.Errorf("%w (limit %d bytes)", ErrResponseTooLarge, c.maxResponseBytes)
	}
	return raw, nil
}

// call performs req and decodes its 2xx JSON body into out, which must be a
// pointer. A nil out still requires the body to be a JSON object.
func (c *Client) call(ctx context.Context, req request, out any) error {
	resp, err := c.send(ctx, req)
	if err != nil {
		return err
	}
	defer resp.Close()
	raw, err := c.readBody(resp)
	if err != nil {
		return opErrorf(req.op, "%w", err)
	}
	if out == nil {
		out = &struct{}{}
	}
	if err := decodeResponse(raw, out); err != nil {
		return opErrorf(req.op, "%w", err)
	}
	return nil
}

func (c *Client) get(ctx context.Context, op, path string, query url.Values, out any) error {
	return c.call(ctx, request{op: op, method: http.MethodGet, path: path, query: query}, out)
}

func (c *Client) post(ctx context.Context, op, path string, body, out any) error {
	return c.call(ctx, request{op: op, method: http.MethodPost, path: path, body: body}, out)
}

// sendProgress records, through httptrace, how far http.Transport got with a
// request (as in package ootle/jsonrpc).
type sendProgress struct {
	started   atomic.Bool
	connected atomic.Bool
}

func (p *sendProgress) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		GetConn: func(string) { p.started.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { p.connected.Store(true) },
	}
}

// provablyNotSent reports whether the transport never had a connection for the
// request, so no byte of it can have been sent.
func (p *sendProgress) provablyNotSent() bool {
	return p.started.Load() && !p.connected.Load()
}

// withoutURL drops the request URL net/http puts in front of its errors
// (`Get "http://...": dial tcp ...`): the base URL may carry credentials.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// transportError returns err, a failure to send a request or to read its
// answer, without the URL net/http puts in front of it and with the base
// URL's secrets replaced in its text: Go's own text can quote what the server
// sent back, and a server that echoes the request line makes net/http quote
// the request target (`malformed HTTP status code "/indexer/info?token=..."`).
// errors.Is and errors.As still see err (see redact.Reword).
func (c *Client) transportError(err error) error {
	return c.secrets.ScrubError(withoutURL(err))
}
