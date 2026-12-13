package walletd

import (
	"regexp"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/drift"
)

// serverRS is the walletd JSON-RPC dispatch table.
const serverRS = "applications/tari_walletd/src/server.rs"

// dispatchLineRE matches the lines of the dispatch table that name a method
// or a namespace: `Some(("accounts", method)) =>` opens a namespace,
// `Some(("wallet", "get_info")) =>` names a whole method, and `"get" =>` names
// a method of the open namespace.
const dispatchLineRE = `^\s*(Some\(\("[a-z_]+", (?:method|"[a-z_]+")\)\)|"[a-z_]+") =>`

var (
	namespaceRE  = regexp.MustCompile(`^Some\(\("([a-z_]+)", method\)\)$`)
	fullMethodRE = regexp.MustCompile(`^Some\(\("([a-z_]+)", "([a-z_]+)"\)\)$`)
	methodRE     = regexp.MustCompile(`^"([a-z_]+)"$`)
)

// upstreamMethods folds the dispatch table's lines into method names.
func upstreamMethods(t *testing.T, lines []string) []string {
	t.Helper()
	var out []string
	namespace := ""
	for _, line := range lines {
		switch {
		case namespaceRE.MatchString(line):
			namespace = namespaceRE.FindStringSubmatch(line)[1]
		case fullMethodRE.MatchString(line):
			m := fullMethodRE.FindStringSubmatch(line)
			out = append(out, m[1]+"."+m[2])
		case methodRE.MatchString(line):
			if namespace == "" {
				t.Fatalf("dispatch entry %s outside a namespace", line)
			}
			out = append(out, namespace+"."+methodRE.FindStringSubmatch(line)[1])
		default:
			t.Fatalf("unrecognised dispatch line %q", line)
		}
	}
	return out
}

// TestUpstreamDrift compares this package with a tari-ootle checkout named by
// OOTLE_UPSTREAM_SRC (run scripts/check-ootle-drift.sh): every type with an
// Upstream marker, and the method table against the daemon's dispatch table.
func TestUpstreamDrift(t *testing.T) {
	src := drift.Source(t)
	drift.CheckPackage(t, src, ".")

	lines, err := drift.NewUpstream(src).Strings(serverRS, dispatchLineRE)
	if err != nil {
		t.Fatal(err)
	}
	want := upstreamMethods(t, lines)
	if len(want) == 0 {
		t.Fatalf("found no methods in %s; the dispatch table moved or changed shape", serverRS)
	}
	var have []string
	for _, mi := range Methods() {
		have = append(have, mi.Name)
	}
	for _, d := range drift.CompareSets("method", have, want) {
		t.Error(d)
	}
	if len(have) != len(want) {
		t.Errorf("this library lists %d methods, upstream dispatches %d", len(have), len(want))
	}
}

// TestUpstreamFingerprintsRecorded checks, without a tari-ootle checkout, that
// the recorded fingerprints cover exactly the marked types.
func TestUpstreamFingerprintsRecorded(t *testing.T) {
	drift.CheckFingerprintFile(t, ".")
}
