package validatornode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

var codeHelpers = map[string]func(error) bool{
	"IsNotFound":         IsNotFound,
	"IsSubstateDown":     IsSubstateDown,
	"IsInvalidOperation": IsInvalidOperation,
	"IsInvalidRequest":   IsInvalidRequest,
	"IsInvalidParams":    IsInvalidParams,
	"IsMethodNotFound":   IsMethodNotFound,
	"IsInternalError":    IsInternalError,
	"IsHostRefused":      IsHostRefused,
}

// TestErrorCodes checks each JSON-RPC error code the node answers with
// (always with HTTP 200) reaches the caller as a *jsonrpc.Error that exactly
// one helper, or none, recognises.
func TestErrorCodes(t *testing.T) {
	tests := []struct {
		code   int
		msg    string
		helper string
	}{
		{CodeParseError, "Parse error", ""},
		{CodeInvalidRequest, "Mempool rejected the transaction: input not found", "IsInvalidRequest"},
		{CodeMethodNotFound, "Method `get_bogus` not found", "IsMethodNotFound"},
		{CodeInvalidParams, "Invalid params: missing field `epoch`", "IsInvalidParams"},
		{CodeInternalError, "Internal error", "IsInternalError"},
		{CodeSubstateDown, "Substate component_5b0d...:3 is DOWN", "IsSubstateDown"},
		{CodeInvalidOperation, "Dry run is not supported", "IsInvalidOperation"},
		{CodeNotFound, "Transaction not found", "IsNotFound"},
		{CodeGeneralError, "Consensus is not running", ""},
		{12345, "something new", ""},
	}
	for _, tt := range tests {
		t.Run(itoa(tt.code), func(t *testing.T) {
			_, err := serveError(t, tt.code, tt.msg).client().GetIdentity(context.Background())
			if err == nil {
				t.Fatal("no error")
			}
			for name, is := range codeHelpers {
				if got := is(err); got != (name == tt.helper) {
					t.Errorf("%s = %v", name, got)
				}
			}
			var rpcErr *jsonrpc.Error
			if !errors.As(err, &rpcErr) || rpcErr.Code != tt.code || rpcErr.Message != tt.msg {
				t.Errorf("errors.As *jsonrpc.Error: %#v", rpcErr)
			}
			if code, ok := jsonrpc.ErrorCode(err); !ok || code != tt.code {
				t.Errorf("ErrorCode = %d, %v", code, ok)
			}
			if !strings.HasPrefix(err.Error(), "validatornode: get_identity: ") {
				t.Errorf("error %q lacks the package and method prefix", err)
			}
			if errors.Is(err, ErrInvalidResponse) || IsAmbiguousSubmit(err) {
				t.Errorf("error %v wraps ErrInvalidResponse or ErrAmbiguousSubmit", err)
			}
		})
	}
}

// TestHTTPErrors checks answers that are not JSON-RPC: the host check's 421,
// a proxy's 404 (which is not IsNotFound) or 5xx, the web UI's HTTP 200 page.
func TestHTTPErrors(t *testing.T) {
	tests := []struct {
		status int
		body   string
		helper string
	}{
		{http.StatusMisdirectedRequest, "Misdirected Request", "IsHostRefused"},
		{http.StatusNotFound, "", ""},
		{http.StatusUnauthorized, "unauthorized", ""},
		{http.StatusServiceUnavailable, `{"error":"unavailable"}`, ""},
		{http.StatusOK, "not json", ""},
	}
	for _, tt := range tests {
		t.Run(itoa(tt.status), func(t *testing.T) {
			_, err := serveBody(t, tt.status, []byte(tt.body)).client().GetIdentity(context.Background())
			for name, is := range codeHelpers {
				if got := is(err); got != (name == tt.helper) {
					t.Errorf("%s = %v", name, got)
				}
			}
			var he *jsonrpc.HTTPError
			if !errors.As(err, &he) || he.StatusCode != tt.status {
				t.Fatalf("errors.As *jsonrpc.HTTPError: %v", err)
			}
			if _, ok := jsonrpc.ErrorCode(err); ok {
				t.Error("an HTTP error has a JSON-RPC code")
			}
			if !strings.HasPrefix(err.Error(), "validatornode: ") {
				t.Errorf("error %q lacks the package prefix", err)
			}
		})
	}
}

