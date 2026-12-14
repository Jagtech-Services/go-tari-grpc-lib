package jsonrpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/jsonstream"
)

// server starts an httptest server whose handler is h and returns a Client for
// it.
func server(t *testing.T, h http.HandlerFunc, opts ...Option) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func writeJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

func TestCallSendsJSONRPCRequest(t *testing.T) {
	var got struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	var path, contentType, auth string
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		path, contentType, auth = r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("Authorization")
		if r.Method != http.MethodPost {
			t.Errorf("method %s, want POST", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":{"answer":42}}`)
	})

	var result struct {
		Answer int `json:"answer"`
	}
	params := map[string]string{"name_or_address": "acct"}
	if err := c.Call(context.Background(), "accounts.get", params, &result, WithBearerToken("tok")); err != nil {
		t.Fatal(err)
	}
	if result.Answer != 42 {
		t.Errorf("result %+v", result)
	}
	if path != DefaultPath {
		t.Errorf("path %q, want %q", path, DefaultPath)
	}
	if contentType != "application/json" {
		t.Errorf("Content-Type %q", contentType)
	}
	if auth != "Bearer tok" {
		t.Errorf("Authorization %q", auth)
	}
	if got.JSONRPC != "2.0" || got.Method != "accounts.get" || string(got.Params) != `{"name_or_address":"acct"}` {
		t.Errorf("request %+v", got)
	}
	var id uint64
	if err := json.Unmarshal(got.ID, &id); err != nil || id == 0 {
		t.Errorf("id %s is not a positive number", got.ID)
	}
}

func TestCallWithoutTokenSendsNoAuthorization(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		if a, ok := r.Header["Authorization"]; ok {
			t.Errorf("Authorization header sent: %q", a)
		}
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":null}`)
	})
	if err := c.Call(context.Background(), "auth.method", struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRequestIDsAreUnique(t *testing.T) {
	seen := map[string]bool{}
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if seen[string(req.ID)] {
			t.Errorf("id %s reused", req.ID)
		}
		seen[string(req.ID)] = true
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":true}`)
	})
	for i := 0; i < 5; i++ {
		if err := c.Call(context.Background(), "m", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCallReturnsJSONRPCError(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		// Some servers send a non-2xx status alongside a JSON-RPC error.
		w.WriteHeader(http.StatusUnauthorized)
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"error":{"code":401,"message":"Unauthorized","data":{"why":"expired"}}}`)
	})
	err := c.Call(context.Background(), "accounts.list", struct{}{}, nil)
	var rpcErr *Error
	if !errors.As(err, &rpcErr) {
		t.Fatalf("error %v is not an *Error", err)
	}
	if rpcErr.Code != 401 || rpcErr.Message != "Unauthorized" || string(rpcErr.Data) != `{"why":"expired"}` {
		t.Errorf("error %+v", rpcErr)
	}
	if !strings.HasPrefix(err.Error(), "accounts.list: ") {
		t.Errorf("error %q does not name the method", err)
	}
}

func TestCallReportsNonJSONRPCResponse(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
	}{
		"html 502":            {http.StatusBadGateway, "<html>\x00bad\x1b[31m gateway</html>"},
		"empty 200":           {http.StatusOK, ""},
		"no result, no error": {http.StatusOK, `{"jsonrpc":"2.0","id":1}`},
		"array":               {http.StatusOK, `[1,2]`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := server(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			err := c.Call(context.Background(), "m", nil, nil)
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) {
				t.Fatalf("error %v is not an *HTTPError", err)
			}
			if httpErr.StatusCode != tc.status {
				t.Errorf("status %d, want %d", httpErr.StatusCode, tc.status)
			}
			if strings.ContainsAny(httpErr.Body, "\x00\x1b") {
				t.Errorf("body %q keeps control characters", httpErr.Body)
			}
		})
	}
}

func TestHTTPErrorBodyIsTruncated(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, strings.Repeat("x", 10_000))
	})
	err := c.Call(context.Background(), "m", nil, nil)
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("error %v is not an *HTTPError", err)
	}
	if len(httpErr.Body) > maxErrorBodyBytes {
		t.Errorf("body is %d bytes, want at most %d", len(httpErr.Body), maxErrorBodyBytes)
	}
}

func TestCallNullResultIsSuccess(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":null}`)
	})
	out := map[string]int{"kept": 1}
	if err := c.Call(context.Background(), "m", nil, &out); err != nil {
		t.Fatal(err)
	}
}

func TestCallDecodeErrorIsReported(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":{"n":"not a number"}}`)
	})
	var out struct {
		N int `json:"n"`
	}
	err := c.Call(context.Background(), "m", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "decode result") {
		t.Fatalf("error %v, want a decode error", err)
	}
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		t.Errorf("a valid envelope with a mistyped result is not an *HTTPError: %v", err)
	}
}

func TestCallRefusesOversizeResponse(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":"`+strings.Repeat("a", 2000)+`"}`)
	}, WithMaxResponseBytes(1000))
	err := c.Call(context.Background(), "m", nil, nil)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("error %v, want ErrResponseTooLarge", err)
	}
}

func TestResponseAtLimitIsRead(t *testing.T) {
	body := `{"jsonrpc":"2.0","id":1,"result":"ok"}`
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, body)
	}, WithMaxResponseBytes(int64(len(body))))
	if err := c.Call(context.Background(), "m", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var followed atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed.Store(true)
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":true}`)
	}))
	defer target.Close()

	for _, withHTTPClient := range []bool{false, true} {
		t.Run(fmt.Sprintf("WithHTTPClient=%v", withHTTPClient), func(t *testing.T) {
			var opts []Option
			if withHTTPClient {
				opts = append(opts, WithHTTPClient(&http.Client{Timeout: time.Minute}))
			}
			c := server(t, func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL+"/json_rpc", http.StatusTemporaryRedirect)
			}, opts...)
			err := c.Call(context.Background(), "m", nil, nil)
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusTemporaryRedirect {
				t.Errorf("error %v, want an *HTTPError with status 307", err)
			}
			if followed.Load() {
				t.Error("the redirect was followed")
			}
		})
	}
}

func TestWithHTTPClientDoesNotModifyCallersClient(t *testing.T) {
	hc := &http.Client{}
	if _, err := New("http://127.0.0.1:1", WithHTTPClient(hc)); err != nil {
		t.Fatal(err)
	}
	if hc.CheckRedirect != nil {
		t.Error("WithHTTPClient set CheckRedirect on the caller's client")
	}
}

