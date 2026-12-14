package validatornode

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// JSON-RPC error codes tari_validator_node answers with (upstream
// applications/tari_validator_node/src/json_rpc/jrpc_errors.rs and
// handlers.rs, and axum-jrpc 0.8 for the standard codes). The node sends every
// JSON-RPC answer, error or not, with HTTP status 200. Branch on these codes,
// never on message text, with the Is* helpers where there is one: a JSON-RPC
// error that comes with any other status was written by something between the
// client and the node, such as a proxy, and says nothing about what the node
// did. The helpers do not match it, although jsonrpc.ErrorCode still reports
// its code (see Call).
const (
	// CodeParseError is the standard JSON-RPC code for a body that is not
	// JSON. The v0.57.0 node never sends it: axum-jrpc 0.8 answers a
	// malformed body with CodeInvalidRequest. A proxy or another server
	// may.
	CodeParseError = -32700
	// CodeInvalidRequest: the request was refused before any method ran
	// (the node answers with "id":null): the body is not JSON, not a
	// JSON-RPC 2.0 request, larger than 2 MiB (axum's default body limit,
	// which the node keeps), or not sent as application/json. Or
	// submit_transaction's mempool refused the transaction as invalid
	// ("Mempool rejected the transaction: ..."): it was discarded, not
	// submitted. Either way it describes only the call that received it;
	// see ErrAmbiguousSubmit for what it does not say about an earlier
	// submission of the same transaction.
	CodeInvalidRequest = -32600
	// CodeMethodNotFound: the node has no such method.
	CodeMethodNotFound = -32601
	// CodeInvalidParams: the params do not deserialize into the method's
	// request type, or add_peer refused a key or address.
	CodeInvalidParams = -32602
	// CodeInternalError: the node failed while handling the call. Its
	// message hides the cause unless the node runs in debug mode. An unknown
	// epoch for get_committee or get_all_vns is reported this way, not as
	// CodeNotFound.
	CodeInternalError = -32603
	// CodeSubstateDown (100): get_state on a substate version whose record
	// the node holds without its value: a consumed version whose value the
	// node has pruned, or a version it holds only the value's hash of (for
	// example one received by state sync). Despite the node's message ("is
	// DOWN"), it does not say the version was consumed, and its absence
	// does not say the version is current: a consumed version whose value
	// is not yet pruned is answered with its data. Use GetSubstate, whose
	// Status reports Down for a consumed version, to tell.
	CodeSubstateDown = 100
	// CodeInvalidOperation (400): the request is well-formed but cannot be
	// carried out: a dry run sent to submit_transaction, a backup snapshot
	// already running or not yet deleted, a layer-one registration of a
	// registered node or exit of an unregistered one.
	CodeInvalidOperation = 400
	// CodeNotFound (404): the transaction, result, block, template or
	// substate named is not in this node's store.
	CodeNotFound = 404
	// CodeGeneralError (500): get_tx_pool while consensus is not running, or
	// a failed backup snapshot.
	CodeGeneralError = 500
)

// ErrInvalidResponse is wrapped into the error of a call whose result does not
// have the shape upstream writes: a required field missing or null, a value
// of the wrong type or out of range, an unknown enumeration value, or
// inconsistent fields. Such a result is never read as an empty or zero
// answer.
var ErrInvalidResponse = errors.New("validatornode: invalid response")

// ErrAmbiguousSubmit is wrapped into the error of a submit_transaction call
// (see Call) that may have submitted the transaction although it failed: the
// request may have reached the node (a transport failure or timeout after a
// connection was made, or a proxy's error answer, JSON-RPC or not, other than
// a refusal of the request itself), the node failed after handing the
// transaction to its mempool (CodeInternalError), or its answer could not be
// read or decoded.
// The transaction may still be propagated and finalize.
//
// Settle it by looking the transaction up by id before building a new one:
// GetTransactionResult on a node of a committee the transaction involves (or
// the indexer), read through GetTransactionResultResponse.Outcome, since a
// Commit decision includes a fee-intent acceptance whose main intent had no
// effect (and whose fee intent may hold the payment: see
// OutcomeOnlyFeeAccepted). CodeNotFound there means only that this node has
// no finalized result yet. Neither it nor OutcomeRejected (an Abort) settles
// the submission until the network's current epoch is more than 3 epochs past
// the transaction's max_epoch (upstream's TRANSACTION_EXPIRY_GRACE_EPOCHS,
// crates/wallet/sdk/src/apis/transaction.rs). Consensus sequences an aborted
// id again when it is resubmitted, up to its max_epoch; a shard group that
// prepared it by then waits an epoch longer for the others, so it can still
// finalize as COMMIT up to two epochs past its max_epoch
// (LOCAL_PREPARED_GRACE_EPOCHS,
// crates/storage/src/consensus_models/transaction_pool.rs). A node keeps
// answering an earlier attempt's Abort until its shard group sequences the new
// attempt, so OutcomeRejected can be stale while a new attempt is under way.
// An indexer can keep answering a cached Abort even after a later attempt
// committed: confirm an Abort with a validator node. Until the transaction
// has an accepted Outcome (OutcomeAccepted or OutcomeOnlyFeeAccepted) or the
// network's epoch is more than 3 past its max_epoch, a replacement must spend
// the same inputs. OutcomeOnlyFeeAccepted settles the transaction, not the
// payment: its fee intent may hold the payment (see OutcomeOnlyFeeAccepted),
// so read what it committed before sending a replacement.
//
// Resending the same transaction cannot spend twice (its id does not change),
// but its answer says nothing about the first submission: a node that has
// seen the id (aborted ids included) answers success without validating or
// propagating it again, and a node that validates it later can refuse it
// (CodeInvalidRequest, for example once its validity window or epoch has
// passed) while the first submission is still on its way to finalizing. Every
// classification of a submit_transaction error is about that call only.
//
// The wrapped error is still available to errors.As (*jsonrpc.Error,
// *jsonrpc.HTTPError).
//
// An error wrapping it also wraps ootle.ErrAmbiguousSubmit, which the walletd,
// indexer and validatornode clients share.
var ErrAmbiguousSubmit = errors.New("validatornode: the transaction may have been submitted; look it up before replacing it")

