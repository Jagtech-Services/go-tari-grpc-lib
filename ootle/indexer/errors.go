package indexer

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// ErrResponseTooLarge is wrapped into the error of a call whose response is
// larger than the client reads (see WithMaxResponseBytes). The response is
// refused whole, never truncated.
var ErrResponseTooLarge = errors.New("indexer: response is larger than the client reads")

// ErrNotSent is wrapped into the error of a call that failed before any of the
// request could be sent: it could not be encoded or built, or no connection to
// the indexer could be made. The indexer cannot have acted on such a request,
// so even a submission may be retried.
//
// It is jsonrpc.ErrNotSent itself, which ootle/walletd and ootle/validatornode
// wrap too, so that one errors.Is check serves all three clients.
//
// Its absence proves nothing: a failed connection is only recognised when the
// HTTP transport reports its progress through net/http/httptrace, as
// http.Transport does.
var ErrNotSent = jsonrpc.ErrNotSent

// ErrAmbiguousSubmit is wrapped into every error of SubmitTransaction after
// which the transaction may nevertheless have reached validators: a transport
// failure once a connection existed, a timeout, an oversize or undecodable
// answer, and every error status the submission handler itself can answer
// with (it tries committee members in turn, so even a 400 or 503 does not
// prove that none admitted it). Never build a replacement transaction on such
// an error: the same transaction (same bytes, same id and inputs) commits at
// most once, a replacement spending other inputs may commit as well.
//
// Reconcile by transaction id with GetTransactionResult, but only a Finalized
// Commit settles it, and only as far as its execution result says (a Commit
// includes a fee-intent commit, which may or may not hold the payment: see
// TransactionFinalized). A Finalized Abort,
// like the lack of any result, does not settle it until the network's
// current epoch is more than 3 epochs past the transaction's max_epoch
// (upstream's TRANSACTION_EXPIRY_GRACE_EPOCHS,
// crates/wallet/sdk/src/apis/transaction.rs). An abort commits nothing, and
// consensus sequences the same transaction again when it is resubmitted (by
// anyone holding its bytes) up to its max_epoch; a shard group that prepared
// it by then waits an epoch longer for the others, so the transaction can
// still finalize as COMMIT up to two epochs past its max_epoch
// (LOCAL_PREPARED_GRACE_EPOCHS,
// crates/storage/src/consensus_models/transaction_pool.rs), and the third
// leaves the indexer time to serve that result. After a 400 in particular,
// the indexer has recorded the transaction as Rejected, and
// GetTransactionResult reports that local, non-final record (see
// TransactionRejected) while an earlier committee member may still sequence
// it. Until the transaction has a Finalized Commit or the network's epoch is
// more than 3 past its max_epoch, a replacement must spend the same inputs.
// A Finalized Commit of only the fee intent settles the transaction, not the
// payment: the fee intent may hold the payment (see TransactionFinalized), so
// read what it committed before sending a replacement.
//
// The indexer remembers up to 4096 finalized results it has verified, aborts
// included, answers from them without asking the committee again, and does
// not drop one when the transaction is sequenced again, so it can keep
// answering Abort after a later attempt committed. Once the network's epoch
// is more than 3 past max_epoch, confirm an Abort with a validator node of a
// committee the transaction involves (ootle/validatornode), not through the
// same indexer; before then, a validator node's Abort is not final either.
//
// The wrapped error is still available to errors.As (*StatusError).
//
// An error wrapping it also wraps ootle.ErrAmbiguousSubmit, which the walletd,
// indexer and validatornode clients share.
var ErrAmbiguousSubmit = errors.New("indexer: the transaction may have been submitted; look it up before replacing it")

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

// IsAmbiguousSubmit reports whether err wraps ErrAmbiguousSubmit.
func IsAmbiguousSubmit(err error) bool { return errors.Is(err, ErrAmbiguousSubmit) }

// ErrInvalidResponse is wrapped into the error of a call whose 2xx response
// does not have the shape upstream serves: not JSON, a required field missing
// or null, a value out of range, or a stream that breaks its framing. Such a
// response is never read as an empty or zero answer.
var ErrInvalidResponse = errors.New("indexer: invalid response")

// ErrInvalidRequest is wrapped into the error of a call refused locally,
// before anything was sent, because its arguments break a rule upstream
// enforces (for example more than MaxSubstatesPerFetch ids, or none: upstream
// requires 1 to 50 by type and at most 20 in the handler), or because they
// are certainly a mistake that upstream would answer as if it were a real
// question (a zero resource address, which no resource has, would be answered
// with "no UTXOs"). It always comes with ErrNotSent.
var ErrInvalidRequest = errors.New("indexer: invalid request")

