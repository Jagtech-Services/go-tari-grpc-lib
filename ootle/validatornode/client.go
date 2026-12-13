package validatornode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// Client is a tari_validator_node JSON-RPC client. It is safe for concurrent
// use.
type Client struct {
	rpc *jsonrpc.Client
	// rejectUnknown makes decoding refuse unknown members; this package's
	// tests set it to catch drift.
	rejectUnknown bool
}

type config struct {
	rpcOpts []jsonrpc.Option
}

// Option configures a Client.
type Option func(*config)

// WithHTTPClient makes the client send requests with a copy of hc. Redirects
// are still never followed.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *config) { c.rpcOpts = append(c.rpcOpts, jsonrpc.WithHTTPClient(hc)) }
}

// WithMaxResponseBytes sets the most the client reads of one response
// (default jsonrpc.DefaultMaxResponseBytes, 64 MiB; n <= 0 restores it); a
// larger answer fails with jsonrpc.ErrResponseTooLarge rather than being
// truncated. Block pages (list_blocks, get_blocks, get_block) are the largest
// answers.
func WithMaxResponseBytes(n int64) Option {
	return func(c *config) { c.rpcOpts = append(c.rpcOpts, jsonrpc.WithMaxResponseBytes(n)) }
}

// WithDefaultTimeout sets the timeout of a call whose context has no deadline
// (default jsonrpc.DefaultTimeout, 60 s; d <= 0 restores it). A health poller
// should use a shorter one (go-tari-ootle-explorer's vnclient used 15 s), or a
// context deadline per call: GetEpochManagerStats waits for a node's initial
// base layer scan, so one scanning node would otherwise hold a serial poll
// for the whole default.
func WithDefaultTimeout(d time.Duration) Option {
	return func(c *config) { c.rpcOpts = append(c.rpcOpts, jsonrpc.WithDefaultTimeout(d)) }
}

// New returns a client for the node at baseURL, for example
// "http://127.0.0.1:18200" (the JSON-RPC path /json_rpc is appended when the
// URL has no path, or only "/") or the full
// "http://127.0.0.1:18200/json_rpc". The scheme must be http or https. Errors
// never quote the URL, which may carry credentials.
//
// The node answers only requests whose host is an IP literal, localhost, or a
// name its operator allowed (validator_node.json_rpc_allowed_hosts); other
// requests fail with HTTP 421 (see IsHostRefused).
func New(baseURL string, opts ...Option) (*Client, error) {
	var cfg config
	for _, opt := range opts {
		opt(&cfg)
	}
	rpc, err := jsonrpc.New(baseURL, cfg.rpcOpts...)
	if err != nil {
		return nil, fmt.Errorf("validatornode: %w", err)
	}
	return &Client{rpc: rpc}, nil
}

// Call calls method with params and decodes its result into result (skipped
// when result is nil). Params are never sent as null, which the node refuses
// with CodeInvalidParams: a nil params of any type (an untyped nil, a nil
// pointer, map or slice) and any value that encodes as null are sent as {},
// as the upstream client does. Note that {} is also how the zero value of a
// request whose fields are all optional reads: for clear_diagnostic_events it
// deletes the whole log. Use Call for the methods without a typed method (see
// Methods), whose params and results this package also defines
// (SubmitTransactionRequest, AddPeerRequest, ...).
//
// result must be a non-nil pointer. When its type reaches one of this
// package's types through pointers, slices, arrays and maps (for example
// *GetIdentityResponse, **GetIdentityResponse, *[]Connection or
// *map[string]Connection), the result is decoded as strictly as by the typed
// methods (see ErrInvalidResponse), and a null result is refused: no method
// of the node answers null. Any other type (a struct of your own, even one
// with fields of this package's types, map[string]any, json.RawMessage) is
// decoded with encoding/json, which zero-fills what is missing.
//
// The error wraps the *jsonrpc.Error or *jsonrpc.HTTPError the node answered
// with, if any. For submit_transaction (MethodInfo.Submits) it also wraps
// ErrAmbiguousSubmit unless it is certain the transaction was not submitted.
// The node sends every JSON-RPC answer with HTTP status 200: a JSON-RPC error
// that comes with another status is a proxy's. Its *jsonrpc.Error is still
// wrapped, so jsonrpc.ErrorCode reports its code, but the Is* helpers do not
// match it and, for submit_transaction, only its HTTP status can show that
// nothing was submitted (see ErrAmbiguousSubmit).
//
// The node authenticates no caller: the state-changing methods are open to
// anyone who can reach its JSON-RPC port.
func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	return c.call(ctx, method, nonNullParams(params), result)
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

// call sends one request and decodes its result.
func (c *Client) call(ctx context.Context, method string, params, result any) error {
	var raw json.RawMessage
	err := c.rpc.Call(ctx, method, params, &raw)
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) && rpcErr.Relayed() {
		err = &relayedError{status: rpcErr.HTTPStatus, err: err}
	}
	if err == nil && result != nil {
		if derr := c.decode(raw, result); derr != nil {
			err = &invalidResponseError{method: method, err: derr}
		}
	}
	if err == nil {
		return nil
	}
	mi, _ := LookupMethod(method)
	if mi.Submits && submitOutcomeUnknown(err) {
		return &ambiguousError{err: fmt.Errorf("validatornode: %w", err)}
	}
	return fmt.Errorf("validatornode: %w", err)
}

// ownPkgPath is this package's import path.
var ownPkgPath = reflect.TypeFor[Client]().PkgPath()

// decode decodes a result strictly when its type reaches this package's
// types, and with encoding/json otherwise.
func (c *Client) decode(raw json.RawMessage, result any) error {
	t := reflect.TypeOf(result)
	if t.Kind() == reflect.Pointer && reachesOwnType(t.Elem()) {
		return decodeStrict(raw, result, c.rejectUnknown)
	}
	return json.Unmarshal(raw, result)
}

// reachesOwnType reports whether t is one of this package's types, or reaches
// one through pointers, slices, arrays and map values.
func reachesOwnType(t reflect.Type) bool {
	for {
		if t.PkgPath() == ownPkgPath {
			return true
		}
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			t = t.Elem()
		default:
			return false
		}
	}
}

// callTyped calls method and returns its decoded result.
func callTyped[T any](ctx context.Context, c *Client, method string, params any) (*T, error) {
	var out T
	if err := c.call(ctx, method, params, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
