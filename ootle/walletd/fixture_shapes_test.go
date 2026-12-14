package walletd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/drift"
)

// The golden round trips pin every member the Go types decode, and the drift
// check pins those types to upstream. Members the package keeps as raw JSON
// (transactions, certificates, substate values, dry-run results) are pinned
// by nothing else, so shapeChecks states, for each such value in the
// fixtures, the members its upstream type writes, in declaration order.
// TestGolden_FixtureShapes checks the fixtures against them offline, and
// TestGolden_FixtureShapesUpstream checks them against the Rust source.

// jnode is a parsed JSON value that keeps object members in order.
type jnode struct {
	kind byte // '{', '[', '"', 'n' (number), 'b' (bool), '0' (null)
	keys []string
	vals []*jnode // members (for '{') or elements (for '[')
}

func parseJSONNode(data []byte) (*jnode, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return parseJSONValue(dec)
}

func parseJSONValue(dec *json.Decoder) (*jnode, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch v := tok.(type) {
	case json.Delim:
		n := &jnode{kind: byte(v)}
		for dec.More() {
			if v == '{' {
				key, err := dec.Token()
				if err != nil {
					return nil, err
				}
				n.keys = append(n.keys, key.(string))
			}
			child, err := parseJSONValue(dec)
			if err != nil {
				return nil, err
			}
			n.vals = append(n.vals, child)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return n, nil
	case string:
		return &jnode{kind: '"'}, nil
	case json.Number:
		return &jnode{kind: 'n'}, nil
	case bool:
		return &jnode{kind: 'b'}, nil
	case nil:
		return &jnode{kind: '0'}, nil
	}
	return nil, fmt.Errorf("unexpected token %v", tok)
}

// match calls visit for every value at path below n. A segment names an
// object member; "*" is every element of an array; "**" is n itself and
// every value below it, at any depth.
func (n *jnode) match(path []string, visit func(*jnode)) {
	if len(path) == 0 {
		visit(n)
		return
	}
	switch seg := path[0]; seg {
	case "*":
		if n.kind == '[' {
			for _, v := range n.vals {
				v.match(path[1:], visit)
			}
		}
	case "**":
		n.match(path[1:], visit)
		for _, v := range n.vals {
			v.match(path, visit)
		}
	default:
		if n.kind == '{' {
			if i := slices.Index(n.keys, seg); i >= 0 {
				n.vals[i].match(path[1:], visit)
			}
		}
	}
}

type shapeCheck struct {
	// fixtures is a glob below testdata/golden, without ".json".
	fixtures string
	// path selects values (see jnode.match).
	path string
	// ref is the upstream type whose serde members are members.
	ref drift.Ref
	// members are the object members, in order; nil when kind is set.
	members []string
	// kind, if not 0, is the JSON kind every selected value must have.
	kind byte
	// optional allows the path to select nothing.
	optional bool
}

const (
	prunedRS    = "crates/transaction/src/v1/pruned.rs"
	unsignedRS  = "crates/transaction/src/v1/unsigned.rs"
	commitRS    = "crates/engine_types/src/commit_result.rs"
	componentRS = "crates/engine_types/src/component.rs"
)

var (
	prunedUnsignedMembers = []string{"network", "fee_instructions", "instructions", "inputs", "min_epoch", "max_epoch",
		"main_signer", "dry_run", "blob_hashes", "blob_sizes", "nonce"}
	unsignedMembers = []string{"network", "fee_instructions", "instructions", "inputs", "min_epoch", "max_epoch",
		"main_signer", "dry_run", "blobs", "nonce"}
	executeResultMembers  = []string{"finalize", "execution_time", "execute_epoch", "wasm_execution_points", "native_execution_points"}
	finalizeResultMembers = []string{"transaction_hash", "events", "logs", "result", "fee_receipt", "total_fees_required"}
)

// prunedChecks are the checks of a PrunedTransaction at prefix in fixture.
func prunedChecks(fixture, prefix string) []shapeCheck {
	return []shapeCheck{
		{fixtures: fixture, path: prefix + ".V1", ref: drift.Ref{Path: prunedRS, Name: "PrunedTransactionV1"},
			members: []string{"body", "seal_signature"}},
		{fixtures: fixture, path: prefix + ".V1.seal_signature", ref: drift.Ref{Path: "crates/transaction/src/v1/signature.rs", Name: "TransactionSealSignature"},
			members: []string{"public_key", "signature"}},
		{fixtures: fixture, path: prefix + ".V1.body", ref: drift.Ref{Path: prunedRS, Name: "PrunedUnsealedTransactionV1"},
			members: []string{"transaction", "signatures"}},
		{fixtures: fixture, path: prefix + ".V1.body.transaction", ref: drift.Ref{Path: prunedRS, Name: "PrunedUnsignedTransactionV1"},
			members: prunedUnsignedMembers},
		// A plain u64 with no str_number: the daemon writes a number and
		// would refuse a string.
		{fixtures: fixture, path: prefix + ".V1.body.transaction.nonce", kind: 'n'},
	}
}

func unsignedChecks(fixture string) []shapeCheck {
	return []shapeCheck{
		{fixtures: fixture, path: "transaction.V1", ref: drift.Ref{Path: unsignedRS, Name: "UnsignedTransactionV1"},
			members: unsignedMembers},
		// The daemon also reads a string (str_number), but serializes a
		// number, so a Rust client sends one.
		{fixtures: fixture, path: "transaction.V1.nonce", kind: 'n'},
	}
}

func shapeChecks() []shapeCheck {
	var checks []shapeCheck
	checks = append(checks, prunedChecks("responses/transactions.get", "transaction")...)
	checks = append(checks, prunedChecks("responses/transactions.list", "transactions.*.transaction")...)
	checks = append(checks, unsignedChecks("requests/transactions.submit")...)
	checks = append(checks, unsignedChecks("requests/transactions.submit_dry_run")...)
	checks = append(checks, []shapeCheck{
		// Every substate value in every fixture.
		{fixtures: "*/*", path: "**.Vault", ref: drift.Ref{Path: "crates/engine_types/src/vault.rs", Name: "Vault"},
			members: []string{"resource_container", "freeze_flags"}},
		{fixtures: "*/*", path: "**.Vault.freeze_flags", kind: 'n'}, // VaultFreezeFlags: serde(transparent) u8
		{fixtures: "*/*", path: "**.Component.header", ref: drift.Ref{Path: componentRS, Name: "ComponentHeader"},
			members: []string{"template_address", "owner_rule", "access_rules", "entity_id", "upgrade_rule", "rules_updater"}},
		{fixtures: "*/*", path: "**.events.*", ref: drift.Ref{Path: "crates/engine_types/src/events.rs", Name: "Event"},
			members: []string{"substate_id", "template_address", "topic", "payload"}},
		{fixtures: "*/*", path: "**.logs.*", ref: drift.Ref{Path: "crates/engine_types/src/logs.rs", Name: "LogEntry"},
			members: []string{"message", "level"}},

		{fixtures: "responses/substates.get", path: "substate_from_remote.substate.Component", ref: drift.Ref{Path: componentRS, Name: "Component"},
			members: []string{"header", "body"}},
		{fixtures: "responses/substates.get", path: "substate_from_remote.substate.Component.header.access_rules",
			ref:     drift.Ref{Path: "crates/template_lib_types/src/access_rules.rs", Name: "ComponentAccessRules"},
			members: []string{"method_access", "default"}},
		{fixtures: "responses/substates.get", path: "substate_from_remote.substate.Component.body", ref: drift.Ref{Path: componentRS, Name: "ComponentBody"},
			members: []string{"state"}},

		{fixtures: "responses/transactions.list", path: "transactions.*.qcs.*",
			ref:     drift.Ref{Path: "crates/consensus_types/src/certificates/proposal_certificate.rs", Name: "ProposalCertificate"},
			members: []string{"height", "header_hash", "parent_id", "epoch", "shard_group", "signatures", "decision"}, optional: true},

		{fixtures: "responses/accounts.stealth_transfer", path: "dry_run_result", ref: drift.Ref{Path: commitRS, Name: "ExecuteResult"},
			members: executeResultMembers},
		{fixtures: "responses/accounts.stealth_transfer", path: "dry_run_result.finalize", ref: drift.Ref{Path: commitRS, Name: "FinalizeResult"},
			members: finalizeResultMembers},
	}...)
	return checks
}

// TestGolden_FixtureShapes checks the raw values in the fixtures against
// shapeChecks.
func TestGolden_FixtureShapes(t *testing.T) {
	for _, sc := range shapeChecks() {
		files, err := filepath.Glob(filepath.Join("testdata", "golden", filepath.FromSlash(sc.fixtures)+".json"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: no fixtures (%v)", sc.fixtures, err)
		}
		found := 0
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			root, err := parseJSONNode(data)
			if err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			root.match(strings.Split(sc.path, "."), func(n *jnode) {
				found++
				switch {
				case sc.kind != 0 && n.kind != sc.kind:
					t.Errorf("%s: %s is a JSON %q, want %q", file, sc.path, n.kind, sc.kind)
				case sc.kind == 0 && n.kind != '{':
					t.Errorf("%s: %s is not an object", file, sc.path)
				case sc.kind == 0 && !slices.Equal(n.keys, sc.members):
					t.Errorf("%s: %s has members %q, want %q (%s)", file, sc.path, n.keys, sc.members, sc.ref)
				}
			})
		}
		if found == 0 && !sc.optional {
			t.Errorf("%s: %s selects nothing", sc.fixtures, sc.path)
		}
	}
}

// TestGolden_FixtureShapesUpstream checks shapeChecks against a tari-ootle
// checkout named by OOTLE_UPSTREAM_SRC.
func TestGolden_FixtureShapesUpstream(t *testing.T) {
	up := drift.NewUpstream(drift.Source(t))
	for _, sc := range shapeChecks() {
		if sc.ref == (drift.Ref{}) {
			continue
		}
		it, err := up.Item(sc.ref)
		if err != nil {
			t.Error(err)
			continue
		}
		if got := it.JSONNames(); !slices.Equal(got, sc.members) {
			t.Errorf("%s writes %q; shapeChecks says %q", sc.ref, got, sc.members)
		}
	}
}

// TestGolden_StealthTransferDryRunResult: the dry run result of the
// accounts.stealth_transfer fixture is a complete ExecuteResult for its
// transaction.
func TestGolden_StealthTransferDryRunResult(t *testing.T) {
	var resp StealthTransferResponse
	if err := json.Unmarshal(readGolden(t, "responses", MethodAccountsStealthTransfer), &resp); err != nil {
		t.Fatal(err)
	}
	var result ExecuteResult
	if err := json.Unmarshal(resp.DryRunResult, &result); err != nil {
		t.Fatal(err)
	}
	if result.Finalize.TransactionHash != Hash32(resp.TransactionID) {
		t.Errorf("dry run result is for %s", result.Finalize.TransactionHash)
	}
}
