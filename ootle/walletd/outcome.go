package walletd

import (
	"errors"
	"fmt"
	"strings"
)

// TransactionStatus is the wallet's status of a transaction. A status this
// package does not know is kept as the daemon wrote it; Outcome refuses it.
//
// Upstream: crates/wallet/sdk/src/models/wallet_transaction.rs#TransactionStatus
type TransactionStatus string

// The transaction statuses.
const (
	// StatusNew: stored, not yet accepted by the network.
	StatusNew TransactionStatus = "New"
	// StatusDryRun: a dry run's record. It was never submitted and never
	// changes.
	StatusDryRun TransactionStatus = "DryRun"
	// StatusPending: submitted, no outcome yet.
	StatusPending TransactionStatus = "Pending"
	// StatusAccepted: committed in full.
	StatusAccepted TransactionStatus = "Accepted"
	// StatusRejected: consensus aborted it; nothing it does was committed
	// (but see Outcome for its fee).
	StatusRejected TransactionStatus = "Rejected"
	// StatusInvalidTransaction: refused before consensus (by the indexer
	// or a validator), or expired: the reason is in invalid_reason, and
	// there is no result. An expired transaction (a reason starting
	// "Expired:") is one the wallet stopped tracking, not one the network
	// refused: see OutcomeInvalidTransaction.
	StatusInvalidTransaction TransactionStatus = "InvalidTransaction"
	// StatusOnlyFeeAccepted: only the fee instructions were committed: the
	// fee was charged and the main instructions were rejected.
	StatusOnlyFeeAccepted TransactionStatus = "OnlyFeeAccepted"
)

// IsFinal reports whether s is a final network outcome, one the wallet never
// changes: Accepted, OnlyFeeAccepted, Rejected or InvalidTransaction. New and
// Pending may still change; DryRun is not an outcome (the transaction was never
// submitted); an unknown status is not final.
func (s TransactionStatus) IsFinal() bool {
	switch s {
	case StatusAccepted, StatusOnlyFeeAccepted, StatusRejected, StatusInvalidTransaction:
		return true
	}
	return false
}

// ErrInconsistentResult is wrapped into the error of Outcome when the
// daemon's status and result contradict each other (for example Accepted with
// a rejected or missing result). The outcome is then unknown: do not act on
// it.
var ErrInconsistentResult = errors.New("walletd: the transaction's status and result disagree")

// OutcomeKind is the kind of a transaction's outcome.
type OutcomeKind string

// The outcome kinds.
const (
	// OutcomePending: no outcome yet. The transaction may still be
	// accepted or rejected.
	OutcomePending OutcomeKind = "Pending"
	// OutcomeAccepted: committed in full.
	OutcomeAccepted OutcomeKind = "Accepted"
	// OutcomeOnlyFeeAccepted: the fee was charged, the main instructions
	// were rejected (Outcome.Reason says why) and nothing else was
	// committed.
	OutcomeOnlyFeeAccepted OutcomeKind = "OnlyFeeAccepted"
	// OutcomeRejected: consensus aborted the transaction and nothing was
	// committed.
	OutcomeRejected OutcomeKind = "Rejected"
	// OutcomeInvalidTransaction: the network refused the transaction
	// before consensus, or the wallet gave up on it (Outcome.InvalidReason
	// says which).
	//
	// A reason starting "Expired:" means the wallet stopped tracking a
	// transaction its indexer could not resolve: the indexer had no result
	// for it, or reported it pending, more than 3 epochs past its
	// max_epoch, by the epoch the wallet believes current. The wallet then
	// releases the inputs it had locked for it. This does not prove that
	// the network refused the transaction, nor that no fee was charged:
	// the indexer may have been behind or out of reach. Before sending the
	// payment again, check the account's balance, or look the transaction
	// up on an indexer you trust.
	//
	// For any other reason the network refused the transaction: nothing
	// was committed and no fee was charged.
	OutcomeInvalidTransaction OutcomeKind = "InvalidTransaction"
)

