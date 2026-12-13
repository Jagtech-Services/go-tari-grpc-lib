package validatornode

import (
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/drift"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/rustsrc"
)

// dispatchEntryRE splits a dispatch entry into method name and handler.
var dispatchEntryRE = regexp.MustCompile(`^"([a-z_]+)" => handlers\.([a-z_]+)$`)

const (
	upstreamServer   = "applications/tari_validator_node/src/json_rpc/server.rs"
	upstreamHandlers = "applications/tari_validator_node/src/json_rpc/handlers.rs"
	upstreamErrors   = "applications/tari_validator_node/src/json_rpc/jrpc_errors.rs"
	upstreamState    = "crates/consensus/src/hotstuff/state_machine/state.rs"
	upstreamSubstate = "crates/engine_types/src/substate.rs"
	upstreamDecision = "crates/consensus_types/src/decision.rs"
	upstreamPreshard = "crates/common_types/src/num_preshards.rs"
	upstreamCommit   = "crates/engine_types/src/commit_result.rs"
	upstreamExec     = "crates/storage/src/consensus_models/transaction_execution.rs"
	upstreamVersions = "crates/common_types/src/shard_state_versions.rs"
	upstreamRecord   = "crates/storage/src/consensus_models/substate.rs"
)

// TestUpstreamDrift compares this package with the tari-ootle checkout named
// by OOTLE_UPSTREAM_SRC (skipped when it is not set; run
// scripts/check-ootle-drift.sh): every marked type, the method table against
// the node's dispatch table, and the codes, limits and names the client
// hard-codes.
func TestUpstreamDrift(t *testing.T) {
	src := drift.Source(t)
	drift.CheckPackage(t, src, ".")
	up := drift.NewUpstream(src)

	strs := func(path, pattern string) []string {
		t.Helper()
		out, err := up.Strings(path, pattern)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	report := func(diffs []string) {
		t.Helper()
		for _, d := range diffs {
			t.Error(d)
		}
	}

	// The method table against the dispatch match (commented-out entries
	// are skipped by Strings).
	dispatched := strs(upstreamServer, `^\s*"([a-z_]+)" => handlers\.`)
	if len(dispatched) < 20 {
		t.Fatalf("found only %d dispatched methods in %s; the dispatch table moved or changed shape", len(dispatched), upstreamServer)
	}
	var have []string
	for _, mi := range Methods() {
		have = append(have, mi.Name)
	}
	report(drift.CompareSets("method", have, dispatched))
	if len(have) != len(dispatched) {
		t.Errorf("this library lists %d methods, upstream dispatches %d", len(have), len(dispatched))
	}
	// Each dispatched name calls the handler of the same name, so the
	// handler a method's documentation describes is the one it reaches.
	for _, line := range strs(upstreamServer, `^\s*("[a-z_]+" => handlers\.[a-z_]+)\(`) {
		m := dispatchEntryRE.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("unrecognised dispatch entry %q", line)
			continue
		}
		if m[1] != m[2] {
			t.Errorf("upstream dispatches %q to handler %s", m[1], m[2])
		}
	}

	// The JSON-RPC route this client defaults to.
	routes := strs(upstreamServer, `\.route\("([^"]+)",[^)]*\bpost\(handler\)`)
	if !contains(routes, "/json_rpc") {
		t.Errorf("%s no longer serves POST /json_rpc (routes with the JSON-RPC handler: %v)", upstreamServer, routes)
	}

	// Application error codes.
	codes := append(strs(upstreamErrors, `ApplicationError\((\d+)\)`), strs(upstreamHandlers, `ApplicationError\((\d+)\)`)...)
	report(drift.CompareSets("application error code", []string{
		strconv.Itoa(CodeSubstateDown), strconv.Itoa(CodeInvalidOperation),
		strconv.Itoa(CodeNotFound), strconv.Itoa(CodeGeneralError),
	}, codes))
	// The helper functions that raise them, by name and code.
	helperCodes := map[string]int{"not_found": CodeNotFound, "general_error": CodeGeneralError, "invalid_operation": CodeInvalidOperation}
	helpers := strs(upstreamErrors, `^pub fn ([a-z_]+)`)
	helperOrder := strs(upstreamErrors, `ApplicationError\((\d+)\)`)
	var appHelpers []string
	for _, h := range helpers {
		if h != "internal_error" {
			appHelpers = append(appHelpers, h)
		}
	}
	if len(appHelpers) != len(helperOrder) {
		t.Errorf("%s: %d application error helpers but %d codes", upstreamErrors, len(appHelpers), len(helperOrder))
	} else {
		for i, h := range appHelpers {
			want, ok := helperCodes[h]
			if !ok {
				t.Errorf("%s: unknown error helper %s", upstreamErrors, h)
				continue
			}
			if helperOrder[i] != strconv.Itoa(want) {
				t.Errorf("%s: %s raises code %s, this package uses %d", upstreamErrors, h, helperOrder[i], want)
			}
		}
	}

	// Limits.
	limits := map[string]int{
		"MAX_BLOCKS_PAGE_LIMIT":          MaxBlocksPageLimit,
		"DEFAULT_DIAGNOSTIC_EVENT_LIMIT": DefaultDiagnosticEventLimit,
		"MAX_DIAGNOSTIC_EVENT_LIMIT":     MaxDiagnosticEventLimit,
	}
	for name, want := range limits {
		got := strs(upstreamHandlers, `const `+name+`: usize = ([0-9_]+);`)
		if len(got) != 1 || got[0] != strconv.Itoa(want) {
			t.Errorf("%s: %s = %v, this package uses %d", upstreamHandlers, name, got, want)
		}
	}
	if got := strs(upstreamHandlers, `transaction_pool_get_all\(([0-9_]+)\)`); len(got) != 1 || got[0] != strconv.Itoa(MaxTxPoolRecords) {
		t.Errorf("%s: get_tx_pool reads %v records, this package documents %d", upstreamHandlers, got, MaxTxPoolRecords)
	}
	if got := strs(upstreamPreshard, `pub const MAX: Self = Self::P([0-9]+);`); len(got) != 1 || got[0] != strconv.Itoa(MaxShard) {
		t.Errorf("%s: NumPreshards::MAX is P%v, this package uses MaxShard %d", upstreamPreshard, got, MaxShard)
	}

	// get_comms_stats's literals.
	report(drift.CompareSets("connection status", []string{string(ConnectionOnline), string(ConnectionOffline)},
		append(strs(upstreamHandlers, `if peers\.is_empty\(\) \{ "([A-Za-z]+)" \}`), strs(upstreamHandlers, `\} else \{ "([A-Za-z]+)" \};`)...)))

	// get_consensus_status writes ConsensusCurrentState's Display form,
	// which the marker check does not see.
	report(drift.CompareSets("consensus state (Display)", consensusStates(),
		strs(upstreamState, `^\s*[A-Za-z]+ => write!\(f, "([A-Za-z]+)"\),`)))

	// Enums with data, which marker checks cover by fingerprint only.
	variants := func(ref drift.Ref) []string {
		t.Helper()
		it, err := up.Item(ref)
		if err != nil {
			t.Fatal(err)
		}
		return it.JSONNames()
	}
	report(drift.CompareSets("Decision variant", []string{"Commit", "Abort"},
		variants(drift.Ref{Path: upstreamDecision, Name: "Decision"})))
	report(drift.CompareSets("SubstateValue variant", substateValueKinds(),
		variants(drift.Ref{Path: upstreamSubstate, Name: "SubstateValue"})))

	// Outcome reads transaction_execution.result.finalize.result, an
	// externally tagged TransactionResult whose variants carry (diff),
	// (diff, reason) and (reason), and passes the RejectReason through as an
	// externally tagged value.
	item := func(ref drift.Ref) *rustsrc.Item {
		t.Helper()
		it, err := up.Item(ref)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	fieldType := func(ref drift.Ref, name string) string {
		t.Helper()
		for _, f := range item(ref).Fields {
			if f.JSONName == name && !f.Serde.Skip && !f.Serde.Flatten {
				return f.Type
			}
		}
		return ""
	}
	for _, step := range []struct {
		ref        drift.Ref
		field, typ string
	}{
		{drift.Ref{Path: upstreamExec, Name: "TransactionExecution"}, "result", "ExecuteResult"},
		{drift.Ref{Path: upstreamCommit, Name: "ExecuteResult"}, "finalize", "FinalizeResult"},
		{drift.Ref{Path: upstreamCommit, Name: "FinalizeResult"}, "result", "TransactionResult"},
	} {
		if got := fieldType(step.ref, step.field); got != step.typ {
			t.Errorf("%s: member %q has type %q, Outcome expects %s", step.ref, step.field, got, step.typ)
		}
	}
	nAttr := regexp.MustCompile(`#\[n\(\d+\)\]\s*`)
	payloads := map[string]string{}
	for _, f := range item(drift.Ref{Path: upstreamCommit, Name: "TransactionResult"}).Fields {
		payloads[f.JSONName] = nAttr.ReplaceAllString(f.Type, "")
	}
	want := map[string]string{"Accept": "(SubstateDiff)", "AcceptFeeRejectRest": "(SubstateDiff, RejectReason)", "Reject": "(RejectReason)"}
	if !reflect.DeepEqual(payloads, want) {
		t.Errorf("%s: TransactionResult variants are %v, Outcome reads %v", upstreamCommit, payloads, want)
	}
	for _, name := range []string{"TransactionResult", "RejectReason"} {
		if sd := item(drift.Ref{Path: upstreamCommit, Name: name}).Serde; sd.Tag != "" || sd.Untagged || sd.Transparent {
			t.Errorf("%s: %s is no longer externally tagged (%+v)", upstreamCommit, name, sd)
		}
	}
	if got := strs(upstreamDecision, `TransactionResult::Accept\(_\) \| TransactionResult::(AcceptFeeRejectRest)\(_, _\) => Decision::Commit`); len(got) != 1 {
		t.Errorf("%s: Decision::from(&TransactionResult) no longer maps AcceptFeeRejectRest to Commit; review FinalDecision's and Outcome's docs", upstreamDecision)
	}

	// get_consensus_status's state_versions: the global shard 0, then the
	// shard group (GetConsensusStatusResponse.StateVersions).
	if len(strs(upstreamHandlers, `\.map\(\|sv\| sv\.(convert_to_map)\(committee_info\.shard_group\(\)\)\)`)) != 1 ||
		len(strs(upstreamVersions, `let shard = if (i == 0) \{`)) != 1 || len(strs(upstreamVersions, `^\s*(Shard::global\(\))$`)) != 1 {
		t.Errorf("%s / %s: the state_versions layout changed; review GetConsensusStatusResponse.StateVersions", upstreamHandlers, upstreamVersions)
	}

	// get_state answers code 100 when the record holds no value, not from
	// its destroyed marker (CodeSubstateDown), and get_substate reports Down
	// from that marker (SubstateDown).
	if len(strs(upstreamHandlers, `let Some\(substate\) = state\.(into_substate)\(\) else \{`)) != 1 ||
		len(strs(upstreamRecord, `Some\(Substate::new\(self\.version, self\.(substate_value)\?\)\)`)) != 1 ||
		len(strs(upstreamHandlers, `Some\(substate\) if substate\.(is_destroyed)\(\) =>`)) != 1 {
		t.Errorf("%s: get_state's or get_substate's test of a substate changed; review CodeSubstateDown and GetState", upstreamHandlers)
	}
}

// TestUpstreamFingerprintsRecorded checks, without the upstream source, that
// every marked type has a recorded fingerprint.
func TestUpstreamFingerprintsRecorded(t *testing.T) {
	drift.CheckFingerprintFile(t, ".")
}

func consensusStates() []string {
	return []string{
		string(ConsensusInitialising), string(ConsensusIdle), string(ConsensusCheckSync),
		string(ConsensusSyncing), string(ConsensusPresyncing), string(ConsensusRunning),
		string(ConsensusSleeping), string(ConsensusShutdown),
	}
}

func substateValueKinds() []string {
	out := []string{
		string(ValueComponent), string(ValueResource), string(ValueVault), string(ValueNonFungible),
		string(ValueClaimedOutputTombstone), string(ValueTransactionReceipt), string(ValueTemplate),
		string(ValueValidatorFeePool), string(ValueUtxo), string(ValueConfidentialOutput),
	}
	sort.Strings(out)
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
