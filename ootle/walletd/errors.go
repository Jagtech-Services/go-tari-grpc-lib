package walletd

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// JSON-RPC error codes tari_ootle_walletd returns (upstream
// clients/wallet_daemon_client/src/error.rs and axum-jrpc). The daemon sends
// every JSON-RPC answer, error or not, with HTTP status 200. Branch on these
// codes, never on message text.
const (
	// CodeParseError: the request body is not JSON.
	CodeParseError = -32700
	// CodeInvalidRequest: the body is not a JSON-RPC request. Raised before
	// any method runs.
	CodeInvalidRequest = -32600
	// CodeMethodNotFound: the daemon has no such method (for example an
	// older daemon). Raised before any method runs.
	CodeMethodNotFound = -32601
	// CodeInvalidParams: the params do not deserialize into the method's
	// request type, or a handler refused a parameter's value.
	CodeInvalidParams = -32602
	// CodeInternalError: the daemon could not serialize a successful
	// result. The method ran.
	CodeInternalError = -32603
	// CodeApplicationInvalidRequest (400): the request is well-formed but
	// cannot be carried out as asked.
	CodeApplicationInvalidRequest = 400
	// CodeUnauthorized (401): no credential, an invalid or expired one, a
	// credential without the required permission, or (for user-session
	// methods) an API key, cookie token or delegated token. The daemon has
	// no separate "forbidden" code.
	CodeUnauthorized = 401
	// CodeNotFound (404): the account, transaction or other entity named
	// does not exist.
	CodeNotFound = 404
	// CodeGeneralError (500): anything else, including failures after a
	// transaction was submitted.
	CodeGeneralError = 500
	// CodeTransactionRejected (1000): the network rejected the transaction.
	CodeTransactionRejected = 1000
	// CodeFaucetAlreadyClaimed (1001): accounts.create_free_test_coins was
	// already claimed.
	CodeFaucetAlreadyClaimed = 1001
	// CodeFaucetEmpty (1002): the test faucet has no funds.
	CodeFaucetEmpty = 1002
	// CodeTransactionPending (1003): the daemon stopped waiting for a
	// submitted transaction to finalize. It may still finalize.
	CodeTransactionPending = 1003
	// CodeDryRunRejected (5): a dry run of transactions.submit_manifest or
	// transactions.publish_template was rejected (in full or its main
	// instructions); the message carries the reason. Nothing was
	// submitted.
	CodeDryRunRejected = 5
)

// ErrAmbiguousSubmit is wrapped into the error of a call that may have
// submitted a transaction although it failed: the request may have reached the
// daemon (a transport failure or timeout after sending), the daemon answered
// with an error raised after it submitted (for example 1003, still pending),
// or its answer could not be read or decoded. The transaction may finalize.
// Never retry blindly. The wrapped error is still available to errors.As
// (*jsonrpc.Error, *jsonrpc.HTTPError).
//
// Not finding the transaction soon after such an error proves nothing. The
// daemon keeps working after the caller has gone: accounts.stealth_transfer,
// accounts.confidential_transfer and transactions.submit build, sign and store
// the transaction in a task that runs to completion even when the HTTP caller
// has disconnected (a stealth transfer first spends seconds building proofs),
// and a stored transaction that is still New is submitted again by the
// wallet's poll. The caller usually does not know the id either: the wallet
// signs the transaction and chooses its nonce. So before treating the payment
// as not sent:
//
//   - wait out the daemon's processing, at least several minutes (the
//     handlers that wait for finalization give up after 5), or to be certain
//     until the epochs the transaction could be valid for have passed;
//   - then reconcile by state, not by absence: transactions in
//     ListTransactions that you did not record, the account's balance, the
//     status of its outputs (OutputLockedForSpend means a transaction is
//     spending them), or a receipt from an indexer.
//
// For StealthTransfer, make a retry safe by design: dry-run the transfer
// first, then submit it with StealthTransferRequest.Inputs set to the dry
// run's Inputs (and InputSelection InputsConfidentialOnly, so no revealed
// funds are drawn instead). A retry naming the same outputs fails while the
// first submission holds or has spent them, instead of spending others.
//
// An error wrapping it also wraps ootle.ErrAmbiguousSubmit, which the walletd,
// indexer and validatornode clients share.
var ErrAmbiguousSubmit = errors.New("walletd: the transaction may have been submitted; check before retrying")

// ambiguousError wraps the error of a submit-type call whose outcome is
// unknown.
type ambiguousError struct{ err error }

