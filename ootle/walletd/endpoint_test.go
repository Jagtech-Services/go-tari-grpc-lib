package walletd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// TestNew_EndpointPath pins the rule New documents: /json_rpc is appended
// only to a URL with no path; a URL with a path is the endpoint as given, so
// a daemon behind a path-prefixed proxy needs the full endpoint.
func TestNew_EndpointPath(t *testing.T) {
	var (
		mu   sync.Mutex
		path string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		path = r.URL.Path
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	t.Cleanup(srv.Close)
	for in, want := range map[string]string{
		"":                  "/json_rpc",
		"/":                 "/json_rpc",
		"/json_rpc":         "/json_rpc",
		"/walletd":          "/walletd",
		"/walletd/":         "/walletd/",
		"/walletd/json_rpc": "/walletd/json_rpc",
	} {
		c, err := New(srv.URL+in, WithAPIKey("k"))
		if err != nil {
			t.Fatal(err)
		}
		var out json.RawMessage
		if err := c.Call(context.Background(), MethodWalletGetInfo, struct{}{}, &out); err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		mu.Lock()
		got := path
		mu.Unlock()
		if got != want {
			t.Errorf("New(base + %q) posted to %q, want %q", in, got, want)
		}
	}
}