// ErrNetworkMismatch is returned by CheckNetwork and VerifyNetwork when an
// indexer serves a different network than the caller expects.
var ErrNetworkMismatch = errors.New("indexer: network mismatch")

// ErrIncompatibleVersion is wrapped into the error of
// GetIndexerInfoResponse.CheckCompatible when the indexer runs another minor
// release than the tari-ootle release this package mirrors
// (ootle.UpstreamVersion), and, together with ErrInvalidResponse, into the
// error of VerifyNetwork when the indexer serves the expected network but its
// /info does not have that release's shape: it runs another version.
var ErrIncompatibleVersion = errors.New("indexer: indexer version is not the one this package reads")

// ErrStreamEnded is wrapped into the error of a streaming call whose stream
// ended without the caller stopping it, so events may have been missed:
// resynchronise before subscribing again. GET /events ends a subscriber that
// falls behind; GET /transactions/events/stream ends one whose catch-up
// reaches pruned events.
//
// The converse does not hold: a stream that has not ended has not
// necessarily delivered every event. GET /transactions/events/stream skips
// events without ending, both when a live-only subscriber falls behind and
// when a resume replay reaches its cap (see
// StreamTransactionEventsRequest.AfterID).
var ErrStreamEnded = errors.New("indexer: event stream ended")

// ErrStreamIdle is wrapped into the error of a streaming call that received
// nothing, not even a keep-alive, for the client's stream idle timeout (see
// WithStreamIdleTimeout).
var ErrStreamIdle = errors.New("indexer: event stream idle")

const (
	// maxErrorBodyBytes is how much of an error response the client reads,
	// upstream's MAX_ERROR_BODY_BYTES (clients/tari_indexer_client
	// rest_api_client.rs).
	maxErrorBodyBytes = 64 << 10

	// maxErrorMessageBytes bounds StatusError.Message.
	maxErrorMessageBytes = 4 << 10

	// MaxRetryAfter caps StatusError.RetryAfter, so that a hostile or broken
	// server cannot make a caller that honours the hint wait for years.
	MaxRetryAfter = 24 * time.Hour
)

// StatusError is a non-2xx HTTP answer from the indexer (or from something in
// front of it). Its presence means the request reached a server.
type StatusError struct {
	// StatusCode is the HTTP status code.
	StatusCode int
	// Message is the "error" member of upstream's JSON error body
	// ({"error":"..."}), or else the start of the plain-text body (axum's
	// extractor rejections are plain text), with control characters removed
	// and at most 4 KiB long. It is empty for an empty body. Secrets of the
	// client's base URL are removed from it.
	Message string
	// RetryAfter is the delay the Retry-After header asks for (seconds or an
	// HTTP date), capped at MaxRetryAfter, or 0 when there is none. The
	// indexer's rate limiter sends it with 429.
	RetryAfter time.Duration
	// FromIndexer reports whether the body had the shape of the indexer's
	// own error body: a JSON object whose "error" member is a string
	// (upstream rest_api/error.rs ErrorResponse). Every answer of an
	// indexer handler has it. A route the server does not have (a wrong base
	// path, an indexer version without the route: axum's fallback answers
	// with an empty body), a proxy's or CDN's error page and axum's
	// plain-text extractor rejections do not. Something in front of the
	// indexer could imitate the shape; it only tells a handler's answer from
	// a routing or misconfiguration answer.
	FromIndexer bool
}

// Error returns "HTTP <code> <status text>: <message>". It has no "indexer: "
// prefix because the client always returns it wrapped as
// "indexer: <route>: HTTP ...".
func (e *StatusError) Error() string {
	text := http.StatusText(e.StatusCode)
	if text == "" {
		text = "status"
	}
	if e.Message == "" {
		return fmt.Sprintf("HTTP %d %s", e.StatusCode, text)
	}
	return fmt.Sprintf("HTTP %d %s: %s", e.StatusCode, text, e.Message)
}

func statusCode(err error) (int, *StatusError) {
	var se *StatusError
	if errors.As(err, &se) {
		return se.StatusCode, se
	}
	return 0, nil
}