// ambiguousError wraps the error of a submission whose outcome is unknown.
type ambiguousError struct{ err error }

func (e *ambiguousError) Error() string {
	return e.err.Error() + " (the transaction may have been submitted; look it up before replacing it)"
}

// Unwrap returns this package's sentinel, the one all three clients share
// (ootle.ErrAmbiguousSubmit) and the error itself.
func (e *ambiguousError) Unwrap() []error {
	return []error{ErrAmbiguousSubmit, ootle.ErrAmbiguousSubmit, e.err}
}

// relayedError is the error of a JSON-RPC error object that came with an HTTP
// status other than 200. The node sends every JSON-RPC answer with 200, so this
// one was written by something between the client and the node (a proxy or
// load balancer, possibly after forwarding the request), and its code says
// nothing about what the node did. It wraps the *jsonrpc.Error.
type relayedError struct {
	status int
	err    error
}

func (e *relayedError) Error() string {
	return fmt.Sprintf("%s (HTTP %d: not the node's answer, which comes with 200)", e.err, e.status)
}

func (e *relayedError) Unwrap() error { return e.err }

func httpStatus(err error) (int, bool) {
	var he *jsonrpc.HTTPError
	if errors.As(err, &he) {
		return he.StatusCode, true
	}
	return 0, false
}

// nodeCode returns the code of the JSON-RPC error object the node answered
// with, if any: not that of one another server answered with (relayedError).
func nodeCode(err error) (int, bool) {
	var re *relayedError
	if errors.As(err, &re) {
		return 0, false
	}
	return jsonrpc.ErrorCode(err)
}

func hasCode(err error, code int) bool {
	c, ok := nodeCode(err)
	return ok && c == code
}

// IsNotFound reports whether err is JSON-RPC code 404: the node has no record
// of what was asked for (for list_blocks without a starting block: no leaf
// block for its current epoch). A node stores only what involves its own
// shard group, and a result only once finalized, so this is not proof that a
// transaction or substate does not exist on the network. An HTTP error is
// never "not found" in this sense: a proxy's 404 (even one whose body is a
// JSON-RPC error with code 404), or the HTTP 200 HTML page the node itself
// answers a wrong URL path with (see IsHostRefused).
func IsNotFound(err error) bool { return hasCode(err, CodeNotFound) }

// IsSubstateDown reports whether err is code 100: get_state on a substate
// version the node holds no value for (see CodeSubstateDown: this is not
// proof the version was consumed).
func IsSubstateDown(err error) bool { return hasCode(err, CodeSubstateDown) }

// IsInvalidOperation reports whether err is code 400 (see
// CodeInvalidOperation).
func IsInvalidOperation(err error) bool { return hasCode(err, CodeInvalidOperation) }

// IsInvalidRequest reports whether err is code -32600: a malformed request,
// or a transaction submit_transaction's mempool refused as invalid. It
// describes this call only: after an ambiguous submission, a resend refused
// this way does not mean the first one failed (see ErrAmbiguousSubmit).
func IsInvalidRequest(err error) bool { return hasCode(err, CodeInvalidRequest) }

// IsInvalidParams reports whether err is code -32602.
func IsInvalidParams(err error) bool { return hasCode(err, CodeInvalidParams) }

// IsMethodNotFound reports whether err is code -32601: the node does not have
// the method (for example it is older or newer than this package).
func IsMethodNotFound(err error) bool { return hasCode(err, CodeMethodNotFound) }

// IsInternalError reports whether err is code -32603.
func IsInternalError(err error) bool { return hasCode(err, CodeInternalError) }

