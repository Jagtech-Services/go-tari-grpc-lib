package walletd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// callErr builds an error as jsonrpc.Client returns it for method.
func callErr(method string, err error) error { return fmt.Errorf("%s: %w", method, err) }

func rpcErr(code int) error { return &jsonrpc.Error{Code: code, Message: "x"} }

// relayedErr is a JSON-RPC error object that came with HTTP status status: a
// proxy's, since the daemon answers every JSON-RPC call with 200.
func relayedErr(status, code int) error {
	return &jsonrpc.Error{Code: code, Message: "x", HTTPStatus: status}
}

func httpErr(status int) error { return &jsonrpc.HTTPError{StatusCode: status} }

func TestErrorHelpers(t *testing.T) {
	for _, tc := range []struct {
		err                                                            error
		unauthorized, notFound, invalid, missing, pending, hostRefused bool
	}{
		{rpcErr(401), true, false, false, false, false, false},
		{httpErr(401), true, false, false, false, false, false},
		{rpcErr(404), false, true, false, false, false, false},
		{httpErr(404), false, false, false, false, false, false},
		{rpcErr(-32602), false, false, true, false, false, false},
		{rpcErr(-32601), false, false, false, true, false, false},
		{rpcErr(1003), false, false, false, false, true, false},
		{rpcErr(500), false, false, false, false, false, false},
		{httpErr(421), false, false, false, false, false, true},
		{rpcErr(421), false, false, false, false, false, false},
		// A JSON-RPC error object that came with a status other than 200 is
		// not the daemon's: its code is ignored and its status read instead.
		{relayedErr(200, 404), false, true, false, false, false, false},
		{relayedErr(404, 404), false, false, false, false, false, false},
		{relayedErr(502, -32602), false, false, false, false, false, false},
		{relayedErr(502, 1003), false, false, false, false, false, false},
		{relayedErr(401, 401), true, false, false, false, false, false},
		{relayedErr(421, 0), false, false, false, false, false, true},
		{io.ErrUnexpectedEOF, false, false, false, false, false, false},
		{nil, false, false, false, false, false, false},
	} {
		err := tc.err
		if err != nil {
			err = wrapCallError(MethodAccountsGet, false, callErr(MethodAccountsGet, err))
		}
		got := [6]bool{IsUnauthorized(err), IsNotFound(err), IsInvalidParams(err), IsMethodNotFound(err), IsPending(err), IsHostRefused(err)}
		want := [6]bool{tc.unauthorized, tc.notFound, tc.invalid, tc.missing, tc.pending, tc.hostRefused}
		if got != want {
			t.Errorf("%v: helpers = %v, want %v", tc.err, got, want)
		}
	}
}