// IsNotFound reports whether err wraps a 404 StatusError that an indexer
// handler answered (StatusError.FromIndexer): the indexer looked and found
// nothing. Only that means "not found": every other failure (503 while
// syncing, 429, a transport error) leaves the question open, and so does a
// 404 without the indexer's error body (see IsRouteNotFound).
func IsNotFound(err error) bool {
	code, se := statusCode(err)
	return code == http.StatusNotFound && se.FromIndexer
}

// IsRouteNotFound reports whether err wraps a 404 StatusError without the
// indexer's error body: the server has no such route (the client's base URL
// or path is wrong, something other than the indexer answered, or the
// indexer is a version without the route). It says nothing about the thing
// asked for; treat it as a configuration error, never as "not found".
func IsRouteNotFound(err error) bool {
	code, se := statusCode(err)
	return code == http.StatusNotFound && !se.FromIndexer
}

// IsRateLimited reports whether err wraps a 429 StatusError, and the delay
// its Retry-After header asked for (0 when it named none).
func IsRateLimited(err error) (retryAfter time.Duration, ok bool) {
	code, se := statusCode(err)
	if code != http.StatusTooManyRequests {
		return 0, false
	}
	return se.RetryAfter, true
}

// IsUnavailable reports whether err wraps a 503 StatusError: the indexer is
// still syncing, or no committee answered. The answer is unknown, not empty.
func IsUnavailable(err error) bool {
	code, _ := statusCode(err)
	return code == http.StatusServiceUnavailable
}

// IsGone reports whether err wraps a 410 StatusError: the resume cursor of an
// event stream is older than the indexer's event retention, so the caller must
// resynchronise from current state.
func IsGone(err error) bool {
	code, _ := statusCode(err)
	return code == http.StatusGone
}

// errPrefix starts every error message of this package.
const errPrefix = "indexer: "

// prefixTrimmed is an error whose text drops the package prefix of the error
// it wraps, so that nesting it in another error of this package does not
// repeat the prefix. errors.Is and errors.As still see the original error.
type prefixTrimmed struct {
	err error
	msg string
}

func (e *prefixTrimmed) Error() string { return e.msg }
func (e *prefixTrimmed) Unwrap() error { return e.err }

// unprefixed returns err with a leading "indexer: " removed from its text. It
// looks only at the start of the text, so a server's message, which a
// *StatusError quotes after "HTTP <code> ...", is never altered.
func unprefixed(err error) error {
	if err == nil {
		return nil
	}
	if msg, ok := strings.CutPrefix(err.Error(), errPrefix); ok {
		return &prefixTrimmed{err: err, msg: msg}
	}
	return err
}

// opErrorf returns the error of a call of route op, "indexer: <op>: "
// followed by fmt.Errorf(format, args...), with the package prefix removed
// from the text of every error among args (see unprefixed), so that the
// message names the package once.
func opErrorf(op, format string, args ...any) error {
	all := make([]any, 0, len(args)+1)
	all = append(all, op)
	for _, a := range args {
		if err, ok := a.(error); ok {
			a = unprefixed(err)
		}
		all = append(all, a)
	}
	return fmt.Errorf(errPrefix+"%s: "+format, all...)
}

// parseRetryAfter reads a Retry-After header value: delay-seconds or an
// HTTP-date. Anything else, and a date in the past, is 0.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if isASCIIDigits(v) {
		secs, err := strconv.ParseUint(v, 10, 64)
		if err != nil || secs > uint64(MaxRetryAfter/time.Second) {
			return MaxRetryAfter
		}
		return time.Duration(secs) * time.Second
	}
	t, err := http.ParseTime(v)
	if err != nil {
		return 0
	}
	d := t.Sub(now)
	switch {
	case d <= 0:
		return 0
	case d > MaxRetryAfter:
		return MaxRetryAfter
	}
	return d
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// sanitize removes control characters and invalid UTF-8 from s, trims it and
// truncates it to max bytes on a rune boundary.
func sanitize(s string, max int) string { return truncateText(cleanText(s), max) }

// cleanText removes control characters (other than a space) and invalid
// UTF-8 from s and trims it.
func cleanText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || (unicode.IsControl(r) && r != ' ') {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return strings.TrimSpace(s)
}

// truncateText truncates s to max bytes on a rune boundary, marking the cut
// with "...".
func truncateText(s string, max int) string {
	if len(s) > max {
		cut := max
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "..."
	}
	return s
}

// clampSeconds converts whole seconds to a Duration without overflowing.
func clampSeconds(secs uint64) time.Duration {
	if secs > uint64(math.MaxInt64/int64(time.Second)) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(secs) * time.Second
}
