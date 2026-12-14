package validatornode

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// TestOutcome checks Outcome tells a full acceptance from a fee-only one
// (both decided Commit upstream) and from a rejection, and fails closed on
// anything else.
func TestOutcome(t *testing.T) {
	commit := Decision{Kind: DecisionCommit}
	abort := Decision{Kind: DecisionAbort, AbortReason: AbortExecutionFailure}
	exec := func(result string) json.RawMessage {
		return json.RawMessage(`{"result":{"finalize":{"transaction_hash":"` + txID + `","events":[],"logs":[],"result":` + result +
			`,"fee_receipt":{},"total_fees_required":0},"execution_time":{"secs":0,"nanos":0},"execute_epoch":1,` +
			`"wasm_execution_points":0,"native_execution_points":0},"resolved_inputs":[],"resulting_outputs":[]}`)
	}
	const (
		diff       = `{"up_substates":[],"down_substates":[],"fee_withdrawals":[]}`
		failure    = `{"ExecutionFailure":{"code":"TemplateError","message":"no funds"}}`
		unitReason = `"FeePaymentInMainIntent"`
	)
	ok := []struct {
		name     string
		result   string
		decision Decision
		kind     OutcomeKind
		reason   string
	}{
		{"accept", `{"Accept":` + diff + `}`, commit, OutcomeAccepted, ""},
		{"fee only", `{"AcceptFeeRejectRest":[` + diff + `,` + failure + `]}`, commit, OutcomeOnlyFeeAccepted, failure},
		{"fee only, unit reason", `{"AcceptFeeRejectRest":[` + diff + `,` + unitReason + `]}`, commit, OutcomeOnlyFeeAccepted, unitReason},
		{"reject", `{"Reject":` + failure + `}`, abort, OutcomeRejected, failure},
		{"reject, unit reason", `{"Reject":` + unitReason + `}`, abort, OutcomeRejected, unitReason},
		{"reject, reason with unknown variant kept", `{"Reject":{"SomethingNew":{"x":1}}}`, abort, OutcomeRejected, `{"SomethingNew":{"x":1}}`},
	}
	for _, tt := range ok {
		t.Run(tt.name, func(t *testing.T) {
			r := GetTransactionResultResponse{TransactionExecution: exec(tt.result), FinalDecision: tt.decision}
			o, err := r.Outcome()
			if err != nil {
				t.Fatal(err)
			}
			if o.Kind != tt.kind || string(o.Reason) != tt.reason {
				t.Errorf("outcome = %s %s, want %s %s", o.Kind, o.Reason, tt.kind, tt.reason)
			}
		})
	}

	refused := []struct {
		name     string
		exec     json.RawMessage
		decision Decision
		want     string
	}{
		{"no execution", nil, commit, "transaction_execution is missing"},
		{"execution null", json.RawMessage(`null`), commit, "is null"},
		{"no result", json.RawMessage(`{"resolved_inputs":[]}`), commit, "field result is missing"},
		{"no finalize", json.RawMessage(`{"result":{"execute_epoch":1}}`), commit, "field result.finalize is missing"},
		{"finalize result missing", json.RawMessage(`{"result":{"finalize":{"events":[]}}}`), commit, "field result.finalize.result is missing"},
		{"finalize result null", exec(`null`), commit, "is null"},
		{"near-miss member", json.RawMessage(`{"result":{"finalize":{"result":{"Accept":{}},"Result":{"Reject":"x"}}}}`), commit, `"Result" is not "result"`},
		{"duplicate member", json.RawMessage(`{"result":{"finalize":{"result":{"Reject":"x"},"result":{"Accept":{}}}}}`), commit, "duplicate member"},
		{"result a string", exec(`"Accept"`), commit, "not a single-variant object"},
		{"result empty object", exec(`{}`), commit, "not a single-variant object"},
		{"two variants", exec(`{"Accept":{},"Reject":"x"}`), commit, "not a single-variant object"},
		{"duplicate variant", exec(`{"Accept":{},"Accept":{}}`), commit, "not a single-variant object"},
		{"unknown variant", exec(`{"AcceptSome":{}}`), commit, `unknown variant "AcceptSome"`},
		{"lower-case variant", exec(`{"accept":{}}`), commit, `unknown variant "accept"`},
		{"accept diff null", exec(`{"Accept":null}`), commit, "Accept's substate diff"},
		{"fee only, one element", exec(`{"AcceptFeeRejectRest":[` + diff + `]}`), commit, "pair"},
		{"fee only, three elements", exec(`{"AcceptFeeRejectRest":[` + diff + `,` + failure + `,1]}`), commit, "pair"},
		{"fee only, object", exec(`{"AcceptFeeRejectRest":{"0":` + diff + `}}`), commit, "pair"},
		{"fee only, null", exec(`{"AcceptFeeRejectRest":null}`), commit, "pair"},
		{"fee only, reason null", exec(`{"AcceptFeeRejectRest":[` + diff + `,null]}`), commit, "reject reason"},
		{"fee only, reason empty", exec(`{"AcceptFeeRejectRest":[` + diff + `,""]}`), commit, "reject reason"},
		{"fee only, reason number", exec(`{"AcceptFeeRejectRest":[` + diff + `,7]}`), commit, "reject reason"},
		{"reject, reason two variants", exec(`{"Reject":{"A":1,"B":2}}`), abort, "reject reason"},
		{"reject, reason payload null", exec(`{"Reject":{"InsufficientFeesPaid":null}}`), abort, "reject reason"},
		{"reject, reason null", exec(`{"Reject":null}`), abort, "reject reason"},
		{"accept but abort", exec(`{"Accept":` + diff + `}`), abort, "is Accept but final_decision is Abort(ExecutionFailure)"},
		{"fee only but abort", exec(`{"AcceptFeeRejectRest":[` + diff + `,` + failure + `]}`), abort, "is AcceptFeeRejectRest but final_decision is Abort"},
		{"reject but commit", exec(`{"Reject":` + failure + `}`), commit, "is Reject but final_decision is Commit"},
		{"no decision", exec(`{"Accept":` + diff + `}`), Decision{}, "final_decision is Unknown"},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			r := GetTransactionResultResponse{TransactionExecution: tt.exec, FinalDecision: tt.decision}
			o, err := r.Outcome()
			if err == nil {
				t.Fatalf("outcome %+v, want an error", o)
			}
			if !errors.Is(err, ErrInvalidResponse) || o.Kind != "" || o.Reason != nil {
				t.Errorf("outcome %+v, error %v: want a zero outcome and ErrInvalidResponse", o, err)
			}
			if !strings.Contains(err.Error(), tt.want) || strings.Count(err.Error(), "validatornode: ") != 1 {
				t.Errorf("error %q does not contain %q once prefixed", err, tt.want)
			}
		})
	}
}