func (e *ambiguousError) Error() string {
	return e.err.Error() + " (the transaction may have been submitted; check before retrying)"
}

// Unwrap returns this package's sentinel, the one all three clients share
// (ootle.ErrAmbiguousSubmit) and the error itself.
func (e *ambiguousError) Unwrap() []error {
	return []error{ErrAmbiguousSubmit, ootle.ErrAmbiguousSubmit, e.err}
}

// rpcCode returns the code of the JSON-RPC error err wraps, if the daemon
// sent it: the daemon answers every JSON-RPC call with HTTP 200, so an error
// object that came with another status is a proxy's (jsonrpc.Error.Relayed),
// and its code says nothing about what the daemon did. httpStatus reports
// that status instead.
func rpcCode(err error) (int, bool) {
	var re *jsonrpc.Error
	if errors.As(err, &re) && !re.Relayed() {
		return re.Code, true
	}
	return 0, false
}

// httpStatus returns the HTTP status of an answer that was not the daemon's
// JSON-RPC answer: a *jsonrpc.HTTPError, or a relayed JSON-RPC error object.
func httpStatus(err error) (int, bool) {
	var he *jsonrpc.HTTPError
	if errors.As(err, &he) {
		return he.StatusCode, true
	}
	var re *jsonrpc.Error
	if errors.As(err, &re) && re.Relayed() {
		return re.HTTPStatus, true
	}
	return 0, false
}

// IsUnauthorized reports whether err is the daemon refusing the call's
// credential: JSON-RPC code 401, or an HTTP 401 from a proxy in front of it.
// In anonymous mode the client has already dropped the cached token, so the
// next call requests a new one.
func IsUnauthorized(err error) bool {
	if code, ok := rpcCode(err); ok {
		return code == CodeUnauthorized
	}
	status, ok := httpStatus(err)
	return ok && status == 401
}

// IsNotFound reports whether err is JSON-RPC code 404: the named account,
// transaction or other entity does not exist. An HTTP error is never "not
// found" in this sense: a proxy's 404, or the HTTP 200 HTML page the daemon
// itself answers a wrong URL path with (its web UI), which surfaces as a
// *jsonrpc.HTTPError with StatusCode 200.
func IsNotFound(err error) bool {
	code, ok := rpcCode(err)
	return ok && code == CodeNotFound
}

// IsInvalidParams reports whether err is JSON-RPC code -32602.
func IsInvalidParams(err error) bool {
	code, ok := rpcCode(err)
	return ok && code == CodeInvalidParams
}

// IsMethodNotFound reports whether err is JSON-RPC code -32601: the daemon
// does not have the method (for example it is older than this package).
func IsMethodNotFound(err error) bool {
	code, ok := rpcCode(err)
	return ok && code == CodeMethodNotFound
}

// IsPending reports whether err is JSON-RPC code 1003: the daemon stopped
// waiting for a submitted transaction, which may still finalize.
func IsPending(err error) bool {
	code, ok := rpcCode(err)
	return ok && code == CodeTransactionPending
}

// IsHostRefused reports whether err is the daemon's host check refusing the
// request: HTTP 421 Misdirected Request, sent when the URL's host is not an IP
// literal, localhost, or a name in the daemon's
// ootle_wallet_daemon.allowed_hosts. Use an allowed name or have the
// operator add it. Nothing was run.
func IsHostRefused(err error) bool {
	status, ok := httpStatus(err)
	return ok && status == http.StatusMisdirectedRequest
}

// IsAmbiguousSubmit reports whether err wraps ErrAmbiguousSubmit.
func IsAmbiguousSubmit(err error) bool { return errors.Is(err, ErrAmbiguousSubmit) }

