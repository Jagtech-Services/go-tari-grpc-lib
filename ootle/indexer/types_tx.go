package indexer

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// SubmitTransactionRequest is the body of POST /transactions and POST
// /transactions/dry-run.
//
// Upstream: clients/tari_indexer_client/src/types.rs#SubmitTransactionRequest
type SubmitTransactionRequest struct {
	// Transaction is the CBOR-encoded TransactionEnvelope.
	Transaction []byte `json:"transaction"`
}

// SubmitTransactionResponse is the answer of POST /transactions.
//
// Upstream: clients/tari_indexer_client/src/types.rs#SubmitTransactionResponse
type SubmitTransactionResponse struct {
	TransactionID TransactionID `json:"transaction_id"`
}

// SubmitTransactionDryRunResponse is the answer of POST /transactions/dry-run.
//
// Upstream: clients/tari_indexer_client/src/types.rs#SubmitTransactionDryRunResponse
type SubmitTransactionDryRunResponse struct {
	TransactionID TransactionID `json:"transaction_id"`
	// Result is the CBOR-encoded ExecuteResult.
	Result []byte `json:"result"`
}

// GetTransactionResultQuery is the query of GET
// /transactions/{transaction_id}/result.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetTransactionResultQuery
type GetTransactionResultQuery struct {
	// IncludeProof asks for the receipt of a committed transaction and the
	// proof that it was committed. The indexer must verify proofs.
	IncludeProof bool `json:"include_proof,omitempty"`
}

// GetTransactionResultResponse is the answer of GET
// /transactions/{transaction_id}/result.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetTransactionResultResponse
type GetTransactionResultResponse struct {
	Result IndexerTransactionFinalizedResult `json:"result"`
	// Receipt is set only for a finalized commit asked for with IncludeProof.
	Receipt *ProvenTransactionReceipt `json:"receipt,omitempty"`
}

// ProvenTransactionReceipt is a committed transaction's receipt substate.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ProvenTransactionReceipt
type ProvenTransactionReceipt struct {
	Version uint64 `json:"version"`
	// Value is the receipt substate's CBOR-encoded SubstateValue.
	Value []byte         `json:"value"`
	Proof *SubstateProof `json:"proof"`
}

// IndexerTransactionFinalizedResult is a transaction's state as the indexer
// knows it: exactly one of Pending, Finalized and Rejected is set. JSON:
// "Pending", {"Finalized":{...}} or {"Rejected":{...}}.
//
// Pending means the indexer has no final result yet, not that the
// transaction exists or will finalize.
//
// Only Finalized can be final: a Commit as far as its execution result says,
// an Abort only once the network's epoch is more than 3 epochs past the
// transaction's max_epoch (see TransactionFinalized). Rejected is not final:
// see TransactionRejected.
//
// Upstream: clients/tari_indexer_client/src/types.rs#IndexerTransactionFinalizedResult
type IndexerTransactionFinalizedResult struct {
	Pending   bool
	Finalized *TransactionFinalized
	Rejected  *TransactionRejected
}

// TransactionFinalized is the Finalized variant of
// IndexerTransactionFinalizedResult. A finalized transaction was committed or
// aborted (FinalDecision), but a Commit includes a fee-intent commit: the main
// intent was rejected (TransactionResult::AcceptFeeRejectRest) and only the
// fee intent was committed. FinalDecision.IsCommit() is therefore never proof
// that a payment happened, and a fee-intent commit is not proof that none
// did: the fee intent may hold more than the fee, and the wallet puts a whole
// merged stealth transfer there, payments included, and leaves the main
// intent empty (upstream crates/wallet/sdk/src/apis/stealth_transfer/api.rs,
// generate_merged_transfer_transaction). Read what was committed from the
// diff, or the recipients' outputs, before treating such a payment as not
// made. Read the outcome from the decoded ExecutionResult's
// finalize.result (Accept against AcceptFeeRejectRest), from the receipt
// (GetTransactionResultQuery.IncludeProof, GetTransactionReceipt), or from
// GetTransaction's Summary.Outcome == OutcomeCommit; treat a Commit with a nil
// ExecutionResult as an unknown outcome, as upstream's SDK does.
//
// An Abort is not final until the network's epoch is more than 3 epochs
// past the transaction's max_epoch (upstream's
// TRANSACTION_EXPIRY_GRACE_EPOCHS, crates/wallet/sdk/src/apis/transaction.rs).
// An abort commits nothing, and consensus sequences an aborted transaction
// again when it is resubmitted (by anyone holding its bytes) up to its
// max_epoch (crates/consensus/src/hotstuff/on_receive_new_transaction.rs); a
// shard group that prepared it by then waits an epoch longer for the others,
// so it can still finalize as COMMIT up to two epochs past its max_epoch
// (crates/storage/src/consensus_models/transaction_pool.rs,
// LOCAL_PREPARED_GRACE_EPOCHS), and the third leaves the indexer time to
// serve that result. Until then a replacement must spend the same inputs as
// the aborted transaction, or wait those epochs out. The indexer remembers
// the finalized results it has verified, aborts included, and answers from
// them without asking the committee again
// (applications/tari_indexer/src/network_client.rs), so it can keep
// answering Abort after a later attempt committed: once the network's epoch
// is more than 3 past max_epoch, confirm an Abort with a validator node of a
// committee the transaction involves.
type TransactionFinalized struct {
	FinalDecision Decision `json:"final_decision"`
	// ExecutionResult is the CBOR-encoded ExecuteResult, as the committee
	// member that answered served it, when known. This package does not
	// decode it.
	ExecutionResult *[]byte  `json:"execution_result"`
	ExecutionTime   Duration `json:"execution_time"`
	FinalizedTime   DateTime `json:"finalized_time"`
	AbortDetails    *string  `json:"abort_details"`
}

