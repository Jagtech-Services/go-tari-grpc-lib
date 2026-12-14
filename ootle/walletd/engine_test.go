package walletd

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRejectReason_Variants(t *testing.T) {
	for _, tc := range []struct {
		json string
		want RejectReason
		text string
	}{
		{`{"ExecutionFailure":{"code":"OutOfCompute","message":"ran out of compute"}}`,
			RejectReason{Kind: RejectExecutionFailure, Code: FailureOutOfCompute, Message: "ran out of compute"},
			"Execution failure (OutOfCompute): ran out of compute"},
		{`{"SubstateNotFound":"vault_01"}`, RejectReason{Kind: RejectSubstateNotFound, Message: "vault_01"}, "Substates not found: vault_01"},
		{`{"FailedToLockInputs":"busy"}`, RejectReason{Kind: RejectFailedToLockInputs, Message: "busy"}, "Failed to lock inputs: busy"},
		{`{"FailedToLockOutputs":"busy"}`, RejectReason{Kind: RejectFailedToLockOutputs, Message: "busy"}, "Failed to lock outputs: busy"},
		{`"ForeignPledgeInputConflict"`, RejectReason{Kind: RejectForeignPledgeInputConflict},
			"Transaction conflicts with an existing foreign pledge"},
		{`{"ForeignShardGroupDecidedToAbort":{"start_shard":0,"end_shard":63,"abort_reason":"LockInputsFailed"}}`,
			RejectReason{Kind: RejectForeignShardGroupDecidedToAbort, StartShard: 0, EndShard: 63, AbortReason: AbortLockInputsFailed},
			"Foreign shard group (0-63) decided to abort: LockInputsFailed"},
		{`{"InsufficientFeesPaid":"paid 10, need 20"}`, RejectReason{Kind: RejectInsufficientFeesPaid, Message: "paid 10, need 20"},
			"Insufficient fees paid: paid 10, need 20"},
		{`"FeePaymentInMainIntent"`, RejectReason{Kind: RejectFeePaymentInMainIntent},
			"Fee payment found in main intent instead of fee intent"},
		{`{"Abort":{"reason":"EpochExpired"}}`, RejectReason{Kind: RejectAbort, AbortReason: AbortEpochExpired}, "Abnormal abort: EpochExpired"},
		// A variant this package does not know is kept by name.
		{`{"SomethingNew":{"x":1}}`, RejectReason{Kind: "SomethingNew"}, "SomethingNew"},
		{`"AnotherUnit"`, RejectReason{Kind: "AnotherUnit"}, "AnotherUnit"},
	} {
		t.Run(string(tc.want.Kind), func(t *testing.T) {
			var r RejectReason
			if err := json.Unmarshal([]byte(tc.json), &r); err != nil {
				t.Fatal(err)
			}
			raw := r.Raw
			r.Raw = nil
			if !reflect.DeepEqual(r, tc.want) {
				t.Errorf("decoded %+v, want %+v", r, tc.want)
			}
			if r.String() != tc.text {
				t.Errorf("String = %q, want %q", r.String(), tc.text)
			}
			// With its raw JSON it re-encodes exactly; without, a known
			// variant encodes the same JSON.
			r.Raw = raw
			out, err := json.Marshal(r)
			if err != nil || string(out) != tc.json {
				t.Errorf("re-encoded %s, %v", out, err)
			}
			r.Raw = nil
			out, err = json.Marshal(r)
			if strings.HasPrefix(string(r.Kind), "SomethingNew") || r.Kind == "AnotherUnit" {
				if err == nil {
					t.Errorf("encoded an unknown variant without its JSON: %s", out)
				}
			} else if err != nil || string(out) != tc.json {
				t.Errorf("encoded %s, %v", out, err)
			}
		})
	}
}

func TestRejectReason_Malformed(t *testing.T) {
	for _, s := range []string{
		`null`, `""`, `42`, `[]`, `{}`,
		`{"a":1,"b":2}`,
		`"ExecutionFailure"`, `"SubstateNotFound"`, `"Abort"`,
		`{"ExecutionFailure":{"code":"TemplateError"}}`,
		`{"ExecutionFailure":{"code":null,"message":"m"}}`,
		`{"ExecutionFailure":"m"}`,
		`{"SubstateNotFound":null}`,
		`{"SubstateNotFound":{"msg":"x"}}`,
		`{"ForeignShardGroupDecidedToAbort":{"start_shard":0,"end_shard":1}}`,
		`{"ForeignShardGroupDecidedToAbort":{"start_shard":-1,"end_shard":1,"abort_reason":"EpochExpired"}}`,
		`{"Abort":{}}`,
		`{"ForeignPledgeInputConflict":{}}`,
		`{"":{}}`,
	} {
		var r RejectReason
		if err := json.Unmarshal([]byte(s), &r); err == nil {
			t.Errorf("%s decoded as %+v", s, r)
		}
	}
}