// TestSecretsNeverInErrors checks no error quotes the endpoint's credentials
// or query.
func TestSecretsNeverInErrors(t *testing.T) {
	const user, pass, token = "alice", "s3cret-pass", "q-token-77"
	node := serveBody(t, http.StatusMisdirectedRequest, []byte("Misdirected Request"))
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	withSecrets := func(base string) string {
		return strings.Replace(base, "http://", "http://"+user+":"+pass+"@", 1) + "/json_rpc?token=" + token
	}

	var errs []error
	for _, endpoint := range []string{withSecrets(node.srv.URL), withSecrets(closed.URL)} {
		c, err := New(endpoint)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.GetIdentity(context.Background())
		errs = append(errs, err)
		err = c.Call(context.Background(), MethodSubmitTransaction, SubmitTransactionRequest{Transaction: []byte(`{"V1":{}}`)}, nil)
		errs = append(errs, err)
	}
	for _, endpoint := range []string{"ftp://" + user + ":" + pass + "@host/?token=" + token, "http://" + user + ":" + pass + "@[::1/?token=" + token, "http:///?token=" + token} {
		_, err := New(endpoint)
		errs = append(errs, err)
	}
	for _, err := range errs {
		if err == nil {
			t.Fatal("no error")
		}
		msg := err.Error()
		if !strings.HasPrefix(msg, "validatornode: ") {
			t.Errorf("error %q lacks the package prefix", msg)
		}
		for _, secret := range []string{user, pass, token} {
			if strings.Contains(msg, secret) {
				t.Errorf("error %q quotes %q", msg, secret)
			}
		}
	}
}

