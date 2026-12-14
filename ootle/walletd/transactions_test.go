package walletd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// unsignedTx returns an unsigned V1 transaction whose fee instructions and
// instructions are the given instruction JSON values.
func unsignedTx(fee, main []string) json.RawMessage {
	list := func(ins []string) string { return "[" + strings.Join(ins, ",") + "]" }
	return json.RawMessage(`{"V1":{"network":38,"fee_instructions":` + list(fee) + `,"instructions":` + list(main) +
		`,"inputs":[],"min_epoch":null,"max_epoch":1200,"main_signer":"SealSigner","dry_run":false,"blobs":[],"nonce":"1"}}`)
}

const (
	payFee      = `{"CallMethod":{"call":{"Address":"` + walletComponent + `"},"method":"pay_fee","args":[{"Literal":"2000"}]}}`
	upgradeIns  = `{"UpdateComponentTemplate":{"component":{"Address":"` + payerComponent + `"},"migrate":null,"new_template":"` + txID2 + `"}}`
	ownerRule   = `{"SetComponentOwnerRule":{"component":{"Address":"` + payerComponent + `"},"owner_rule":"None"}}`
	accessRules = `{"SetComponentAccessRules":{"component":{"Workspace":1},"access_rules":{"default":"DenyAll","method_access":{}}}}`
	dropProofs  = `"DropAllProofsInWorkspace"`
	submitted1  = `{"transaction_id":"` + txID1 + `"}`
)

func submitReq(tx json.RawMessage) TransactionSubmitRequest {
	return TransactionSubmitRequest{Transaction: tx, SealSigner: KeyID{Branch: KeyBranchAccount}, DetectInputs: true}
}

