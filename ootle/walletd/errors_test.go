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
