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
	// (but see Outcome for its fee). Final in the wallet's record only: the
	// transaction may still commit until the network's epoch is more than 3
	// past its max_epoch (see OutcomeRejected).
	StatusRejected TransactionStatus = "Rejected"
	// StatusInvalidTransaction: the wallet gave up on the transaction
	// before it had a result: its indexer refused or rejected it, or it
	// expired (a reason starting "Expired:"). The reason is in
	// invalid_reason, and there is no result. It is the wallet's verdict,
	// not the network's, and not proof that the transaction cannot
	// commit: see OutcomeInvalidTransaction.
	StatusInvalidTransaction TransactionStatus = "InvalidTransaction"
	// StatusOnlyFeeAccepted: the fee intent was committed, so the fee was
	// charged, and the main intent was rejected. The fee intent may hold
	// more than the fee, a merged stealth transfer's payments for one, so
	// this does not prove that a payment was not made: see
	// OutcomeOnlyFeeAccepted.
	StatusOnlyFeeAccepted TransactionStatus = "OnlyFeeAccepted"
)

// IsFinal reports whether s is final in the wallet's record, a status the
// wallet never changes: Accepted, OnlyFeeAccepted, Rejected or
// InvalidTransaction. New and Pending may still change; DryRun is not an
// outcome (the transaction was never submitted); an unknown status is not
// final. Rejected and InvalidTransaction are final only in the wallet's
// record, not settled network outcomes: the transaction may still commit
// (see OutcomeRejected and OutcomeInvalidTransaction).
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
	// OutcomeOnlyFeeAccepted: the fee intent was committed, so the fee was
	// charged, and the main intent was rejected (Outcome.Reason says why).
	//
	// The fee intent may hold more than the fee, so this does not prove that
	// a payment was not made. A fee intent may hold transfers and method
	// calls (the network refuses only template publishing and changes to a
	// component's template or rules there: upstream
	// crates/transaction/src/v1/instruction.rs, is_allowed_in_fee_intent),
	// and the wallet puts a whole stealth transfer there, payments
	// included, and leaves the main intent empty, when it merges the
	// transfer with its fee: a transfer of native XTR without a fee swap
	// whose inputs and outputs fit the fee intent's free compute grace
	// (upstream crates/wallet/sdk/src/apis/stealth_transfer/api.rs: the
	// merge_candidate check in StealthTransferApi::transfer,
	// merged_statement_fits_credit and
	// generate_merged_transfer_transaction). Whether a transfer is merged is
	// decided after its inputs are selected, and no field of the request or
	// the response says which shape was sent. Read what the fee intent
	// committed (Result.Result.Diff) or the recipients' outputs before
	// treating a payment as not made, and do not send it again until then.
	OutcomeOnlyFeeAccepted OutcomeKind = "OnlyFeeAccepted"
	// OutcomeRejected: consensus aborted the transaction and nothing was
	// committed. The wallet's record of it is final, but the network's is
	// not until the network's epoch is more than 3 epochs past the
	// transaction's max_epoch (upstream's TRANSACTION_EXPIRY_GRACE_EPOCHS):
	// up to its max_epoch consensus sequences an aborted transaction again
	// when anyone resubmits it, and a shard group that prepared it by then
	// can still finalize it as COMMIT up to two epochs later. Until then, a
	// replacement must spend the same inputs.
	OutcomeRejected OutcomeKind = "Rejected"
	// OutcomeInvalidTransaction: the wallet gave up on the transaction
	// before it had a result (Outcome.InvalidReason says why), and released
	// the inputs it had locked for it. Whatever the reason, this does not
	// prove that the network refused the transaction, nor that no fee was
	// charged: the transaction may still have been committed.
	//
	// The wallet records InvalidTransaction when its indexer refuses the
	// submission (HTTP 400) or reports the transaction rejected. That is
	// the indexer's own record, not a network verdict (see
	// indexer.TransactionRejected): the indexer tries committee members
	// in turn and reports the last one's answer, and a member tried
	// earlier may have admitted the transaction before its answer was lost
	// or timed out. A reason starting "Expired:" (Outcome.Expired) means
	// the wallet stopped tracking a transaction its indexer could not
	// resolve: the indexer had no result for it, or reported it pending,
	// more than 3 epochs past its max_epoch, by the epoch the wallet
	// believes current; the indexer may have been behind or out of reach.
	//
	// Before sending the payment again, settle it. Only two answers settle
	// it: an indexer's Finalized Commit (it committed; its execution result
	// says whether in full or only its fee intent, which may hold the
	// payment: see OutcomeOnlyFeeAccepted), or the network's epoch being
	// more than 3 epochs past its max_epoch (a COMMIT can finalize up to two
	// epochs past it) without it committing, checked with a validator node,
	// not the indexer (which may answer a cached Abort). The account's balance and the status of the outputs the
	// transaction spent can show that it committed, never that it will not:
	// the wallet released its inputs, so they read Unspent until it commits.
	// Until it is settled, make the replacement spend the same inputs, so
	// that at most one of the two can commit (for StealthTransfer, see
	// ErrAmbiguousSubmit). A fresh payment built on an InvalidTransaction
	// can pay twice.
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
	// Reason is why the main intent (OutcomeOnlyFeeAccepted) or the
	// transaction (OutcomeRejected with a Reject result) was rejected; nil
	// otherwise, including a Rejected outcome without a Reject result,
	// whose reason the daemon does not report.
	Reason *RejectReason
	// InvalidReason is the daemon's reason for OutcomeInvalidTransaction,
	// from transactions.get or transactions.list. transactions.get_result
	// and transactions.wait_result do not carry it, so an outcome built
	// from them has none and Expired reads false even for an expired
	// transaction: read the reason with GetTransaction first (upstream
	// always records one). See OutcomeInvalidTransaction, and Expired.
	InvalidReason string
	// FinalFee is the fee the daemon reports for the transaction (its
	// final_fee: the result's FeeReceipt.TotalFeesPaid), 0 when it reports
	// none. For OutcomeAccepted and OutcomeOnlyFeeAccepted it was charged.
	// For OutcomeRejected the daemon reports the fee of the execution that
	// was then aborted, although nothing was committed: check the account's
	// balance before relying on it. A pending outcome's FinalFee is 0.
	FinalFee uint64
}

// Expired reports whether o is an OutcomeInvalidTransaction the wallet stopped
// tracking: its InvalidReason starts "Expired:", the text upstream's wallet
// writes then (crates/wallet/sdk/src/apis/transaction.rs,
// expire_if_past_validity). It is false when InvalidReason was not read (see
// InvalidReason). A false Expired does not mean the network refused the
// transaction: any OutcomeInvalidTransaction may still have been committed,
// fee included (see OutcomeInvalidTransaction).
func (o Outcome) Expired() bool {
	return o.Kind == OutcomeInvalidTransaction && strings.HasPrefix(o.InvalidReason, expiredReasonPrefix)
}

// expiredReasonPrefix starts the invalid_reason upstream's wallet stores for a
// transaction it stopped tracking.
const expiredReasonPrefix = "Expired:"

// IsFinal reports whether o is final in the wallet's record (anything but
// OutcomePending): waiting again will not change it. OutcomeRejected and
// OutcomeInvalidTransaction are final only in that sense, not settled
// network outcomes: the transaction may still commit (see OutcomeRejected
// and OutcomeInvalidTransaction).
func (o Outcome) IsFinal() bool { return o.Kind != OutcomePending && o.Kind != "" }

// FailureReason returns why the transaction (or its main intent) failed,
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