func TestTransactionResult_Decode(t *testing.T) {
	diff := `{"up_substates":[],"down_substates":[],"fee_withdrawals":[]}`
	for _, tc := range []struct {
		json   string
		kind   TransactionResultKind
		reason RejectReasonKind
	}{
		{`{"Accept":` + diff + `}`, ResultAccept, ""},
		{`{"AcceptFeeRejectRest":[` + diff + `,{"ExecutionFailure":{"code":"AccessDenied","message":"no"}}]}`, ResultAcceptFeeRejectRest, RejectExecutionFailure},
		{`{"Reject":"FeePaymentInMainIntent"}`, ResultReject, RejectFeePaymentInMainIntent},
	} {
		var r TransactionResult
		if err := json.Unmarshal([]byte(tc.json), &r); err != nil {
			t.Fatalf("%s: %v", tc.json, err)
		}
		if r.Kind != tc.kind || (tc.reason == "") != (r.Reason == nil) || (r.Reason != nil && r.Reason.Kind != tc.reason) {
			t.Errorf("%s: %+v", tc.json, r)
		}
		if (tc.kind == ResultReject) != (r.Diff == nil) {
			t.Errorf("%s: diff %s", tc.json, r.Diff)
		}
		out, err := json.Marshal(r)
		if err != nil || string(out) != tc.json {
			t.Errorf("re-encoded %s, %v", out, err)
		}
	}
	for _, s := range []string{
		`null`, `{}`, `"Accept"`,
		`{"Accept":null}`, `{"Accept":[]}`,
		`{"AcceptFeeRejectRest":[` + diff + `]}`,
		`{"AcceptFeeRejectRest":[` + diff + `,"FeePaymentInMainIntent",1]}`,
		`{"AcceptFeeRejectRest":[null,"FeePaymentInMainIntent"]}`,
		`{"AcceptFeeRejectRest":{"diff":` + diff + `}}`,
		`{"Reject":null}`, `{"Reject":{"Bogus":1,"Other":2}}`,
		`{"Commit":` + diff + `}`,
		`{"Accept":` + diff + `,"Reject":"FeePaymentInMainIntent"}`,
	} {
		var r TransactionResult
		if err := json.Unmarshal([]byte(s), &r); err == nil {
			t.Errorf("%s decoded as %+v", s, r)
		}
	}
	if _, err := json.Marshal(TransactionResult{Kind: "Commit"}); err == nil {
		t.Error("encoded an unknown result")
	}
}

func TestFeeBreakdown(t *testing.T) {
	var b FeeBreakdown
	in := `{"breakdown":{"Initial":1,"Storage":2,"WasmExecution":3,"InputFanout":4}}`
	if err := json.Unmarshal([]byte(in), &b); err != nil {
		t.Fatal(err)
	}
	if len(b.Breakdown) != 4 || b.Breakdown[FeeInputFanout] != 4 {
		t.Errorf("breakdown = %v", b.Breakdown)
	}
	// Upstream writes the rows in enum order, which is not name order.
	if out, err := json.Marshal(b); err != nil || string(out) != in {
		t.Errorf("encoded %s, %v", out, err)
	}
	b.Breakdown["Zeta"], b.Breakdown["Alpha"] = 6, 5
	if out, _ := json.Marshal(b); string(out) != `{"breakdown":{"Initial":1,"Storage":2,"WasmExecution":3,"InputFanout":4,"Alpha":5,"Zeta":6}}` {
		t.Errorf("encoded %s", out)
	}
	for _, s := range []string{
		`{"breakdown":{"Initial":1,"Initial":2}}`,
		`{"breakdown":null}`, `{}`, `{"breakdown":[]}`, `{"breakdown":{"Initial":-1}}`, `{"breakdown":{"Initial":"1"}}`,
	} {
		var b FeeBreakdown
		if err := json.Unmarshal([]byte(s), &b); err == nil {
			t.Errorf("%s decoded as %v", s, b)
		}
	}
}

func TestFinalizeResult_Required(t *testing.T) {
	var get TransactionGetResponse
	if err := json.Unmarshal(readGolden(t, "responses", MethodTransactionsGet), &get); err != nil {
		t.Fatal(err)
	}
	full, err := json.Marshal(get.Result)
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(full, &members); err != nil {
		t.Fatal(err)
	}
	for name := range members {
		for _, change := range []string{"missing", "null"} {
			m := map[string]json.RawMessage{}
			for k, v := range members {
				m[k] = v
			}
			if change == "missing" {
				delete(m, name)
			} else {
				m[name] = json.RawMessage("null")
			}
			data, _ := json.Marshal(m)
			var f FinalizeResult
			if err := json.Unmarshal(data, &f); err == nil {
				t.Errorf("%s %s: decoded", name, change)
			}
		}
	}
	for _, name := range []string{"events", "logs"} {
		m := map[string]json.RawMessage{}
		for k, v := range members {
			m[k] = v
		}
		m[name] = json.RawMessage(`{}`)
		data, _ := json.Marshal(m)
		var f FinalizeResult
		if err := json.Unmarshal(data, &f); err == nil {
			t.Errorf("%s as an object: decoded", name)
		}
	}
	var receipt FeeReceipt
	if err := json.Unmarshal([]byte(`{"total_fee_payment":1,"total_fees_paid":1,"total_fee_overcharge":0,"cost_breakdown":{"breakdown":{}}}`), &receipt); err == nil {
		t.Error("receipt without exhaust_burn decoded")
	}
}