// TestSubmitAmbiguity checks which submit_transaction failures wrap
// ErrAmbiguousSubmit: all but those that prove the transaction was not
// submitted. The same failures of other methods, add_peer included, never do.
func TestSubmitAmbiguity(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	type setup struct {
		name string
		// handler serves the call; nil means a closed port.
		handler http.HandlerFunc
		opts    []Option
		timeout time.Duration
		// ambiguous is whether a submit_transaction failing this way wraps
		// ErrAmbiguousSubmit.
		ambiguous bool
	}
	rpcErr := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(rpcErrorBody(code, "refused")) }
	}
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code); _, _ = w.Write([]byte("refused")) }
	}
	body := func(b string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(b)) }
	}
	// relayed answers with a JSON-RPC error and an HTTP status other than
	// 200, as a JSON-RPC-aware proxy does; the node never does.
	relayed := func(status, code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(rpcErrorBody(code, "upstream error"))
		}
	}
	tests := []setup{
		{name: "connection refused", handler: nil, ambiguous: false},
		{name: "parse error", handler: rpcErr(CodeParseError), ambiguous: false},
		{name: "mempool rejected", handler: rpcErr(CodeInvalidRequest), ambiguous: false},
		{name: "method not found", handler: rpcErr(CodeMethodNotFound), ambiguous: false},
		{name: "invalid params", handler: rpcErr(CodeInvalidParams), ambiguous: false},
		{name: "dry run refused", handler: rpcErr(CodeInvalidOperation), ambiguous: false},
		{name: "host refused 421", handler: status(http.StatusMisdirectedRequest), ambiguous: false},
		{name: "proxy body limit 413", handler: status(http.StatusRequestEntityTooLarge), ambiguous: false},
		{name: "proxy 404", handler: status(http.StatusNotFound), ambiguous: false},
		{name: "proxy 401", handler: status(http.StatusUnauthorized), ambiguous: false},
		{name: "proxy 400", handler: status(http.StatusBadRequest), ambiguous: false},
		{name: "proxy 405", handler: status(http.StatusMethodNotAllowed), ambiguous: false},
		{name: "proxy 429", handler: status(http.StatusTooManyRequests), ambiguous: false},
		{name: "proxy conflict 409", handler: status(http.StatusConflict), ambiguous: true},
		{name: "proxy too early 425", handler: status(http.StatusTooEarly), ambiguous: true},
		{name: "client closed 499", handler: status(499), ambiguous: true},
		{name: "unknown 4xx 460", handler: status(460), ambiguous: true},
		{name: "relayed 404 invalid request", handler: relayed(http.StatusNotFound, CodeInvalidRequest), ambiguous: false},
		{name: "relayed 409 invalid request", handler: relayed(http.StatusConflict, CodeInvalidRequest), ambiguous: true},
		{name: "relayed 502 internal error", handler: relayed(http.StatusBadGateway, CodeInternalError), ambiguous: true},
		{name: "mempool error", handler: rpcErr(CodeInternalError), ambiguous: true},
		{name: "not found code", handler: rpcErr(CodeNotFound), ambiguous: true},
		{name: "general error", handler: rpcErr(CodeGeneralError), ambiguous: true},
		{name: "unknown code", handler: rpcErr(777), ambiguous: true},
		{name: "request timeout 408", handler: status(http.StatusRequestTimeout), ambiguous: true},
		{name: "server error 500", handler: status(http.StatusInternalServerError), ambiguous: true},
		{name: "bad gateway 502", handler: status(http.StatusBadGateway), ambiguous: true},
		{name: "answer not JSON-RPC", handler: body("<html>ok</html>"), ambiguous: true},
		{name: "result missing", handler: body(`{"jsonrpc":"2.0","id":1}`), ambiguous: true},
		{name: "result null", handler: body(`{"jsonrpc":"2.0","id":1,"result":null}`), ambiguous: true},
		{name: "result undecodable", handler: body(`{"jsonrpc":"2.0","id":1,"result":{"transaction_id":"zz","dry_run_result":null}}`), ambiguous: true},
		{name: "answer too large", handler: body(`{"jsonrpc":"2.0","id":1,"result":{"transaction_id":"` + txID + `","dry_run_result":null}}`), opts: []Option{WithMaxResponseBytes(32)}, ambiguous: true},
		{name: "connection dropped", handler: func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}, ambiguous: true},
		{name: "timeout", handler: func(_ http.ResponseWriter, r *http.Request) {
			// Reading the body lets the server notice the client hang up.
			_, _ = io.ReadAll(r.Body)
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}, timeout: 50 * time.Millisecond, ambiguous: true},
	}
	// A proxy's 5xx with a code that, from the node, would show nothing was
	// submitted: the request may have reached the node before the proxy
	// failed.
	for _, st := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout} {
		for _, code := range []int{CodeParseError, CodeInvalidRequest, CodeMethodNotFound, CodeInvalidParams, CodeInvalidOperation} {
			tests = append(tests, setup{name: "relayed " + itoa(st) + " code " + itoa(code), handler: relayed(st, code), ambiguous: true})
		}
	}
	submit := SubmitTransactionRequest{Transaction: []byte(`{"V1":{}}`)}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			endpoint := closedURL
			if tt.handler != nil {
				srv := httptest.NewServer(tt.handler)
				t.Cleanup(srv.Close)
				endpoint = srv.URL
			}
			c, err := New(endpoint, tt.opts...)
			if err != nil {
				t.Fatal(err)
			}
			ctxFor := func() (context.Context, context.CancelFunc) {
				if tt.timeout > 0 {
					return context.WithTimeout(context.Background(), tt.timeout)
				}
				return context.WithTimeout(context.Background(), 10*time.Second)
			}
			call := func(method string, params, result any) error {
				ctx, cancel := ctxFor()
				defer cancel()
				return c.Call(ctx, method, params, result)
			}

			err = call(MethodSubmitTransaction, submit, new(SubmitTransactionResponse))
			if err == nil {
				t.Fatal("no error")
			}
			if got := IsAmbiguousSubmit(err); got != tt.ambiguous {
				t.Errorf("IsAmbiguousSubmit = %v, want %v (error: %v)", got, tt.ambiguous, err)
			}
			if !strings.HasPrefix(err.Error(), "validatornode: submit_transaction: ") {
				t.Errorf("error %q lacks the prefix", err)
			}
			// The underlying error stays reachable.
			if code, ok := jsonrpc.ErrorCode(err); ok {
				var rpcErr *jsonrpc.Error
				if !errors.As(err, &rpcErr) || rpcErr.Code != code {
					t.Errorf("errors.As *jsonrpc.Error failed on %v", err)
				}
			}
			if tt.handler == nil && !errors.Is(err, jsonrpc.ErrNotSent) {
				t.Errorf("connection refused does not wrap jsonrpc.ErrNotSent: %v", err)
			}

			for _, method := range []string{MethodAddPeer, MethodGetTransaction, MethodGetIdentity} {
				if err := call(method, struct{}{}, nil); err != nil && IsAmbiguousSubmit(err) {
					t.Errorf("%s error wraps ErrAmbiguousSubmit: %v", method, err)
				}
			}
			ctx, cancel := ctxFor()
			defer cancel()
			if _, err := c.GetIdentity(ctx); IsAmbiguousSubmit(err) {
				t.Errorf("GetIdentity error wraps ErrAmbiguousSubmit: %v", err)
			}
		})
	}
}