// preSubmitCodes lists, for each method that submits a transaction, the
// JSON-RPC error codes its handler (applications/tari_walletd/src/handlers at
// ootle.UpstreamVersion) raises only before it stores or submits anything. Any
// other code from such a method leaves open whether the transaction was
// submitted. CodeInvalidRequest, CodeMethodNotFound and the CodeInvalidParams
// of params that do not deserialize are raised before dispatch for every
// method; every handler listed also raises CodeInvalidParams itself only
// before submitting, so it is listed for each. TestUpstreamDrift fingerprints
// every dispatched handler and the helpers listed in its reviewedHelpers
// (testdata/upstream-handler-fingerprints.txt), so a change to any of them
// fails the drift check until this table has been reviewed again. Code these
// claims rest on that is in neither is not covered: keep reviewedHelpers
// complete.
//
// Codes never listed, so always ambiguous for these methods:
// CodeInternalError (-32603, raised when serializing a successful result
// fails, so after the method ran), CodeGeneralError (500, raised after
// submission by every handler below), CodeTransactionPending (1003, submitted
// and still pending) and CodeTransactionRejected (1000, raised after the
// transaction reached the network, where its fee may have been charged).
var preSubmitCodes = map[string][]int{
	// handle_transfer: 401 from check_auth/enforce_scopes; -32602 for a
	// max_fee over the limit or a view-only account; 404 from
	// get_account_or_default ("No default account found" is not_found at
	// this release, not a plain 500). After submitting: 1003 (wait timed
	// out) and 500 (fee or transaction rejected).
	MethodAccountsTransfer: {CodeUnauthorized, CodeInvalidParams, CodeNotFound},
	// handle_stealth_transfer: 401; -32602 for the max_fee limit, a
	// view-only account, and prepare_stealth_transfer_params /
	// StealthTransferParams::validate (outputs, network, pay_to, memo,
	// destination tag). An unknown owner_account is a 500 from get_account,
	// so 404 is not listed. The submission runs in a spawned task whose
	// failures are 500.
	MethodAccountsStealthTransfer: {CodeUnauthorized, CodeInvalidParams},
	// handle_claim_burn: 401; -32602; 400 (invalid_request) while resolving
	// the burn proof. After submitting only 500.
	MethodAccountsClaimBurn: {CodeUnauthorized, CodeInvalidParams, CodeApplicationInvalidRequest},
	// handle_confidential_transfer: 401; -32602; 404 from
	// get_account_or_default. After submitting only 500.
	MethodAccountsConfidentialTransfer: {CodeUnauthorized, CodeInvalidParams, CodeNotFound},
	// handle_create_free_test_coins: 401; -32602. Its 404 can also come after
	// submission (with 1000, 1001, 1002, 1003 and 500), so 404 is not listed.
	MethodAccountsCreateFreeTestCoins: {CodeUnauthorized, CodeInvalidParams},
	// handle_mint_faucet: 401; -32602. After submitting 1003, 1000, 500.
	MethodNFTsMintFaucetNFT: {CodeUnauthorized, CodeInvalidParams},
	// nfts handle_transfer: 401; -32602. After submitting 1003, 500.
	MethodNFTsTransfer: {CodeUnauthorized, CodeInvalidParams},
	// handle_claim_validator_fees: 401; -32602; 404 from
	// get_account_with_inputs (get_account_or_default). After submitting
	// 1003, 500.
	MethodValidatorsClaimFees: {CodeUnauthorized, CodeInvalidParams, CodeNotFound},
	// handle_submit and handle_submit_instruction (submit_inner): 401 (also
	// for a component upgrade or rules change without Admin); -32602 (locks,
	// schema, network, blobs, epoch bounds, signers, signatures with
	// detect_inputs); 400 from derive_stealth_signers. At this release
	// their 404 comes only from input detection, before submitting, but the
	// error mapping of the submission itself (map_transaction_submission_error)
	// also turns a network "not found" into 404, so it is not listed. 500
	// can come after the wallet stored the transaction (submitting the same
	// transaction twice is a 500 from the store).
	MethodTransactionsSubmit:            {CodeUnauthorized, CodeInvalidParams, CodeApplicationInvalidRequest},
	MethodTransactionsSubmitInstruction: {CodeUnauthorized, CodeInvalidParams, CodeApplicationInvalidRequest},
	// handle_submit_manifest: 401; -32602; 400 ("No default account found"
	// is invalid_request here); 404 (or_jrpc_not_found while building).
	// After submitting only 500. (Code 5 is raised only for a dry run.)
	MethodTransactionsSubmitManifest: {CodeUnauthorized, CodeInvalidParams, CodeApplicationInvalidRequest, CodeNotFound},
	// handle_publish_template: 401; -32602; 400. Its 404 can also come after
	// submission (submit_inner), so it is not listed.
	MethodTransactionsPublishTemplate: {CodeUnauthorized, CodeInvalidParams, CodeApplicationInvalidRequest},
	// transaction_requests handle_submit: 401; -32602; 400 (expired or
	// invalid request). Its 404 can also come after submission.
	MethodTransactionRequestsSubmit: {CodeUnauthorized, CodeInvalidParams, CodeApplicationInvalidRequest},
}

