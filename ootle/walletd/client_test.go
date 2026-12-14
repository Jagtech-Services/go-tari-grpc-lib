package walletd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

func TestNew_Endpoint(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{MethodWalletGetInfo: rawResult(`{"version":"0.57.0","network":"esmeralda","network_byte":38}`)})
	// The fake serves /json_rpc only: a base URL with no path or "/" gets it
	// appended, and the full endpoint works as given.
	for _, base := range []string{f.srv.URL, f.srv.URL + "/", f.srv.URL + "/json_rpc"} {
		c, err := New(base)
		if err != nil {
			t.Fatalf("New(%q): %v", base, err)
		}
		if _, err := c.WalletInfo(context.Background()); err != nil {
			t.Errorf("WalletInfo via %q: %v", base, err)
		}
	}
	for _, bad := range []string{"", "ftp://127.0.0.1:1", "http://", "127.0.0.1:9000"} {
		if _, err := New(bad); err == nil || !strings.HasPrefix(err.Error(), "walletd: ") {
			t.Errorf("New(%q) = %v, want a walletd: error", bad, err)
		}
	}
}

// TestClient_ErrorsDoNotRevealTheURL: the base URL may carry credentials, so
// no error may quote it.
func TestClient_ErrorsDoNotRevealTheURL(t *testing.T) {
	for _, base := range []string{
		"http://gw:s3cret-pw@127.0.0.1:1/s3cret-path", // unreachable
		"http://gw:s3cret-pw/x@127.0.0.1:1",           // unparseable
		"http://127.0.0.1:1/%zzs3cret-path",           // unparseable
	} {
		c, err := New(base, WithAPIKey("tw_s3cret-key"))
		if err == nil {
			_, err = c.GetAccount(context.Background(), AccountByName("payments"))
		}
		if err == nil {
			t.Fatalf("%s: no error", base)
		}
		for _, secret := range []string{"s3cret", "gw:"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error reveals %q: %v", secret, err)
			}
		}
	}
}

func TestClient_DoesNotFollowRedirects(t *testing.T) {
	var landed atomic.Int32
	landing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		landed.Add(1)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":` + accountJSON + `}`))
	}))
	defer landing.Close()
	for _, code := range []int{301, 302, 303, 307, 308} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, landing.URL+"/json_rpc", code)
			}))
			defer srv.Close()
			c, err := New(srv.URL, WithAPIKey("tw_key"))
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.GetAccount(context.Background(), AccountByName("payments"))
			var he *jsonrpc.HTTPError
			if !errors.As(err, &he) || he.StatusCode != code || !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", code)) {
				t.Fatalf("err = %v, want an HTTP %d error", err, code)
			}
		})
	}
	if n := landed.Load(); n != 0 {
		t.Errorf("the redirect target was hit %d times", n)
	}
}

