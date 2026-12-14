package validatornode

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/drift"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/rustsrc"
)

const (
	upstreamServer   = "applications/tari_validator_node/src/json_rpc/server.rs"
	upstreamHandlers = "applications/tari_validator_node/src/json_rpc/handlers.rs"
	upstreamBoot     = "applications/tari_validator_node/src/bootstrap.rs"
	upstreamProtoVer = "networking/swarm/src/protocol_version.rs"
	upstreamErrors   = "applications/tari_validator_node/src/json_rpc/jrpc_errors.rs"
	upstreamMempool  = "applications/tari_validator_node/src/p2p/services/mempool/service.rs"
	upstreamMempErr  = "applications/tari_validator_node/src/p2p/services/mempool/error.rs"
	upstreamState    = "crates/consensus/src/hotstuff/state_machine/state.rs"
	upstreamSubstate = "crates/engine_types/src/substate.rs"
	upstreamDecision = "crates/consensus_types/src/decision.rs"
	upstreamPreshard = "crates/common_types/src/num_preshards.rs"
	upstreamCommit   = "crates/engine_types/src/commit_result.rs"
	upstreamExec     = "crates/storage/src/consensus_models/transaction_execution.rs"
	upstreamVersions = "crates/common_types/src/shard_state_versions.rs"
	upstreamRecord   = "crates/storage/src/consensus_models/substate.rs"
)

// upstreamDeps is the upstream code outside the marked definitions that
// decides the JSON form of this package's types (see drift.Dep).
var upstreamDeps = []drift.Dep{
	// Fixed-length hex (Hash32, keys) and hex (TransactionId,
	// SubstateAddress).
	{Ref: drift.Ref{Path: "crates/template_lib_types/src/serde_helpers.rs", Name: "mod:fixed_hex"}, Covers: []string{"crate::serde_helpers::fixed_hex"}},
	{Ref: drift.Ref{Path: "crates/template_lib_types/src/hex.rs", Name: "file:*"}},
	{Ref: drift.Ref{Path: "crates/ootle_serde/src/hex.rs", Name: "file:*"}, Covers: []string{"ootle_serde::hex"}},
	// BlockID: create_hash_type! makes BlockId a transparent ootle_serde::hex
	// newtype over a 32-byte FixedHash.
	{Ref: drift.Ref{Path: "crates/consensus_types/src/ids/block_id.rs", Name: "call:create_hash_type:BlockId"}},
	{Ref: drift.Ref{Path: "crates/consensus_types/src/ids/macros.rs", Name: "macro:create_hash_type"}},
	// DateTime parses time::PrimitiveDateTime's human-readable form, which
	// belongs to the time crate.
	{Ref: drift.Ref{Path: "Cargo.lock", Name: "crate:time"}},
	// submit_transaction's error mapping, on which submitOutcomeUnknown
	// rests: -32602 (its params) and 400 (a dry run) before the mempool,
	// -32600 only for the mempool's validation refusal, -32603 for any other
	// mempool error.
	{Ref: drift.Ref{Path: upstreamHandlers, Name: "fn:submit_transaction"}, Review: submitReview},
	// The crates the error classification rests on: axum-jrpc answers every
	// JSON-RPC call with HTTP 200 and raises -32700, -32600 and -32601
	// before dispatch (and -32600 for a malformed body); axum's extractors
	// and 2 MiB default body limit answer 413 and 415 before any handler
	// runs.
	{Ref: drift.Ref{Path: "Cargo.lock", Name: "crate:axum-jrpc"}, Review: transportReview},
	{Ref: drift.Ref{Path: "Cargo.lock", Name: "crate:axum"}, Review: transportReview},
	// get_identity's protocol_version, from which GetIdentityResponse.Network
	// reads the network: the swarm protocol version the node is started with
	// (format!("/tari/{}/0.0.1", config.network); the selection also holds
	// the other format! that names the network), the handler that answers
	// with it, and how upstream writes, parses and compares one.
	{Ref: drift.Ref{Path: upstreamBoot, Name: "call:format:network"}, Review: identityReview},
	{Ref: drift.Ref{Path: upstreamHandlers, Name: "fn:get_identity"}, Review: identityReview},
	{Ref: drift.Ref{Path: upstreamProtoVer, Name: "impl:Display:ProtocolVersion"}, Review: identityReview},
	{Ref: drift.Ref{Path: upstreamProtoVer, Name: "fn:parse_protocol_str"}, Review: identityReview},
	{Ref: drift.Ref{Path: upstreamProtoVer, Name: "impl:FromStr:Version"}, Review: identityReview},
	{Ref: drift.Ref{Path: upstreamProtoVer, Name: "fn:is_same_network"}, Review: identityReview},
	// What list_blocks answers: the handler picks the first block (FromID,
	// or the current epoch's leaf) and the RocksDB store lists the blocks
	// after it in the index of its locked block's epoch, which is not a
	// parent chain.
	{Ref: drift.Ref{Path: upstreamHandlers, Name: "fn:list_blocks"}, Review: listBlocksReview},
	{Ref: drift.Ref{Path: "crates/state_store_rocksdb/src/reader.rs", Name: "fn:blocks_get_parent_chain"}, Review: listBlocksReview},
}