func TestErrorsDoNotLeakEndpoint(t *testing.T) {
	// A port nothing listens on: the dial fails, and net/http's error would
	// normally quote the URL, credentials included.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	c, err := New("http://user:s3cr3t@" + addr + "/json_rpc?token=t0ken")
	if err != nil {
		t.Fatal(err)
	}
	err = c.Call(context.Background(), "m", nil, nil)
	if err == nil {
		t.Fatal("call to a closed port succeeded")
	}
	for _, secret := range []string{"s3cr3t", "t0ken"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error %q leaks %q", err, secret)
		}
	}
}

func TestNewValidatesEndpoint(t *testing.T) {
	for _, bad := range []string{"", "ftp://h/json_rpc", "127.0.0.1:5100", "http://", "http://user:s3cr3t@[::1/json_rpc"} {
		_, err := New(bad)
		if err == nil {
			t.Errorf("New(%q) succeeded", bad)
			continue
		}
		if strings.Contains(err.Error(), "s3cr3t") {
			t.Errorf("New(%q) error %q leaks the password", bad, err)
		}
	}
}

func TestNewPath(t *testing.T) {
	cases := map[string]string{
		"http://h:1":              "http://h:1/json_rpc",
		"http://h:1/":             "http://h:1/json_rpc",
		"http://h:1/json_rpc":     "http://h:1/json_rpc",
		"https://h/custom/rpc":    "https://h/custom/rpc",
		" http://h:1/json_rpc#x ": "http://h:1/json_rpc",
	}
	for in, want := range cases {
		c, err := New(in)
		if err != nil {
			t.Errorf("New(%q): %v", in, err)
			continue
		}
		if c.endpoint != want {
			t.Errorf("New(%q) endpoint %q, want %q", in, c.endpoint, want)
		}
	}
}

func TestDefaultTimeoutAppliesWithoutDeadline(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}, WithDefaultTimeout(50*time.Millisecond))
	start := time.Now()
	err := c.Call(context.Background(), "m", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %v, want context.DeadlineExceeded", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("the default timeout did not bound the call")
	}
}

func TestCallerDeadlineIsNotShortened(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":true}`)
	}, WithDefaultTimeout(20*time.Millisecond))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Call(ctx, "transactions.wait_result", nil, nil); err != nil {
		t.Fatalf("a call within the caller's deadline failed: %v", err)
	}
}

// listUtxos is a StreamFunc for a result shaped {"utxos":[...]} that keeps the
// "n" of each element.
func listUtxos(out *[]int) StreamFunc {
	return func(dec *json.Decoder, open json.Delim) error {
		if open != '{' {
			return fmt.Errorf("result opens with %v", open)
		}
		for dec.More() {
			key, err := jsonstream.ObjectKey(dec)
			if err != nil {
				return err
			}
			if key != "utxos" {
				if err := jsonstream.SkipValue(dec); err != nil {
					return err
				}
				continue
			}
			err = jsonstream.Array(dec, func(dec *json.Decoder) error {
				var u struct {
					N int `json:"n"`
				}
				if err := dec.Decode(&u); err != nil {
					return err
				}
				*out = append(*out, u.N)
				return nil
			})
			if err != nil {
				return err
			}
		}
		return nil
	}
}

func TestCallStream(t *testing.T) {
	cases := map[string]string{
		"result first": `{"result":{"other":[1,{"a":2}],"utxos":[{"n":1},{"n":2,"x":{}}]},"jsonrpc":"2.0","id":1}`,
		"result last":  `{"jsonrpc":"2.0","id":1,"extra":{"nested":[1,2]},"result":{"utxos":[{"n":1},{"n":2}]}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			c := server(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, body) })
			var got []int
			if err := c.CallStream(context.Background(), "stealth_utxos.list", nil, listUtxos(&got)); err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(got) != "[1 2]" {
				t.Errorf("got %v", got)
			}
		})
	}
}

func TestCallStreamErrors(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		check  func(t *testing.T, err error)
	}{
		"json-rpc error after null result": {200, `{"jsonrpc":"2.0","id":1,"result":null,"error":{"code":-32601,"message":"nope"}}`, func(t *testing.T, err error) {
			var rpcErr *Error
			if !errors.As(err, &rpcErr) || rpcErr.Code != -32601 {
				t.Errorf("error %v, want *Error -32601", err)
			}
		}},
		"json-rpc error first": {200, `{"error":{"code":1,"message":"m"},"jsonrpc":"2.0","id":1}`, func(t *testing.T, err error) {
			var rpcErr *Error
			if !errors.As(err, &rpcErr) {
				t.Errorf("error %v, want *Error", err)
			}
		}},
		"not json": {502, `<html>bad gateway</html>`, func(t *testing.T, err error) {
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != 502 || !strings.Contains(httpErr.Body, "bad gateway") {
				t.Errorf("error %v, want *HTTPError 502 with the body", err)
			}
		}},
		"empty body": {200, ``, func(t *testing.T, err error) {
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) {
				t.Errorf("error %v, want *HTTPError", err)
			}
		}},
		"no result": {200, `{"jsonrpc":"2.0","id":1}`, func(t *testing.T, err error) {
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) {
				t.Errorf("error %v, want *HTTPError", err)
			}
		}},
		"scalar result": {200, `{"jsonrpc":"2.0","id":1,"result":5}`, func(t *testing.T, err error) {
			if err == nil || !strings.Contains(err.Error(), "not an object or array") {
				t.Errorf("error %v", err)
			}
		}},
		"bad element": {200, `{"jsonrpc":"2.0","id":1,"result":{"utxos":[{"n":"x"}]}}`, func(t *testing.T, err error) {
			if err == nil || !strings.Contains(err.Error(), "decode result") {
				t.Errorf("error %v, want a decode error", err)
			}
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := server(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			var got []int
			err := c.CallStream(context.Background(), "m", nil, listUtxos(&got))
			if err == nil {
				t.Fatal("no error")
			}
			tc.check(t, err)
		})
	}
}

func TestCallStreamTruncatedIsATransportError(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		// Promise more than is sent, so the client sees the body end early.
		w.Header().Set("Content-Length", "1000")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"utxos":[{"n":1},`)
	})
	var got []int
	err := c.CallStream(context.Background(), "m", nil, listUtxos(&got))
	if err == nil {
		t.Fatal("no error")
	}
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		t.Errorf("a response cut short is reported as not JSON-RPC: %v", err)
	}
}

