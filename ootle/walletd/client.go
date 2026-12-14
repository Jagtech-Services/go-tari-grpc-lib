package walletd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// Client is a tari_ootle_walletd JSON-RPC client. It is safe for concurrent
// use.
type Client struct {
	rpc     *jsonrpc.Client
	apiKey  string
	network *ootle.Network
	// defaultTimeout is the jsonrpc client's timeout for a call whose
	// context has no deadline.
	defaultTimeout time.Duration
	// now is the clock the anonymous token cache reads; tests replace it.
	now func() time.Time

	mu      sync.Mutex
	tokens  map[string]cachedToken
	flights map[string]*tokenFlight
}

// cachedToken is an anonymous JWT and the local time after which it is not
// used any more.
type cachedToken struct {
	token   string
	expires time.Time
}

// tokenFlight is an auth.request in progress for one permission set; callers
// needing the same set wait for it instead of sending their own.
type tokenFlight struct {
	done  chan struct{}
	token string
	err   error
}

type config struct {
	apiKey         string
	network        *ootle.Network
	defaultTimeout time.Duration
	rpcOpts        []jsonrpc.Option
}

// Option configures a Client.
type Option func(*config)

// WithAPIKey makes every call that needs a credential carry key as its bearer
// token: a tw_ API key (minted with auth.create_api_key), or a tc_ cookie token
// or JWT obtained elsewhere. The client then never calls auth.request. Methods
// that need no credential (auth.method, wallet.get_info, ...) are sent without
// it. An empty key leaves the client in anonymous mode.
func WithAPIKey(key string) Option {
	return func(c *config) { c.apiKey = key }
}

// WithHTTPClient makes the client send requests with a copy of hc. Redirects
// are still never followed.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *config) { c.rpcOpts = append(c.rpcOpts, jsonrpc.WithHTTPClient(hc)) }
}

// WithMaxResponseBytes sets the most the client reads of one response
// (default jsonrpc.DefaultMaxResponseBytes, 64 MiB; n <= 0 restores it); a
// larger answer fails with jsonrpc.ErrResponseTooLarge. The lists
// ListStealthUTXOs and ListTransactions return are not limited by it as a
// whole, but each entry is: one larger fails with jsonrpc.ErrResponseTooLarge.
func WithMaxResponseBytes(n int64) Option {
	return func(c *config) { c.rpcOpts = append(c.rpcOpts, jsonrpc.WithMaxResponseBytes(n)) }
}

// WithDefaultTimeout sets the timeout of a call whose context has no deadline
// (default jsonrpc.DefaultTimeout, 60 s; d <= 0 restores it). Calls that wait
// for the daemon get longer when this is shorter than the daemon's own wait:
// WaitTransactionResult (its timeout plus a margin), and the methods whose
// handlers wait for the transaction they submitted to finalize (Transfer, and
// Call of accounts.create_free_test_coins, nfts.mint_faucet_nft, nfts.transfer
// and validators.claim_fees: the daemon's 5 minutes plus a margin).
func WithDefaultTimeout(d time.Duration) Option {
	return func(c *config) {
		c.defaultTimeout = d
		c.rpcOpts = append(c.rpcOpts, jsonrpc.WithDefaultTimeout(d))
	}
}

// WithNetwork tells the client which network the daemon serves, so
// StealthTransfer can check its destinations without first asking the daemon
// (wallet.get_info).
func WithNetwork(n ootle.Network) Option {
	return func(c *config) { c.network = &n }
}