func TestAmbiguousErrorUnwrap(t *testing.T) {
	inner := &jsonrpc.Error{Code: CodeInternalError, Message: "Mempool error"}
	amb := &ambiguousError{err: fmt.Errorf("validatornode: submit_transaction: %w", inner)}
	if !errors.Is(amb, ErrAmbiguousSubmit) || !IsInternalError(amb) || !IsAmbiguousSubmit(amb) {
		t.Errorf("ambiguousError does not unwrap: %v", amb)
	}
	if !strings.Contains(amb.Error(), "may have been submitted") {
		t.Errorf("message %q does not say the transaction may have been submitted", amb.Error())
	}
}

// TestRelayedJSONRPCError checks that a JSON-RPC error answered with an HTTP
// status other than 200, which only something between the client and the node
// sends, is not read as the node's: none of the helpers match it (a proxy's
// JSON 404 is not IsNotFound), while the *jsonrpc.Error stays reachable. The
// same answer with 200 is the node's. A WithHTTPClient transport does not
// change this.
func TestRelayedJSONRPCError(t *testing.T) {
	// The error shape of Google APIs, which a gateway in front of the node
	// may answer with.
	const googleNotFound = `{"error":{"code":404,"message":"Requested entity was not found.","status":"NOT_FOUND"}}`
	tx := mustParse(t, ParseTransactionID, txID)
	ownTransport := &http.Client{Transport: roundTripFunc(http.DefaultTransport.RoundTrip)}
	for _, tt := range []struct {
		name   string
		status int
		opts   []Option
		helper string
	}{
		{"node 200", http.StatusOK, nil, "IsNotFound"},
		{"proxy 404", http.StatusNotFound, nil, ""},
		{"proxy 502", http.StatusBadGateway, nil, ""},
		{"proxy 404, own http.Client", http.StatusNotFound, []Option{WithHTTPClient(ownTransport)}, ""},
		{"node 200, own http.Client", http.StatusOK, []Option{WithHTTPClient(ownTransport)}, "IsNotFound"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			node := serveBody(t, tt.status, []byte(googleNotFound))
			c, err := New(node.srv.URL, tt.opts...)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.GetTransactionResult(context.Background(), tx)
			if err == nil {
				t.Fatal("no error")
			}
			for name, is := range codeHelpers {
				if got := is(err); got != (name == tt.helper) {
					t.Errorf("%s = %v (error: %v)", name, got, err)
				}
			}
			var rpcErr *jsonrpc.Error
			if !errors.As(err, &rpcErr) || rpcErr.Code != CodeNotFound {
				t.Errorf("errors.As *jsonrpc.Error: %#v", rpcErr)
			}
			if code, ok := jsonrpc.ErrorCode(err); !ok || code != CodeNotFound {
				t.Errorf("ErrorCode = %d, %v", code, ok)
			}
			if !strings.HasPrefix(err.Error(), "validatornode: get_transaction_result: ") {
				t.Errorf("error %q lacks the package and method prefix", err)
			}
			if relayed := strings.Contains(err.Error(), "HTTP "+itoa(tt.status)); relayed != (tt.status != http.StatusOK) {
				t.Errorf("error %q: names the HTTP status = %v", err, relayed)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