func TestCallStreamHasNoByteLimit(t *testing.T) {
	const n = 50_000
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		b.WriteString(`{"jsonrpc":"2.0","id":1,"result":{"utxos":[`)
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `{"n":%d}`, i)
		}
		b.WriteString(`]}}`)
		writeJSON(w, b.String())
	}, WithMaxResponseBytes(1024))
	count := 0
	err := c.CallStream(context.Background(), "m", nil, func(dec *json.Decoder, open json.Delim) error {
		return jsonstream.ObjectMembers(dec, func(key string, dec *json.Decoder) error {
			return jsonstream.Array(dec, func(dec *json.Decoder) error {
				count++
				return jsonstream.SkipValue(dec)
			})
		})
	})
	// ObjectMembers reads the closing '}' itself, which CallStream then also
	// expects, so this StreamFunc breaks the contract and must be reported.
	if err == nil {
		t.Fatal("a StreamFunc that consumed the closing delimiter was not reported")
	}

	count = 0
	err = c.CallStream(context.Background(), "m", nil, func(dec *json.Decoder, open json.Delim) error {
		for dec.More() {
			if _, err := jsonstream.ObjectKey(dec); err != nil {
				return err
			}
			if err := jsonstream.Array(dec, func(dec *json.Decoder) error {
				count++
				return jsonstream.SkipValue(dec)
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count != n {
		t.Errorf("read %d elements, want %d", count, n)
	}
}

func TestCallStreamDecodeErrorStops(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":{"utxos":[{"n":1}]}}`)
	})
	sentinel := errors.New("stop")
	err := c.CallStream(context.Background(), "m", nil, func(*json.Decoder, json.Delim) error { return sentinel })
	if !errors.Is(err, sentinel) {
		t.Errorf("error %v, want the StreamFunc's error", err)
	}
}

func TestErrorCode(t *testing.T) {
	err := fmt.Errorf("outer: %w", &Error{Code: 1003, Message: "pending"})
	if code, ok := ErrorCode(err); !ok || code != 1003 {
		t.Fatalf("ErrorCode = %d, %v; want 1003, true", code, ok)
	}
	if _, ok := ErrorCode(&HTTPError{StatusCode: 502}); ok {
		t.Fatal("ErrorCode reported a code for an *HTTPError")
	}
	if _, ok := ErrorCode(nil); ok {
		t.Fatal("ErrorCode reported a code for nil")
	}
}

func TestConnectionRefusedIsNotSent(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	c, err := New("http://" + addr)
	if err != nil {
		t.Fatal(err)
	}
	err = c.Call(context.Background(), "transactions.submit", struct{}{}, nil)
	if !errors.Is(err, ErrNotSent) {
		t.Fatalf("err = %v; want it to wrap ErrNotSent", err)
	}
}

func TestEncodeFailureIsNotSent(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("the request reached the server")
	})
	err := c.Call(context.Background(), "m", map[string]any{"bad": make(chan int)}, nil)
	if !errors.Is(err, ErrNotSent) {
		t.Fatalf("err = %v; want it to wrap ErrNotSent", err)
	}
}

// TestFailuresAfterSendingAreNotNotSent checks the dangerous direction: a call
// the daemon received must never be reported as not sent, because a caller may
// then retry a payment.
func TestFailuresAfterSendingAreNotNotSent(t *testing.T) {
	hangUp := func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	stall := func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}
	truncated := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"res`)
	}
	tests := []struct {
		name    string
		handler http.HandlerFunc
		timeout time.Duration
		stream  bool
	}{
		{"connection closed without an answer", hangUp, 0, false},
		{"no answer before the deadline", stall, 200 * time.Millisecond, false},
		{"truncated answer", truncated, 0, false},
		{"truncated answer, streamed", truncated, 0, true},
		{"no answer before the deadline, streamed", stall, 200 * time.Millisecond, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := server(t, tt.handler)
			ctx := context.Background()
			if tt.timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.timeout)
				defer cancel()
			}
			var err error
			if tt.stream {
				err = c.CallStream(ctx, "m", struct{}{}, func(dec *json.Decoder, open json.Delim) error {
					return jsonstream.SkipValue(dec)
				})
			} else {
				err = c.Call(ctx, "m", struct{}{}, nil)
			}
			if err == nil {
				t.Fatal("call succeeded")
			}
			if errors.Is(err, ErrNotSent) {
				t.Fatalf("err = %v; it wraps ErrNotSent although the server received the request", err)
			}
		})
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("custom transport failed")
}

// TestUnknownTransportIsNeverNotSent: a RoundTripper that does not report its
// progress may have sent the request, so its failures are not ErrNotSent.
func TestUnknownTransportIsNeverNotSent(t *testing.T) {
	c, err := New("http://127.0.0.1:1", WithHTTPClient(&http.Client{Transport: failingTransport{}}))
	if err != nil {
		t.Fatal(err)
	}
	err = c.Call(context.Background(), "m", struct{}{}, nil)
	if err == nil || errors.Is(err, ErrNotSent) {
		t.Fatalf("err = %v; want a failure that does not wrap ErrNotSent", err)
	}
}