// New returns a client for the daemon at baseURL, for example
// "http://127.0.0.1:9000" or the full "http://127.0.0.1:9000/json_rpc". The
// scheme must be http or https. Errors never quote the URL, which may carry
// credentials.
//
// The JSON-RPC path /json_rpc is appended only when the URL has no path (or
// only "/"). A URL with a path is the endpoint as given:
// "https://host/walletd" posts to /walletd, not to /walletd/json_rpc. Behind a
// proxy that serves the daemon under a path, pass the full endpoint
// ("https://host/walletd/json_rpc"); code that always appended /json_rpc to a
// base URL must keep appending it before calling New.
//
// The daemon answers only requests whose host is an IP literal, localhost, or
// a name its operator allowed (ootle_wallet_daemon.allowed_hosts); other
// requests fail with HTTP 421 (see IsHostRefused). A wrong path is not
// refused: the daemon answers it with its web UI (HTTP 200, HTML), which
// surfaces as a *jsonrpc.HTTPError with StatusCode 200 ("HTTP 200, response
// is not JSON-RPC"); only a proxy answers it with 404.
func New(baseURL string, opts ...Option) (*Client, error) {
	var cfg config
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.network != nil && !cfg.network.Valid() {
		return nil, errors.New("walletd: WithNetwork: unknown network")
	}
	rpc, err := jsonrpc.New(baseURL, cfg.rpcOpts...)
	if err != nil {
		return nil, fmt.Errorf("walletd: %w", trimPrefix(err))
	}
	if cfg.defaultTimeout <= 0 {
		cfg.defaultTimeout = jsonrpc.DefaultTimeout
	}
	return &Client{
		rpc:            rpc,
		apiKey:         cfg.apiKey,
		network:        cfg.network,
		defaultTimeout: cfg.defaultTimeout,
		now:            time.Now,
		tokens:         map[string]cachedToken{},
		flights:        map[string]*tokenFlight{},
	}, nil
}

// CallOption configures one call.
type CallOption func(*callConfig)

type callConfig struct {
	perms    []Permission
	permsSet bool
	dryRun   bool
}

// WithAnonymousPermissions sets the permissions the client requests for this
// call in anonymous mode, in place of the method's Permissions from Methods.
// Use it for a request that needs more than the method always requires (see
// MethodInfo.Permissions) or for a method this package does not know. It has
// no effect with an API key.
func WithAnonymousPermissions(perms ...Permission) CallOption {
	return func(cc *callConfig) {
		cc.perms = append([]Permission(nil), perms...)
		cc.permsSet = true
	}
}

// withDryRun marks a call of a submitting method as one that does not submit
// (its request is a dry run), so its errors are never ambiguous.
func withDryRun(dryRun bool) CallOption {
	return func(cc *callConfig) { cc.dryRun = dryRun }
}

// Call calls method with params and decodes its result into result (skipped
// when result is nil). A nil params, or one that encodes as null (a nil
// pointer, map or slice, or a json.RawMessage holding null), is sent as {}:
// the daemon refuses null for most methods. It handles authentication as the typed methods do: an API key
// when the client has one, otherwise an anonymous token for the method's
// permissions (see New and Methods).
//
// accounts.transfer, accounts.create_free_test_coins, nfts.mint_faucet_nft,
// nfts.transfer and validators.claim_fees wait in the daemon for the
// transaction they submit to finalize, for up to 5 minutes; when ctx has no
// deadline, Call gives them 6 minutes (or the client's default timeout, if
// longer). A deadline on ctx is never extended.
//
// The error wraps the *jsonrpc.Error or *jsonrpc.HTTPError the daemon
// answered with, if any. For a method whose MethodInfo.Submits is set, it also
// wraps ErrAmbiguousSubmit unless it is certain no transaction was submitted;
// Call treats every request to such a method as a submission, dry runs
// included.
func (c *Client) Call(ctx context.Context, method string, params, result any, opts ...CallOption) error {
	return c.call(ctx, method, nonNullParams(params), result, opts...)
}

// nonNullParams returns params, encoded, or {} when it is nil or encodes as
// null. A params value that cannot be encoded is returned as it is, for
// jsonrpc to report (as never sent).
func nonNullParams(params any) any {
	if params == nil {
		return struct{}{}
	}
	b, err := json.Marshal(params)
	if err != nil {
		return params
	}
	if string(b) == "null" {
		return struct{}{}
	}
	return json.RawMessage(b)
}

