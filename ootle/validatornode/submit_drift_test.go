package validatornode

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/drift"
)

const (
	// upstreamMempoolHandle holds MempoolHandle, which hands a submission to
	// the mempool service and returns its answer.
	upstreamMempoolHandle = "applications/tari_validator_node/src/p2p/services/mempool/handle.rs"
	// submitFingerprintFile records the fingerprints of submitPathCode.
	submitFingerprintFile = "testdata/upstream-submit-fingerprints.txt"
)

// submitPathCode is the upstream code that submitOutcomeUnknown's reading of
// a submit_transaction error rests on, selected as drift.Ref selectors (see
// rustsrc.File.Select): the handler's mapping of mempool errors to codes; the
// mempool's error type, whose #[from] conversions decide which failures
// become TransactionValidationError, the only one answered with -32600; and
// every function a local submission passes through in the mempool service,
// from the request to the seen-id filter, validation, propagation and the
// hand-over to consensus. -32600 is read as "not submitted" only because the
// mempool raises TransactionValidationError solely from its validation of the
// transaction, before it propagates it or sends it anywhere. A function the
// path starts to call changes the fingerprint of its caller; a change to code
// outside this list that the path already calls is not seen, so keep it
// complete.
var submitPathCode = []drift.Ref{
	{Path: upstreamHandlers, Name: "fn:submit_transaction"},
	{Path: upstreamMempoolHandle, Name: "fn:submit_transaction"},
	{Path: upstreamMempErr, Name: "file:*"},
	{Path: upstreamMempool, Name: "fn:run"},
	{Path: upstreamMempool, Name: "fn:handle_request"},
	{Path: upstreamMempool, Name: "fn:handle"},
	{Path: upstreamMempool, Name: "fn:handle_new_transaction_from_local"},
	{Path: upstreamMempool, Name: "fn:transaction_exists"},
	{Path: upstreamMempool, Name: "fn:handle_new_transaction"},
	{Path: upstreamMempool, Name: "fn:notify_consensus"},
	{Path: upstreamMempool, Name: "fn:propagate"},
	{Path: upstreamMempool, Name: "impl:Gossip:MempoolGossip"},
}

// TestUpstreamDriftSubmitPath compares the fingerprints of submitPathCode in
// the tari-ootle checkout named by OOTLE_UPSTREAM_SRC (run
// scripts/check-ootle-drift.sh) with those recorded in submitFingerprintFile
// when submitOutcomeUnknown was last reviewed against it, so that any change
// to that code fails the check until it has been reviewed again. With
// OOTLE_DRIFT_UPDATE=1 it records them instead.
func TestUpstreamDriftSubmitPath(t *testing.T) {
	src := drift.Source(t)
	up := drift.NewUpstream(src)
	current := map[drift.Ref]string{}
	failed := false
	for _, ref := range submitPathCode {
		fp, err := up.Fingerprint(ref)
		if err != nil {
			t.Errorf("%s: %v; %s", ref, err, submitPathTodo)
			failed = true
			continue
		}
		current[ref] = fp
	}
	if os.Getenv(drift.EnvUpdate) == "1" {
		if failed {
			t.Fatalf("not recording %s: some of submitPathCode could not be read (see above)", submitFingerprintFile)
		}
		if err := writeSubmitFingerprints(submitFingerprintFile, current); err != nil {
			t.Fatal(err)
		}
		t.Logf("recorded %d fingerprints in %s", len(current), submitFingerprintFile)
		return
	}
	recorded, err := drift.ReadFingerprints(submitFingerprintFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range submitPathDiffs(current, recorded) {
		t.Error(d)
	}
}

// submitPathTodo is what a change to submitPathCode asks the reviewer to do.
const submitPathTodo = "check that CodeInvalidRequest (-32600) from submit_transaction still means the mempool " +
	"refused the transaction before propagating it or sending it anywhere (MempoolError::TransactionValidationError, " +
	"also reached through its #[from], raised only by the validation in handle_new_transaction, before any " +
	"propagate), that the other codes submitOutcomeUnknown reads as not submitted are still raised before the " +
	"mempool, and that ErrAmbiguousSubmit's account of a resend still holds; fix submitOutcomeUnknown and its " +
	"docs if not, keep submitPathCode complete, then run with " + drift.EnvUpdate + "=1"

// submitPathDiffs compares the current fingerprints of submitPathCode with the
// recorded ones, as messages for the reviewer.
func submitPathDiffs(current, recorded map[drift.Ref]string) []string {
	var out []string
	for _, ref := range submitPathCode {
		got, ok := current[ref]
		if !ok {
			continue // could not be read: already reported
		}
		want, ok := recorded[ref]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s has no recorded fingerprint in %s: %s", ref, submitFingerprintFile, submitPathTodo))
		case want != got:
			out = append(out, fmt.Sprintf("%s changed upstream since submitOutcomeUnknown was last reviewed against it: %s", ref, submitPathTodo))
		}
	}
	listed := map[drift.Ref]bool{}
	for _, ref := range submitPathCode {
		listed[ref] = true
	}
	var stale []string
	for ref := range recorded {
		if !listed[ref] {
			stale = append(stale, fmt.Sprintf("%s has a recorded fingerprint in %s but is no longer in submitPathCode; run with %s=1", ref, submitFingerprintFile, drift.EnvUpdate))
		}
	}
	sort.Strings(stale)
	return append(out, stale...)
}

