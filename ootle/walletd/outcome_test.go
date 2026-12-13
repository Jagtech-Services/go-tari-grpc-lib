package walletd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixtures in testdata/outcomes are transactions.wait_result (wait_*),
// transactions.get (get_*) and transactions.get_result (get_result_*) results
// of every outcome shape upstream produces.

func readOutcome(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "outcomes", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// outcomeOf decodes fixture name with the response type its prefix names and
// decides its outcome.
func outcomeOf(t *testing.T, name string) (Outcome, error) {
	t.Helper()
	data := readOutcome(t, name)
	switch {
	case strings.HasPrefix(name, "wait_"):
		var r TransactionWaitResultResponse
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
		return r.Outcome()
	case strings.HasPrefix(name, "get_result_"):
		var r TransactionGetResultResponse
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
		return r.Outcome()
	case strings.HasPrefix(name, "get_"):
		var r TransactionGetResponse
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
		return r.Outcome()
	}
	t.Fatalf("fixture %s has no known prefix", name)
	return Outcome{}, nil
}

func TestOutcome_Shapes(t *testing.T) {
	for _, tc := range []struct {
		fixture       string
		kind          OutcomeKind
		status        TransactionStatus
		final         bool
		timedOut      bool
		result        TransactionResultKind // "" for none
		reason        string                // Outcome.Reason.String(), "" for nil
		invalidReason string
		finalFee      uint64
	}{
		{fixture: "wait_accept", kind: OutcomeAccepted, status: StatusAccepted, final: true, result: ResultAccept, finalFee: 1234},
		{fixture: "wait_fee_only", kind: OutcomeOnlyFeeAccepted, status: StatusOnlyFeeAccepted, final: true,
			result: ResultAcceptFeeRejectRest, finalFee: 1000,
			reason: "Execution failure (InsufficientFunds): Insufficient funds: vault holds 10, withdrawal of 1000000 requested"},
		{fixture: "get_result_fee_only", kind: OutcomeOnlyFeeAccepted, status: StatusOnlyFeeAccepted, final: true,
			result: ResultAcceptFeeRejectRest, finalFee: 1000,
			reason: "Execution failure (InsufficientFunds): Insufficient funds: vault holds 10, withdrawal of 1000000 requested"},
		{fixture: "wait_reject", kind: OutcomeRejected, status: StatusRejected, final: true, result: ResultReject,
			reason: "Failed to lock inputs: substate " + vaultID1 + " is locked by another transaction"},
		// A Rejected transaction without a result (TransactionInvalidEvent).
		{fixture: "wait_rejected_no_result", kind: OutcomeRejected, status: StatusRejected, final: true},
		{fixture: "get_rejected_no_result", kind: OutcomeRejected, status: StatusRejected, final: true},
		// Consensus aborted after an accepting execution: nothing was
		// committed, but the daemon reports that execution's fee.
		{fixture: "get_rejected_after_accept", kind: OutcomeRejected, status: StatusRejected, final: true,
			result: ResultAccept, finalFee: 1234},
		{fixture: "wait_invalid", kind: OutcomeInvalidTransaction, status: StatusInvalidTransaction, final: true},
		{fixture: "get_invalid", kind: OutcomeInvalidTransaction, status: StatusInvalidTransaction, final: true,
			invalidReason: "Transaction rejected by the indexer: input " + vaultID1 + " is DOWN"},
		{fixture: "get_pending", kind: OutcomePending, status: StatusPending},
		// A timed-out wait is never final, whatever status it reports.
		{fixture: "wait_timed_out", kind: OutcomePending, timedOut: true},
		{fixture: "wait_timed_out_rejected", kind: OutcomePending, timedOut: true},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			o, err := outcomeOf(t, tc.fixture)
			if err != nil {
				t.Fatal(err)
			}
			if o.Kind != tc.kind || o.Status != tc.status || o.IsFinal() != tc.final || o.TimedOut != tc.timedOut {
				t.Errorf("outcome = %s/%s final %v timed out %v", o.Kind, o.Status, o.IsFinal(), o.TimedOut)
			}
			if o.Status.IsFinal() != (tc.final && !tc.timedOut) {
				t.Errorf("status %q IsFinal = %v", o.Status, o.Status.IsFinal())
			}
			switch {
			case tc.result == "" && o.Result != nil:
				t.Errorf("result = %s", o.Result.Result.Kind)
			case tc.result != "" && (o.Result == nil || o.Result.Result.Kind != tc.result):
				t.Errorf("result = %+v, want %s", o.Result, tc.result)
			}
			gotReason := ""
			if o.Reason != nil {
				gotReason = o.Reason.String()
			}
			if gotReason != tc.reason {
				t.Errorf("reason = %q, want %q", gotReason, tc.reason)
			}
			if o.InvalidReason != tc.invalidReason || o.FinalFee != tc.finalFee {
				t.Errorf("invalid reason %q, final fee %d", o.InvalidReason, o.FinalFee)
			}
			want := tc.invalidReason
			if want == "" {
				want = tc.reason
			}
			if o.FailureReason() != want {
				t.Errorf("FailureReason = %q, want %q", o.FailureReason(), want)
			}
		})
	}
}

