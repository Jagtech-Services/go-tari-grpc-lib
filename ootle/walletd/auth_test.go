package walletd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// fakeJWT returns a token shaped like the daemon's: a JWT whose claims are
// upstream's Claims (permissions, exp, delegated, delegation_id; no iat).
func fakeJWT(exp int64, tag string) string {
	enc := base64.RawURLEncoding.EncodeToString
	claims := fmt.Sprintf(`{"permissions":[{"Accounts":["Read",null]}],"exp":%d,"delegated":false,"delegation_id":null}`, exp)
	return enc([]byte(`{"typ":"JWT","alg":"HS256"}`)) + "." + enc([]byte(claims)) + "." + enc([]byte("sig-"+tag))
}

// tokenIssuer is an auth.request handler that hands out numbered tokens
// expiring at exp (or opaque tokens when exp is 0).
type tokenIssuer struct {
	n   atomic.Int32
	exp int64
}

func (ti *tokenIssuer) handle(rpcCall) reply {
	n := ti.n.Add(1)
	if ti.exp == 0 {
		return reply{result: map[string]string{"token": fmt.Sprintf("opaque-%d", n)}}
	}
	return reply{result: map[string]string{"token": fakeJWT(ti.exp, fmt.Sprint(n))}}
}

// fakeClock is a settable clock for the token cache.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (fc *fakeClock) Now() time.Time {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.now
}

func (fc *fakeClock) Advance(d time.Duration) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	fc.now = fc.now.Add(d)
}

// TestAnonymousAuth_Flow: without an API key the client asks auth.request for
// exactly the permissions the method needs, with credentials "None" and no
// Authorization header, then sends the call with the token it got.
func TestAnonymousAuth_Flow(t *testing.T) {
	issuer := &tokenIssuer{}
	f := newFakeWalletd(t, map[string]handler{
		MethodAuthRequest:      issuer.handle,
		MethodStealthUTXOsList: rawResult(`{"utxos":[]}`),
		MethodAccountsGet:      rawResult(accountJSON),
	})
	c := f.client(t)
	ctx := context.Background()
	res := mustResource(t, nativeRes)

	if _, err := c.ListStealthUTXOs(ctx, StealthUTXOsListRequest{ResourceAddress: res}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetAccount(ctx, AccountByName("payments")); err != nil {
		t.Fatal(err)
	}
	calls := f.Calls()
	want := []struct{ method, params, auth string }{
		{MethodAuthRequest, `{"permissions":[{"StealthUtxos":["Read",null]}],"credentials":"None"}`, ""},
		{MethodStealthUTXOsList, `{"resource_address":"` + nativeRes + `","account_address":null,"filter_by_status":null}`, "Bearer opaque-1"},
		{MethodAuthRequest, `{"permissions":[{"Accounts":["Read",null]}],"credentials":"None"}`, ""},
		{MethodAccountsGet, `{"name_or_address":{"Name":"payments"}}`, "Bearer opaque-2"},
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v", f.methods())
	}
	for i, w := range want {
		got := calls[i]
		if got.Method != w.method || compactJSON(t, got.Params) != w.params || got.Auth != w.auth {
			t.Errorf("call %d = %s %s auth %q\nwant     %s %s auth %q", i, got.Method, got.Params, got.Auth, w.method, w.params, w.auth)
		}
	}
}

func TestAnonymousAuth_TokenCaching(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	for _, tc := range []struct {
		name string
		// exp is the token's exp claim relative to start; 0 issues opaque
		// tokens.
		exp time.Duration
		// reusedFor is how long the client must reuse a token.
		reusedFor time.Duration
	}{
		{"default 5 min lifetime is capped at 4 min", 5 * time.Minute, maxTokenTTL},
		{"2 min lifetime is used until 30 s before exp", 2 * time.Minute, 90 * time.Second},
		{"exp in the past still gets the floor", -time.Hour, minTokenTTL},
		{"short exp gets the floor", 40 * time.Second, minTokenTTL},
		{"daemon clock far ahead is capped", 24 * time.Hour, maxTokenTTL},
		{"opaque token gets the floor", 0, minTokenTTL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issuer := &tokenIssuer{}
			if tc.exp != 0 {
				issuer.exp = start.Add(tc.exp).Unix()
			}
			f := newFakeWalletd(t, map[string]handler{
				MethodAuthRequest: issuer.handle,
				MethodAccountsGet: rawResult(accountJSON),
			})
			clock := &fakeClock{now: start}
			c := f.client(t)
			c.now = clock.Now
			ctx := context.Background()
			get := func() {
				t.Helper()
				if _, err := c.GetAccount(ctx, AccountByName("payments")); err != nil {
					t.Fatal(err)
				}
			}
			get()
			clock.Advance(tc.reusedFor - time.Second)
			get()
			if n := f.count(MethodAuthRequest); n != 1 {
				t.Fatalf("auth.request called %d times before the token's reuse ended", n)
			}
			clock.Advance(time.Second)
			get()
			if n := f.count(MethodAuthRequest); n != 2 {
				t.Fatalf("auth.request called %d times, want a new token at %v", n, tc.reusedFor)
			}
			calls := f.Calls()
			if calls[1].Auth != calls[2].Auth || calls[4].Auth == calls[2].Auth {
				t.Errorf("tokens used: %q %q %q", calls[1].Auth, calls[2].Auth, calls[4].Auth)
			}
		})
	}
}