// listBlocksReview is what a change to list_blocks asks the reviewer to
// check.
const listBlocksReview = "the ListBlocks and ListBlocksRequest.FromID docs in api.go and types.go (which block comes first, " +
	"which blocks follow it and in what order, what an empty list means, and the error codes)"

// identityReview is what a change to the protocol version code asks the
// reviewer to check.
const identityReview = "GetIdentityResponse.Network in identity.go, which reads the network from " +
	"protocol_version as the node writes and parses it, and says the node's swarm drops peers of another network"

// submitReview is what a change to submit_transaction asks the reviewer to
// check.
const submitReview = "submitOutcomeUnknown in errors.go, which treats -32700, -32600, -32601, -32602 and 400 " +
	"from submit_transaction as not submitted (each must still be raised only before the transaction reaches " +
	"the mempool, or for the mempool's validation refusal)"

// transportReview is what a new axum or axum-jrpc version asks the reviewer
// to check.
const transportReview = "nodeCode, refusedBeforeForwarding, submitOutcomeUnknown and the Code* docs in errors.go " +
	"(which codes and statuses are raised before the handler runs, and that every node answer is HTTP 200)"

// TestUpstreamDrift compares this package with the tari-ootle checkout named
// by OOTLE_UPSTREAM_SRC (skipped when it is not set; run
// scripts/check-ootle-drift.sh): every marked type, the method table against
// the node's dispatch table, the error mapping submit_transaction's
// classification rests on, and the codes, limits and names the client
// hard-codes.
func TestUpstreamDrift(t *testing.T) {
	src := drift.Source(t)
	drift.CheckPackage(t, src, ".", upstreamDeps...)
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

	// code reads an upstream file without its comments.
	code := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(src, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		out, err := stripRustComments(string(b))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return out
	}

	// The method table against every arm of the dispatch match, and each
	// arm calls the handler of the same name, so the handler a method's
	// documentation describes is the one it reaches.
	dispatched, problems, err := dispatchTable(code(upstreamServer))
	if err != nil {
		t.Fatalf("%s: %v", upstreamServer, err)
	}
	for _, p := range problems {
		t.Errorf("%s: %s", upstreamServer, p)
	}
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

	// submit_transaction's error mapping is fingerprinted as a Dep
	// (upstreamDeps), recorded with OOTLE_DRIFT_UPDATE=1 like the rest.
	// -32600 is chosen by is_transaction_validator_error, which selects only
	// the validation refusal.
	if body, err := rustFnBody(code(upstreamMempErr), "pub fn is_transaction_validator_error("); err != nil ||
		normaliseRust(body) != "matches!(self, MempoolError::TransactionValidationError(_))" {
		t.Errorf("%s: is_transaction_validator_error changed%s; review submitOutcomeUnknown, which treats the -32600 it selects as not submitted", upstreamMempErr, because(err))
	}
	// Where the mempool raises the validation refusal, and what it does
	// before and after it, is fingerprinted by TestUpstreamDriftSubmitPath
	// (submitPathCode).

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

// TestUpstreamDepsTransport (R2-DRIFT-4): the crates that the classification
// of refusals as pre-submit rests on are fingerprinted with a review note, so
// a new version fails the drift check until that classification has been
// reviewed against it.
func TestUpstreamDepsTransport(t *testing.T) {
	for _, crate := range []string{"axum-jrpc", "axum"} {
		found := false
		for _, d := range upstreamDeps {
			if d.Ref == (drift.Ref{Path: "Cargo.lock", Name: "crate:" + crate}) && d.Review != "" {
				found = true
			}
		}
		if !found {
			t.Errorf("upstreamDeps does not fingerprint the %s crate with a review note", crate)
		}
	}
}

// TestUpstreamDepsSubmit checks submit_transaction's error mapping, on which
// submitOutcomeUnknown rests, is a Dep whose fingerprint is recorded in
// testdata (so OOTLE_DRIFT_UPDATE=1, after a review, is the only way to
// accept a change to it) and whose drift message names that review.
func TestUpstreamDepsSubmit(t *testing.T) {
	ref := drift.Ref{Path: upstreamHandlers, Name: "fn:submit_transaction"}
	found := false
	for _, d := range upstreamDeps {
		if d.Ref == ref && strings.Contains(d.Review, "submitOutcomeUnknown") {
			found = true
		}
	}
	if !found {
		t.Errorf("upstreamDeps does not fingerprint %s#%s with a review of submitOutcomeUnknown", ref.Path, ref.Name)
	}
	recorded, err := os.ReadFile(filepath.Join("testdata", "upstream-fingerprints.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains("\n"+string(recorded), "\n"+ref.Path+"#"+ref.Name+" ") {
		t.Errorf("testdata/upstream-fingerprints.txt records no fingerprint for %s#%s", ref.Path, ref.Name)
	}
}

// because returns ": " and err's text, or "" for a nil err.
func because(err error) string {
	if err == nil {
		return ""
	}
	return ": " + err.Error()
}

// normaliseRust collapses every run of whitespace to one space.
func normaliseRust(s string) string { return strings.Join(strings.Fields(s), " ") }

// rustFnBody returns the body, without its braces, of the one function in
// comment-free Rust code whose declaration starts with sig, which must end
// with the parameter list's "(".
func rustFnBody(src, sig string) (string, error) {
	if n := strings.Count(src, sig); n != 1 {
		return "", fmt.Errorf("found %q %d times", sig, n)
	}
	params := strings.Index(src, sig) + len(sig) - 1
	end, err := rustClose(src, params)
	if err != nil {
		return "", err
	}
	open, err := rustBodyStart(src, end+1)
	if err != nil {
		return "", fmt.Errorf("%q: %w", sig, err)
	}
	end, err = rustClose(src, open)
	if err != nil {
		return "", err
	}
	return src[open+1 : end], nil
}

// rustBodyStart returns the index of the brace opening the body of the item
// whose header continues at src[from:]. A brace inside brackets (an array
// length, [u8; { N }]) or inside generics (a const argument, Bytes<{ N }>)
// belongs to the header.
func rustBodyStart(src string, from int) (int, error) {
	depth, angles := 0, 0
	for i := from; i < len(src); i++ {
		if end, ok := rustLiteralEnd(src, i); ok {
			if end < 0 {
				return -1, fmt.Errorf("unterminated literal at offset %d", i)
			}
			i = end - 1
			continue
		}
		switch src[i] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case '<':
			if depth == 0 {
				angles++
			}
		case '>':
			if depth == 0 && src[i-1] != '-' && src[i-1] != '=' {
				angles--
			}
		case '{':
			if depth == 0 && angles <= 0 {
				return i, nil
			}
			end, err := rustClose(src, i)
			if err != nil {
				return -1, err
			}
			i = end
		case ';':
			if depth == 0 {
				return -1, errors.New("no body")
			}
		}
	}
	return -1, errors.New("no body")
}

var (
	// stringArmRE matches a match arm pattern of string literals.
	stringArmRE  = regexp.MustCompile(`^"[^"\\]*"(?:\s*\|\s*"[^"\\]*")*$`)
	armLiteralRE = regexp.MustCompile(`"([^"\\]*)"`)
	// handlerCallRE matches the expression of a dispatch arm that calls a
	// handler, alone or as the only expression of a block.
	handlerCallRE = regexp.MustCompile(`^(?:\{\s*)?handlers\.([A-Za-z0-9_]+)\(value\)\.await(?:\s*\})?$`)
	fallbackArmRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
)

// dispatchTable reads the node's dispatch match out of comment-free
// server.rs: the method names of every arm, whatever they look like and
// whatever the arm calls, and a problem for each arm that does not call the
// handler named like its method, and for each arm other than string arms and
// the final method_not_found fallback.
func dispatchTable(server string) (names, problems []string, err error) {
	const head = "match value.method.as_str() {"
	if n := strings.Count(server, head); n != 1 {
		return nil, nil, fmt.Errorf("found %q %d times; the dispatch table moved or changed shape", head, n)
	}
	open := strings.Index(server, head) + len(head) - 1
	end, err := rustClose(server, open)
	if err != nil {
		return nil, nil, err
	}
	arms, err := matchArms(server[open+1 : end])
	if err != nil {
		return nil, nil, err
	}
	for i, arm := range arms {
		pattern, body := strings.TrimSpace(arm.pattern), normaliseRust(arm.body)
		switch {
		case stringArmRE.MatchString(pattern):
			call := handlerCallRE.FindStringSubmatch(body)
			for _, m := range armLiteralRE.FindAllStringSubmatch(pattern, -1) {
				names = append(names, m[1])
				switch {
				case call == nil:
					problems = append(problems, fmt.Sprintf("upstream dispatches %q to %q, not to handlers.%s(value); review the method", m[1], body, m[1]))
				case call[1] != m[1]:
					problems = append(problems, fmt.Sprintf("upstream dispatches %q to handler %s", m[1], call[1]))
				}
			}
		case i == len(arms)-1 && fallbackArmRE.MatchString(pattern) && strings.Contains(body, "method_not_found("):
			// Any other name: CodeMethodNotFound.
		default:
			problems = append(problems, fmt.Sprintf("unrecognised dispatch arm %q => %q", pattern, body))
		}
	}
	return names, problems, nil
}

// matchArm is one arm of a match expression.
type matchArm struct{ pattern, body string }

// matchArms splits the inside of a comment-free match block into its arms.
func matchArms(block string) ([]matchArm, error) {
	var arms []matchArm
	start, bodyStart, pattern := 0, -1, ""
	for i := 0; i < len(block); i++ {
		if end, ok := rustLiteralEnd(block, i); ok {
			if end < 0 {
				return nil, errors.New("unterminated literal")
			}
			i = end - 1
			continue
		}
		switch c := block[i]; {
		case c == '(' || c == '[' || c == '{':
			end, err := rustClose(block, i)
			if err != nil {
				return nil, err
			}
			blockArm := c == '{' && bodyStart >= 0 && strings.TrimSpace(block[bodyStart:i]) == ""
			i = end
			if blockArm {
				// A block arm ends with its block; a comma may follow.
				arms = append(arms, matchArm{pattern, block[bodyStart : end+1]})
				start, bodyStart = end+1, -1
			}
		case c == '=' && bodyStart < 0 && strings.HasPrefix(block[i:], "=>"):
			pattern, bodyStart = block[start:i], i+2
			i++
		case c == ',':
			if bodyStart >= 0 {
				arms = append(arms, matchArm{pattern, block[bodyStart:i]})
				bodyStart = -1
			} else if p := strings.TrimSpace(block[start:i]); p != "" {
				return nil, fmt.Errorf("match arm %q has no =>", p)
			}
			start = i + 1
		}
	}
	if bodyStart >= 0 {
		arms = append(arms, matchArm{pattern, block[bodyStart:]})
	} else if p := strings.TrimSpace(block[start:]); p != "" {
		return nil, fmt.Errorf("match arm %q has no =>", p)
	}
	return arms, nil
}

// stripRustComments returns src with every comment replaced by a space,
// keeping string and character literals as they are.
func stripRustComments(src string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(src); {
		if end, ok := rustLiteralEnd(src, i); ok {
			if end < 0 {
				return "", fmt.Errorf("unterminated literal at offset %d", i)
			}
			b.WriteString(src[i:end])
			i = end
			continue
		}
		switch {
		case strings.HasPrefix(src[i:], "//"):
			if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
				i += j
			} else {
				i = len(src)
			}
			b.WriteByte(' ')
		case strings.HasPrefix(src[i:], "/*"):
			// Block comments nest.
			depth, j := 0, i
			for j < len(src) {
				switch {
				case strings.HasPrefix(src[j:], "/*"):
					depth, j = depth+1, j+2
				case strings.HasPrefix(src[j:], "*/"):
					depth, j = depth-1, j+2
				default:
					j++
				}
				if depth == 0 {
					break
				}
			}
			if depth != 0 {
				return "", fmt.Errorf("unterminated block comment at offset %d", i)
			}
			b.WriteByte(' ')
			i = j
		default:
			b.WriteByte(src[i])
			i++
		}
	}
	return b.String(), nil
}