// TransactionRejected is the Rejected variant of
// IndexerTransactionFinalizedResult. It is this indexer's own record, not a
// network verdict, and it is not final.
//
// The indexer writes it when it submitted the transaction and no committee
// member it tried accepted it, the last one answering "bad request"
// (applications/tari_indexer/src/transaction_manager/mod.rs, submit_transaction;
// network_client.rs, try_with_committee). A member tried earlier may have
// admitted the transaction before its answer was lost or timed out, so the
// transaction can still be sequenced. GetTransactionResult reports this
// record ahead of the committee's Pending (and ahead of a committee it cannot
// reach), and reports Finalized instead once the committee has a final result.
// Until the network's epoch is more than 3 epochs past the transaction's
// max_epoch (see TransactionFinalized), a replacement must spend the same
// inputs (so that at most one of the two can commit) or wait for the
// original to expire: building a fresh payment on a Rejected result can pay
// twice.
type TransactionRejected struct {
	Details      string   `json:"details"`
	RejectedTime DateTime `json:"rejected_time"`
}

// UnmarshalJSON reads exactly one variant.
func (r *IndexerTransactionFinalizedResult) UnmarshalJSON(data []byte) error {
	if s, err := jsonString(data); err == nil {
		if s != "Pending" {
			return fmt.Errorf("transaction result: unknown variant %q", truncate(s))
		}
		*r = IndexerTransactionFinalizedResult{Pending: true}
		return nil
	}
	var v struct {
		Finalized *json.RawMessage `json:"Finalized"`
		Rejected  *json.RawMessage `json:"Rejected"`
	}
	if err := decodeWith(data, &v, true); err != nil {
		return fmt.Errorf("transaction result: want \"Pending\", {\"Finalized\":{...}} or {\"Rejected\":{...}}: %w", err)
	}
	switch {
	case v.Finalized != nil && v.Rejected == nil:
		var f TransactionFinalized
		if err := decodeStrict(*v.Finalized, &f); err != nil {
			return fmt.Errorf("transaction result Finalized: %w", err)
		}
		if !f.FinalDecision.IsCommit() && !f.FinalDecision.IsAbort() {
			return errors.New("transaction result Finalized: no decision")
		}
		*r = IndexerTransactionFinalizedResult{Finalized: &f}
	case v.Rejected != nil && v.Finalized == nil:
		var rj TransactionRejected
		if err := decodeStrict(*v.Rejected, &rj); err != nil {
			return fmt.Errorf("transaction result Rejected: %w", err)
		}
		*r = IndexerTransactionFinalizedResult{Rejected: &rj}
	default:
		return errors.New("transaction result: want exactly one variant")
	}
	return nil
}

// MarshalJSON writes upstream's form.
func (r IndexerTransactionFinalizedResult) MarshalJSON() ([]byte, error) {
	switch {
	case r.Pending && r.Finalized == nil && r.Rejected == nil:
		return []byte(`"Pending"`), nil
	case r.Finalized != nil && !r.Pending && r.Rejected == nil:
		return json.Marshal(map[string]*TransactionFinalized{"Finalized": r.Finalized})
	case r.Rejected != nil && !r.Pending && r.Finalized == nil:
		return json.Marshal(map[string]*TransactionRejected{"Rejected": r.Rejected})
	}
	return nil, errors.New("indexer: cannot marshal a transaction result that is not exactly one variant")
}

// GetTransactionResponse is the answer of GET /transactions/{transaction_id}.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetTransactionResponse
type GetTransactionResponse struct {
	Transaction TransactionEntry `json:"transaction"`
}

// ListRecentTransactionsRequest is the query of GET /transactions/recent.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListRecentTransactionsRequest
type ListRecentTransactionsRequest struct {
	// Limit may be at most 100.
	Limit  *uint32            `json:"limit"`
	LastID *TransactionID     `json:"last_id"`
	Source *TransactionSource `json:"source"`
}

// ListRecentTransactionsResponse is the answer of GET /transactions/recent.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListRecentTransactionsResponse
type ListRecentTransactionsResponse struct {
	Transactions []TransactionEntry `json:"transactions"`
}