// TestEchoedCredentialsAreRedacted: a server (a proxy's error page, a
// debugging endpoint) that echoes the request must not get the call's
// credentials into an error, which callers log.
func TestEchoedCredentialsAreRedacted(t *testing.T) {
	const (
		token = "tw_bearer-token-0123456789"
		pass  = "url-passw0rd"
		query = "query-t0ken-value"
		path  = "path-secret-segment"
	)
	secrets := []string{token, pass, query, path}
	// echo is what an echoing server sends back: the request's credentials.
	echo := func(r *http.Request) string {
		return r.Header.Get("Authorization") + " " + r.URL.String()
	}
	// echoSplit also splits the token with a control character, which the
	// *HTTPError body drops: the token must be found after that too.
	echoSplit := func(r *http.Request) string {
		auth := r.Header.Get("Authorization")
		return echo(r) + " " + auth[:12] + "\x00" + auth[12:]
	}
	cases := map[string]func(w http.ResponseWriter, r *http.Request){
		"html page": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, "<html>denied: "+echoSplit(r)+"</html>")
		},
		"secret across the cut": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, strings.Repeat("x", maxErrorBodyBytes-5)+token+strings.Repeat("y", 1000))
		},
		"json-rpc error": func(w http.ResponseWriter, r *http.Request) {
			msg, _ := json.Marshal("bad token " + echo(r))
			writeJSON(w, `{"jsonrpc":"2.0","id":1,"error":{"code":401,"message":`+string(msg)+`,"data":{"seen":`+string(msg)+`}}}`)
		},
		"json-rpc error, data left invalid": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, `{"jsonrpc":"2.0","id":1,"error":{"code":401,"message":"m","data":{"`+pass+`":1}}}`)
		},
	}
	for name, h := range cases {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%v", name, stream), func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(h))
				t.Cleanup(srv.Close)
				u := strings.Replace(srv.URL, "http://", "http://user:"+pass+"@", 1) + "/" + path + "/json_rpc?key=" + query
				c, err := New(u)
				if err != nil {
					t.Fatal(err)
				}
				if stream {
					var got []int
					err = c.CallStream(context.Background(), "m", nil, listUtxos(&got), WithBearerToken(token))
				} else {
					err = c.Call(context.Background(), "m", nil, nil, WithBearerToken(token))
				}
				if err == nil {
					t.Fatal("no error")
				}
				text := err.Error()
				var rpcErr *Error
				if errors.As(err, &rpcErr) {
					text += " " + string(rpcErr.Data)
					if len(rpcErr.Data) > 0 && !json.Valid(rpcErr.Data) {
						t.Errorf("Data %q is not JSON", rpcErr.Data)
					}
				}
				var httpErr *HTTPError
				if errors.As(err, &httpErr) && len(httpErr.Body) > maxErrorBodyBytes {
					t.Errorf("body is %d bytes", len(httpErr.Body))
				}
				for _, s := range secrets {
					// Any 8-byte piece of a secret counts as a leak.
					for i := 0; i+8 <= len(s); i++ {
						if strings.Contains(text, s[i:i+8]) {
							t.Fatalf("error leaks %q (piece of %q): %s", s[i:i+8], s, text)
						}
					}
				}
				if !strings.Contains(text, "[reda") { // the cut may shorten it
					t.Errorf("error %q shows no redaction", text)
				}
			})
		}
	}
}

// leaks reports the first 8-byte piece of secret that text contains.
func leaks(text, secret string) (string, bool) {
	for i := 0; i+8 <= len(secret); i++ {
		if strings.Contains(text, secret[i:i+8]) {
			return secret[i : i+8], true
		}
	}
	return "", false
}

// TestTokenAfterAJSONEscapeIsRedacted: the raw JSON text an error keeps (an
// error object's data, a JSON error page) can hold a token the daemon issued,
// which the client cannot know, right after a string escape that ends in a
// letter or digit ("\n", or "\u003d" for '='). It is redacted there too. The
// backslashes in the bodies are literal.
func TestTokenAfterAJSONEscapeIsRedacted(t *testing.T) {
	const token = "tw_q83vEi8d0lKQ_-Xy1aYJcV5Vt2WkJ0fH3n9sNcR7uZM"
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"error object's data": {http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":401,"message":"m","data":"keys:\n` + token + `"}}`},
		"JSON error page":     {http.StatusUnauthorized, `{"error":"rejected key\u003d` + token + `"}`},
	} {
		t.Run(name, func(t *testing.T) {
			c := server(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				writeJSON(w, tc.body)
			})
			var got []int
			for i, err := range []error{
				c.Call(context.Background(), "m", nil, nil),
				c.CallStream(context.Background(), "m", nil, listUtxos(&got)),
			} {
				if err == nil {
					t.Fatalf("call %d: no error", i)
				}
				text := err.Error()
				var rpcErr *Error
				var httpErr *HTTPError
				switch {
				case errors.As(err, &rpcErr):
					if !json.Valid(rpcErr.Data) {
						t.Errorf("call %d: Data %q is not JSON", i, rpcErr.Data)
					}
					text += " " + string(rpcErr.Data)
				case errors.As(err, &httpErr):
					text += " " + httpErr.Body
				default:
					t.Fatalf("call %d: error %v is neither an *Error nor an *HTTPError", i, err)
				}
				if piece, ok := leaks(text, token); ok {
					t.Errorf("call %d: error leaks %q of the token: %s", i, piece, text)
				}
				if !strings.Contains(text, `[redacted]`) {
					t.Errorf("call %d: error %q shows no redaction", i, text)
				}
			}
		})
	}
}

// TestSecretCutAtTheLimitDoesNotLeak: an *HTTPError keeps only the start of a
// body, and where it stops may split a secret the body echoes. No part of the
// secret may leak when text before it shrinks once cleaned or scrubbed, which
// moves it across the end of the excerpt, when the body ends inside it, or
// when it lies across the end of what httpError looks through. The bearer
// token is tried both shaped like one the wallet daemon issues, which is
// recognised from its first characters, and not, when only the whole of it
// is known.
func TestSecretCutAtTheLimitDoesNotLeak(t *testing.T) {
	// Each body puts the token 20 bytes before one of those ends; the
	// fillers are not hex digits, whose long runs an excerpt replaces.
	cases := map[string]struct {
		body    func(token string) string
		cutOff  bool // the connection ends right after the token's start
		quoted  bool // the *HTTPError keeps an excerpt, the token replaced
		streams []bool
	}{
		"after control characters": {body: func(token string) string {
			lead := "<html>" + strings.Repeat("\n\t", 150) // cleaned to <html>
			return lead + strings.Repeat("z", maxErrorBodyBytes-20-len("<html>")) + token + strings.Repeat("y", 2000)
		}, quoted: true, streams: []bool{false, true}},
		"after whole echoes": {body: func(token string) string {
			echo := "Authorization: Bearer " + token + "; "
			scrubbed := len(echo) - len(token) + len("[redacted]")
			return strings.Repeat(echo, 5) + strings.Repeat("z", maxErrorBodyBytes-20-5*scrubbed) + token + strings.Repeat("y", 2000)
		}, quoted: true, streams: []bool{false, true}},
		"body ends inside the secret": {body: func(token string) string {
			return "<html>" + strings.Repeat("z", 100) + token[:20]
		}, cutOff: true, streams: []bool{true}},
		"across the end of what is looked through": {body: func(token string) string {
			return strings.Repeat("z", maxErrorScanBytes-20) + token + strings.Repeat("y", 2000)
		}, streams: []bool{false, true}},
	}
	for _, token := range []string{"tw_bearer-token-0123456789abcdefghijklmnop", "bearer-token-0123456789abcdefghijklmnop"} {
		for name, tc := range cases {
			for _, stream := range tc.streams {
				t.Run(fmt.Sprintf("%s/%s/stream=%v", token[:3], name, stream), func(t *testing.T) {
					c := server(t, func(w http.ResponseWriter, r *http.Request) {
						if tc.cutOff {
							// Promise more than is sent: the connection
							// ends after the start of the token.
							w.Header().Set("Content-Length", "100000")
						}
						w.WriteHeader(http.StatusBadGateway)
						_, _ = io.WriteString(w, tc.body(token))
					})
					var err error
					if stream {
						var got []int
						err = c.CallStream(context.Background(), "m", nil, listUtxos(&got), WithBearerToken(token))
					} else {
						err = c.Call(context.Background(), "m", nil, nil, WithBearerToken(token))
					}
					if err == nil {
						t.Fatal("no error")
					}
					var httpErr *HTTPError
					if !tc.cutOff && !errors.As(err, &httpErr) {
						t.Fatalf("error %v is not an *HTTPError", err)
					}
					if piece, ok := leaks(err.Error(), token); ok {
						t.Fatalf("error leaks %q of the token: %s", piece, err)
					}
					if httpErr != nil && (httpErr.Body != "") != tc.quoted {
						t.Errorf("Body = %q, want an excerpt: %v", httpErr.Body, tc.quoted)
					}
					if tc.quoted && !strings.HasSuffix(strings.TrimRight(httpErr.Body, "y"), "[redacted]") {
						t.Errorf("Body = %q, want the token replaced at its end", httpErr.Body)
					}
				})
			}
		}
	}
}