func TestTokenTTL(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, tc := range []struct {
		token string
		want  time.Duration
	}{
		{fakeJWT(now.Add(5*time.Minute).Unix(), "a"), maxTokenTTL},
		{fakeJWT(now.Add(3*time.Minute).Unix(), "a"), 150 * time.Second},
		{fakeJWT(now.Add(time.Minute).Unix(), "a"), minTokenTTL},
		{"not-a-jwt", minTokenTTL},
		{"a.!!!.c", minTokenTTL},
		{"a." + base64.RawURLEncoding.EncodeToString([]byte(`{"exp":"soon"}`)) + ".c", minTokenTTL},
		{"a." + base64.RawURLEncoding.EncodeToString([]byte(`{"exp":-5}`)) + ".c", minTokenTTL},
		{"a." + base64.RawURLEncoding.EncodeToString([]byte(`{"permissions":[]}`)) + ".c", minTokenTTL},
		// Padding is tolerated.
		{"a." + base64.URLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, now.Add(3*time.Minute).Unix()))) + ".c", 150 * time.Second},
	} {
		if got := tokenTTL(tc.token, now); got != tc.want {
			t.Errorf("tokenTTL(%q) = %v, want %v", tc.token, got, tc.want)
		}
	}
}

// TestAnonymousAuth_PermissionSetsAreCachedSeparately: a token is only
// reused for the same permission set.
func TestAnonymousAuth_PermissionSetsAreCachedSeparately(t *testing.T) {
	issuer := &tokenIssuer{}
	f := newFakeWalletd(t, map[string]handler{
		MethodAuthRequest:         issuer.handle,
		MethodAccountsGet:         rawResult(accountJSON),
		MethodAccountsGetDefault:  rawResult(accountJSON),
		MethodAccountsGetBalances: rawResult(`{"address":"` + walletComponent + `","balances":[]}`),
		MethodStealthUTXOsList:    rawResult(`{"utxos":[]}`),
	})
	c := f.client(t)
	ctx := context.Background()
	for range 2 {
		if _, err := c.GetAccount(ctx, AccountByName("payments")); err != nil {
			t.Fatal(err)
		}
		if _, err := c.GetDefaultAccount(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := c.GetBalances(ctx, AccountsGetBalancesRequest{}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.ListStealthUTXOs(ctx, StealthUTXOsListRequest{ResourceAddress: mustResource(t, nativeRes)}, nil); err != nil {
			t.Fatal(err)
		}
	}
	// Accounts(Read) for the three accounts methods, StealthUtxos(Read) for
	// the list.
	if n := f.count(MethodAuthRequest); n != 2 {
		t.Errorf("auth.request called %d times, want 2", n)
	}
}

// TestAnonymousAuth_Unauthorized: a 401 drops the token the call used and is
// returned as is; the client does not retry. The next call gets a new token.
func TestAnonymousAuth_Unauthorized(t *testing.T) {
	issuer := &tokenIssuer{}
	var reject atomic.Bool
	reject.Store(true)
	f := newFakeWalletd(t, map[string]handler{
		MethodAuthRequest: issuer.handle,
		MethodAccountsGet: func(rpcCall) reply {
			if reject.Load() {
				return reply{err: &jsonrpc.Error{Code: 401, Message: "Unauthorized: Token expired"}}
			}
			return reply{result: json.RawMessage(accountJSON)}
		},
	})
	c := f.client(t)
	ctx := context.Background()
	_, err := c.GetAccount(ctx, AccountByName("payments"))
	if !IsUnauthorized(err) || IsAmbiguousSubmit(err) {
		t.Fatalf("err = %v", err)
	}
	if got := f.methods(); strings.Join(got, ",") != "auth.request,accounts.get" {
		t.Fatalf("calls = %v, want no retry", got)
	}
	reject.Store(false)
	if _, err := c.GetAccount(ctx, AccountByName("payments")); err != nil {
		t.Fatal(err)
	}
	calls := f.Calls()
	if len(calls) != 4 || calls[2].Method != MethodAuthRequest || calls[3].Auth != "Bearer opaque-2" {
		t.Fatalf("calls = %v", f.methods())
	}

	// With an API key a 401 is returned the same way, and nothing is
	// requested.
	reject.Store(true)
	_, err = f.client(t, WithAPIKey("tw_revoked")).GetAccount(ctx, AccountByName("payments"))
	if !IsUnauthorized(err) || f.count(MethodAuthRequest) != 2 {
		t.Fatalf("err = %v, calls = %v", err, f.methods())
	}
}

// TestAnonymousAuth_Concurrent: callers needing the same permissions at the
// same time share one auth.request.
func TestAnonymousAuth_Concurrent(t *testing.T) {
	release := make(chan struct{})
	var requests atomic.Int32
	f := newFakeWalletd(t, map[string]handler{
		MethodAuthRequest: func(rpcCall) reply {
			requests.Add(1)
			<-release
			return reply{result: map[string]string{"token": "shared"}}
		},
		MethodAccountsGet: rawResult(accountJSON),
	})
	c := f.client(t)
	const n = 16
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.GetAccount(context.Background(), AccountByName("payments"))
			errs <- err
		}()
	}
	// Let every goroutine reach the token cache before the token arrives.
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.flights) == 1
	})
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("auth.request called %d times, want 1", got)
	}
	for _, call := range f.Calls() {
		if call.Method == MethodAccountsGet && call.Auth != "Bearer shared" {
			t.Errorf("Authorization = %q", call.Auth)
		}
	}
}