// TransactionEntry is a transaction the indexer holds.
//
// Upstream: clients/tari_indexer_client/src/types.rs#TransactionEntry
type TransactionEntry struct {
	TransactionID TransactionID `json:"transaction_id"`
	// Transaction is the pruned transaction (upstream PrunedTransaction), as
	// received.
	Transaction    json.RawMessage           `json:"transaction"`
	CreatedAt      DateTime                  `json:"created_at"`
	Summary        *TransactionResultSummary `json:"summary"`
	RejectedReason *string                   `json:"rejected_reason"`
	Source         TransactionSource         `json:"source"`
}

// TransactionSource is how the indexer learnt of a transaction.
//
// Upstream: clients/tari_indexer_client/src/types.rs#TransactionSource
type TransactionSource string

// The TransactionSource variants.
const (
	SourceLocal  TransactionSource = "local"
	SourceGossip TransactionSource = "gossip"
)

// TransactionResultSummary is a finalized transaction's outcome.
//
// Upstream: clients/tari_indexer_client/src/types.rs#TransactionResultSummary
type TransactionResultSummary struct {
	Outcome       FinalizeOutcome `json:"outcome"`
	TotalFeesPaid uint64          `json:"total_fees_paid"`
	FinalizedAt   DateTime        `json:"finalized_at"`
}

// QueryTransactionEventsRequest is the query of GET /transactions/events.
//
// Upstream: clients/tari_indexer_client/src/types.rs#QueryTransactionEventsRequest
type QueryTransactionEventsRequest struct {
	Topic           *string                `json:"topic"`
	SubstateID      *SubstateID            `json:"substate_id"`
	ResourceAddress *ootle.ResourceAddress `json:"resource_address,omitempty"`
	// Limit may be at most 1000; 0 is answered with no events.
	Limit *uint32 `json:"limit"`
	// Offset may be at most 10000.
	Offset   *uint32 `json:"offset"`
	BeforeID *uint64 `json:"before_id,omitempty"`
}

// QueryTransactionEventsResponse is the answer of GET /transactions/events.
//
// Upstream: clients/tari_indexer_client/src/types.rs#QueryTransactionEventsResponse
type QueryTransactionEventsResponse struct {
	Events []TransactionEventEntry `json:"events"`
	// NextBeforeID, when set, continues the listing as BeforeID.
	NextBeforeID *uint64 `json:"next_before_id,omitempty"`
}

// TransactionEventEntry is upstream's (TransactionId, Encoded<Event>) tuple.
type TransactionEventEntry struct {
	TransactionID TransactionID
	// Event is the CBOR-encoded Event.
	Event []byte
}

// UnmarshalJSON reads [transaction_id, event].
func (e *TransactionEventEntry) UnmarshalJSON(data []byte) error {
	var v TransactionEventEntry
	if err := decodeTuple(data, &v.TransactionID, &v.Event); err != nil {
		return fmt.Errorf("transaction event: %w", err)
	}
	*e = v
	return nil
}

// MarshalJSON writes [transaction_id, event].
func (e TransactionEventEntry) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{e.TransactionID, e.Event})
}

// StreamTransactionEventsRequest is the query of GET
// /transactions/events/stream.
//
// Upstream: clients/tari_indexer_client/src/types.rs#StreamTransactionEventsRequest
type StreamTransactionEventsRequest struct {
	Topic           *string                `json:"topic"`
	SubstateID      *SubstateID            `json:"substate_id"`
	TemplateAddress *Hash32                `json:"template_address"`
	ResourceAddress *ootle.ResourceAddress `json:"resource_address,omitempty"`
	// AfterID resumes after this event id (exclusive): the indexer replays
	// the stored events after it, then switches to live events. An id older
	// than the indexer's event retention is refused with 410 (see IsGone).
	//
	// The replay is capped: it reads at most 20 pages (10,000 events) and
	// then switches to live events without an error, so stored events
	// between the last one replayed and the first live one are never sent.
	// Without AfterID the stream is live only, and events the indexer drops
	// for a slow subscriber are skipped without notice (upstream
	// rest_api/handlers/transaction_events.rs). Always pass AfterID (the last
	// ID received), treat the stream as a hint and reconcile payments with
	// QueryTransactionEvents, receipts or GetTransactionResult.
	AfterID *int64 `json:"after_id"`
}

// NewEpochEvent is the data of a "NewEpoch" event of GET /events.
//
// Upstream: clients/tari_indexer_client/src/event.rs#NewEpochEvent
type NewEpochEvent struct {
	Epoch uint64 `json:"epoch"`
}

// TransactionFinalizedEvent is the data of a "TransactionFinalized" event of
// GET /events.
//
// Upstream: clients/tari_indexer_client/src/event.rs#TransactionFinalizedEvent
type TransactionFinalizedEvent struct {
	TransactionID TransactionID   `json:"transaction_id"`
	Outcome       FinalizeOutcome `json:"outcome"`
}

// StreamedTransactionEvent is the data of an event of GET
// /transactions/events/stream.
//
// Upstream: clients/tari_indexer_client/src/event.rs#StreamedTransactionEvent
type StreamedTransactionEvent struct {
	TransactionID TransactionID `json:"transaction_id"`
	// Event is the CBOR-encoded Event.
	Event []byte `json:"event"`
}
