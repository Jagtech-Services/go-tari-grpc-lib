package drift

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// repoRoot is the repository root, relative to this package.
const repoRoot = "../../.."

// readRepoFile returns a file of the repository, relative to its root.
func readRepoFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// squeeze collapses every run of whitespace to one space.
func squeeze(s string) string { return strings.Join(strings.Fields(s), " ") }

// TestRecordedFingerprintRules checks AGENTS.md and the README cover every
// recorded fingerprint file, not only upstream-fingerprints.txt, and say that
// OOTLE_DRIFT_UPDATE=1 rewrites them all.
func TestRecordedFingerprintRules(t *testing.T) {
	const pattern = "upstream-*fingerprints.txt"
	agents := squeeze(readRepoFile(t, "AGENTS.md"))
	if !strings.Contains(agents, "Don't hand-edit `ootle/**/testdata/"+pattern+"`") {
		t.Errorf("AGENTS.md does not forbid hand-editing ootle/**/testdata/%s", pattern)
	}
	if !strings.Contains(agents, "Don't keep an upstream fingerprint or digest anywhere else") {
		t.Error("AGENTS.md does not forbid keeping an upstream digest outside the recorded files")
	}
	readme := squeeze(readRepoFile(t, "README.md"))
	if !strings.Contains(readme, "This rewrites every `ootle/**/testdata/"+pattern+"`") {
		t.Errorf("README.md's drift steps do not say OOTLE_DRIFT_UPDATE=1 rewrites every %s", pattern)
	}
	// Every recorded file must be one the rules name.
	n := 0
	err := filepath.WalkDir(filepath.Join(repoRoot, "ootle"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Base(filepath.Dir(path)) != "testdata" ||
			!strings.Contains(d.Name(), "fingerprint") {
			return err
		}
		n++
		if ok, _ := filepath.Match(pattern, d.Name()); !ok {
			t.Errorf("%s is not named %s, so AGENTS.md's rule does not cover it", path, pattern)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Error("found no recorded fingerprint files under ootle/")
	}
}

// digestConstRE matches a Go constant or variable named for a digest or
// fingerprint and set to a hex string.
var digestConstRE = regexp.MustCompile(`(?i)\b\w*(?:digest|fingerprint)\w*\s*(?:string\s*)?=\s*"[0-9a-f]{8,}"`)

// TestNoHandRecordedDigests checks no Go file under ootle/ keeps an upstream
// digest in a constant: one there could only be updated by hand, without
// OOTLE_DRIFT_UPDATE=1 and the review it asks for.
func TestNoHandRecordedDigests(t *testing.T) {
	err := filepath.WalkDir(filepath.Join(repoRoot, "ootle"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range digestConstRE.FindAllString(string(b), -1) {
			t.Errorf("%s keeps a digest by hand (%s); record it as a drift.Dep instead", path, m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The samples are split so that this file does not match itself.
	for _, s := range []string{`const submitTransactionDigest = ` + `"f7913666274f69c3"`, `fooFingerprint string = ` + `"0123456789abcdef"`} {
		if !digestConstRE.MatchString(s) {
			t.Errorf("digestConstRE does not match %s", s)
		}
	}
}

// TestReadmeFeeIntentCommit checks the README never reads a fee-intent commit
// (OnlyFeeAccepted, AcceptFeeRejectRest) as proof that nothing was paid: the
// wallet daemon merges a native-XTR stealth transfer into the fee intent,
// payments included, and leaves the main intent empty.
func TestReadmeFeeIntentCommit(t *testing.T) {
	readme := squeeze(strings.ReplaceAll(readRepoFile(t, "README.md"), "//", " "))
	for _, want := range []string{
		"OnlyFeeAccepted does not prove that nothing was paid: the wallet puts a merged stealth transfer's payments in the fee intent, so read what it committed first",
		"a Commit can be a fee-intent commit, and the fee intent can hold the payment itself",
		"a `Commit` decision includes fee-intent commits (`OnlyFeeAccepted`), whose fee intent can hold the payment",
		"a fee-intent commit (`OnlyFeeAccepted`) is not a success, nor proof that nothing was paid",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md does not say %q", want)
		}
	}
	for _, stale := range []string{"fee-only", "nothing else was committed"} {
		if strings.Contains(readme, stale) {
			t.Errorf("README.md says %q again", stale)
		}
	}
}

// TestReadmeSendingSettlesRejected checks the README's sending example treats
// Rejected, like InvalidTransaction, as the wallet's record rather than a
// settled network outcome (see walletd.OutcomeRejected).
func TestReadmeSendingSettlesRejected(t *testing.T) {
	readme := readRepoFile(t, "README.md")
	start := strings.Index(readme, "### Sending (walletd)")
	if start < 0 {
		t.Fatal("README.md has no Sending (walletd) section")
	}
	section := readme[start:]
	if end := strings.Index(section[1:], "\n#"); end >= 0 {
		section = section[:end+1]
	}
	text := squeeze(strings.ReplaceAll(section, "//", " "))
	for _, want := range []string{
		"Rejected and InvalidTransaction are the wallet's record, not settled network outcomes: settle them before paying again",
		"A Rejected transfer can still commit until the network's epoch is more than 3 epochs past its max_epoch",
		"Only an indexer's Finalized Commit, or the network's epoch being more than 3 epochs past max_epoch without a commit (checked with a validator node), settles them",
		"the balance and output status never show that a transfer will not commit",
		"a replacement must spend the same inputs",
		"walletd.OutcomeRejected",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("README.md's sending example does not say %q", want)
		}
	}
	// max_epoch passing settles nothing: a shard group can still finalize a
	// COMMIT up to two epochs past it (TRANSACTION_EXPIRY_GRACE_EPOCHS).
	all := squeeze(readme)
	for _, stale := range []string{"max_epoch has passed", "max_epoch passing", "epoch is past the transaction's `max_epoch`", "epoch is past its max_epoch"} {
		if strings.Contains(all, stale) {
			t.Errorf("README.md says %q again", stale)
		}
	}
}