// TestAnonymousAuth_WaiterOutlivesLeader: when the caller that sent
// auth.request gives up, a caller waiting for the same token asks again
// rather than failing with the other caller's cancellation.
func TestAnonymousAuth_WaiterOutlivesLeader(t *testing.T) {
	first := make(chan struct{})
	var requests atomic.Int32
	f := newFakeWalletd(t, map[string]handler{
		MethodAuthRequest: func(rpcCall) reply {
			if requests.Add(1) == 1 {
				<-first // hold the first request until its caller has gone
			}
			return reply{result: map[string]string{"token": fmt.Sprintf("t%d", requests.Load())}}
		},
		MethodAccountsGet: rawResult(accountJSON),
	})
	defer close(first)
	c := f.client(t)

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderErr := make(chan error, 1)
	go func() {
		_, err := c.GetAccount(leaderCtx, AccountByName("payments"))
		leaderErr <- err
	}()
	waitFor(t, func() bool { return requests.Load() == 1 })

	waiterErr := make(chan error, 1)
	go func() {
		_, err := c.GetAccount(context.Background(), AccountByName("payments"))
		waiterErr <- err
	}()
	time.Sleep(20 * time.Millisecond) // let the waiter join the flight
	cancelLeader()
	if err := <-leaderErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader err = %v", err)
	}
	if err := <-waiterErr; err != nil {
		t.Fatalf("waiter err = %v", err)
	}
	if got := requests.Load(); got != 2 {
		t.Errorf("auth.request called %d times, want 2", got)
	}
}