// TestNon2xxResultIsAnError: a JSON-RPC result in an answer whose status is
// not 2xx is not trusted; a JSON-RPC error object still is the daemon's. The
// *HTTPError says which it was: a JSON-RPC result refused for its status, or
// an answer that is not JSON-RPC.
func TestNon2xxResultIsAnError(t *testing.T) {
	checkWording := func(t *testing.T, err error, result bool) {
		t.Helper()
		var httpErr *HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("error %v, want an *HTTPError", err)
		}
		text := err.Error()
		if got := strings.Contains(text, "JSON-RPC result with a non-2xx status"); got != result {
			t.Errorf("error %q: says it was a JSON-RPC result: %v, want %v", text, got, result)
		}
		if got := strings.Contains(text, "response is not JSON-RPC"); got == result {
			t.Errorf("error %q: says it was not JSON-RPC: %v, want %v", text, got, !result)
		}
	}
	for _, status := range []int{http.StatusMovedPermanently, http.StatusNotFound, http.StatusBadGateway} {
		c := server(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":{"utxos":[{"n":1}]}}`)
		})
		var out map[string]any
		err := c.Call(context.Background(), "m", nil, &out)
		var httpErr *HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != status {
			t.Errorf("Call, HTTP %d with a result: error %v, result %v; want an *HTTPError", status, err, out)
		}
		checkWording(t, err, true)
		var got []int
		err = c.CallStream(context.Background(), "m", nil, listUtxos(&got))
		if !errors.As(err, &httpErr) || httpErr.StatusCode != status {
			t.Errorf("CallStream, HTTP %d with a result: error %v; want an *HTTPError", status, err)
		}
		checkWording(t, err, true)
		if len(got) != 0 {
			t.Errorf("CallStream, HTTP %d: the result reached the StreamFunc: %v", status, got)
		}
	}
	// The same status with an answer that is not JSON-RPC, or is cut short
	// after its result, keeps saying so.
	for _, body := range []string{
		`<html>502 Bad Gateway</html>`,
		`{"jsonrpc":"2.0","id":1}`,
		`{"jsonrpc":"2.0","id":1,"result":{"utxos":[]},`,
	} {
		c := server(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			writeJSON(w, body)
		})
		checkWording(t, c.Call(context.Background(), "m", nil, nil), false)
		var got []int
		checkWording(t, c.CallStream(context.Background(), "m", nil, listUtxos(&got)), false)
	}
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":null,"error":{"code":401,"message":"Unauthorized"}}`)
	})
	var got []int
	err := c.CallStream(context.Background(), "m", nil, listUtxos(&got))
	if code, ok := ErrorCode(err); !ok || code != 401 {
		t.Errorf("CallStream, HTTP 401 with an error object: %v; want *Error 401", err)
	}
}

func TestMaxResponseBytesWithoutLimit(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"jsonrpc":"2.0","id":1,"result":{"utxos":[{"n":1}]}}`)
	}, WithMaxResponseBytes(math.MaxInt64))
	var out map[string]any
	if err := c.Call(context.Background(), "m", nil, &out); err != nil || out == nil {
		t.Errorf("Call: %v, %v", out, err)
	}
	var got []int
	if err := c.CallStream(context.Background(), "m", nil, listUtxos(&got)); err != nil || len(got) != 1 {
		t.Errorf("CallStream: %v, %v", got, err)
	}
}

// endless answers with prefix followed by up to max bytes of fill, then keeps
// the connection open until the client goes away: a hostile daemon.
func endless(prefix string, fill byte, max int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, prefix)
		chunk := []byte(strings.Repeat(string(fill), 32<<10))
		for sent := 0; sent < max; sent += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
	}
}

// TestCallStreamBoundsMemory: CallStream reads a list of any length, but a
// hostile answer must not make it buffer one value of any size, or track
// nesting of any depth, until the deadline.
func TestCallStreamBoundsMemory(t *testing.T) {
	const (
		limit   = 64 << 10
		timeout = 5 * time.Second
	)
	cases := map[string]struct {
		h     http.HandlerFunc
		check func(err error) bool
	}{
		"deep nesting in an unknown member": {endless(`{"jsonrpc":"2.0","id":1,"x":`, '[', 4<<20), func(err error) bool {
			var httpErr *HTTPError
			return errors.As(err, &httpErr)
		}},
		"deep nesting in the result": {endless(`{"jsonrpc":"2.0","id":1,"result":{"other":`, '[', 4<<20), func(err error) bool {
			return err != nil && strings.Contains(err.Error(), "decode result")
		}},
		"huge string in an unknown member": {endless(`{"jsonrpc":"2.0","id":1,"x":"`, 'a', 4<<20), func(err error) bool {
			return errors.Is(err, ErrResponseTooLarge)
		}},
		"huge number in an unknown member": {endless(`{"jsonrpc":"2.0","id":1,"x":1`, '1', 4<<20), func(err error) bool {
			return errors.Is(err, ErrResponseTooLarge)
		}},
		"huge error message": {endless(`{"jsonrpc":"2.0","id":1,"error":{"code":1,"message":"`, 'a', 4<<20), func(err error) bool {
			return errors.Is(err, ErrResponseTooLarge)
		}},
		"huge element": {endless(`{"jsonrpc":"2.0","id":1,"result":{"utxos":[{"n":1,"pad":"`, 'a', 4<<20), func(err error) bool {
			return errors.Is(err, ErrResponseTooLarge)
		}},
		"endless whitespace": {endless(`{"jsonrpc":"2.0","id":1,"result":`, ' ', 4<<20), func(err error) bool {
			return errors.Is(err, ErrResponseTooLarge)
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := server(t, tc.h, WithMaxResponseBytes(limit), WithDefaultTimeout(timeout))
			start := time.Now()
			var got []int
			err := c.CallStream(context.Background(), "m", nil, listUtxos(&got))
			if errors.Is(err, context.DeadlineExceeded) || time.Since(start) > timeout/2 {
				t.Fatalf("the call ran until the deadline: %v", err)
			}
			if !tc.check(err) {
				t.Errorf("error %v", err)
			}
		})
	}
}