// exactBodyServer answers every request with a JSON-RPC response whose result
// is result, padded with spaces to exactly size bytes.
func exactBodyServer(t *testing.T, result string, size int) *httptest.Server {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"result":` + result + `}`
	if len(body) > size {
		t.Fatalf("body is %d bytes, more than %d", len(body), size)
	}
	padded := body + strings.Repeat(" ", size-len(body))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(padded))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestClient_ResponseSizeLimit(t *testing.T) {
	limits := []int64{4096}
	if !testing.Short() {
		limits = append(limits, 0) // 0: the default, 64 MiB
	}
	for _, limit := range limits {
		size := limit
		var opts []Option
		if limit == 0 {
			size = jsonrpc.DefaultMaxResponseBytes
		} else {
			opts = append(opts, WithMaxResponseBytes(limit))
		}
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			for _, tc := range []struct {
				size    int64
				wantErr bool
			}{{size, false}, {size + 1, true}} {
				srv := exactBodyServer(t, accountJSON, int(tc.size))
				c, err := New(srv.URL, append([]Option{WithAPIKey("tw_key")}, opts...)...)
				if err != nil {
					t.Fatal(err)
				}
				_, err = c.GetAccount(context.Background(), AccountByName("payments"))
				switch {
				case tc.wantErr && !errors.Is(err, jsonrpc.ErrResponseTooLarge):
					t.Errorf("%d bytes: err = %v, want ErrResponseTooLarge", tc.size, err)
				case !tc.wantErr && err != nil:
					t.Errorf("%d bytes: %v", tc.size, err)
				}
			}
		})
	}
}

func TestCall_NilParamsSendsEmptyObject(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{
		MethodSettingsGet: rawResult(`{}`),
		"custom.method":   rawResult(`{"ok":true}`),
	})
	c := f.client(t, WithAPIKey("tw_key"))
	if err := c.Call(context.Background(), MethodSettingsGet, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.paramsOf(t, MethodSettingsGet); got != `{}` {
		t.Errorf("params = %s, want {}", got)
	}
	var out struct{ OK bool }
	if err := c.Call(context.Background(), "custom.method", map[string]int{"a": 1}, &out); err != nil || !out.OK {
		t.Fatalf("custom call: %v %+v", err, out)
	}
	if got := f.paramsOf(t, "custom.method"); got != `{"a":1}` {
		t.Errorf("params = %s", got)
	}
}

// TestCall_NullParamsSendsEmptyObject: params that encode as null (typed nils)
// are sent as {}, as an untyped nil is; params that cannot be encoded are
// never sent, so a submit is not ambiguous.
func TestCall_NullParamsSendsEmptyObject(t *testing.T) {
	var nilIface any = (*AccountsGetBalancesRequest)(nil)
	null := json.RawMessage(`null`)
	for name, params := range map[string]any{
		"nil pointer":              (*AccountsGetBalancesRequest)(nil),
		"nil pointer in interface": nilIface,
		"nil map":                  map[string]any(nil),
		"nil slice":                []any(nil),
		"nil raw message":          json.RawMessage(nil),
		"raw null":                 null,
		"pointer to raw null":      &null,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{MethodSettingsGet: rawResult(`{}`)})
			c := f.client(t, WithAPIKey("tw_key"))
			if err := c.Call(context.Background(), MethodSettingsGet, params, nil); err != nil {
				t.Fatal(err)
			}
			if got := f.paramsOf(t, MethodSettingsGet); got != `{}` {
				t.Errorf("params = %s, want {}", got)
			}
		})
	}
	f := newFakeWalletd(t, map[string]handler{MethodTransactionsSubmit: rawResult(`{}`)})
	c := f.client(t, WithAPIKey("tw_key"))
	err := c.Call(context.Background(), MethodTransactionsSubmit, map[string]any{"x": func() {}}, nil)
	if err == nil || IsAmbiguousSubmit(err) || !errors.Is(err, jsonrpc.ErrNotSent) || len(f.Calls()) != 0 {
		t.Errorf("unencodable params: %v (sent %d requests)", err, len(f.Calls()))
	}
}

// TestClient_APIKeyIsSentDirectly: with an API key the client never calls
// auth.request, sends the key itself as the bearer, and names the account as
// accounts.get expects.
func TestClient_APIKeyIsSentDirectly(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{
		MethodAccountsGet:        rawResult(accountJSON),
		MethodAccountsGetDefault: rawResult(accountJSON),
		MethodAuthRequest:        rawResult(`{"token":"should-not-be-used"}`),
	})
	c := f.client(t, WithAPIKey("tw_static-key"))
	ctx := context.Background()
	if _, err := c.GetAccount(ctx, AccountByName("payments")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetAccount(ctx, AccountByAddress(mustComponent(t, walletComponent))); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetDefaultAccount(ctx); err != nil {
		t.Fatal(err)
	}
	calls := f.Calls()
	if len(calls) != 3 {
		t.Fatalf("calls = %v", f.methods())
	}
	want := []struct{ method, params string }{
		{MethodAccountsGet, `{"name_or_address":{"Name":"payments"}}`},
		{MethodAccountsGet, `{"name_or_address":{"ComponentAddress":"` + walletComponent + `"}}`},
		{MethodAccountsGetDefault, `{}`},
	}
	for i, w := range want {
		if calls[i].Method != w.method || compactJSON(t, calls[i].Params) != w.params {
			t.Errorf("call %d = %s %s, want %s %s", i, calls[i].Method, calls[i].Params, w.method, w.params)
		}
		if calls[i].Auth != "Bearer tw_static-key" {
			t.Errorf("call %d Authorization = %q", i, calls[i].Auth)
		}
	}
}

// TestClient_UnauthenticatedMethodsSendNoAuthorization: methods that need no
// credential are sent without one, with or without an API key, and never
// trigger auth.request.
func TestClient_UnauthenticatedMethodsSendNoAuthorization(t *testing.T) {
	for _, apiKey := range []string{"", "tw_key"} {
		f := newFakeWalletd(t, map[string]handler{
			MethodWalletGetInfo: rawResult(`{"version":"0.57.0","network":"esmeralda","network_byte":38}`),
			MethodAuthMethod:    rawResult(`{"method":"none"}`),
			MethodAuthRequest:   rawResult(`{"token":"tok"}`),
		})
		c := f.client(t, WithAPIKey(apiKey))
		ctx := context.Background()
		if _, err := c.WalletInfo(ctx); err != nil {
			t.Fatal(err)
		}
		mode, err := c.AuthMethod(ctx)
		if err != nil || mode != AuthModeNone {
			t.Fatalf("AuthMethod = %q, %v", mode, err)
		}
		for _, call := range f.Calls() {
			if call.Auth != "" {
				t.Errorf("api key %q: %s sent Authorization %q", apiKey, call.Method, call.Auth)
			}
		}
		if f.count(MethodAuthRequest) != 0 {
			t.Errorf("api key %q: auth.request was called", apiKey)
		}
	}
}

func TestCall_UnknownMethod(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{MethodAuthRequest: rawResult(`{"token":"tok"}`)})
	ctx := context.Background()

	// Anonymous mode: no permissions are known, so no token is requested.
	err := f.client(t).Call(ctx, "future.method", nil, nil)
	if !IsMethodNotFound(err) || f.count(MethodAuthRequest) != 0 {
		t.Fatalf("err = %v, calls = %v", err, f.methods())
	}
	if got := f.Calls()[0].Auth; got != "" {
		t.Errorf("Authorization = %q", got)
	}

	// With WithAnonymousPermissions the token is requested for those.
	err = f.client(t).Call(ctx, "future.method", nil, nil, WithAnonymousPermissions(PermSettings(CrudRead)))
	if !IsMethodNotFound(err) {
		t.Fatal(err)
	}
	if got := f.paramsOf(t, MethodAuthRequest); got != `{"permissions":[{"Settings":"Read"}],"credentials":"None"}` {
		t.Errorf("auth.request params = %s", got)
	}

	// With an API key it is sent with the key.
	_ = f.client(t, WithAPIKey("tw_key")).Call(ctx, "future.method", nil, nil)
	calls := f.Calls()
	if last := calls[len(calls)-1]; last.Auth != "Bearer tw_key" {
		t.Errorf("Authorization = %q", last.Auth)
	}
}

func TestClient_Errors(t *testing.T) {
	ctx := context.Background()

	t.Run("JSON-RPC error", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodAccountsGet: rpcError(404, "Account with name or address 'x' not found")})
		_, err := f.client(t, WithAPIKey("k")).GetAccount(ctx, AccountByName("x"))
		var rpcErr *jsonrpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != 404 || !IsNotFound(err) {
			t.Fatalf("err = %v", err)
		}
		want := "walletd: accounts.get: daemon error 404: Account with name or address 'x' not found"
		if err.Error() != want {
			t.Errorf("err = %q, want %q", err, want)
		}
	})

	t.Run("not JSON-RPC", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "<html>bad gateway</html>", http.StatusBadGateway)
		}))
		defer srv.Close()
		c, _ := New(srv.URL, WithAPIKey("k"))
		_, err := c.GetAccount(ctx, AccountByName("x"))
		var he *jsonrpc.HTTPError
		if !errors.As(err, &he) || he.StatusCode != 502 || !strings.Contains(err.Error(), "HTTP 502") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("421 host check", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Misdirected Request", http.StatusMisdirectedRequest)
		}))
		defer srv.Close()
		c, _ := New(srv.URL, WithAPIKey("k"))
		_, err := c.GetAccount(ctx, AccountByName("x"))
		if !strings.Contains(err.Error(), "HTTP 421") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("missing required member", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodAccountsGet: rawResult(`{"account":{"name":null}}`)})
		_, err := f.client(t, WithAPIKey("k")).GetAccount(ctx, AccountByName("x"))
		if err == nil || !strings.Contains(err.Error(), "decode result") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("null result", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodAccountsGet: rawResult(`null`)})
		_, err := f.client(t, WithAPIKey("k")).GetAccount(ctx, AccountByName("x"))
		if err == nil {
			t.Fatal("no error")
		}
	})

	t.Run("empty account reference", func(t *testing.T) {
		f := newFakeWalletd(t, nil)
		_, err := f.client(t, WithAPIKey("k")).GetAccount(ctx, ComponentAddressOrName{})
		if err == nil || len(f.Calls()) != 0 {
			t.Fatalf("err = %v, calls = %v", err, f.methods())
		}
	})
}

// TestCall_DecodesIntoAny: Call decodes into any value encoding/json can.
func TestCall_DecodesIntoAny(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{MethodSettingsGet: rawResult(`{"indexer_url":"http://indexer"}`)})
	var out map[string]json.RawMessage
	if err := f.client(t, WithAPIKey("k")).Call(context.Background(), MethodSettingsGet, nil, &out); err != nil {
		t.Fatal(err)
	}
	if string(out["indexer_url"]) != `"http://indexer"` {
		t.Errorf("out = %v", out)
	}
}