// TestAnonymousAuth_Failures: an auth.request failure fails the call, names
// the step, and is not cached.
func TestAnonymousAuth_Failures(t *testing.T) {
	for _, tc := range []struct {
		name string
		h    handler
		want string
	}{
		{"refused", rpcError(500, "No webauthn finish login request present in request!"), "anonymous auth: auth.request: daemon error 500"},
		{"empty token", rawResult(`{"token":""}`), "empty token"},
		{"no token", rawResult(`{}`), `missing "token"`},
		{"null token", rawResult(`{"token":null}`), `null "token"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{MethodAuthRequest: tc.h, MethodAccountsGet: rawResult(accountJSON)})
			c := f.client(t)
			for range 2 {
				_, err := c.GetAccount(context.Background(), AccountByName("payments"))
				if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "walletd: accounts.get: ") {
					t.Fatalf("err = %v, want %q", err, tc.want)
				}
			}
			if got := strings.Join(f.methods(), ","); got != "auth.request,auth.request" {
				t.Errorf("calls = %s", got)
			}
		})
	}
}

func TestRequestToken(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{MethodAuthRequest: rawResult(`{"token":"jwt"}`)})
	c := f.client(t, WithAPIKey("tw_key"))
	ctx := context.Background()

	token, err := c.RequestToken(ctx, PermAdmin(), PermVnFees(VnFeesClaim, nil))
	if err != nil || token != "jwt" {
		t.Fatalf("RequestToken = %q, %v", token, err)
	}
	if got := f.paramsOf(t, MethodAuthRequest); got != `{"permissions":["Admin",{"VnFees":["Claim",null]}],"credentials":"None"}` {
		t.Errorf("params = %s", got)
	}
	if _, err := c.RequestToken(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.paramsOf(t, MethodAuthRequest); got != `{"permissions":[],"credentials":"None"}` {
		t.Errorf("params = %s", got)
	}
	for _, call := range f.Calls() {
		if call.Auth != "" {
			t.Errorf("auth.request sent Authorization %q", call.Auth)
		}
	}
	// Not cached.
	if _, err := c.RequestToken(ctx, PermAdmin(), PermVnFees(VnFeesClaim, nil)); err != nil || f.count(MethodAuthRequest) != 3 {
		t.Fatalf("err = %v, calls = %v", err, f.methods())
	}
	// A zero Permission is refused before sending.
	if _, err := c.RequestToken(ctx, Permission{}); err == nil || !errors.Is(err, jsonrpc.ErrNotSent) || f.count(MethodAuthRequest) != 3 {
		t.Errorf("zero permission: err = %v", err)
	}
}

func TestAnonymousAuthAccepted(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		h       handler
		want    bool
		wantErr bool
	}{
		{"accepted", rawResult(`{"token":"jwt"}`), true, false},
		{"refused", rpcError(500, "No webauthn finish login request present in request!"), false, false},
		{"unauthorized", rpcError(401, "Unauthorized"), false, false},
		{"empty token", rawResult(`{"token":""}`), false, true},
		// Errors that do not say the credentials were refused: unknown.
		{"method not found", rpcError(CodeMethodNotFound, "Method not found"), false, true},
		{"params do not deserialize", rpcError(CodeInvalidParams, "Invalid params"), false, true},
		{"invalid request", rpcError(CodeInvalidRequest, "Invalid request"), false, true},
		{"bad request", rpcError(CodeApplicationInvalidRequest, "bad"), false, true},
		{"not found", rpcError(CodeNotFound, "not found"), false, true},
		{"internal error", rpcError(CodeInternalError, "Internal error"), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{MethodAuthRequest: tc.h})
			// The API key must not be sent: the probe is about anonymous
			// access.
			got, err := f.client(t, WithAPIKey("tw_key")).AnonymousAuthAccepted(ctx)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("AnonymousAuthAccepted = %v, %v", got, err)
			}
			call := f.Calls()[0]
			if call.Auth != "" {
				t.Errorf("Authorization = %q", call.Auth)
			}
			if got := compactJSON(t, call.Params); got != `{"permissions":[{"StealthUtxos":["Read",null]},{"Accounts":["Read",null]}],"credentials":"None"}` {
				t.Errorf("params = %s", got)
			}
		})
	}

	t.Run("not JSON-RPC", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "bad gateway", http.StatusBadGateway)
		}))
		defer srv.Close()
		c, _ := New(srv.URL)
		if got, err := c.AnonymousAuthAccepted(ctx); got || err == nil || !strings.Contains(err.Error(), "HTTP 502") {
			t.Fatalf("AnonymousAuthAccepted = %v, %v", got, err)
		}
	})

	t.Run("down", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		c, _ := New(url)
		got, err := c.AnonymousAuthAccepted(ctx)
		if got || err == nil || !errors.Is(err, jsonrpc.ErrNotSent) {
			t.Fatalf("AnonymousAuthAccepted = %v, %v", got, err)
		}
	})

	// A JSON-RPC error object that came with a status other than 200 was
	// written by a proxy (the daemon answers every JSON-RPC call with 200),
	// so its code does not say the daemon refused the credentials: the
	// probe's answer is unknown, as for every other classifier.
	for _, tc := range []struct{ status, code int }{
		{http.StatusBadGateway, CodeGeneralError},
		{http.StatusServiceUnavailable, CodeGeneralError},
		{http.StatusGatewayTimeout, CodeUnauthorized},
		{http.StatusUnauthorized, CodeUnauthorized},
		{http.StatusInternalServerError, CodeGeneralError},
	} {
		t.Run(fmt.Sprintf("relayed HTTP %d code %d", tc.status, tc.code), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"error":{"code":%d,"message":"upstream said no"}}`, tc.code)
			}))
			defer srv.Close()
			c, _ := New(srv.URL)
			got, err := c.AnonymousAuthAccepted(ctx)
			var re *jsonrpc.Error
			if got || err == nil || !errors.As(err, &re) || !re.Relayed() || re.Code != tc.code {
				t.Fatalf("AnonymousAuthAccepted = %v, %v", got, err)
			}
			if !strings.HasPrefix(err.Error(), "walletd: ") || strings.HasPrefix(err.Error(), "walletd: walletd: ") {
				t.Errorf("err = %q", err)
			}
		})
	}
}