// IsHostRefused reports whether err is the node's host check refusing the
// request: HTTP 421 Misdirected Request, sent when the URL's host is not an IP
// literal, localhost, or a name in the node's
// validator_node.json_rpc_allowed_hosts. Use an allowed name or have the
// operator add it.
//
// A wrong URL path is not refused that way: the node answers a path it does
// not route (anything but /, /json_rpc and /health) with its web UI, HTTP 200
// and HTML, which reaches the caller as a *jsonrpc.HTTPError with StatusCode
// 200 and a body that is not JSON-RPC. An HTTP 404 comes only from a proxy in
// front of the node.
func IsHostRefused(err error) bool {
	status, ok := httpStatus(err)
	return ok && status == http.StatusMisdirectedRequest
}

// IsAmbiguousSubmit reports whether err wraps ErrAmbiguousSubmit.
func IsAmbiguousSubmit(err error) bool { return errors.Is(err, ErrAmbiguousSubmit) }

// refusedBeforeForwarding lists the HTTP statuses that, in an answer the node
// did not write as JSON-RPC (one that is not JSON-RPC, or a JSON-RPC error
// with a status other than 200), always mean the request was refused before
// any handler ran: statuses about the request itself (its syntax, size,
// headers, path, HTTP method, credentials or rate). Of these the node itself
// sends 421 (its host check); the others come from a proxy that refused to
// forward the request. The node answers a wrong path with its web UI, HTTP
// 200 and HTML, which is not on the list, so a submission sent to a wrong path
// is reported as ambiguous although nothing ran. Other statuses are not on the
// list because a proxy can send them after it forwarded the request, while the
// node handles it: 408 (an idle or stream timeout), 409, nginx's 499, every
// 5xx, and any status not known here. walletd uses the same list.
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

// submitOutcomeUnknown reports whether err, the error of a submit_transaction
// call, leaves open whether this call submitted the transaction. It is
// certain it did not when:
//
//   - err wraps jsonrpc.ErrNotSent (the request never left this process);
//   - err is an answer the node did not write as JSON-RPC (not JSON-RPC, or a
//     JSON-RPC error with a status other than 200) whose status is in
//     refusedBeforeForwarding: the node's host check (421), or a proxy's
//     refusal (for example 404, 405 or 413), before the handler ran;
//   - err is JSON-RPC, with HTTP status 200, CodeParseError (which only a
//     proxy or another server sends), CodeMethodNotFound or
//     CodeInvalidParams (raised before the handler submits),
//     CodeInvalidOperation (a dry run, refused before submission) or
//     CodeInvalidRequest (the request was refused before the handler ran,
//     for example a body over 2 MiB, or the mempool's validation refused the
//     transaction, which it then discards without propagating it).
//
// Anything else is ambiguous: a transport failure or timeout once a
// connection existed, HTTP 408, 409, 499, 5xx or any other status not in
// refusedBeforeForwarding (with or without a JSON-RPC body), an oversize or
// undecodable answer (including the node's HTTP 200 web-UI page for a wrong
// path, although that one submits nothing), CodeInternalError ("Mempool
// error", which the mempool can raise after propagating the transaction) and
// any other code. The drift check fingerprints the upstream code this
// classification rests on (submitPathCode in the package's tests, recorded in
// testdata/upstream-submit-fingerprints.txt): submit_transaction's mapping of
// mempool errors to codes, the mempool's error type and its #[from]
// conversions, and each function a local submission passes through in the
// mempool service, validation, propagation and the hand-over to consensus
// included. A change to any of it fails the check until this classification
// has been reviewed again; code outside that list is not covered, so keep it
// complete.
func submitOutcomeUnknown(err error) bool {
	if errors.Is(err, jsonrpc.ErrNotSent) {
		return false
	}
	var re *relayedError
	if errors.As(err, &re) {
		return !refusedBeforeForwarding[re.status]
	}
	if code, ok := nodeCode(err); ok {
		switch code {
		case CodeParseError, CodeInvalidRequest, CodeMethodNotFound, CodeInvalidParams, CodeInvalidOperation:
			return false
		}
		return true
	}
	if status, ok := httpStatus(err); ok && refusedBeforeForwarding[status] {
		return false
	}
	return true
}

// errPrefix starts every error message of this package.
const errPrefix = "validatornode: "

// unprefixed returns err's message without this package's prefix, for an
// error nested in another of this package's errors, so that a message names
// the package once.
func unprefixed(err error) string { return strings.TrimPrefix(err.Error(), errPrefix) }

// invalidResponseError is the error of a result that does not have the shape
// upstream writes. It wraps ErrInvalidResponse and the cause.
type invalidResponseError struct {
	method string
	err    error
}

func (e *invalidResponseError) Error() string {
	return e.method + ": " + unprefixed(ErrInvalidResponse) + ": " + unprefixed(e.err)
}

func (e *invalidResponseError) Unwrap() []error { return []error{ErrInvalidResponse, e.err} }