func TestTransactionSubmitRequest_JSON(t *testing.T) {
	tx := unsignedTx([]string{payFee}, nil)
	out, err := json.Marshal(submitReq(tx))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"transaction":` + compactJSON(t, tx) + `,"seal_signer":{"Derived":{"key_branch":"account","index":0}},` +
		`"other_signers":[],"signatures":[],"detect_inputs":true,"detect_inputs_use_unversioned":true,"lock_ids":[]}`
	if string(out) != want {
		t.Errorf("params =\n%s\nwant\n%s", out, want)
	}
	no := false
	req := submitReq(tx)
	req.DetectInputsUseUnversioned = &no
	if out, _ := json.Marshal(req); !strings.Contains(string(out), `"detect_inputs_use_unversioned":false`) {
		t.Errorf("params = %s", out)
	}
	// A derived key without a branch cannot be encoded, so nothing is sent.
	f := newFakeWalletd(t, map[string]handler{MethodTransactionsSubmit: rawResult(submitted1)})
	req.SealSigner = KeyID{}
	_, err = f.client(t, WithAPIKey("k")).SubmitTransaction(context.Background(), req)
	if !errors.Is(err, jsonrpc.ErrNotSent) || IsAmbiguousSubmit(err) || f.count(MethodTransactionsSubmit) != 0 {
		t.Errorf("err = %v", err)
	}
}

func TestSubmitTransaction_RefusesMalformedTransactions(t *testing.T) {
	ctx := context.Background()
	for name, tx := range map[string]json.RawMessage{
		"nil":                   nil,
		"null":                  json.RawMessage(`null`),
		"array":                 json.RawMessage(`[]`),
		"empty object":          json.RawMessage(`{}`),
		"unknown version":       json.RawMessage(`{"V3":{"fee_instructions":[],"instructions":[]}}`),
		"two versions":          json.RawMessage(`{"V1":{},"V2":{}}`),
		"body not an object":    json.RawMessage(`{"V1":[]}`),
		"instructions not list": json.RawMessage(`{"V1":{"fee_instructions":{},"instructions":[]}}`),
		"not JSON":              json.RawMessage(`{"V1":`),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{
				MethodTransactionsSubmit:       rawResult(submitted1),
				MethodTransactionsSubmitDryRun: rawResult(submitted1),
			})
			c := f.client(t, WithAPIKey("k"))
			_, err := c.SubmitTransaction(ctx, submitReq(tx))
			if !errors.Is(err, ErrInvalidSubmission) || IsAmbiguousSubmit(err) {
				t.Errorf("submit: %v", err)
			}
			_, err = c.DryRun(ctx, submitReq(tx))
			if !errors.Is(err, ErrInvalidSubmission) {
				t.Errorf("dry run: %v", err)
			}
			if len(f.Calls()) != 0 {
				t.Errorf("calls: %v", f.methods())
			}
		})
	}
}

// TestSubmitTransaction_AnonymousAdmin: in anonymous mode the client requests
// Admin exactly when the daemon requires it.
func TestSubmitTransaction_AnonymousAdmin(t *testing.T) {
	ctx := context.Background()
	const create = `{"Transactions":"Create"}`
	for _, tc := range []struct {
		name      string
		fee, main []string
		admin     bool
	}{
		{"plain", []string{payFee}, []string{dropProofs}, false},
		{"upgrade", []string{payFee}, []string{upgradeIns}, true},
		{"owner rule in fee instructions", []string{ownerRule, payFee}, nil, true},
		{"access rules", []string{payFee}, []string{dropProofs, accessRules}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{
				MethodAuthRequest:        rawResult(`{"token":"jwt"}`),
				MethodTransactionsSubmit: rawResult(submitted1),
			})
			if _, err := f.client(t).SubmitTransaction(ctx, submitReq(unsignedTx(tc.fee, tc.main))); err != nil {
				t.Fatal(err)
			}
			want := `{"permissions":[` + create + `],"credentials":"None"}`
			if tc.admin {
				want = `{"permissions":[` + create + `,"Admin"],"credentials":"None"}`
			}
			if got := f.paramsOf(t, MethodAuthRequest); got != want {
				t.Errorf("auth.request params = %s, want %s", got, want)
			}
		})
	}
	t.Run("caller's permissions win", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{
			MethodAuthRequest:        rawResult(`{"token":"jwt"}`),
			MethodTransactionsSubmit: rawResult(submitted1),
		})
		_, err := f.client(t).SubmitTransaction(ctx, submitReq(unsignedTx([]string{payFee}, []string{upgradeIns})), WithAnonymousPermissions(PermAdmin()))
		if err != nil {
			t.Fatal(err)
		}
		if got := f.paramsOf(t, MethodAuthRequest); got != `{"permissions":["Admin"],"credentials":"None"}` {
			t.Errorf("auth.request params = %s", got)
		}
	})
	t.Run("dry run needs only read", func(t *testing.T) {
		var dry TransactionSubmitDryRunResponse
		f := newFakeWalletd(t, map[string]handler{
			MethodAuthRequest:              rawResult(`{"token":"jwt"}`),
			MethodTransactionsSubmitDryRun: rawResult(string(readGolden(t, "responses", MethodTransactionsSubmitDryRun))),
		})
		dry, err := f.client(t).DryRun(ctx, submitReq(unsignedTx([]string{payFee}, []string{upgradeIns})))
		if err != nil || dry.RequiredFees != 1235 {
			t.Fatal(err)
		}
		if got := f.paramsOf(t, MethodAuthRequest); got != `{"permissions":[{"Transactions":"Read"}],"credentials":"None"}` {
			t.Errorf("auth.request params = %s", got)
		}
	})
}

func TestSubmitTransaction_Ambiguity(t *testing.T) {
	ctx := context.Background()
	tx := unsignedTx([]string{payFee}, nil)
	for _, tc := range []struct {
		name      string
		h         handler
		ambiguous bool
	}{
		{"unauthorized", rpcError(401, "Component upgrade requires admin"), false},
		{"invalid params", rpcError(-32602, "lock_ids: lock 7 is not free"), false},
		{"view-only stealth output", rpcError(400, "cannot sign for a view-only output"), false},
		{"method not found", rpcError(-32601, "Method not found"), false},
		{"input not found", rpcError(404, "Substate not found"), true},
		{"stored then failed", rpcError(500, "Failed to submit transaction: duplicate"), true},
		{"rejected", rpcError(1000, "rejected"), true},
		{"pending", rpcError(1003, "pending"), true},
		{"result not serializable", rpcError(-32603, "Internal error"), true},
		{"missing transaction id", rawResult(`{}`), true},
		{"malformed transaction id", rawResult(`{"transaction_id":"abc"}`), true},
		{"null result", rawResult(`null`), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{MethodTransactionsSubmit: tc.h})
			_, err := f.client(t, WithAPIKey("k")).SubmitTransaction(ctx, submitReq(tx))
			if err == nil {
				t.Fatal("no error")
			}
			if IsAmbiguousSubmit(err) != tc.ambiguous {
				t.Errorf("IsAmbiguousSubmit = %v for %v", !tc.ambiguous, err)
			}
			if !strings.HasPrefix(err.Error(), "walletd: ") {
				t.Errorf("err = %v", err)
			}
		})
	}
	t.Run("connection dropped after sending", func(t *testing.T) {
		c, _ := New(droppingServer(t), WithAPIKey("k"))
		_, err := c.SubmitTransaction(ctx, submitReq(tx))
		if !IsAmbiguousSubmit(err) || errors.Is(err, jsonrpc.ErrNotSent) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("daemon down", func(t *testing.T) {
		c, _ := New(closedURL(t), WithAPIKey("k"))
		_, err := c.SubmitTransaction(ctx, submitReq(tx))
		if IsAmbiguousSubmit(err) || !errors.Is(err, jsonrpc.ErrNotSent) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("dry run is never ambiguous", func(t *testing.T) {
		for _, h := range []handler{rpcError(500, "boom"), rawResult(`{}`), rpcError(1003, "pending")} {
			f := newFakeWalletd(t, map[string]handler{MethodTransactionsSubmitDryRun: h})
			_, err := f.client(t, WithAPIKey("k")).DryRun(ctx, submitReq(tx))
			if err == nil || IsAmbiguousSubmit(err) {
				t.Errorf("err = %v", err)
			}
		}
	})
}

func TestDryRun_Response(t *testing.T) {
	ctx := context.Background()
	golden := string(readGolden(t, "responses", MethodTransactionsSubmitDryRun))
	var reject TransactionWaitResultResponse
	if err := json.Unmarshal(readOutcome(t, "wait_reject"), &reject); err != nil {
		t.Fatal(err)
	}
	rejectResult, _ := json.Marshal(reject.Result)

	t.Run("a rejection is a result", func(t *testing.T) {
		body := `{"transaction_id":"` + txID1 + `","required_fees":1,"result":{"finalize":` + string(rejectResult) +
			`,"execution_time":{"secs":0,"nanos":1},"execute_epoch":12,"wasm_execution_points":0,"native_execution_points":0}}`
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsSubmitDryRun: rawResult(body)})
		resp, err := f.client(t, WithAPIKey("k")).DryRun(ctx, submitReq(unsignedTx([]string{payFee}, nil)))
		if err != nil {
			t.Fatal(err)
		}
		r := resp.Result
		if r.Finalize.Result.Kind != ResultReject || r.Finalize.Result.Reason.Kind != RejectFailedToLockInputs || r.ExecuteEpoch == nil || *r.ExecuteEpoch != 12 {
			t.Errorf("result = %+v", r)
		}
		// Lists upstream defaults when absent decode as empty.
		if resp.UpgradableComponents == nil || resp.ComponentUpgrades == nil || resp.ComponentRulesChanges == nil {
			t.Errorf("lists = %+v", resp)
		}
	})
	for name, body := range map[string]string{
		"result for another transaction": strings.Replace(golden, `"transaction_id": "`+txID1, `"transaction_id": "`+txID2, 1),
		"missing required_fees":          strings.Replace(golden, `"required_fees": 1235,`, ``, 1),
		"null result":                    `{"transaction_id":"` + txID1 + `","required_fees":1,"result":null}`,
		"unknown result variant":         strings.Replace(golden, `"Accept":`, `"Commit":`, 1),
		"missing total_fees_required":    strings.Replace(golden, `"total_fees_required": 1234`, `"x": 1`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if body == golden {
				t.Fatal("replacement did not apply")
			}
			f := newFakeWalletd(t, map[string]handler{MethodTransactionsSubmitDryRun: rawResult(body)})
			if _, err := f.client(t, WithAPIKey("k")).DryRun(ctx, submitReq(unsignedTx([]string{payFee}, nil))); err == nil {
				t.Error("decoded")
			}
		})
	}
}

func TestSubmitManifest(t *testing.T) {
	ctx := context.Background()
	golden := string(readGolden(t, "responses", MethodTransactionsSubmitDryRun))
	manifest := TransactionSubmitManifestRequest{Manifest: "fn main() {}", MaxFee: 10}

	t.Run("empty values are sent as empty", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsSubmitManifest: rawResult(`{"transaction_id":"` + txID2 + `"}`)})
		resp, err := f.client(t, WithAPIKey("k")).SubmitManifest(ctx, manifest)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"manifest":"fn main() {}","variables":{},"seal_signer_key_id":null,"signing_key_ids":[],"max_fee":10,"dry_run":false,"blobs":{}}`
		if got := f.paramsOf(t, MethodTransactionsSubmitManifest); got != want {
			t.Errorf("params = %s", got)
		}
		if resp.TransactionID.String() != txID2 || resp.Result != nil || resp.UpgradableComponents == nil {
			t.Errorf("resp = %+v", resp)
		}
	})
	t.Run("dry run", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsSubmitManifest: rawResult(golden)})
		req := manifest
		req.DryRun = true
		resp, err := f.client(t, WithAPIKey("k")).SubmitManifest(ctx, req)
		if err != nil || resp.RequiredFees == nil || *resp.RequiredFees != 1235 || resp.Result == nil {
			t.Fatalf("%+v, %v", resp, err)
		}
	})
	t.Run("empty manifest", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{})
		_, err := f.client(t, WithAPIKey("k")).SubmitManifest(ctx, TransactionSubmitManifestRequest{})
		if !errors.Is(err, ErrInvalidSubmission) || len(f.Calls()) != 0 {
			t.Errorf("err = %v", err)
		}
	})
	for _, tc := range []struct {
		name      string
		h         handler
		dryRun    bool
		ambiguous bool
	}{
		{"no default account", rpcError(400, "No default account found"), false, false},
		{"unknown input", rpcError(404, "Substate not found"), false, false},
		{"bad manifest", rpcError(-32602, "manifest: parse error"), false, false},
		{"unauthorized", rpcError(401, "Unauthorized"), false, false},
		{"submission failed", rpcError(500, "Failed to submit"), false, true},
		{"undecodable", rawResult(`{"transaction_id":null}`), false, true},
		{"result for another transaction", rawResult(strings.Replace(golden, `"transaction_id": "`+txID1, `"transaction_id": "`+txID2, 1)), false, true},
		{"dry run rejected", rpcError(CodeDryRunRejected, "Dry-run transaction rejected: Execution failure (TemplateError): panic"), true, false},
		{"dry run without result", rawResult(`{"transaction_id":"` + txID1 + `"}`), true, false},
		{"dry run failed", rpcError(500, "boom"), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{MethodTransactionsSubmitManifest: tc.h})
			req := manifest
			req.DryRun = tc.dryRun
			_, err := f.client(t, WithAPIKey("k")).SubmitManifest(ctx, req)
			if err == nil {
				t.Fatal("no error")
			}
			if IsAmbiguousSubmit(err) != tc.ambiguous {
				t.Errorf("IsAmbiguousSubmit = %v for %v", !tc.ambiguous, err)
			}
		})
	}
	t.Run("dry run rejection code", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsSubmitManifest: rpcError(CodeDryRunRejected, "Dry-run transaction rejected")})
		req := manifest
		req.DryRun = true
		_, err := f.client(t, WithAPIKey("k")).SubmitManifest(ctx, req)
		if code, ok := jsonrpc.ErrorCode(err); !ok || code != CodeDryRunRejected {
			t.Errorf("err = %v", err)
		}
	})
}