func TestSubmitOutcomeUnknown(t *testing.T) {
	notSent := fmt.Errorf("%w: dial tcp: connection refused", jsonrpc.ErrNotSent)
	tooLarge := fmt.Errorf("read response: %w", jsonrpc.ErrResponseTooLarge)
	for _, tc := range []struct {
		method    string
		err       error
		ambiguous bool
	}{
		// Never sent, refused before dispatch, or refused by middleware.
		{MethodAccountsTransfer, notSent, false},
		{MethodAccountsTransfer, rpcErr(CodeParseError), false},
		{MethodAccountsTransfer, rpcErr(CodeInvalidRequest), false},
		{MethodAccountsTransfer, rpcErr(CodeMethodNotFound), false},
		{MethodAccountsTransfer, httpErr(400), false},
		{MethodAccountsTransfer, httpErr(404), false},
		{MethodAccountsTransfer, httpErr(405), false},
		{MethodAccountsTransfer, httpErr(421), false},
		{MethodAccountsTransfer, httpErr(401), false},
		{MethodAccountsTransfer, httpErr(403), false},
		{MethodAccountsTransfer, httpErr(407), false},
		{MethodAccountsTransfer, httpErr(411), false},
		{MethodAccountsTransfer, httpErr(413), false},
		{MethodAccountsTransfer, httpErr(414), false},
		{MethodAccountsTransfer, httpErr(415), false},
		{MethodAccountsTransfer, httpErr(429), false},
		{MethodAccountsTransfer, httpErr(431), false},
		// Raised by the handler before it submits.
		{MethodAccountsTransfer, rpcErr(CodeUnauthorized), false},
		{MethodAccountsTransfer, rpcErr(CodeInvalidParams), false},
		{MethodAccountsTransfer, rpcErr(CodeNotFound), false},
		{MethodAccountsStealthTransfer, rpcErr(CodeInvalidParams), false},
		{MethodAccountsClaimBurn, rpcErr(CodeApplicationInvalidRequest), false},
		{MethodTransactionsSubmitManifest, rpcErr(CodeNotFound), false},
		{MethodValidatorsClaimFees, rpcErr(CodeNotFound), false},
		// Ambiguous: after sending, or raised after submission.
		{MethodAccountsTransfer, io.ErrUnexpectedEOF, true},
		{MethodAccountsTransfer, context.DeadlineExceeded, true},
		{MethodAccountsTransfer, tooLarge, true},
		{MethodAccountsTransfer, httpErr(502), true},
		{MethodAccountsTransfer, httpErr(504), true},
		// A proxy can send these after it forwarded the request, while the
		// daemon runs the method.
		{MethodAccountsTransfer, httpErr(408), true},
		{MethodAccountsTransfer, httpErr(409), true},
		{MethodAccountsTransfer, httpErr(499), true},
		{MethodAccountsTransfer, httpErr(422), true},
		{MethodAccountsTransfer, httpErr(302), true},
		{MethodAccountsTransfer, rpcErr(CodeGeneralError), true},
		{MethodAccountsTransfer, rpcErr(CodeTransactionPending), true},
		{MethodAccountsTransfer, rpcErr(CodeTransactionRejected), true},
		{MethodAccountsTransfer, rpcErr(CodeInternalError), true},
		{MethodAccountsTransfer, rpcErr(CodeApplicationInvalidRequest), true},
		{MethodAccountsTransfer, rpcErr(7), true},
		// 404 is raised before submitting only by some handlers.
		{MethodAccountsStealthTransfer, rpcErr(CodeNotFound), true},
		{MethodAccountsCreateFreeTestCoins, rpcErr(CodeNotFound), true},
		{MethodTransactionsSubmit, rpcErr(CodeNotFound), true},
		{MethodTransactionsPublishTemplate, rpcErr(CodeNotFound), true},
		{MethodTransactionRequestsSubmit, rpcErr(CodeNotFound), true},
		{MethodNFTsMintFaucetNFT, rpcErr(CodeTransactionRejected), true},
		// transactions.submit and transactions.submit_manifest.
		{MethodTransactionsSubmit, rpcErr(CodeUnauthorized), false},
		{MethodTransactionsSubmit, rpcErr(CodeInvalidParams), false},
		{MethodTransactionsSubmit, rpcErr(CodeApplicationInvalidRequest), false},
		{MethodTransactionsSubmit, rpcErr(CodeGeneralError), true},
		{MethodTransactionsSubmit, rpcErr(CodeTransactionRejected), true},
		{MethodTransactionsSubmit, rpcErr(CodeTransactionPending), true},
		{MethodTransactionsSubmit, rpcErr(CodeDryRunRejected), true},
		{MethodTransactionsSubmitManifest, rpcErr(CodeUnauthorized), false},
		{MethodTransactionsSubmitManifest, rpcErr(CodeInvalidParams), false},
		{MethodTransactionsSubmitManifest, rpcErr(CodeApplicationInvalidRequest), false},
		{MethodTransactionsSubmitManifest, rpcErr(CodeGeneralError), true},
		{MethodTransactionsSubmitManifest, rpcErr(CodeDryRunRejected), true},
		{MethodAccountsCreateFreeTestCoins, rpcErr(CodeFaucetEmpty), true},
	} {
		err := callErr(tc.method, tc.err)
		if got := submitOutcomeUnknown(tc.method, err); got != tc.ambiguous {
			t.Errorf("%s %v: ambiguous = %v, want %v", tc.method, tc.err, got, tc.ambiguous)
		}
		wrapped := wrapCallError(tc.method, true, err)
		if IsAmbiguousSubmit(wrapped) != tc.ambiguous {
			t.Errorf("%s %v: IsAmbiguousSubmit = %v", tc.method, tc.err, !tc.ambiguous)
		}
		// A call that cannot submit is never ambiguous.
		if IsAmbiguousSubmit(wrapCallError(tc.method, false, err)) {
			t.Errorf("%s %v: ambiguous without submitting", tc.method, tc.err)
		}
	}
}