func TestHashAndSignature(t *testing.T) {
	h, err := ParseHash32(strings.ToUpper(txID1))
	if err != nil || h.String() != txID1 {
		t.Errorf("hash %s, %v", h, err)
	}
	for _, s := range []string{"", txID1[:62], txID1 + "00", "0x" + txID1[2:], strings.Repeat("g", 64)} {
		if _, err := ParseHash32(s); !errors.Is(err, ErrInvalidHex) {
			t.Errorf("%q: %v", s, err)
		}
	}
	var hj Hash32
	if err := json.Unmarshal([]byte(`null`), &hj); err == nil {
		t.Error("null hash decoded")
	}
	sigHex := strings.Repeat("ab", 64)
	s, err := ParseSr25519Signature(sigHex)
	if err != nil || s.String() != sigHex {
		t.Errorf("signature %s, %v", s, err)
	}
	for _, bad := range []string{sigHex[:126], sigHex + "ab", strings.Repeat("zz", 64)} {
		if _, err := ParseSr25519Signature(bad); !errors.Is(err, ErrInvalidHex) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	var ts TransactionSignature
	if err := json.Unmarshal([]byte(`{"public_key":"`+payerKey+`"}`), &ts); err == nil {
		t.Error("signature without signature decoded")
	}
}

func TestDuration(t *testing.T) {
	if d := (Duration{Secs: 2, Nanos: 5}).Std(); d != 2*time.Second+5 {
		t.Errorf("%v", d)
	}
	for _, d := range []Duration{{Secs: 1 << 62}, {Secs: 9223372036, Nanos: 999999999}, {Secs: 1<<64 - 1, Nanos: 999999999}} {
		if got := d.Std(); got != time.Duration(1<<63-1) {
			t.Errorf("%+v.Std() = %v, want the largest time.Duration", d, got)
		}
	}
	var d Duration
	if err := json.Unmarshal([]byte(`{"secs":1}`), &d); err == nil {
		t.Error("duration without nanos decoded")
	}
}

func TestSubstateID(t *testing.T) {
	for _, tc := range []struct {
		id  string
		typ SubstateType
	}{
		{walletComponent, SubstateComponent},
		{nativeRes, SubstateResource},
		{vaultID1, SubstateVault},
		{"tombstone_" + txID1, SubstateClaimedOutputTombstone},
		{"txreceipt_" + txID1, SubstateTransactionReceipt},
		{"vnfp_" + txID1, SubstateValidatorFeePool},
		{"template_" + txID1, SubstateTemplate},
		{"nft_" + txID1 + "_str_ticket", SubstateNonFungible},
		{"utxo_" + txID1 + "_" + utxoID1, SubstateUtxo},
		{"coutput_" + txID1 + "_" + utxoID1, SubstateConfidentialOutput},
	} {
		id, err := ParseSubstateID(tc.id)
		if err != nil || id.Type() != tc.typ {
			t.Errorf("%s: %s, %v", tc.id, id.Type(), err)
		}
	}
	for _, bad := range []string{"", "component", "component_", "component_" + txID1[:10], "account_" + txID1, "nft_", txID1} {
		if _, err := ParseSubstateID(bad); !errors.Is(err, ErrInvalidSubstateID) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if SubstateID("thing_1").Type() != "" {
		t.Error("unknown prefix has a type")
	}
	var id SubstateID
	for _, bad := range []string{`null`, `""`, `1`} {
		if err := json.Unmarshal([]byte(bad), &id); err == nil {
			t.Errorf("%s decoded", bad)
		}
	}
	if err := json.Unmarshal([]byte(`"thing_1"`), &id); err != nil || id != "thing_1" {
		t.Errorf("tolerant decode: %q, %v", id, err)
	}
}

func TestSubstate_Value(t *testing.T) {
	var s Substate
	if err := json.Unmarshal([]byte(`{"substate":{"Vault":{}},"version":2}`), &s); err != nil || s.ValueType() != "Vault" || s.Version != 2 {
		t.Errorf("%+v, %v", s, err)
	}
	for _, bad := range []string{`{"substate":{},"version":1}`, `{"substate":"Vault","version":1}`, `{"substate":{"Vault":{}}}`, `{"substate":null,"version":1}`} {
		if err := json.Unmarshal([]byte(bad), &s); err == nil {
			t.Errorf("%s decoded", bad)
		}
	}
}
