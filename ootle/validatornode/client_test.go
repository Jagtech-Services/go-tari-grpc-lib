package validatornode

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// TestRequestEnvelope checks every request is a JSON-RPC 2.0 POST with a
// fresh numeric id and object params ({} for a method without params, as the
// upstream client sends).
func TestRequestEnvelope(t *testing.T) {
	node := serveResult(t, `{"size":0}`)
	c := node.client()
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := c.GetMempoolStats(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Call(ctx, MethodGetMempoolStats, nil, nil); err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for i, r := range node.requests() {
		if r.HTTPMethod != http.MethodPost || r.Path != "/json_rpc" || r.ContentType != "application/json" {
			t.Errorf("request %d: %s %s %s", i, r.HTTPMethod, r.Path, r.ContentType)
		}
		var id uint64
		if err := json.Unmarshal(r.Request.ID, &id); err != nil {
			t.Errorf("request %d: id %s is not a number", i, r.Request.ID)
		}
		if ids[string(r.Request.ID)] {
			t.Errorf("request %d reuses id %s", i, r.Request.ID)
		}
		ids[string(r.Request.ID)] = true
		if r.Request.JSONRPC != "2.0" || r.Request.Method != MethodGetMempoolStats || string(r.Request.Params) != `{}` {
			t.Errorf("request %d: %+v", i, r.Request)
		}
	}
	if len(ids) != 4 {
		t.Errorf("%d requests", len(ids))
	}
}

func TestEndpointPath(t *testing.T) {
	for suffix, want := range map[string]string{"": "/json_rpc", "/": "/json_rpc", "/json_rpc": "/json_rpc", "/vn/json_rpc": "/vn/json_rpc"} {
		node := serveResult(t, `{"size":0}`)
		c, err := New(node.srv.URL + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.GetMempoolStats(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := node.last().Path; got != want {
			t.Errorf("endpoint %q: path %q, want %q", suffix, got, want)
		}
	}
}

func TestNewErrors(t *testing.T) {
	for _, endpoint := range []string{"", "127.0.0.1:18200", "ftp://127.0.0.1:18200", "http://", "http://[::1"} {
		c, err := New(endpoint)
		if err == nil || c != nil {
			t.Errorf("New(%q) = %v, %v", endpoint, c, err)
			continue
		}
		if !strings.HasPrefix(err.Error(), "validatornode: ") {
			t.Errorf("New(%q): error %q lacks the prefix", endpoint, err)
		}
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"size":1}}`))
	}))
	t.Cleanup(target.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/json_rpc", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirect.Close)

	c, err := New(redirect.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.GetMempoolStats(context.Background())
	var he *jsonrpc.HTTPError
	if !errors.As(err, &he) || he.StatusCode != http.StatusTemporaryRedirect {
		t.Errorf("error %v, want HTTP 307", err)
	}
	if hits.Load() != 0 {
		t.Error("the redirect was followed")
	}
}

func TestMaxResponseBytes(t *testing.T) {
	node := serveResult(t, `{"size":1,"padding":"`+strings.Repeat("x", 4096)+`"}`)
	c, err := New(node.srv.URL, WithMaxResponseBytes(1024))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetMempoolStats(context.Background()); !errors.Is(err, jsonrpc.ErrResponseTooLarge) {
		t.Errorf("error %v, want ErrResponseTooLarge", err)
	}
	c, err = New(node.srv.URL, WithMaxResponseBytes(8192))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.GetMempoolStats(context.Background()); err != nil || got.Size != 1 {
		t.Errorf("within the limit: %v, %v", got, err)
	}
}

func TestDefaultTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	c, err := New(srv.URL, WithDefaultTimeout(50*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = c.GetIdentity(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error %v, want a deadline", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
}

type countingTransport struct {
	n    atomic.Int32
	next http.RoundTripper
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return c.next.RoundTrip(r)
}

func TestWithHTTPClient(t *testing.T) {
	node := serveResult(t, `{"size":2}`)
	rt := &countingTransport{next: http.DefaultTransport}
	c, err := New(node.srv.URL, WithHTTPClient(&http.Client{Transport: rt}))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.GetMempoolStats(context.Background()); err != nil || got.Size != 2 {
		t.Fatalf("%v, %v", got, err)
	}
	if rt.n.Load() != 1 {
		t.Errorf("transport used %d times", rt.n.Load())
	}
}

// TestCallDecoding checks Call decodes this package's result types strictly
// and any other type with encoding/json, and skips a nil result.
func TestCallDecoding(t *testing.T) {
	ctx := context.Background()
	c := serveResult(t, `{"deleted":3,"extra":true}`).client()
	c.rejectUnknown = false

	var own ClearDiagnosticEventsResponse
	if err := c.Call(ctx, MethodClearDiagnosticEvents, ClearDiagnosticEventsRequest{}, &own); err != nil || own.Deleted != 3 {
		t.Errorf("own type: %+v, %v", own, err)
	}
	var wrong CreateBackupSnapshotResponse
	if err := c.Call(ctx, MethodCreateBackupSnapshot, nil, &wrong); !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("own type, missing member: %v", err)
	}
	var foreign map[string]any
	if err := c.Call(ctx, MethodClearDiagnosticEvents, nil, &foreign); err != nil || foreign["deleted"] != 3.0 {
		t.Errorf("foreign type: %v, %v", foreign, err)
	}
	var lenient struct{ Path string }
	if err := c.Call(ctx, MethodCreateBackupSnapshot, nil, &lenient); err != nil || lenient.Path != "" {
		t.Errorf("foreign struct: %+v, %v", lenient, err)
	}
	if err := c.Call(ctx, MethodClearDiagnosticEvents, nil, nil); err != nil {
		t.Errorf("nil result: %v", err)
	}
	if err := c.Call(ctx, "get_bogus", nil, nil); err != nil {
		t.Errorf("a method outside the table: %v", err)
	}
	// A JSON-RPC error with a nil result is still an error.
	if err := serveError(t, CodeMethodNotFound, "Method `get_bogus` not found").client().Call(ctx, "get_bogus", nil, nil); !IsMethodNotFound(err) {
		t.Errorf("unknown method: %v", err)
	}
}

func TestConcurrentCalls(t *testing.T) {
	c := serveBody(t, 200, readFixture(t, "get_identity")).client()
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.GetIdentity(context.Background())
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

// The tests below are ported from go-tari-ootle-explorer's
// internal/vnclient, which this package replaces. Its RPCError, StatusError,
// DecodeError and NetworkError are here *jsonrpc.Error, *jsonrpc.HTTPError,
// ErrInvalidResponse (or *jsonrpc.HTTPError for an answer that is not
// JSON-RPC at all) and jsonrpc.ErrNotSent.

func TestExplorerPortRPCErrorMethodNotFound(t *testing.T) {
	node := serveBody(t, 200, []byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32601,\"message\":\"Method `get_bogus` not found\",\"data\":null}}"))
	_, err := node.client().GetIdentity(context.Background())
	var rpcErr *jsonrpc.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != CodeMethodNotFound || rpcErr.Message != "Method `get_bogus` not found" || !IsMethodNotFound(err) {
		t.Errorf("error %v", err)
	}
}

func TestExplorerPortStatusError(t *testing.T) {
	_, err := serveBody(t, http.StatusServiceUnavailable, []byte(`{"error":"unavailable"}`)).client().GetIdentity(context.Background())
	var he *jsonrpc.HTTPError
	if !errors.As(err, &he) || he.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("error %v, want HTTP 503", err)
	}
}

func TestExplorerPortNotJSONRPC(t *testing.T) {
	_, err := serveBody(t, http.StatusOK, []byte("not json")).client().GetIdentity(context.Background())
	var he *jsonrpc.HTTPError
	if !errors.As(err, &he) || he.StatusCode != http.StatusOK {
		t.Errorf("error %v, want an HTTPError", err)
	}
}

func TestExplorerPortResultShapeMismatch(t *testing.T) {
	_, err := serveResult(t, `"unexpected string, not an object"`).client().GetIdentity(context.Background())
	if !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("error %v, want ErrInvalidResponse", err)
	}
}

func TestExplorerPortNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c, err := New(url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetIdentity(context.Background()); !errors.Is(err, jsonrpc.ErrNotSent) {
		t.Errorf("error %v, want ErrNotSent", err)
	}
}

func TestExplorerPortGetCommitteeParams(t *testing.T) {
	node := serveBody(t, 200, readFixture(t, "get_committee"))
	sa := mustParse(t, ParseSubstateAddress, saV3)
	if _, err := node.client().GetCommittee(context.Background(), 10990, sa); err != nil {
		t.Fatal(err)
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(node.last().Request.Params, &params); err != nil {
		t.Fatal(err)
	}
	if len(params) != 2 || string(params["epoch"]) != "10990" || string(params["substate_address"]) != `"`+saV3+`"` {
		t.Errorf("params %s", node.last().Request.Params)
	}
}