// rustClose returns the index of the bracket closing the one at open in
// comment-free Rust code, skipping literals and nested brackets of every kind.
func rustClose(s string, open int) (int, error) {
	depth := 0
	for i := open; i < len(s); i++ {
		if end, ok := rustLiteralEnd(s, i); ok {
			if end < 0 {
				return -1, fmt.Errorf("unterminated literal at offset %d", i)
			}
			i = end - 1
			continue
		}
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
			if depth == 0 {
				return i, nil
			}
		}
	}
	return -1, fmt.Errorf("bracket at offset %d is not closed", open)
}

// rustLiteralEnd reports whether a string, raw string, byte string or
// character literal starts at i, and where it ends (-1: it does not). A
// lifetime ('a) is not a literal.
func rustLiteralEnd(s string, i int) (int, bool) {
	identBefore := i > 0 && (s[i-1] == '_' || s[i-1] >= 'a' && s[i-1] <= 'z' || s[i-1] >= 'A' && s[i-1] <= 'Z' || s[i-1] >= '0' && s[i-1] <= '9')
	j := i
	if !identBefore && strings.HasPrefix(s[j:], "b") && j+1 < len(s) && (s[j+1] == '"' || s[j+1] == '\'' || s[j+1] == 'r') {
		j++
	}
	switch {
	case !identBefore && s[j] == 'r' && j+1 < len(s) && (s[j+1] == '"' || s[j+1] == '#'):
		k := j + 1
		for k < len(s) && s[k] == '#' {
			k++
		}
		if k >= len(s) || s[k] != '"' {
			return 0, false // a raw identifier
		}
		closing := "\"" + strings.Repeat("#", k-j-1)
		end := strings.Index(s[k+1:], closing)
		if end < 0 {
			return -1, true
		}
		return k + 1 + end + len(closing), true
	case s[j] == '"':
		for k := j + 1; k < len(s); k++ {
			switch s[k] {
			case '\\':
				k++
			case '"':
				return k + 1, true
			}
		}
		return -1, true
	case s[j] == '\'':
		if j+1 < len(s) && s[j+1] == '\\' {
			if end := strings.IndexByte(s[j+2:], '\''); end >= 0 {
				return j + 2 + end + 1, true
			}
			return -1, true
		}
		_, n := utf8.DecodeRuneInString(s[j+1:])
		if j+1+n < len(s) && s[j+1+n] == '\'' {
			return j + 1 + n + 1, true
		}
		return 0, false // a lifetime
	}
	return 0, false
}