// TestAmbiguousError_Unwraps: the ambiguous wrapper keeps the cause reachable.
func TestAmbiguousError_Unwraps(t *testing.T) {
	err := wrapCallError(MethodAccountsTransfer, true, callErr(MethodAccountsTransfer, rpcErr(CodeTransactionPending)))
	var rpc *jsonrpc.Error
	if !errors.As(err, &rpc) || rpc.Code != CodeTransactionPending || !IsPending(err) || !errors.Is(err, ErrAmbiguousSubmit) {
		t.Fatalf("err = %v", err)
	}
	want := "walletd: accounts.transfer: daemon error 1003: x (the transaction may have been submitted; check before retrying)"
	if err.Error() != want {
		t.Errorf("err = %q\nwant  %q", err, want)
	}
	plain := wrapCallError(MethodAccountsGet, false, callErr(MethodAccountsGet, io.EOF))
	if !errors.Is(plain, io.EOF) || !strings.HasPrefix(plain.Error(), "walletd: accounts.get: ") {
		t.Errorf("plain = %v", plain)
	}
}

// TestSubmit_RelayedJSONRPCErrorIsAmbiguous: a proxy that forwarded a
// transfer and then answered 5xx with a JSON-RPC error object of its own must
// not have that object's code read as the daemon refusing the call before
// submitting. Only its HTTP status can show that, as for any proxy answer.
func TestSubmit_RelayedJSONRPCErrorIsAmbiguous(t *testing.T) {
	for _, tc := range []struct {
		status, code int
		ambiguous    bool
	}{
		{502, CodeInvalidParams, true},
		{504, CodeInvalidRequest, true},
		{503, CodeParseError, true},
		{500, CodeMethodNotFound, true},
		{409, CodeUnauthorized, true},
		{499, CodeNotFound, true},
		// Statuses that are refusals of the request itself stay so.
		{401, CodeUnauthorized, false},
		{429, CodeGeneralError, false},
		// The daemon's own answer (200) is classified by its code.
		{200, CodeInvalidParams, false},
		{200, CodeGeneralError, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"error":{"code":%d,"message":"upstream said no"}}`, tc.code)
		}))
		c, err := New(srv.URL, WithAPIKey("tw_key"))
		if err != nil {
			t.Fatal(err)
		}
		payer, _ := ParsePublicKey(payerKey)
		_, err = c.Transfer(context.Background(), AccountsTransferRequest{
			Amount: mustAmount(t, "1000"), ResourceAddress: mustResource(t, nativeRes), DestinationPublicKey: payer, MaxFee: 2000,
		})
		srv.Close()
		var re *jsonrpc.Error
		if !errors.As(err, &re) || re.Code != tc.code || re.HTTPStatus != tc.status {
			t.Fatalf("HTTP %d code %d: err = %v", tc.status, tc.code, err)
		}
		if got := IsAmbiguousSubmit(err); got != tc.ambiguous {
			t.Errorf("HTTP %d code %d: ambiguous = %v, want %v (%v)", tc.status, tc.code, got, tc.ambiguous, err)
		}
		if got := IsInvalidParams(err); got != (tc.status == 200 && tc.code == CodeInvalidParams) {
			t.Errorf("HTTP %d code %d: IsInvalidParams = %v", tc.status, tc.code, got)
		}
	}
}

// TestTransfer_ProxyTimeoutAfterForwarding: a proxy that forwarded the whole
// request and then gave up waiting for the daemon answers 408. The transfer may
// have been submitted, so the error must be ambiguous.
func TestTransfer_ProxyTimeoutAfterForwarding(t *testing.T) {
	forwarded := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err == nil {
			forwarded++
		}
		http.Error(w, "stream timeout", http.StatusRequestTimeout)
	}))
	defer srv.Close()
	c, err := New(srv.URL, WithAPIKey("tw_key"))
	if err != nil {
		t.Fatal(err)
	}
	payer, _ := ParsePublicKey(payerKey)
	_, err = c.Transfer(context.Background(), AccountsTransferRequest{
		Amount: mustAmount(t, "1000"), ResourceAddress: mustResource(t, nativeRes), DestinationPublicKey: payer, MaxFee: 2000,
	})
	var he *jsonrpc.HTTPError
	if forwarded != 1 || !errors.As(err, &he) || he.StatusCode != 408 || !IsAmbiguousSubmit(err) {
		t.Fatalf("forwarded %d, err = %v", forwarded, err)
	}
}