func TestWaitTimeoutSecs(t *testing.T) {
	for _, tc := range []struct {
		timeout time.Duration
		secs    uint64
	}{
		{0, 1}, {-5 * time.Second, 1}, {1, 1}, {999 * time.Millisecond, 1}, {time.Second, 1},
		{time.Second + 1, 2}, {1500 * time.Millisecond, 2}, {2 * time.Second, 2}, {30 * time.Second, 30},
		{MaxWaitTimeout, 86400},
	} {
		got, err := waitTimeoutSecs(tc.timeout)
		if err != nil || got != tc.secs {
			t.Errorf("%v: %d, %v; want %d", tc.timeout, got, err, tc.secs)
		}
	}
	if _, err := waitTimeoutSecs(MaxWaitTimeout + 1); err == nil {
		t.Error("over MaxWaitTimeout accepted")
	}
}

func TestWaitTransactionResult(t *testing.T) {
	ctx := context.Background()
	id, _ := ParseTransactionID(txID1)
	accept := string(readOutcome(t, "wait_accept"))

	t.Run("timeout is always sent, rounded up", func(t *testing.T) {
		for timeout, want := range map[time.Duration]string{0: "1", 300 * time.Millisecond: "1", 2500 * time.Millisecond: "3"} {
			f := newFakeWalletd(t, map[string]handler{MethodTransactionsWaitResult: rawResult(accept)})
			if _, err := f.client(t, WithAPIKey("k")).WaitTransactionResult(ctx, id, timeout); err != nil {
				t.Fatal(err)
			}
			if got := f.paramsOf(t, MethodTransactionsWaitResult); got != `{"transaction_id":"`+txID1+`","timeout_secs":`+want+`}` {
				t.Errorf("%v: params = %s", timeout, got)
			}
		}
	})
	t.Run("too long", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{})
		if _, err := f.client(t, WithAPIKey("k")).WaitTransactionResult(ctx, id, 25*time.Hour); err == nil || len(f.Calls()) != 0 {
			t.Errorf("err = %v, calls %v", err, f.methods())
		}
	})
	slow := func(d time.Duration) handler {
		return func(rpcCall) reply {
			time.Sleep(d)
			return reply{result: json.RawMessage(accept)}
		}
	}
	t.Run("the HTTP deadline outlasts the daemon's timeout", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsWaitResult: slow(300 * time.Millisecond)})
		c := f.client(t, WithAPIKey("k"), WithDefaultTimeout(50*time.Millisecond))
		resp, err := c.WaitTransactionResult(ctx, id, time.Second)
		if err != nil || resp.TimedOut {
			t.Fatalf("%+v, %v", resp, err)
		}
		// Other calls keep the default timeout.
		f.setHandler(MethodTransactionsGetResult, slow(300*time.Millisecond))
		if _, err := c.GetTransactionResult(ctx, id); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("get_result: %v", err)
		}
	})
	t.Run("a caller's deadline is not extended", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsWaitResult: slow(300 * time.Millisecond)})
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		_, err := f.client(t, WithAPIKey("k")).WaitTransactionResult(short, id, 10*time.Second)
		if !errors.Is(err, context.DeadlineExceeded) || IsAmbiguousSubmit(err) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("answer for another transaction", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsWaitResult: rawResult(strings.ReplaceAll(accept, txID1, txID2))})
		if _, err := f.client(t, WithAPIKey("k")).WaitTransactionResult(ctx, id, time.Second); err == nil {
			t.Error("accepted")
		}
	})
	t.Run("unknown transaction", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsWaitResult: rpcError(404, "Transaction "+txID1+" not found")})
		if _, err := f.client(t, WithAPIKey("k")).WaitTransactionResult(ctx, id, time.Second); !IsNotFound(err) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("timed out is not final", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsWaitResult: rawResult(string(readOutcome(t, "wait_timed_out_rejected")))})
		resp, err := f.client(t, WithAPIKey("k")).WaitTransactionResult(ctx, id, time.Second)
		if err != nil || !resp.TimedOut {
			t.Fatalf("%+v, %v", resp, err)
		}
		if o, err := resp.Outcome(); err != nil || o.IsFinal() || o.Kind != OutcomePending || !o.TimedOut || o.Status != "" {
			t.Errorf("outcome = %+v, %v", o, err)
		}
	})
}