// refusedBeforeForwarding lists the HTTP statuses that, in an answer that is
// not JSON-RPC, always mean the request was refused before any method ran:
// statuses about the request itself (its syntax, size, headers, path, HTTP
// method, credentials or rate), which the daemon's middleware (host check 421,
// malformed Authorization header 400, wrong HTTP method 405) and proxies (a
// wrong path 404) send instead of forwarding it. The daemon itself answers a
// wrong path with its web UI, HTTP 200 and HTML, which is not on the list, so
// a submitting method sent to a wrong path is reported as ambiguous although
// nothing ran. Other statuses are not on the
// list because they can be sent after the request was forwarded while the
// daemon runs the method: 408 (a proxy's idle or stream timeout, for example
// Envoy's after 5 minutes without response headers, which accounts.transfer
// can take), 409, nginx's 499, every 5xx, and any status not known here.
var refusedBeforeForwarding = map[int]bool{
	400: true, // Bad Request
	401: true, // Unauthorized
	403: true, // Forbidden
	404: true, // Not Found
	405: true, // Method Not Allowed
	407: true, // Proxy Authentication Required
	411: true, // Length Required
	413: true, // Content Too Large
	414: true, // URI Too Long
	415: true, // Unsupported Media Type
	421: true, // Misdirected Request
	429: true, // Too Many Requests
	431: true, // Request Header Fields Too Large
}

// submitOutcomeUnknown reports whether err, the error of a call of a method
// that submits a transaction, leaves open whether it submitted one. It is
// certain nothing was submitted when:
//
//   - err wraps jsonrpc.ErrNotSent (the request never left this process);
//   - err is an answer that is not the daemon's JSON-RPC answer (not
//     JSON-RPC, or a JSON-RPC error that came with a status other than 200,
//     which only a proxy sends) with a status in refusedBeforeForwarding: a
//     refusal, by the daemon's middleware or a proxy, of the request itself
//     before any method ran;
//   - err is the daemon's JSON-RPC CodeParseError, CodeInvalidRequest or
//     CodeMethodNotFound (raised before dispatch), or a code preSubmitCodes
//     lists for method.
//
// Anything else (a transport failure or timeout after sending, an HTTP 408 or
// other status a proxy can send after forwarding, an HTTP 5xx, an oversize or
// undecodable answer, any other JSON-RPC code) is ambiguous.
func submitOutcomeUnknown(method string, err error) bool {
	if errors.Is(err, jsonrpc.ErrNotSent) {
		return false
	}
	if code, ok := rpcCode(err); ok {
		if code == CodeParseError || code == CodeInvalidRequest || code == CodeMethodNotFound {
			return false
		}
		for _, c := range preSubmitCodes[method] {
			if c == code {
				return false
			}
		}
		return true
	}
	if status, ok := httpStatus(err); ok && refusedBeforeForwarding[status] {
		return false
	}
	return true
}

// wrapCallError prefixes err with the package name and, for a call that may
// have submitted a transaction, wraps ErrAmbiguousSubmit when its outcome is
// unknown.
func wrapCallError(method string, submits bool, err error) error {
	if submits && submitOutcomeUnknown(method, err) {
		return &ambiguousError{err: fmt.Errorf("walletd: %w", trimResultPrefix(method, err))}
	}
	return fmt.Errorf("walletd: %w", trimResultPrefix(method, err))
}

// prefixTrimmed is an error whose text drops the package prefix of an error
// it wraps, so that wrapping it under another "walletd: " prefix does not
// repeat the prefix. errors.Is and errors.As still see the original error.
type prefixTrimmed struct {
	err error
	msg string
}

func (e *prefixTrimmed) Error() string { return e.msg }
func (e *prefixTrimmed) Unwrap() error { return e.err }

// trimPrefix returns err with a leading "walletd: " removed from its text.
func trimPrefix(err error) error {
	if err == nil {
		return nil
	}
	if msg, ok := strings.CutPrefix(err.Error(), "walletd: "); ok {
		return &prefixTrimmed{err: err, msg: msg}
	}
	return err
}

// trimResultPrefix removes the package prefix of a result type's own decode
// error from the text jsonrpc writes for it, "<method>: decode result: ...".
// It looks only at the start of the text, so a daemon's message (which
// follows "<method>: daemon error <code>: ") is never altered.
func trimResultPrefix(method string, err error) error {
	if err == nil {
		return nil
	}
	head := method + ": decode result: "
	if rest, ok := strings.CutPrefix(err.Error(), head+"walletd: "); ok {
		return &prefixTrimmed{err: err, msg: head + rest}
	}
	return err
}