func TestAuthMethod(t *testing.T) {
	for _, tc := range []struct {
		result  string
		want    AuthMode
		wantErr bool
	}{
		{`{"method":"none"}`, AuthModeNone, false},
		{`{"method":"webauthn"}`, AuthModeWebauthn, false},
		{`{"method":""}`, "", true},
		{`{}`, "", true},
	} {
		f := newFakeWalletd(t, map[string]handler{MethodAuthMethod: rawResult(tc.result)})
		got, err := f.client(t).AuthMethod(context.Background())
		if got != tc.want || (err != nil) != tc.wantErr {
			t.Errorf("%s: AuthMethod = %q, %v", tc.result, got, err)
		}
		if call := f.Calls()[0]; call.Auth != "" || compactJSON(t, call.Params) != `{}` {
			t.Errorf("call = %+v", call)
		}
	}
}

func TestAPIKeys(t *testing.T) {
	const created = `{"id":7,"name":"gateway","permissions":[{"StealthUtxos":["Read",null]},{"Accounts":["Read",null]}],"api_key":"tw_0123456789abcdef","created_at":1800000000}`
	const listed = `{"keys":[{"id":7,"name":"gateway","permissions":[{"StealthUtxos":["Read",null]}],"created_at":1800000000,"last_used_at":null,"revoked_at":null,"expires_at":1900000000}]}`
	f := newFakeWalletd(t, map[string]handler{
		MethodAuthCreateAPIKey: rawResult(created),
		MethodAuthListAPIKeys:  rawResult(listed),
		MethodAuthRevokeAPIKey: rawResult(`{}`),
	})
	c := f.client(t, WithAPIKey("tc_cookie"))
	ctx := context.Background()

	exp := int64(1900000000)
	resp, err := c.CreateAPIKey(ctx, AuthCreateAPIKeyRequest{
		Name:        "gateway",
		Permissions: []string{PermStealthUtxos(CrudRead, nil).String(), PermAccounts(CrudRead, nil).String()},
		ExpiresAt:   &exp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.ID != 7 || resp.APIKey != "tw_0123456789abcdef" || len(resp.Permissions) != 2 || resp.Permissions[1] != PermAccounts(CrudRead, nil) {
		t.Errorf("resp = %#v", resp)
	}
	if got := f.paramsOf(t, MethodAuthCreateAPIKey); got != `{"name":"gateway","permissions":["stealth_utxos:read","accounts:read"],"confirm_admin":false,"expires_at":1900000000}` {
		t.Errorf("params = %s", got)
	}
	for _, s := range []string{fmt.Sprint(resp), fmt.Sprintf("%v", resp), fmt.Sprintf("%+v", resp), fmt.Sprintf("%#v", resp), fmt.Sprint(&resp)} {
		if strings.Contains(s, "0123456789abcdef") {
			t.Errorf("printing the response reveals the key: %s", s)
		}
	}

	keys, err := c.ListAPIKeys(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0].ID != 7 || keys[0].LastUsedAt != nil || keys[0].ExpiresAt == nil || *keys[0].ExpiresAt != exp {
		t.Errorf("keys = %+v", keys)
	}
	if got := f.paramsOf(t, MethodAuthListAPIKeys); got != `{"include_revoked":true}` {
		t.Errorf("params = %s", got)
	}

	if err := c.RevokeAPIKey(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if got := f.paramsOf(t, MethodAuthRevokeAPIKey); got != `{"id":7}` {
		t.Errorf("params = %s", got)
	}
	for _, call := range f.Calls() {
		if call.Auth != "Bearer tc_cookie" {
			t.Errorf("%s Authorization = %q", call.Method, call.Auth)
		}
	}

	// Anonymous mode asks for Admin, which these methods require. A daemon
	// with authentication off grants it, and its JWT is not delegated, so
	// the daemon takes it as a user session (it refuses only API keys,
	// cookie tokens and delegated tokens for these methods).
	f2 := newFakeWalletd(t, map[string]handler{
		MethodAuthRequest:     rawResult(`{"token":"jwt"}`),
		MethodAuthListAPIKeys: rawResult(listed),
	})
	if _, err := f2.client(t).ListAPIKeys(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := f2.paramsOf(t, MethodAuthRequest); got != `{"permissions":["Admin"],"credentials":"None"}` {
		t.Errorf("auth.request params = %s", got)
	}
	if calls := f2.Calls(); calls[1].Auth != "Bearer jwt" {
		t.Errorf("Authorization = %q", calls[1].Auth)
	}
	// The daemon refusing an API key for them is a plain 401.
	f2.setHandler(MethodAuthListAPIKeys, rpcError(401, "Unauthorized: user authentication required"))
	if _, err := f2.client(t, WithAPIKey("tw_key")).ListAPIKeys(ctx, false); !IsUnauthorized(err) {
		t.Fatalf("err = %v", err)
	}
}

// waitFor polls cond until it holds or a few seconds pass.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}