// TestCallStreamErrorsDoNotQuoteTheResult: a result of the wrong kind is named
// by its kind, not quoted: it may echo the call's credentials, and has no
// length limit.
func TestCallStreamErrorsDoNotQuoteTheResult(t *testing.T) {
	const token = "tw_bearer-token-0123456789"
	echo := `"Bearer ` + token + strings.Repeat(" x", 50_000) + `"`
	cases := map[string]string{
		"scalar result":       `{"jsonrpc":"2.0","id":1,"result":` + echo + `}`,
		"list is a string":    `{"jsonrpc":"2.0","id":1,"result":{"utxos":` + echo + `}}`,
		"element is a string": `{"jsonrpc":"2.0","id":1,"result":{"utxos":[` + echo + `]}}`,
		"result is a token":   `{"jsonrpc":"2.0","id":1,"result":true}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			c := server(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, body) })
			var got []int
			err := c.CallStream(context.Background(), "m", nil, listUtxos(&got), WithBearerToken(token))
			if err == nil {
				t.Fatal("no error")
			}
			if piece, ok := leaks(err.Error(), token); ok {
				t.Errorf("error leaks %q: %.200s", piece, err)
			}
			if len(err.Error()) > 2*maxErrorBodyBytes {
				t.Errorf("error is %d bytes: %.200s", len(err.Error()), err)
			}
		})
	}
}

// echoingResult is a result type whose decoding error quotes what it was
// given, as some decoders do.
type echoingResult struct{}

var errEchoing = errors.New("refused")

// echoError is the part of echoingResult's error that quotes what it was
// given.
type echoError struct{ given string }

func (e *echoError) Error() string { return e.given }

func (*echoingResult) UnmarshalJSON(b []byte) error {
	return fmt.Errorf("%w: %w", errEchoing, &echoError{given: string(b)})
}

// errorChain returns err and every error errors.Unwrap (or an Unwrap
// returning a list) reaches from it: what an error reporter that records each
// layer of an error, such as sentry-go's, records.
func errorChain(err error) []error {
	var chain []error
	for todo := []error{err}; len(todo) > 0; {
		e := todo[0]
		todo = todo[1:]
		if e == nil {
			continue
		}
		chain = append(chain, e)
		switch u := e.(type) {
		case interface{ Unwrap() error }:
			todo = append(todo, u.Unwrap())
		case interface{ Unwrap() []error }:
			todo = append(todo, u.Unwrap()...)
		}
	}
	return chain
}

// TestDecodeErrorsAreScrubbed: a decoder's error may quote the server's
// answer, so its text is scrubbed and bounded, in every error the chain
// exposes to errors.Unwrap, while errors.Is still sees it.
func TestDecodeErrorsAreScrubbed(t *testing.T) {
	const token = "tw_bearer-token-0123456789"
	body := `{"jsonrpc":"2.0","id":1,"result":{"seen":"Bearer ` + token + strings.Repeat("x", 100_000) + `","utxos":[]}}`
	c := server(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, body) })
	check := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, errEchoing) {
			t.Fatalf("error %v does not wrap the decoder's", err)
		}
		var echo *echoError
		if !errors.As(err, &echo) {
			t.Fatalf("errors.As does not find the decoder's *echoError in %v", err)
		}
		for i, layer := range errorChain(err) {
			if piece, ok := leaks(layer.Error(), token); ok {
				t.Errorf("layer %d (%T) leaks %q: %.200s", i, layer, piece, layer)
			}
			if len(layer.Error()) > 2*maxErrorBodyBytes+100 {
				t.Errorf("layer %d (%T) is %d bytes", i, layer, len(layer.Error()))
			}
		}
	}
	t.Run("Call", func(t *testing.T) {
		check(t, c.Call(context.Background(), "m", nil, &echoingResult{}, WithBearerToken(token)))
	})
	t.Run("CallStream", func(t *testing.T) {
		check(t, c.CallStream(context.Background(), "m", nil, func(dec *json.Decoder, open json.Delim) error {
			for dec.More() {
				if _, err := jsonstream.ObjectKey(dec); err != nil {
					return err
				}
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					return err
				}
				if err := json.Unmarshal(raw, &echoingResult{}); err != nil {
					return err
				}
			}
			return nil
		}, WithBearerToken(token)))
	})
}

// TestErrorRecordsHTTPStatus: an error object is read whatever the status,
// and carries that status, so a client can tell the daemon's own answer (200)
// from one a proxy wrote or relayed (Relayed).
func TestErrorRecordsHTTPStatus(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusUnauthorized, http.StatusBadGateway} {
		c := server(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			writeJSON(w, `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"bad"}}`)
		})
		for name, call := range map[string]func() error{
			"Call": func() error { return c.Call(context.Background(), "m", nil, nil) },
			"CallStream": func() error {
				var got []int
				return c.CallStream(context.Background(), "m", nil, listUtxos(&got))
			},
		} {
			err := call()
			var rpcErr *Error
			if !errors.As(err, &rpcErr) || rpcErr.Code != -32602 || rpcErr.HTTPStatus != status {
				t.Fatalf("%s, HTTP %d: err = %#v", name, status, err)
			}
			if got, want := rpcErr.Relayed(), status != http.StatusOK; got != want {
				t.Errorf("%s, HTTP %d: Relayed() = %v, want %v", name, status, got, want)
			}
		}
	}
	if (&Error{Code: 1}).Relayed() {
		t.Error("an Error not read from an answer must not read as relayed")
	}
}

// TestAnswerBodiesAreNotQuoted: an *HTTPError keeps no excerpt of a JSON-RPC
// answer, nor of a body that reads like one (an answer cut short or garbled,
// or a proxy echoing the request, plain or escaped). Such a body can carry a
// secret the client cannot know, here a key in hex that no scrub recognises.
// Each case says whether its body is quoted, so the rule is pinned by the
// cases and not read back from the code under test.
func TestAnswerBodiesAreNotQuoted(t *testing.T) {
	const (
		token = "eyJ0eXAiOiJKV1QiLCJhbGciOiJFZERTQSJ9.eyJpZCI6NDIsInBlcm1pc3Npb25zIjpbIkFkbWluIl19.c2lnbmF0dXJlLWJ5dGVz"
		// A key in hex, as keys.import sends it and accounts.export_view_key
		// answers with: neither one of the client's credentials nor shaped
		// like a token.
		key = "8f3e5b2a9c1d4e7f6a0b3c5d7e9f1a2b4c6d8e0f1a3b5c7d9e1f3a5b7c9d1e3f"
	)
	answer := `{"jsonrpc":"2.0","id":1,"result":{"view_secret_key":"` + key + `","token":"` + token + `"}}`
	type bodyCase struct {
		name   string
		status int
		body   string
		// echo, when set, builds the body from the request the client sent,
		// whose params carry key.
		echo   func(req []byte) string
		result bool // a JSON-RPC result refused for its status
		quoted bool // the *HTTPError keeps an excerpt of the body
		// cut: the body ends inside a value, which CallStream reports as
		// a failed read rather than an *HTTPError.
		cut bool
	}
	cases := []bodyCase{
		{name: "result under 502", status: http.StatusBadGateway, body: answer, result: true},
		{name: "result under 401", status: http.StatusUnauthorized, body: answer, result: true},
		{name: "result cut short", status: http.StatusOK, body: answer[:len(answer)-40], cut: true},
		{name: "result without jsonrpc, cut", status: http.StatusBadGateway, body: `{"id":1,"result":{"view_secret_key":"` + key + `","token":"` + token, cut: true},
		{name: "params without jsonrpc", status: http.StatusBadGateway, body: `{"id":1,"method":"keys.import","params":{"secret_key":"` + key + `"}}`},
		{name: "echoed request", status: http.StatusBadGateway, echo: func(req []byte) string { return "<pre>" + string(req) + "</pre>" }},
		{name: "token in a proxy page", status: http.StatusBadGateway, body: `<html>bad token ` + token + ` refused</html>`, quoted: true},
		{name: "token start in a proxy page", status: http.StatusBadGateway, body: `<html>bad token ` + token[:24], quoted: true},

		// A proxy that refuses the request may embed it in its answer
		// escaped: as a JSON string (once or twice), or in an HTML page.
		{name: "request in a JSON string", status: http.StatusForbidden, echo: func(req []byte) string {
			out, _ := json.Marshal(map[string]any{"message": "Forbidden", "request": map[string]string{"raw_body": string(req)}})
			return string(out)
		}},
		{name: "request escaped twice", status: http.StatusForbidden, echo: func(req []byte) string {
			once, _ := json.Marshal(string(req))
			out, _ := json.Marshal(map[string]string{"error": "upstream refused " + string(once)})
			return string(out)
		}},
		{name: "request in an html/template page", status: http.StatusForbidden, echo: func(req []byte) string {
			var page strings.Builder
			_ = template.Must(template.New("").Parse(`<html><pre>{{.}}</pre></html>`)).Execute(&page, string(req))
			return page.String()
		}},
		{name: "request with &quot;", status: http.StatusForbidden, echo: func(req []byte) string {
			return "<html><pre>" + strings.ReplaceAll(string(req), `"`, "&quot;") + "</pre></html>"
		}},
		{name: "request percent-encoded", status: http.StatusForbidden, echo: func(req []byte) string {
			return `<html><a href="/retry?body=` + url.QueryEscape(string(req)) + `">retry</a></html>`
		}},
		// Or in a form that leaves no JSON-RPC member whole as received,
		// which removing control characters and invalid UTF-8 for the
		// excerpt joins up again: UTF-16, or a line break every few
		// characters.
		{name: "request in UTF-16LE", status: http.StatusForbidden, echo: func(req []byte) string {
			return utf16LE("<html><pre>" + string(req) + "</pre></html>")
		}},
		{name: "request split by CR LF", status: http.StatusForbidden, echo: func(req []byte) string {
			return "<html><pre>" + splitEvery(string(req), "\r\n", 4) + "</pre></html>"
		}},
		// No such check sees every form a proxy may echo the request in,
		// such as one with a character cleaning keeps inside each member
		// name; the excerpt is kept then, but not a run of 64 or more hex
		// digits in it, the form of the key, wherever the excerpt ends.
		{name: "request with broken member names", status: http.StatusForbidden, quoted: true, echo: func(req []byte) string {
			return "<html><pre>" + strings.NewReplacer("jsonrpc", "json\u200brpc", `"params"`, `"par\u200bams"`).Replace(string(req)) + "</pre></html>"
		}},
		{name: "key in a proxy page", status: http.StatusBadGateway, quoted: true, body: `<html>upstream refused key ` + key + `</html>`},
		{name: "key across the excerpt's end", status: http.StatusBadGateway, quoted: true,
			body: `<html>` + strings.Repeat("z", maxErrorBodyBytes-20-len(`<html>`)) + key + `</html>`},
	}
	// An answer without its jsonrpc member (garbled, or rewritten by a
	// proxy), embedded with its quotes escaped in each form an echo may give
	// them.
	for _, q := range []string{`\"`, `\\\"`, `&quot;`, `&QUOT;`, `&#34;`, `&#034;`, `&#x22;`, `&#X0022;`, `\u0022`, `\x22`, `%22`, `'`, `&#39;`, `\u0027`} {
		cases = append(cases, bodyCase{
			name:   "answer without jsonrpc, quotes written " + q,
			status: http.StatusBadGateway,
			body:   `<html>upstream answered {` + q + `id` + q + `:1,` + q + `result` + q + `:{` + q + `view_secret_key` + q + `:` + q + key + q + `}}</html>`,
		})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := server(t, func(w http.ResponseWriter, r *http.Request) {
				body := tc.body
				if tc.echo != nil {
					req, err := io.ReadAll(r.Body)
					if err != nil {
						t.Errorf("read request: %v", err)
					}
					body = tc.echo(req)
				}
				w.WriteHeader(tc.status)
				writeJSON(w, body)
			})
			params := map[string]string{"secret_key": key}
			var got []int
			for i, err := range []error{
				c.Call(context.Background(), "keys.import", params, nil),
				c.CallStream(context.Background(), "keys.import", params, listUtxos(&got)),
			} {
				if err == nil {
					t.Fatal("no error")
				}
				for _, secret := range []string{token, key} {
					if piece, ok := leaks(err.Error(), secret); ok {
						t.Errorf("call %d: error leaks %q of a secret: %s", i, piece, err)
					}
				}
				if strings.Contains(err.Error(), "eyJ") {
					t.Errorf("call %d: error keeps the start of the token: %s", i, err)
				}
				var httpErr *HTTPError
				if !errors.As(err, &httpErr) {
					if tc.cut && i == 1 {
						continue
					}
					t.Fatalf("call %d: error %v is not an *HTTPError", i, err)
				}
				if httpErr.result != tc.result {
					t.Errorf("call %d: result = %v, want %v (%s)", i, httpErr.result, tc.result, err)
				}
				if quoted := httpErr.Body != ""; quoted != tc.quoted {
					t.Errorf("call %d: Body = %q, want an excerpt: %v", i, httpErr.Body, tc.quoted)
				}
			}
		})
	}
	// A proxy's page without such members keeps its (scrubbed) excerpt.
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		writeJSON(w, `<html>502 Bad Gateway</html>`)
	})
	err := c.Call(context.Background(), "m", nil, nil)
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Body != "<html>502 Bad Gateway</html>" {
		t.Errorf("proxy page: %v, Body %q", err, httpErr.Body)
	}
}