func TestOutcome_FeeOnlyReasonIsTyped(t *testing.T) {
	o, err := outcomeOf(t, "wait_fee_only")
	if err != nil {
		t.Fatal(err)
	}
	if o.Reason.Kind != RejectExecutionFailure || o.Reason.Code != FailureInsufficientFunds {
		t.Errorf("reason = %+v", o.Reason)
	}
	r := o.Result
	if r.FeeReceipt.TotalFeesPaid != 1000 || r.TotalFeesRequired != 2600 || r.FeeReceipt.CostBreakdown.Breakdown[FeeStorage] != 288 {
		t.Errorf("fees = %+v, required %d", r.FeeReceipt, r.TotalFeesRequired)
	}
}

// TestOutcome_Inconsistent: status and result combinations upstream never
// produces are refused, never guessed.
func TestOutcome_Inconsistent(t *testing.T) {
	var wait TransactionWaitResultResponse
	if err := json.Unmarshal(readOutcome(t, "wait_accept"), &wait); err != nil {
		t.Fatal(err)
	}
	var feeOnly TransactionWaitResultResponse
	if err := json.Unmarshal(readOutcome(t, "wait_fee_only"), &feeOnly); err != nil {
		t.Fatal(err)
	}
	var reject TransactionWaitResultResponse
	if err := json.Unmarshal(readOutcome(t, "wait_reject"), &reject); err != nil {
		t.Fatal(err)
	}
	other, _ := ParseTransactionID(txID2)
	for name, r := range map[string]TransactionWaitResultResponse{
		"accepted without result":       {TransactionID: wait.TransactionID, Status: StatusAccepted},
		"accepted with reject":          {TransactionID: wait.TransactionID, Status: StatusAccepted, Result: reject.Result},
		"accepted with fee only":        {TransactionID: wait.TransactionID, Status: StatusAccepted, Result: feeOnly.Result},
		"fee only with accept":          {TransactionID: wait.TransactionID, Status: StatusOnlyFeeAccepted, Result: wait.Result},
		"fee only without result":       {TransactionID: wait.TransactionID, Status: StatusOnlyFeeAccepted},
		"result of another transaction": {TransactionID: other, Status: StatusAccepted, Result: wait.Result},
	} {
		t.Run(name, func(t *testing.T) {
			o, err := r.Outcome()
			if !errors.Is(err, ErrInconsistentResult) {
				t.Errorf("outcome %+v, err %v", o, err)
			}
		})
	}
	for name, status := range map[string]TransactionStatus{"dry run": StatusDryRun, "unknown": "Committed", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			r := TransactionWaitResultResponse{TransactionID: wait.TransactionID, Status: status, Result: wait.Result}
			if o, err := r.Outcome(); err == nil {
				t.Errorf("outcome %+v", o)
			}
		})
	}
}