// writeSubmitFingerprints writes submitFingerprintFile, sorted, in the form
// drift.ReadFingerprints reads.
func writeSubmitFingerprints(file string, fps map[drift.Ref]string) error {
	refs := make([]drift.Ref, 0, len(fps))
	for r := range fps {
		refs = append(refs, r)
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].String() < refs[j].String() })
	var b strings.Builder
	b.WriteString("# Fingerprints of the tari-ootle code that submitOutcomeUnknown's reading of submit_transaction\n")
	b.WriteString("# errors was reviewed against (submitPathCode): -32600 must mean only that the mempool refused the\n")
	b.WriteString("# transaction before propagating it.\n")
	b.WriteString("# Generated by the TestUpstreamDriftSubmitPath test with OOTLE_DRIFT_UPDATE=1; do not edit.\n")
	for _, r := range refs {
		fmt.Fprintf(&b, "%s %s\n", r, fps[r])
	}
	return os.WriteFile(file, []byte(b.String()), 0o644)
}

// TestSubmitPathFingerprintsRecorded checks, without a tari-ootle checkout,
// that submitFingerprintFile records a fingerprint for exactly submitPathCode.
func TestSubmitPathFingerprintsRecorded(t *testing.T) {
	recorded, err := drift.ReadFingerprints(submitFingerprintFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(recorded) == 0 {
		t.Fatalf("%s records nothing; run scripts/check-ootle-drift.sh with %s=1", submitFingerprintFile, drift.EnvUpdate)
	}
	current := map[drift.Ref]string{}
	for _, ref := range submitPathCode {
		if fp, ok := recorded[ref]; ok {
			current[ref] = fp
		} else {
			t.Errorf("%s has no recorded fingerprint in %s; run scripts/check-ootle-drift.sh with %s=1", ref, submitFingerprintFile, drift.EnvUpdate)
		}
	}
	for _, d := range submitPathDiffs(current, recorded) {
		t.Error(d)
	}
}

// TestSubmitPathDiffs checks that a changed, missing or no longer listed
// fingerprint is reported, and that matching ones are not.
func TestSubmitPathDiffs(t *testing.T) {
	recorded := map[drift.Ref]string{}
	for i, ref := range submitPathCode {
		recorded[ref] = fmt.Sprintf("%016x", i)
	}
	current := map[drift.Ref]string{}
	for ref, fp := range recorded {
		current[ref] = fp
	}
	if d := submitPathDiffs(current, recorded); len(d) != 0 {
		t.Fatalf("unchanged code reported: %q", d)
	}
	notify := drift.Ref{Path: upstreamMempool, Name: "fn:notify_consensus"}
	current[notify] = "changed"
	if d := submitPathDiffs(current, recorded); len(d) != 1 || !strings.Contains(d[0], "fn:notify_consensus changed upstream") {
		t.Errorf("a changed fingerprint: %q", d)
	}
	current[notify] = recorded[notify]
	delete(recorded, notify)
	recorded[drift.Ref{Path: upstreamMempool, Name: "fn:gone"}] = "0"
	if d := submitPathDiffs(current, recorded); len(d) != 2 || !strings.Contains(d[0], "no recorded fingerprint") || !strings.Contains(d[1], "no longer in submitPathCode") {
		t.Errorf("a missing and a stale fingerprint: %q", d)
	}
}