// call is Call for the typed methods; params must not be nil.
func (c *Client) call(ctx context.Context, method string, params, result any, opts ...CallOption) error {
	ctx, cancel := c.finalizeDeadline(ctx, method)
	defer cancel()
	mi, known := lookupMethod(method)
	var cc callConfig
	for _, opt := range opts {
		opt(&cc)
	}
	token, key, err := c.credential(ctx, mi, known, &cc)
	if err != nil {
		return fmt.Errorf("walletd: %s: %w", method, trimPrefix(err))
	}
	err = c.rpc.Call(ctx, method, params, result, jsonrpc.WithBearerToken(token))
	return c.finish(method, mi.Submits && !cc.dryRun, key, token, err)
}

// finalizingMethods are the methods whose handlers, after submitting a
// transaction, wait for it to finalize before answering (upstream
// wait_for_result and wait_for_result_and_account in
// applications/tari_walletd/src/handlers), for up to daemonFinalizeTimeout.
var finalizingMethods = map[string]bool{
	MethodAccountsTransfer:            true,
	MethodAccountsCreateFreeTestCoins: true,
	MethodNFTsMintFaucetNFT:           true,
	MethodNFTsTransfer:                true,
	MethodValidatorsClaimFees:         true,
}

const (
	// daemonFinalizeTimeout is how long a finalizing method's handler waits
	// for the transaction before answering 1003 (upstream
	// RESULT_WAIT_TIMEOUT).
	daemonFinalizeTimeout = 5 * time.Minute
	// finalizeMargin covers what the handler does before and after the
	// wait: building, signing and submitting the transaction, and answering.
	finalizeMargin = time.Minute
)

// finalizeDeadline gives a call of a finalizing method whose context has no
// deadline one long enough for the daemon's own wait, so a transfer that
// finalizes (or is rejected) after the default timeout is answered instead of
// becoming ambiguous. It never shortens the client's default timeout and never
// changes a deadline ctx already has.
func (c *Client) finalizeDeadline(ctx context.Context, method string) (context.Context, context.CancelFunc) {
	if !finalizingMethods[method] {
		return ctx, func() {}
	}
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, max(daemonFinalizeTimeout+finalizeMargin, c.defaultTimeout))
}

// callStream is call for a streamed result (see jsonrpc.Client.CallStream).
func (c *Client) callStream(ctx context.Context, method string, params any, decode jsonrpc.StreamFunc, opts ...CallOption) error {
	mi, known := lookupMethod(method)
	var cc callConfig
	for _, opt := range opts {
		opt(&cc)
	}
	token, key, err := c.credential(ctx, mi, known, &cc)
	if err != nil {
		return fmt.Errorf("walletd: %s: %w", method, trimPrefix(err))
	}
	err = c.rpc.CallStream(ctx, method, params, decode, jsonrpc.WithBearerToken(token))
	return c.finish(method, mi.Submits && !cc.dryRun, key, token, err)
}

// finish classifies a call's error. On a 401 it drops the anonymous token the
// call used, so the next call requests a new one; it does not retry.
func (c *Client) finish(method string, submits bool, key, token string, err error) error {
	if err == nil {
		return nil
	}
	if key != "" && IsUnauthorized(err) {
		c.dropToken(key, token)
	}
	return wrapCallError(method, submits, err)
}

// credential returns the bearer token for a call ("" for none) and, for an
// anonymous token, its cache key.
func (c *Client) credential(ctx context.Context, mi MethodInfo, known bool, cc *callConfig) (token, key string, err error) {
	if known && mi.Auth == AuthNone {
		return "", "", nil
	}
	if c.apiKey != "" {
		return c.apiKey, "", nil
	}
	perms := mi.Permissions
	if cc.permsSet {
		perms = cc.perms
	}
	if len(perms) == 0 {
		// A method this package does not know, called without
		// WithAnonymousPermissions: send it without a credential.
		return "", "", nil
	}
	key = permissionsKey(perms)
	token, err = c.anonymousToken(ctx, key, perms)
	if err != nil {
		return "", "", err
	}
	return token, key, nil
}