// Outcome is what became of a submitted transaction, decided from the
// daemon's status and result together. Build one with the Outcome method of a
// TransactionGetResponse, TransactionGetResultResponse,
// TransactionWaitResultResponse or WalletTransaction.
type Outcome struct {
	Kind OutcomeKind
	// Status is the daemon's status. It is "" for a wait that timed out,
	// whose status is only the one the transaction had when the wait began.
	Status TransactionStatus
	// TimedOut is set when a wait ended without an outcome (Kind is then
	// OutcomePending).
	TimedOut bool
	// Result is the finalized result, if the daemon has one. For
	// OutcomeRejected it may be nil, a Reject, or even an accepting result
	// whose transaction consensus then aborted (nothing of it was
	// committed).
	Result *FinalizeResult
	// Reason is why the main instructions (OutcomeOnlyFeeAccepted) or the
	// transaction (OutcomeRejected with a Reject result) were rejected; nil
	// otherwise, including a Rejected outcome without a Reject result,
	// whose reason the daemon does not report.
	Reason *RejectReason
	// InvalidReason is the daemon's reason for OutcomeInvalidTransaction,
	// from transactions.get or transactions.list (transactions.get_result
	// and transactions.wait_result do not carry it). See
	// OutcomeInvalidTransaction for a reason starting "Expired:", and
	// Expired.
	InvalidReason string
	// FinalFee is the fee the daemon reports for the transaction (its
	// final_fee: the result's FeeReceipt.TotalFeesPaid), 0 when it reports
	// none. For OutcomeAccepted and OutcomeOnlyFeeAccepted it was charged.
	// For OutcomeRejected the daemon reports the fee of the execution that
	// was then aborted, although nothing was committed: check the account's
	// balance before relying on it. A pending outcome's FinalFee is 0.
	FinalFee uint64
}

// Expired reports whether o is an OutcomeInvalidTransaction the wallet gave up
// on rather than one the network refused: its InvalidReason starts
// "Expired:", the text upstream's wallet writes when it stops tracking a
// transaction (crates/wallet/sdk/src/apis/transaction.rs,
// expire_if_past_validity). Such a transaction may still have been committed,
// fee included: see OutcomeInvalidTransaction.
func (o Outcome) Expired() bool {
	return o.Kind == OutcomeInvalidTransaction && strings.HasPrefix(o.InvalidReason, expiredReasonPrefix)
}

// expiredReasonPrefix starts the invalid_reason upstream's wallet stores for a
// transaction it stopped tracking.
const expiredReasonPrefix = "Expired:"

// IsFinal reports whether o is a final outcome (anything but OutcomePending).
func (o Outcome) IsFinal() bool { return o.Kind != OutcomePending && o.Kind != "" }

// FailureReason returns why the transaction (or its main instructions) failed,
// as upstream's WalletTransaction::failure_reason_as_string does: the invalid
// reason if any, otherwise the reject reason; "" if neither is known.
func (o Outcome) FailureReason() string {
	if o.InvalidReason != "" {
		return o.InvalidReason
	}
	if o.Reason != nil {
		return o.Reason.String()
	}
	return ""
}

// decideOutcome builds the outcome of a transaction from its status, result,
// final fee and invalid reason, refusing combinations upstream never produces.
func decideOutcome(status TransactionStatus, result *FinalizeResult, finalFee uint64, invalidReason string) (Outcome, error) {
	o := Outcome{Status: status, Result: result, FinalFee: finalFee, InvalidReason: invalidReason}
	inconsistent := func(format string, args ...any) (Outcome, error) {
		return Outcome{}, fmt.Errorf("%w: %s", ErrInconsistentResult, fmt.Sprintf(format, args...))
	}
	switch status {
	case StatusNew, StatusPending:
		o.Kind, o.FinalFee = OutcomePending, 0
	case StatusAccepted:
		if result == nil || result.Result.Kind != ResultAccept {
			return inconsistent("status Accepted with %s", describeResult(result))
		}
		o.Kind = OutcomeAccepted
	case StatusOnlyFeeAccepted:
		if result == nil || result.Result.Kind != ResultAcceptFeeRejectRest || result.Result.Reason == nil {
			return inconsistent("status OnlyFeeAccepted with %s", describeResult(result))
		}
		o.Kind, o.Reason = OutcomeOnlyFeeAccepted, result.Result.Reason
	case StatusRejected:
		o.Kind = OutcomeRejected
		if result != nil && result.Result.Kind == ResultReject {
			o.Reason = result.Result.Reason
		}
	case StatusInvalidTransaction:
		o.Kind = OutcomeInvalidTransaction
	case StatusDryRun:
		return Outcome{}, errors.New("walletd: the transaction is a dry run: it was never submitted and has no outcome")
	default:
		return Outcome{}, fmt.Errorf("walletd: unknown transaction status %q", status)
	}
	return o, nil
}

func describeResult(r *FinalizeResult) string {
	if r == nil {
		return "no result"
	}
	return fmt.Sprintf("a %s result", r.Result.Kind)
}

// optFee returns *fee, or 0.
func optFee(fee *uint64) uint64 {
	if fee == nil {
		return 0
	}
	return *fee
}

// optString returns *s, or "".
func optString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