func TestWaitTransactionOutcome(t *testing.T) {
	ctx := context.Background()
	id, _ := ParseTransactionID(txID1)
	for _, tc := range []struct {
		name     string
		wait     handler
		get      handler
		kind     OutcomeKind
		timedOut bool
		reason   string
		gets     int
		// wantErr, when set, is a phrase the error must contain; the call
		// must then fail rather than return an outcome.
		wantErr string
	}{
		{name: "accepted", wait: rawResult(string(readOutcome(t, "wait_accept"))), kind: OutcomeAccepted},
		{name: "fee only", wait: rawResult(string(readOutcome(t, "wait_fee_only"))), kind: OutcomeOnlyFeeAccepted,
			reason: "Execution failure (InsufficientFunds): Insufficient funds: vault holds 10, withdrawal of 1000000 requested"},
		{name: "rejected", wait: rawResult(string(readOutcome(t, "wait_rejected_no_result"))), kind: OutcomeRejected},
		{name: "invalid: reason from transactions.get", wait: rawResult(string(readOutcome(t, "wait_invalid"))),
			get: rawResult(string(readOutcome(t, "get_invalid"))), kind: OutcomeInvalidTransaction, gets: 1,
			reason: "Transaction rejected by the indexer: input " + vaultID1 + " is DOWN"},
		// PAY-2/DOC-3: without its reason an InvalidTransaction cannot be
		// told from an expired one, so the call fails instead of returning
		// a final outcome whose Expired reads false.
		{name: "invalid: lookup fails", wait: rawResult(string(readOutcome(t, "wait_invalid"))),
			get: rpcError(500, "db locked"), gets: 1,
			wantErr: "walletd: transactions.wait_result: the transaction is InvalidTransaction, but reading its reason failed, so it may have expired rather than been refused: transactions.get: daemon error 500: db locked"},
		// Upstream gap: a stored Rejected transaction without a result
		// makes wait_result time out.
		{name: "timed out: rejected without result", wait: rawResult(string(readOutcome(t, "wait_timed_out_rejected"))),
			get: rawResult(string(readOutcome(t, "get_rejected_no_result"))), kind: OutcomeRejected, gets: 1},
		{name: "timed out: still pending", wait: rawResult(string(readOutcome(t, "wait_timed_out"))),
			get: rawResult(string(readOutcome(t, "get_pending"))), kind: OutcomePending, timedOut: true, gets: 1},
		{name: "timed out: lookup fails", wait: rawResult(string(readOutcome(t, "wait_timed_out"))),
			get: rpcError(500, "db locked"), kind: OutcomePending, timedOut: true, gets: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handlers := map[string]handler{MethodTransactionsWaitResult: tc.wait}
			if tc.get != nil {
				handlers[MethodTransactionsGet] = tc.get
			}
			f := newFakeWalletd(t, handlers)
			o, err := f.client(t, WithAPIKey("k")).WaitTransactionOutcome(ctx, id, time.Second)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("outcome %+v, err %v; want an error containing %q", o, err, tc.wantErr)
				}
				if code, ok := jsonrpc.ErrorCode(err); !ok || code != 500 {
					t.Errorf("the lookup's error is not wrapped: %v", err)
				}
				if o != (Outcome{}) {
					t.Errorf("outcome %+v returned with the error", o)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if o.Kind != tc.kind || o.TimedOut != tc.timedOut || o.FailureReason() != tc.reason {
				t.Errorf("outcome = %+v (reason %q)", o, o.FailureReason())
			}
			if o.IsFinal() == (tc.kind == OutcomePending) {
				t.Errorf("IsFinal = %v", o.IsFinal())
			}
			if n := f.count(MethodTransactionsGet); n != tc.gets {
				t.Errorf("%d transactions.get calls", n)
			}
		})
	}
	t.Run("inconsistent answer", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsWaitResult: rawResult(
			`{"transaction_id":"` + txID1 + `","result":null,"status":"Accepted","final_fee":0,"timed_out":false}`)})
		if _, err := f.client(t, WithAPIKey("k")).WaitTransactionOutcome(ctx, id, time.Second); !errors.Is(err, ErrInconsistentResult) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestGetTransaction(t *testing.T) {
	ctx := context.Background()
	id, _ := ParseTransactionID(txID1)
	other, _ := ParseTransactionID(txID2)
	golden := string(readGolden(t, "responses", MethodTransactionsGet))
	f := newFakeWalletd(t, map[string]handler{MethodTransactionsGet: rawResult(golden)})
	c := f.client(t, WithAPIKey("k"))
	if _, err := c.GetTransaction(ctx, other); !errors.Is(err, ErrInconsistentResult) {
		t.Errorf("result of another transaction: %v", err)
	}
	for name, body := range map[string]string{
		"transaction not an object": `{"transaction":[],"result":null,"status":"Pending","final_fee":null,"invalid_reason":null,"last_update_time":"2026-12-01 10:11:12.0"}`,
		"missing last_update_time":  `{"transaction":{},"result":null,"status":"Pending","final_fee":null,"invalid_reason":null}`,
		"null status":               `{"transaction":{},"result":null,"status":null,"last_update_time":"2026-12-01 10:11:12.0"}`,
	} {
		f.setHandler(MethodTransactionsGet, rawResult(body))
		if _, err := c.GetTransaction(ctx, id); err == nil {
			t.Errorf("%s: decoded", name)
		}
	}
	f.setHandler(MethodTransactionsGet, rpcError(404, "Transaction not found"))
	if _, err := c.GetTransaction(ctx, id); !IsNotFound(err) {
		t.Errorf("err = %v", err)
	}
	f.setHandler(MethodTransactionsGetResult, rawResult(strings.ReplaceAll(string(readGolden(t, "responses", MethodTransactionsGetResult)), txID1, txID2)))
	if _, err := c.GetTransactionResult(ctx, id); err == nil {
		t.Error("get_result for another transaction accepted")
	}
}