// Token cache timing. Upstream JWT claims carry an absolute expiry (exp) but
// no issue time, so a token's lifetime can only be estimated against the local
// clock. The daemon validates tokens with jsonwebtoken's default 60 s leeway
// and sets exp to issue time plus its jwt_expiry (5 min by default), so every
// token it issues is accepted for at least 60 s after issue, whatever the two
// clocks say.
const (
	// minTokenTTL is how long a token is reused when its expiry cannot be
	// read or appears to have passed: under the 60 s every token is good for,
	// with room for the request that fetched it.
	minTokenTTL = 50 * time.Second
	// maxTokenTTL caps reuse whatever the token claims, so a daemon clock
	// running ahead of ours cannot keep an expired token in use (the default
	// lifetime is 5 min).
	maxTokenTTL = 4 * time.Minute
	// tokenRefreshMargin is how long before its claimed expiry a token stops
	// being reused.
	tokenRefreshMargin = 30 * time.Second
)

// tokenTTL returns how long a token received at received may be reused.
func tokenTTL(token string, received time.Time) time.Duration {
	exp, ok := jwtExpiry(token)
	if !ok {
		return minTokenTTL
	}
	ttl := time.Unix(exp, 0).Sub(received) - tokenRefreshMargin
	return min(max(ttl, minTokenTTL), maxTokenTTL)
}

// jwtExpiry reads the exp claim of a JWT without verifying it.
func jwtExpiry(token string) (int64, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return 0, false
	}
	var claims struct {
		Exp *json.Number `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp == nil {
		return 0, false
	}
	exp, err := claims.Exp.Int64()
	if err != nil || exp <= 0 {
		return 0, false
	}
	return exp, true
}

// anonymousToken returns a cached token for perms, or requests one. Callers
// needing the same permissions at the same time share one auth.request.
func (c *Client) anonymousToken(ctx context.Context, key string, perms []Permission) (string, error) {
	for {
		c.mu.Lock()
		if t, ok := c.tokens[key]; ok && c.now().Before(t.expires) {
			c.mu.Unlock()
			return t.token, nil
		}
		if f, ok := c.flights[key]; ok {
			c.mu.Unlock()
			select {
			case <-f.done:
			case <-ctx.Done():
				return "", fmt.Errorf("anonymous auth: %w", ctx.Err())
			}
			if f.err == nil {
				return f.token, nil
			}
			if isContextError(f.err) && ctx.Err() == nil {
				// The caller that sent the request gave up; ask again
				// for this one.
				continue
			}
			return "", f.err
		}
		f := &tokenFlight{done: make(chan struct{})}
		c.flights[key] = f
		c.mu.Unlock()

		token, err := c.requestToken(ctx, perms)
		received := c.now()

		c.mu.Lock()
		delete(c.flights, key)
		if err == nil {
			c.tokens[key] = cachedToken{token: token, expires: received.Add(tokenTTL(token, received))}
		} else {
			err = fmt.Errorf("anonymous auth: %w", trimResultPrefix(MethodAuthRequest, err))
		}
		f.token, f.err = token, err
		close(f.done)
		c.mu.Unlock()
		return token, err
	}
}

func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// dropToken forgets the cached token for key if it is still token.
func (c *Client) dropToken(key, token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.tokens[key]; ok && t.token == token {
		delete(c.tokens, key)
	}
}

// requestToken calls auth.request with credentials "None" and no
// Authorization header. Its error carries the method name but no package
// prefix.
func (c *Client) requestToken(ctx context.Context, perms []Permission) (string, error) {
	var resp authLoginResponse
	req := AuthLoginRequest{Permissions: perms}
	if req.Permissions == nil {
		req.Permissions = []Permission{}
	}
	if err := c.rpc.Call(ctx, MethodAuthRequest, req, &resp); err != nil {
		return "", err
	}
	return resp.Token, nil
}
