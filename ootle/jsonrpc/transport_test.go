package jsonrpc

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"testing"
)

// The endpoint secrets of the tests below: a path segment long enough to be
// redacted on its own, and a token in the query.
const (
	pathSecret  = "s3cr3tpathsegmentABCDEFGH"
	querySecret = "querytoken0123456789abcdefXYZ"
)

// echoRequestLine listens on a local port and answers every request with its
// own request line, which net/http then fails to read as a status line
// (`malformed HTTP status code "<request target>"`), as when an endpoint URL
// points at an echo or debugging service by mistake. It returns the address.
func echoRequestLine(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				br := bufio.NewReader(conn)
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				// Read the rest of the request, so that closing the
				// connection does not reset it before the answer is read.
				length := 0
				for {
					h, err := br.ReadString('\n')
					if err != nil {
						return
					}
					if h == "\r\n" {
						break
					}
					if name, value, ok := strings.Cut(h, ":"); ok && strings.EqualFold(name, "Content-Length") {
						length, _ = strconv.Atoi(strings.TrimSpace(value))
					}
				}
				_, _ = io.CopyN(io.Discard, br, int64(length))
				_, _ = io.WriteString(conn, line)
			}()
		}
	}()
	return ln.Addr().String()
}

// checkNoEndpointSecrets fails t if any error in err's chain quotes a piece
// of secrets, or if err's text does not show a redaction.
func checkNoEndpointSecrets(t *testing.T, err error, secrets ...string) {
	t.Helper()
	for i, layer := range errorChain(err) {
		for _, secret := range secrets {
			if piece, ok := leaks(layer.Error(), secret); ok {
				t.Errorf("layer %d (%T) leaks %q: %s", i, layer, piece, layer)
			}
		}
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("error %q shows no redaction", err)
	}
}

// TestEchoedRequestLineIsRedacted: Go's transport error quotes what a server
// sent back as its status line. An endpoint that echoes the request line
// makes it quote the request target, the endpoint's path and query
// included; the error has them replaced. The second endpoint's token holds
// a quote and a backslash, which Go's %q writes escaped.
func TestEchoedRequestLineIsRedacted(t *testing.T) {
	addr := echoRequestLine(t)
	for _, token := range []string{querySecret, `qu"ote\querytoken0123456789`} {
		c, err := New("http://" + addr + "/" + pathSecret + "/json_rpc?token=" + token)
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		for i, err := range []error{
			c.Call(context.Background(), "keys.list", nil, nil),
			c.CallStream(context.Background(), "keys.list", nil, listUtxos(&got)),
		} {
			if err == nil {
				t.Fatalf("call %d: no error", i)
			}
			if !strings.Contains(err.Error(), "malformed HTTP status code") {
				t.Fatalf("call %d: error %q is not the echo's", i, err)
			}
			if errors.Is(err, ErrNotSent) {
				t.Errorf("call %d: error %q wraps ErrNotSent, but the request was sent", i, err)
			}
			checkNoEndpointSecrets(t, err, pathSecret, token)
		}
	}
}

// quotingTransport fails every request with an error that quotes its request
// target and wraps cause. It reports through httptrace that it looked for a
// connection, and that it got one when connected is set.
type quotingTransport struct {
	connected bool
	cause     error
}

func (q quotingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	reportConn(req, q.connected)
	if req.Body != nil {
		_ = req.Body.Close()
	}
	return nil, fmt.Errorf("proxy refused %q: %w", req.URL.RequestURI(), q.cause)
}

// reportConn reports through req's httptrace hooks that the transport looked
// for a connection and, when connected is set, got one.
func reportConn(req *http.Request, connected bool) {
	trace := httptrace.ContextClientTrace(req.Context())
	if trace == nil {
		return
	}
	if trace.GetConn != nil {
		trace.GetConn(req.URL.Host)
	}
	if connected && trace.GotConn != nil {
		trace.GotConn(httptrace.GotConnInfo{})
	}
}

// TestScrubbedTransportErrorsKeepTheirMeaning: a transport error whose text
// had the endpoint's secrets replaced still wraps ErrNotSent where the
// request provably was not sent, and errors.Is and errors.As still see what
// it wraps.
func TestScrubbedTransportErrorsKeepTheirMeaning(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused")}
	for _, tc := range []struct {
		name      string
		connected bool
		cause     error
	}{
		{"dial refused", false, refused},
		{"deadline before a connection", false, context.DeadlineExceeded},
		{"deadline after connecting", true, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hc := &http.Client{Transport: quotingTransport{connected: tc.connected, cause: tc.cause}}
			c, err := New("http://127.0.0.1:1/"+pathSecret+"/json_rpc?token="+querySecret, WithHTTPClient(hc))
			if err != nil {
				t.Fatal(err)
			}
			var got []int
			for i, err := range []error{
				c.Call(context.Background(), "m", nil, nil),
				c.CallStream(context.Background(), "m", nil, listUtxos(&got)),
			} {
				if err == nil {
					t.Fatalf("call %d: no error", i)
				}
				if errors.Is(err, ErrNotSent) == tc.connected {
					t.Errorf("call %d: errors.Is(%q, ErrNotSent) = %v", i, err, !tc.connected)
				}
				if !errors.Is(err, tc.cause) {
					t.Errorf("call %d: error %q does not wrap %v", i, err, tc.cause)
				}
				var opErr *net.OpError
				if errors.As(err, &opErr) != (tc.cause == refused) {
					t.Errorf("call %d: errors.As(%q, *net.OpError) = %v", i, err, !(tc.cause == refused))
				}
				checkNoEndpointSecrets(t, err, pathSecret, querySecret)
			}
		})
	}
}

// failingBody is a response body whose reads fail with err.
type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }
func (failingBody) Close() error               { return nil }

// failingBodyTransport answers every request with status 200 and a body of
// contentType whose read fails with an error that quotes the request target
// and wraps io.ErrUnexpectedEOF.
type failingBodyTransport struct{ contentType string }

func (f failingBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	reportConn(req, true)
	if req.Body != nil {
		_ = req.Body.Close()
	}
	return &http.Response{
		StatusCode:    http.StatusOK,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        http.Header{"Content-Type": {f.contentType}},
		Body:          failingBody{fmt.Errorf("read from %q: %w", req.URL.RequestURI(), io.ErrUnexpectedEOF)},
		ContentLength: -1,
		Request:       req,
	}, nil
}

// TestReadErrorsAreScrubbed: a read of the answer that fails has the
// endpoint's secrets replaced in its text, and still wraps its cause.
func TestReadErrorsAreScrubbed(t *testing.T) {
	hc := &http.Client{Transport: failingBodyTransport{contentType: "application/json"}}
	c, err := New("http://127.0.0.1:1/"+pathSecret+"/json_rpc?token="+querySecret, WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for i, err := range []error{
		c.Call(context.Background(), "m", nil, nil),
		c.CallStream(context.Background(), "m", nil, listUtxos(&got)),
	} {
		if err == nil {
			t.Fatalf("call %d: no error", i)
		}
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("call %d: error %q does not wrap io.ErrUnexpectedEOF", i, err)
		}
		if errors.Is(err, ErrNotSent) {
			t.Errorf("call %d: error %q wraps ErrNotSent", i, err)
		}
		checkNoEndpointSecrets(t, err, pathSecret, querySecret)
	}
}