// TestDispatchTable checks dispatchTable reports every way a method can be
// added to the dispatch match, not only the one-line arms of today.
func TestDispatchTable(t *testing.T) {
	const pre = "async fn handler(value: JsonRpcExtractor) {\n    let result = match value.method.as_str() {\n"
	const post = "        method => Ok(value.method_not_found(method)),\n    };\n}\n"
	for _, tt := range []struct {
		name     string
		arms     string
		names    []string
		problems int
	}{
		{"one-line arms", `"get_identity" => handlers.get_identity(value).await,
        // "get_transaction_status" => handlers.get_transaction_status(value).await,
        /* "get_old" => handlers.get_old(value).await, */
        "get_x" => handlers.get_x(value).await, // "// not a comment" in one
`, []string{"get_identity", "get_x"}, 0},
		{"digits and capitals", `"get_state_v2" => handlers.get_state_v2(value).await,
        "getState" => handlers.getState(value).await,
`, []string{"get_state_v2", "getState"}, 0},
		{"alias of another handler", `"get_state_v2" => handlers.get_state(value).await,
`, []string{"get_state_v2"}, 1},
		{"block arm", `"get_substate_transaction_inclusion_proof" => {
            handlers.get_substate_transaction_inclusion_proof(value).await
        },
        "get_y" => { handlers.get_y(value).await }
`, []string{"get_substate_transaction_inclusion_proof", "get_y"}, 0},
		{"block arm doing more", `"get_z" => {
            let v = value;
            handlers.get_z(v).await
        },
`, []string{"get_z"}, 1},
		{"other receiver", `"get_fee_pool" => fee_handlers.get_fee_pool(value).await,
`, []string{"get_fee_pool"}, 1},
		{"or pattern", `"get_a" | "get_b" => handlers.get_a(value).await,
`, []string{"get_a", "get_b"}, 1},
		{"string with braces", `"get_c" => handlers.get_c(value).await.map_err(|e| anyhow!("{} }} {{", e)),
`, []string{"get_c"}, 1},
		{"guard", `m if m.starts_with("get_") => handlers.get(value).await,
`, nil, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src, err := stripRustComments(pre + "        " + tt.arms + post)
			if err != nil {
				t.Fatal(err)
			}
			names, problems, err := dispatchTable(src)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(names, tt.names) {
				t.Errorf("names = %q, want %q", names, tt.names)
			}
			if len(problems) != tt.problems {
				t.Errorf("problems = %q, want %d", problems, tt.problems)
			}
		})
	}
	src, _ := stripRustComments(pre + post[:strings.Index(post, "method")] + "_ => unreachable!(),\n    };\n}\n")
	if _, problems, err := dispatchTable(src); err != nil || len(problems) != 1 {
		t.Errorf("a wildcard fallback: problems %q, error %v", problems, err)
	}
}