// walletTransactionJSON returns a transactions.list record for id.
func walletTransactionJSON(id, status string) string {
	return `{"id":"` + id + `","transaction":{"V1":{}},"status":"` + status + `","finalize":null,"final_fee":null,"qcs":[],` +
		`"invalid_reason":null,"execution_time":null,"finalized_time":null,"new_account_info":null,"is_dry_run":false,` +
		`"submitted_at":null,"last_update_time":"2026-12-01 10:11:12.0"}`
}

func TestListTransactions(t *testing.T) {
	ctx := context.Background()
	t.Run("keep", func(t *testing.T) {
		body := `{"transactions":[` + walletTransactionJSON(txID1, "Accepted") + `,` + walletTransactionJSON(txID2, "Pending") + `]}`
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsList: rawResult(body)})
		txs, err := f.client(t, WithAPIKey("k")).ListTransactions(ctx, TransactionGetAllRequest{}, func(w *WalletTransaction) bool {
			w.Transaction, w.QCs = nil, nil
			return w.Status == StatusPending
		})
		if err != nil || len(txs) != 1 || txs[0].ID.String() != txID2 || txs[0].Transaction != nil {
			t.Fatalf("%+v, %v", txs, err)
		}
		if got := f.paramsOf(t, MethodTransactionsList); got != `{"status":null,"account":null}` {
			t.Errorf("params = %s", got)
		}
	})
	t.Run("not limited by the response size limit", func(t *testing.T) {
		var items []string
		for i := 0; i < 200; i++ {
			items = append(items, walletTransactionJSON(txID1, "Accepted"))
		}
		f := newFakeWalletd(t, map[string]handler{MethodTransactionsList: rawResult(`{"transactions":[` + strings.Join(items, ",") + `]}`)})
		txs, err := f.client(t, WithAPIKey("k"), WithMaxResponseBytes(4096)).ListTransactions(ctx, TransactionGetAllRequest{}, nil)
		if err != nil || len(txs) != 200 {
			t.Fatalf("%d, %v", len(txs), err)
		}
	})
	good := walletTransactionJSON(txID1, "Accepted")
	for _, tc := range []struct{ name, body, want string }{
		{"result not an object", `[]`, "result is not an object"},
		{"no transactions", `{"other":1}`, "no transactions"},
		{"null transactions", `{"transactions":null}`, "transactions"},
		{"twice", `{"transactions":[],"transactions":[]}`, "transactions appears twice"},
		{"malformed record", `{"transactions":[` + good + `,{"id":"` + txID2 + `"}]}`, "transactions[1]"},
		{"qcs not a list", `{"transactions":[` + strings.Replace(good, `"qcs":[]`, `"qcs":{}`, 1) + `]}`, "transactions[0]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{MethodTransactionsList: rawResult(tc.body)})
			txs, err := f.client(t, WithAPIKey("k")).ListTransactions(ctx, TransactionGetAllRequest{}, nil)
			if err == nil || txs != nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%d transactions, err = %v", len(txs), err)
			}
		})
	}
}

func ExampleClient_WaitTransactionOutcome() {
	ctx := context.Background()
	c, err := New("http://127.0.0.1:9000", WithAPIKey("tw_..."))
	if err != nil {
		return
	}
	var tx json.RawMessage // an unsigned transaction, {"V1": {...}}
	sub, err := c.SubmitTransaction(ctx, TransactionSubmitRequest{
		Transaction:  tx,
		SealSigner:   KeyID{Branch: KeyBranchAccount, Index: 0},
		DetectInputs: true,
	})
	if IsAmbiguousSubmit(err) {
		return // look it up in ListTransactions before building it again
	} else if err != nil {
		return
	}
	for {
		o, err := c.WaitTransactionOutcome(ctx, sub.TransactionID, 30*time.Second)
		if err != nil {
			return
		}
		if !o.IsFinal() {
			continue
		}
		switch o.Kind {
		case OutcomeAccepted:
			fmt.Println("accepted, fee", o.FinalFee)
		default:
			fmt.Println(o.Kind, o.FailureReason())
		}
		return
	}
}
