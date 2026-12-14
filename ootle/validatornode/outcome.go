package validatornode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// OutcomeKind is what became of a finalized transaction.
type OutcomeKind string

// The outcome kinds, from the upstream TransactionResult of the transaction's
// finalized execution (crates/engine_types/src/commit_result.rs; the drift
// test compares them).
const (
	// OutcomeAccepted: the transaction was committed in full (upstream
	// Accept).
	OutcomeAccepted OutcomeKind = "Accepted"
	// OutcomeOnlyFeeAccepted: only the fee intent was committed (upstream
	// AcceptFeeRejectRest). The fee was charged; the main intent was
	// rejected and had no effect. Outcome.Reason says why. The node's
	// FinalDecision for it is Commit. The fee intent may hold more than the
	// fee, so this does not prove that a payment was not made: the wallet
	// puts a whole merged stealth transfer there, payments included, and
	// leaves the main intent empty (upstream
	// crates/wallet/sdk/src/apis/stealth_transfer/api.rs,
	// generate_merged_transfer_transaction). Read what the fee intent
	// committed before treating a payment as not made.
	OutcomeOnlyFeeAccepted OutcomeKind = "OnlyFeeAccepted"
	// OutcomeRejected: the transaction was aborted and nothing of it was
	// committed (upstream Reject). Outcome.Reason says why. This is not final
	// until the network's current epoch is more than 3 epochs past the
	// transaction's max_epoch (upstream's TRANSACTION_EXPIRY_GRACE_EPOCHS):
	// consensus sequences an aborted transaction again when it is
	// resubmitted, up to its max_epoch
	// (crates/consensus/src/hotstuff/on_receive_new_transaction.rs), and it
	// can then finalize as COMMIT up to two epochs past its max_epoch. A node
	// whose shard group has not yet sequenced the new attempt still answers
	// the earlier attempt's Abort, so Rejected can be stale while a new
	// attempt is under way. Until then a replacement must spend the same
	// inputs (see ErrAmbiguousSubmit).
	OutcomeRejected OutcomeKind = "Rejected"
)

// Outcome is what became of a transaction, read from its finalized execution
// (GetTransactionResultResponse.Outcome).
type Outcome struct {
	Kind OutcomeKind
	// Reason is why the main intent (OutcomeOnlyFeeAccepted) or the
	// transaction (OutcomeRejected) was rejected: the upstream
	// RejectReason, externally tagged, passed through: a variant name such
	// as "FeePaymentInMainIntent", or a single-member object such as
	// {"ExecutionFailure":{"code":"TemplateError","message":"..."}}. Nil for
	// OutcomeAccepted.
	Reason json.RawMessage
}

// Outcome reads what became of the transaction from its finalized execution
// (transaction_execution.result.finalize.result, upstream's
// TransactionResult): OutcomeAccepted, OutcomeOnlyFeeAccepted or
// OutcomeRejected. Unlike FinalDecision, which is Commit for both of the
// first two, it says whether the transaction's instructions took effect.
//
// It fails closed: an execution without that result, a result of any other
// shape (including a variant this package does not know), a malformed reject
// reason, or a FinalDecision that disagrees with the result (Commit for a
// rejection, Abort for an acceptance) is an error wrapping
// ErrInvalidResponse, never a guess.
func (r GetTransactionResultResponse) Outcome() (Outcome, error) {
	const at = "transaction_execution.result.finalize.result"
	fail := func(format string, args ...any) (Outcome, error) {
		return Outcome{}, fmt.Errorf("%w: "+format, append([]any{ErrInvalidResponse}, args...)...)
	}
	if len(bytes.TrimSpace(r.TransactionExecution)) == 0 {
		return fail("transaction_execution is missing")
	}
	// The path to the result, decoded with the package's strict rules:
	// every member present and not null, no near-miss or duplicate names;
	// the execution's other members are skipped.
	var exec struct {
		Result struct {
			Finalize struct {
				Result json.RawMessage `json:"result"`
			} `json:"finalize"`
		} `json:"result"`
	}
	if err := decodeStrict(r.TransactionExecution, &exec, false); err != nil {
		return fail("transaction_execution: %s", unprefixed(err))
	}
	variant, payload, err := externalTag(exec.Result.Finalize.Result)
	if err != nil {
		return fail("%s %v", at, err)
	}
	var o Outcome
	switch variant {
	case "Accept":
		if err := checkObject(payload); err != nil {
			return fail("%s: Accept's substate diff %v", at, err)
		}
		o.Kind = OutcomeAccepted
	case "AcceptFeeRejectRest":
		var pair []json.RawMessage
		if err := json.Unmarshal(payload, &pair); err != nil || len(pair) != 2 {
			return fail("%s: AcceptFeeRejectRest is not a [substate diff, reject reason] pair", at)
		}
		if err := checkObject(pair[0]); err != nil {
			return fail("%s: AcceptFeeRejectRest's substate diff %v", at, err)
		}
		if err := checkRejectReason(pair[1]); err != nil {
			return fail("%s: AcceptFeeRejectRest's reject reason %v", at, err)
		}
		o.Kind, o.Reason = OutcomeOnlyFeeAccepted, pair[1]
	case "Reject":
		if err := checkRejectReason(payload); err != nil {
			return fail("%s: Reject's reject reason %v", at, err)
		}
		o.Kind, o.Reason = OutcomeRejected, payload
	default:
		return fail("%s has the unknown variant %q", at, truncate(variant))
	}
	switch {
	case o.Kind == OutcomeRejected && !r.FinalDecision.IsAbort(),
		o.Kind != OutcomeRejected && !r.FinalDecision.IsCommit():
		return fail("%s is %s but final_decision is %s", at, variant, truncate(r.FinalDecision.String()))
	}
	return o, nil
}

// externalTag splits an externally tagged enum value {"Variant": payload},
// refusing anything else: null, another type, no member or several members.
func externalTag(raw json.RawMessage) (string, json.RawMessage, error) {
	errShape := errors.New("is not a single-variant object")
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "", nil, errShape
	}
	if !dec.More() {
		return "", nil, errShape
	}
	tok, err := dec.Token()
	if err != nil {
		return "", nil, errShape
	}
	name, _ := tok.(string)
	var payload json.RawMessage
	if err := dec.Decode(&payload); err != nil || dec.More() {
		return "", nil, errShape
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return "", nil, errShape
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", nil, errShape
	}
	return name, payload, nil
}

// checkRejectReason checks raw has the shape of an upstream RejectReason: an
// externally tagged enum, so a non-empty variant name (a unit variant) or a
// single-member object whose payload is not null.
func checkRejectReason(raw json.RawMessage) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '"' {
		s, err := jsonString(raw, "reject reason")
		if err != nil || s == "" {
			return errors.New("is not a variant name")
		}
		return nil
	}
	name, payload, err := externalTag(raw)
	if err != nil {
		return err
	}
	if name == "" || string(bytes.TrimSpace(payload)) == "null" {
		return errors.New("is not a single-variant object")
	}
	return nil
}