// TestRustFnBody checks that rustFnBody finds a function's body whole,
// whatever its literals, comments and signature hold.
func TestRustFnBody(t *testing.T) {
	const fn = `impl X {
    pub async fn submit_transaction(&self, value: JsonRpcExtractor) -> JrpcResult {
        let s = "}{ // not a comment"; let c = '}'; let r = r#"{"#;
        /* } */ // }
        debug!(target: LOG_TARGET, "Transaction {} ({})", tx_id, f(1));
        self.mempool.submit_transaction(t).await.map_err(|e| JsonRpcErrorReason::InternalError)?;
        Ok(x)
    }
    pub async fn submit_transaction_two(&self) {}
}`
	src, err := stripRustComments(fn)
	if err != nil {
		t.Fatal(err)
	}
	body, err := rustFnBody(src, "pub async fn submit_transaction(")
	if err != nil {
		t.Fatal(err)
	}
	want := `let s = "}{ // not a comment"; let c = '}'; let r = r#"{"#; debug!(target: LOG_TARGET, "Transaction {} ({})", tx_id, f(1)); self.mempool.submit_transaction(t).await.map_err(|e| JsonRpcErrorReason::InternalError)?; Ok(x)`
	if got := normaliseRust(body); got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
	// R2-DRIFT-10: a brace in the return type (a const generic argument, an
	// array length) does not stand in for the body.
	for name, ret := range map[string]string{
		"const argument": "Result<Bytes<{ LEN }>, E>",
		"comparison":     "Small<{ N < 3 }>",
		"array length":   "[u8; { 2 * 16 }]",
	} {
		src, err := stripRustComments(strings.Replace(fn, "-> JrpcResult {", "-> "+ret+" {", 1))
		if err != nil {
			t.Fatal(err)
		}
		got, err := rustFnBody(src, "pub async fn submit_transaction(")
		if err != nil || normaliseRust(got) != want {
			t.Errorf("%s: body = %q, %v", name, got, err)
		}
	}
	if _, err := rustFnBody("fn submit_transaction(x: u8) -> u8;", "fn submit_transaction("); err == nil {
		t.Error("a declaration without a body was read")
	}
}

// TestUpstreamFingerprintsRecorded checks, without the upstream source, that
// every marked type has a recorded fingerprint.
func TestUpstreamFingerprintsRecorded(t *testing.T) {
	drift.CheckFingerprintFile(t, ".", upstreamDeps...)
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