// TestRedactHexRuns: an *HTTPError excerpt replaces every run of 64 or more
// hex digits, in either case, and nothing shorter.
func TestRedactHexRuns(t *testing.T) {
	const key = "8f3e5b2a9c1d4e7f6a0b3c5d7e9f1a2b4c6d8e0f1a3b5c7d9e1f3a5b7c9d1e3f"
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"no hex here: xyz", "no hex here: xyz"},
		{key[:63], key[:63]},
		{key, "[redacted]"},
		{strings.ToUpper(key), "[redacted]"},
		{key + "0", "[redacted]"},
		{key + key, "[redacted]"},
		{"0x" + key, "0x[redacted]"},
		{`{"secret_key":"` + key + `"}`, `{"secret_key":"[redacted]"}`},
		{key + " " + key[:63] + " " + key, "[redacted] " + key[:63] + " [redacted]"},
		{"é" + key + "é", "é[redacted]é"},
		{"id " + key[:32] + "-" + key[32:], "id " + key[:32] + "-" + key[32:]},
	} {
		if got := redactHexRuns(tc.in); got != tc.want {
			t.Errorf("redactHexRuns(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// utf16LE encodes s as UTF-16LE, after a byte order mark.
func utf16LE(s string) string {
	out := []byte{0xff, 0xfe}
	for _, u := range utf16.Encode([]rune(s)) {
		out = append(out, byte(u), byte(u>>8))
	}
	return string(out)
}

// splitEvery returns s with sep after every n bytes.
func splitEvery(s, sep string, n int) string {
	var b strings.Builder
	for len(s) > n {
		b.WriteString(s[:n] + sep)
		s = s[n:]
	}
	b.WriteString(s)
	return b.String()
}

// TestLongErrorBodiesAreNotQuoted: an *HTTPError quotes only a body it has
// looked through whole for JSON-RPC, which is at most maxErrorScanBytes long,
// through Call and CallStream alike. A JSON-RPC member anywhere in that body
// means no excerpt, and so does a longer body, in which one could come later.
func TestLongErrorBodiesAreNotQuoted(t *testing.T) {
	const page = "<html>502 Bad Gateway</html>"
	// padded is page, spaces and tail, n bytes in all.
	padded := func(n int, tail string) string {
		return page + strings.Repeat(" ", n-len(page)-len(tail)) + tail
	}
	for _, tc := range []struct {
		name   string
		body   string
		quoted bool
	}{
		{"at the limit", padded(maxErrorScanBytes, ""), true},
		{"a byte over the limit", padded(maxErrorScanBytes+1, ""), false},
		{"far over the limit", padded(8<<20, ""), false},
		{"a member at the end of the limit", padded(maxErrorScanBytes, `"params`), false},
		{"a member past the limit", padded(maxErrorScanBytes+len(`"params`), `"params`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := server(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, tc.body)
			})
			var got []int
			for i, err := range []error{
				c.Call(context.Background(), "m", nil, nil),
				c.CallStream(context.Background(), "m", nil, listUtxos(&got)),
			} {
				var httpErr *HTTPError
				if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusBadGateway {
					t.Fatalf("call %d: error %v, want an *HTTPError with status 502", i, err)
				}
				want := ""
				if tc.quoted {
					want = page
				}
				if httpErr.Body != want {
					t.Errorf("call %d: Body = %q, want %q", i, httpErr.Body, want)
				}
			}
		})
	}
}

// TestErrorBodyScanIsBounded: what httpError does with a body is bounded by
// maxErrorScanBytes, however long the body (Call reads one of up to
// DefaultMaxResponseBytes whole), so that a server answering each call with
// a 64 MiB error page cannot cost the caller seconds of CPU after the read,
// where the call's deadline cannot stop it. It is measured in memory
// allocated, not in time, so that the test does not depend on the machine or
// its load: the check copies what it looks through, to lower case.
func TestErrorBodyScanIsBounded(t *testing.T) {
	const line = "<p>Internal Server Error</p>\n"
	body := []byte(strings.Repeat(line, DefaultMaxResponseBytes/len(line)))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	httpErr := httpError(http.StatusInternalServerError, body, false, false, nil)
	runtime.ReadMemStats(&after)
	if httpErr.Body != "" {
		t.Errorf("Body = %.40q..., want none for a %d-byte body", httpErr.Body, len(body))
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > 4*maxErrorScanBytes {
		t.Errorf("httpError allocated %d bytes for a %d-byte body, want at most %d", n, len(body), 4*maxErrorScanBytes)
	}
}