func TestTransactionStatus_IsFinal(t *testing.T) {
	for s, final := range map[TransactionStatus]bool{
		StatusNew: false, StatusDryRun: false, StatusPending: false, StatusAccepted: true, StatusRejected: true,
		StatusInvalidTransaction: true, StatusOnlyFeeAccepted: true, "Committed": false, "": false,
	} {
		if s.IsFinal() != final {
			t.Errorf("%q.IsFinal() = %v", s, !final)
		}
	}
	if (Outcome{}).IsFinal() {
		t.Error("the zero Outcome is final")
	}
}

func TestWalletTransaction_Outcome(t *testing.T) {
	var list TransactionGetAllResponse
	if err := json.Unmarshal(readGolden(t, "responses", MethodTransactionsList), &list); err != nil {
		t.Fatal(err)
	}
	accepted, invalid := list.Transactions[0], list.Transactions[1]
	o, err := accepted.Outcome()
	if err != nil || o.Kind != OutcomeAccepted || o.FinalFee != 1234 {
		t.Errorf("accepted: %+v, %v", o, err)
	}
	if accepted.ExecutionTime == nil || accepted.FinalizedTime == nil || accepted.SubmittedAt == nil {
		t.Errorf("times = %+v %+v %v", accepted.ExecutionTime, accepted.FinalizedTime, accepted.SubmittedAt)
	}
	if d := accepted.FinalizedTime.Std(); d.String() != "3.5s" {
		t.Errorf("finalized time = %v", d)
	}
	o, err = invalid.Outcome()
	if err != nil || o.Kind != OutcomeInvalidTransaction || !strings.HasPrefix(o.InvalidReason, "Expired: ") || o.FinalFee != 0 {
		t.Errorf("invalid: %+v, %v", o, err)
	}
	dry := accepted
	dry.IsDryRun = true
	if _, err := dry.Outcome(); err == nil {
		t.Error("a dry run has an outcome")
	}
	mismatched := accepted
	mismatched.ID = invalid.ID
	if _, err := mismatched.Outcome(); !errors.Is(err, ErrInconsistentResult) {
		t.Errorf("mismatched id: %v", err)
	}
}

// TestOutcome_Expired: an InvalidTransaction whose reason starts "Expired:"
// (upstream transaction.rs, expire_if_past_validity) is one the wallet gave up
// on, which may still have been committed; any other reason is a refusal.
func TestOutcome_Expired(t *testing.T) {
	var list TransactionGetAllResponse
	if err := json.Unmarshal(readGolden(t, "responses", MethodTransactionsList), &list); err != nil {
		t.Fatal(err)
	}
	expired, err := list.Transactions[1].Outcome()
	if err != nil || !expired.Expired() {
		t.Errorf("expired: Expired() = false for %+v, %v", expired, err)
	}
	accepted, err := list.Transactions[0].Outcome()
	if err != nil || accepted.Expired() {
		t.Errorf("accepted: Expired() = true for %+v, %v", accepted, err)
	}
	for _, tc := range []struct {
		o    Outcome
		want bool
	}{
		{Outcome{Kind: OutcomeInvalidTransaction, InvalidReason: "Expired: the network reported no outcome by epoch 9, more than 3 epochs past the transaction's max_epoch 5"}, true},
		{Outcome{Kind: OutcomeInvalidTransaction, InvalidReason: "Transaction rejected by indexer: input not found"}, false},
		{Outcome{Kind: OutcomeInvalidTransaction}, false},
		{Outcome{Kind: OutcomeRejected, InvalidReason: "Expired: x"}, false},
	} {
		if got := tc.o.Expired(); got != tc.want {
			t.Errorf("%+v: Expired() = %v", tc.o, got)
		}
	}
}
