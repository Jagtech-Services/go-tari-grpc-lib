package walletd

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/drift"
)

const (
	// serverRS holds the walletd JSON-RPC router, dispatch table and
	// ApplicationErrorCode.
	serverRS = "applications/tari_walletd/src/server.rs"
	// handlersDir holds the handler modules the dispatch table calls.
	handlersDir = "applications/tari_walletd/src/handlers"
	// handlerFingerprintFile records the fingerprints of the upstream
	// functions the method table, preSubmitCodes and finalizingMethods were
	// reviewed against.
	handlerFingerprintFile = "testdata/upstream-handler-fingerprints.txt"
)

// reviewedHelpers are the upstream functions, besides the handlers
// themselves, that decide which error code a submitting method answers with
// and when: the waits of the finalizing methods, the error helpers and their
// codes, account lookups that raise 404, the submission's error mapping, and
// the server's mapping of handler errors to JSON-RPC errors.
var reviewedHelpers = []drift.Ref{
	{Path: handlersDir + "/helpers.rs", Name: "wait_for_result"},
	{Path: handlersDir + "/helpers.rs", Name: "wait_for_result_unbounded"},
	{Path: handlersDir + "/helpers.rs", Name: "wait_for_result_and_account"},
	{Path: handlersDir + "/helpers.rs", Name: "wait_for_result_and_account_unbounded"},
	{Path: handlersDir + "/helpers.rs", Name: "get_account_with_inputs"},
	{Path: handlersDir + "/helpers.rs", Name: "get_account"},
	{Path: handlersDir + "/helpers.rs", Name: "get_account_or_default"},
	{Path: handlersDir + "/helpers.rs", Name: "invalid_params"},
	{Path: handlersDir + "/helpers.rs", Name: "application_error"},
	{Path: handlersDir + "/helpers.rs", Name: "still_pending"},
	{Path: handlersDir + "/helpers.rs", Name: "not_found"},
	{Path: handlersDir + "/helpers.rs", Name: "or_jrpc_not_found"},
	{Path: handlersDir + "/helpers.rs", Name: "invalid_request"},
	{Path: handlersDir + "/helpers.rs", Name: "unauthorized"},
	{Path: handlersDir + "/helpers.rs", Name: "transaction_rejected"},
	{Path: handlersDir + "/helpers.rs", Name: "faucet_already_claimed"},
	{Path: handlersDir + "/helpers.rs", Name: "faucet_empty"},
	{Path: handlersDir + "/helpers.rs", Name: "general_error"},
	{Path: handlersDir + "/transaction.rs", Name: "submit_inner"},
	{Path: handlersDir + "/transaction.rs", Name: "submit_inner_for_request"},
	{Path: handlersDir + "/transaction.rs", Name: "map_transaction_submission_error"},
	{Path: serverRS, Name: "call_handler_with_cookies"},
	{Path: serverRS, Name: "call_handler_any_response"},
	{Path: serverRS, Name: "resolve_handler_error"},
	{Path: serverRS, Name: "is_not_found"},
	{Path: serverRS, Name: "resolve_any_error"},
}

// Upstream files whose code decides the JSON form of this package's types.
const (
	substateRS      = "crates/engine_types/src/substate.rs"
	substateSerdeRS = "crates/engine_types/src/substate_serde.rs"
	utxoRS          = "crates/template_lib_types/src/substates/utxo.rs"
	borTagRS        = "crates/tari_bor/src/tag.rs"
	serdeHelpersRS  = "crates/template_lib_types/src/serde_helpers.rs"
	libHexRS        = "crates/template_lib_types/src/hex.rs"
	ootleHexRS      = "crates/ootle_serde/src/hex.rs"
	strNumberRS     = "crates/ootle_serde/src/str_number.rs"
	stringRS        = "crates/ootle_serde/src/string.rs"
	clientSerdeRS   = "clients/wallet_daemon_client/src/serialize.rs"
	feesRS          = "crates/engine_types/src/fees/mod.rs"
)

// upstreamDeps is the upstream code outside the marked definitions that
// decides the JSON form of this package's types (see drift.Dep).
var upstreamDeps = []drift.Dep{
	// SubstateId: its Display string, read with FromStr.
	{Ref: drift.Ref{Path: substateSerdeRS, Name: "impl:Serialize:SubstateId"}, Covers: []string{"SubstateId"}},
	{Ref: drift.Ref{Path: substateSerdeRS, Name: "impl:Deserialize:SubstateId"}, Covers: []string{"SubstateId"}},
	{Ref: drift.Ref{Path: substateRS, Name: "impl:Display:SubstateId"}},
	{Ref: drift.Ref{Path: substateRS, Name: "impl:FromStr:SubstateId"}},
	// UTXOAddress mirrors UtxoAddressContents because UtxoAddress derives
	// serde over BorTag<UtxoAddressContents, TAG>, whose serde is the bare
	// inner value.
	{Ref: drift.Ref{Path: utxoRS, Name: "UtxoAddress"}},
	{Ref: drift.Ref{Path: borTagRS, Name: "mod:serde_impl"}},
	// Fixed-length hex (Hash32, keys, UtxoId) and hex (TransactionId).
	{Ref: drift.Ref{Path: serdeHelpersRS, Name: "mod:fixed_hex"}, Covers: []string{"crate::serde_helpers::fixed_hex"}},
	{Ref: drift.Ref{Path: libHexRS, Name: "file:*"}},
	{Ref: drift.Ref{Path: ootleHexRS, Name: "file:*"}, Covers: []string{"ootle_serde::hex"}},
	// Request fields read from a number or a string.
	{Ref: drift.Ref{Path: strNumberRS, Name: "file:*"}, Covers: []string{"ootle_serde::str_number::deserialize", "ootle_serde::str_number::option::deserialize"}},
	{Ref: drift.Ref{Path: stringRS, Name: "file:*"}, Covers: []string{"ootle_serde::string::option::deserialize"}},
	{Ref: drift.Ref{Path: clientSerdeRS, Name: "fn:string_or_struct"}, Covers: []string{"string_or_struct"}},
	{Ref: drift.Ref{Path: clientSerdeRS, Name: "fn:opt_string_or_struct"}, Covers: []string{"opt_string_or_struct"}},
	{Ref: drift.Ref{Path: feesRS, Name: "fn:deserialize_breakdown"}, Covers: []string{"deserialize_breakdown"}},
}

// TestUpstreamDrift compares this package with a tari-ootle checkout named by
// OOTLE_UPSTREAM_SRC (run scripts/check-ootle-drift.sh): every type with an
// Upstream marker; the method table against the daemon's dispatch table; the
// JSON-RPC route and the error codes this package hard-codes; and the
// handlers and helpers that the method table (permissions, Submits),
// preSubmitCodes and finalizingMethods describe, by fingerprint, so that any
// change to them fails the check until someone has reviewed those tables.
func TestUpstreamDrift(t *testing.T) {
	src := drift.Source(t)
	drift.CheckPackage(t, src, ".", upstreamDeps...)
	up := drift.NewUpstream(src)
	rs := newRustSources(src)

	// The method table against the dispatch match.
	arms, problems, err := dispatchArms(rs)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
	var want []string
	for _, a := range arms {
		want = append(want, a.method)
	}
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

	strs := func(path, pattern string) []string {
		t.Helper()
		out, err := up.Strings(path, pattern)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	// The blinded-output limit StealthTransfer checks before sending
	// (maxBlindedOutputs): its value, and that the daemon still checks it
	// before spawning the build (the -32602 preSubmitCodes relies on) and in
	// the range proof the change output also counts toward.
	if v := strs("crates/engine_types/src/crypto/helpers.rs", `\bconst\s+MAX_LAZY_BP_AGG_FACTORS\s*:\s*\w+\s*=\s*([0-9_]+)\s*;`); len(v) != 1 || strings.ReplaceAll(v[0], "_", "") != strconv.Itoa(maxBlindedOutputs) {
		t.Errorf("MAX_LAZY_BP_AGG_FACTORS = %v upstream, maxBlindedOutputs = %d", v, maxBlindedOutputs)
	}
	for _, path := range []string{
		"crates/wallet/sdk/src/apis/stealth_transfer/params.rs",
		"crates/wallet/crypto/src/bullet_proof.rs",
	} {
		if len(strs(path, `>\s*(MAX_LAZY_BP_AGG_FACTORS)\b`)) == 0 {
			t.Errorf("%s no longer checks a count against MAX_LAZY_BP_AGG_FACTORS; review maxBlindedOutputs and preSubmitCodes", path)
		}
	}

	// The JSON-RPC route New defaults to.
	if routes := strs(serverRS, `\.route\("([^"]+)",\s*post\(handler\)\)`); !containsString(routes, "/json_rpc") {
		t.Errorf("%s no longer serves POST /json_rpc (routes with the JSON-RPC handler: %v)", serverRS, routes)
	}

	// The application error codes.
	it, err := up.Item(drift.Ref{Path: serverRS, Name: "ApplicationErrorCode"})
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, m := range regexp.MustCompile(`(\w+)\s*=\s*(-?\d+)`).FindAllStringSubmatch(it.Body, -1) {
		codes = append(codes, m[1]+"="+m[2])
	}
	for _, d := range drift.CompareSets("ApplicationErrorCode", []string{
		"NotFound=" + strconv.Itoa(CodeNotFound),
		"InvalidRequest=" + strconv.Itoa(CodeApplicationInvalidRequest),
		"Unauthorized=" + strconv.Itoa(CodeUnauthorized),
		"TransactionRejected=" + strconv.Itoa(CodeTransactionRejected),
		"FaucetAlreadyClaimed=" + strconv.Itoa(CodeFaucetAlreadyClaimed),
		"FaucetEmpty=" + strconv.Itoa(CodeFaucetEmpty),
		"TransactionPending=" + strconv.Itoa(CodeTransactionPending),
		"GeneralError=" + strconv.Itoa(CodeGeneralError),
	}, codes) {
		t.Error(d)
	}
	// Codes written as literals outside ApplicationErrorCode: only the dry
	// run's rejection.
	files, err := rs.dir(handlersDir)
	if err != nil {
		t.Fatal(err)
	}
	var literals []string
	for _, file := range append(files, serverRS) {
		text, err := rs.nonTest(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`ApplicationError\((\d+)\)`).FindAllStringSubmatch(text, -1) {
			literals = append(literals, path.Base(file)+": "+m[1])
		}
	}
	for _, d := range drift.CompareSets("ApplicationError literal", []string{"transaction.rs: " + strconv.Itoa(CodeDryRunRejected)}, literals) {
		t.Error(d)
	}

	checkHandlerFingerprints(t, rs, arms)

	// The golden fixtures' object shapes against the upstream structs they
	// were captured from (the script runs only TestUpstreamDrift*).
	t.Run("fixture shapes", TestGolden_FixtureShapesUpstream)
}

// TestUpstreamFingerprintsRecorded checks, without a tari-ootle checkout, that
// the recorded fingerprints cover exactly the marked types, and that the
// handler fingerprints cover every helper and one handler per method.
func TestUpstreamFingerprintsRecorded(t *testing.T) {
	drift.CheckFingerprintFile(t, ".", upstreamDeps...)

	recorded, err := drift.ReadFingerprints(handlerFingerprintFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range reviewedHelpers {
		if _, ok := recorded[h]; !ok {
			t.Errorf("%s has no recorded fingerprint in %s", h, handlerFingerprintFile)
		}
	}
	handlers := 0
	for r := range recorded {
		if strings.HasPrefix(r.Name, "handle_") {
			handlers++
		}
	}
	if handlers != len(Methods()) {
		t.Errorf("%s records %d handlers, the method table has %d methods", handlerFingerprintFile, handlers, len(Methods()))
	}
}

// checkHandlerFingerprints compares the fingerprints of every dispatched
// handler and of reviewedHelpers with handlerFingerprintFile, or records them
// with OOTLE_DRIFT_UPDATE=1.
func checkHandlerFingerprints(t *testing.T, rs *rustSources, arms []dispatchArm) {
	t.Helper()
	// What a change to each function asks the reviewer to look at.
	review := map[drift.Ref]string{}
	failed := false
	for _, a := range arms {
		file, err := rs.findFn(handlersDir, a.module, a.fn)
		if err != nil {
			t.Error(err)
			failed = true
			continue
		}
		ref := drift.Ref{Path: file, Name: a.fn}
		if prev, ok := review[ref]; ok {
			review[ref] = prev + ", " + a.method
		} else {
			review[ref] = "the handler of " + a.method
		}
	}
	for _, h := range reviewedHelpers {
		review[h] = "a helper of the submitting handlers"
	}
	current := map[drift.Ref]string{}
	for ref := range review {
		fp, err := rs.fnFingerprint(ref.Path, ref.Name)
		if err != nil {
			t.Error(err)
			failed = true
			continue
		}
		current[ref] = fp
	}
	if os.Getenv(drift.EnvUpdate) == "1" {
		if failed {
			t.Fatalf("not recording %s: some handlers or helpers could not be read (see above)", handlerFingerprintFile)
		}
		if err := writeHandlerFingerprints(handlerFingerprintFile, current); err != nil {
			t.Fatal(err)
		}
		t.Logf("recorded %d handler fingerprints in %s", len(current), handlerFingerprintFile)
		return
	}
	recorded, err := drift.ReadFingerprints(handlerFingerprintFile)
	if err != nil {
		t.Fatal(err)
	}
	const todo = "review MethodInfo.Permissions and Submits in methods.go, preSubmitCodes in errors.go and finalizingMethods in client.go against it, then run with " + drift.EnvUpdate + "=1"
	for ref, fp := range current {
		want, ok := recorded[ref]
		switch {
		case !ok:
			t.Errorf("%s (%s) has no recorded fingerprint: %s", ref, review[ref], todo)
		case want != fp:
			t.Errorf("%s (%s) changed upstream since it was last reviewed: %s", ref, review[ref], todo)
		}
	}
	for ref := range recorded {
		if _, ok := current[ref]; !ok {
			t.Errorf("%s has a recorded fingerprint but is no longer a handler or reviewed helper: %s", ref, todo)
		}
	}
}

// writeHandlerFingerprints writes handlerFingerprintFile, sorted, in the form
// drift.ReadFingerprints reads.
func writeHandlerFingerprints(file string, fps map[drift.Ref]string) error {
	refs := make([]drift.Ref, 0, len(fps))
	for r := range fps {
		refs = append(refs, r)
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].String() < refs[j].String() })
	var b strings.Builder
	b.WriteString("# Fingerprints of the tari-ootle walletd handlers and helpers that the method table,\n")
	b.WriteString("# preSubmitCodes and finalizingMethods were reviewed against.\n")
	b.WriteString("# Generated by the TestUpstreamDrift test with OOTLE_DRIFT_UPDATE=1; do not edit.\n")
	for _, r := range refs {
		fmt.Fprintf(&b, "%s %s\n", r, fps[r])
	}
	return os.WriteFile(file, []byte(b.String()), 0o644)
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// dispatchArm is one method of the daemon's dispatch match and the handler
// function its arm calls (module::fn).
type dispatchArm struct {
	method, module, fn string
}

var (
	// `Some(("accounts", method)) => match method {` opens a namespace.
	namespaceArmRE = regexp.MustCompile(`^Some\(\("([^"]+)",\s*method\)\)\s*=>\s*match method \{$`)
	// `Some(("wallet", "get_info")) =>` names a whole method.
	fullMethodArmRE = regexp.MustCompile(`^Some\(\("([^"]+)",\s*"([^"]+)"\)\)\s*=>`)
	// `"get" =>` or `"a" | "b" =>` names methods of the open namespace.
	methodArmRE = regexp.MustCompile(`^"[^"]+"(?:\s*\|\s*"[^"]+")*\s*=>`)
	// `_ =>` answers method-not-found.
	fallbackArmRE = regexp.MustCompile(`^_\s*=>`)
	literalRE     = regexp.MustCompile(`"([^"]+)"`)
	// A handler reference, `accounts::handle_transfer`.
	handlerRefRE = regexp.MustCompile(`\b([a-z_][a-z0-9_]*)::(handle_[a-z0-9_]+)\b`)
)

// dispatchArms reads the dispatch match of server.rs's fn handler: every
// method it dispatches, with the handler its arm calls. Every arm of the
// match must be one it recognises, so a method written in an unexpected form
// is reported as a problem instead of going unseen.
func dispatchArms(rs *rustSources) (arms []dispatchArm, problems []string, err error) {
	body, err := rs.fnText(serverRS, "handler")
	if err != nil {
		return nil, nil, err
	}
	type arm struct {
		methods []string
		text    string
	}
	var all []*arm
	var cur *arm
	namespace := ""
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.Contains(line, "=>") {
			if cur != nil {
				cur.text += "\n" + line
			}
			continue
		}
		switch {
		case namespaceArmRE.MatchString(line):
			namespace, cur = namespaceArmRE.FindStringSubmatch(line)[1], nil
		case fullMethodArmRE.MatchString(line):
			m := fullMethodArmRE.FindStringSubmatch(line)
			namespace = ""
			cur = &arm{methods: []string{m[1] + "." + m[2]}, text: line}
			all = append(all, cur)
		case methodArmRE.MatchString(line):
			if namespace == "" {
				problems = append(problems, fmt.Sprintf("%s: dispatch arm %q outside a namespace", serverRS, line))
				cur = nil
				continue
			}
			pattern := methodArmRE.FindString(line)
			cur = &arm{text: line}
			for _, m := range literalRE.FindAllStringSubmatch(pattern, -1) {
				cur.methods = append(cur.methods, namespace+"."+m[1])
			}
			all = append(all, cur)
		case fallbackArmRE.MatchString(line):
			cur = nil
		default:
			problems = append(problems, fmt.Sprintf("%s: unrecognised dispatch arm %q; read it and extend dispatchArms", serverRS, line))
			cur = nil
		}
	}
	for _, a := range all {
		refs := map[string][2]string{}
		for _, m := range handlerRefRE.FindAllStringSubmatch(a.text, -1) {
			refs[m[1]+"::"+m[2]] = [2]string{m[1], m[2]}
		}
		if len(refs) != 1 {
			problems = append(problems, fmt.Sprintf("%s: the arm of %v calls %d handlers, want 1: %q", serverRS, a.methods, len(refs), a.text))
			continue
		}
		for _, r := range refs {
			for _, m := range a.methods {
				arms = append(arms, dispatchArm{method: m, module: r[0], fn: r[1]})
			}
		}
	}
	return arms, problems, nil
}

// rustSources reads upstream Rust files with comments removed, and finds and
// fingerprints function definitions in them.
type rustSources struct {
	root  string
	clean map[string]string
}

func newRustSources(root string) *rustSources {
	return &rustSources{root: root, clean: map[string]string{}}
}

// file returns path's source with comments blanked out (newlines kept).
func (r *rustSources) file(file string) (string, error) {
	if s, ok := r.clean[file]; ok {
		return s, nil
	}
	b, err := os.ReadFile(filepath.Join(r.root, filepath.FromSlash(file)))
	if err != nil {
		return "", err
	}
	s, err := stripRustComments(string(b))
	if err != nil {
		return "", fmt.Errorf("%s: %w", file, err)
	}
	r.clean[file] = s
	return s, nil
}

// dir lists the .rs files under dir, recursively, as upstream paths.
func (r *rustSources) dir(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(filepath.Join(r.root, filepath.FromSlash(dir)), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".rs") {
			return err
		}
		rel, err := filepath.Rel(r.root, p)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	sort.Strings(out)
	return out, err
}

// nonTest returns path's source with comments and #[cfg(test)] items blanked
// out.
func (r *rustSources) nonTest(file string) (string, error) {
	s, err := r.file(file)
	if err != nil {
		return "", err
	}
	b := []byte(s)
	for _, span := range testSpans(s) {
		for i := span[0]; i < span[1]; i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}
	return string(b), nil
}

// fnDefRE finds a function definition's name; the body is found by
// fnSpans.
var fnDefRE = regexp.MustCompile(`\bfn\s+([A-Za-z_][A-Za-z0-9_]*)\b`)

// fnSpans returns the spans, from the fn keyword to the closing brace, of the
// definitions (with a body) of fn name in s, outside #[cfg(test)] items.
func fnSpans(s, name string) [][2]int {
	tests := testSpans(s)
	var out [][2]int
	for _, m := range fnDefRE.FindAllStringSubmatchIndex(s, -1) {
		if s[m[2]:m[3]] != name || inLiteral(s, m[0]) {
			continue
		}
		inTest := false
		for _, sp := range tests {
			if m[0] >= sp[0] && m[0] < sp[1] {
				inTest = true
			}
		}
		if inTest {
			continue
		}
		open, ok := itemBodyStart(s, m[1])
		if !ok {
			continue // a declaration without a body
		}
		end, ok := matchBrace(s, open)
		if !ok {
			continue
		}
		out = append(out, [2]int{m[0], end})
	}
	return out
}

// fnText returns the only definition of fn name in path.
func (r *rustSources) fnText(file, name string) (string, error) {
	s, err := r.file(file)
	if err != nil {
		return "", err
	}
	spans := fnSpans(s, name)
	if len(spans) != 1 {
		return "", fmt.Errorf("%s defines fn %s %d times outside tests, want 1", file, name, len(spans))
	}
	return s[spans[0][0]:spans[0][1]], nil
}

// fnFingerprint is a short digest of fn name's definition in path, comments
// and formatting excluded.
func (r *rustSources) fnFingerprint(file, name string) (string, error) {
	text, err := r.fnText(file, name)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(squeezeRust(text)))
	return hex.EncodeToString(sum[:])[:16], nil
}

// findFn returns the file of module (handlers/<module>.rs, or a file under
// handlers/<module>/) that defines fn name.
func (r *rustSources) findFn(dir, module, name string) (string, error) {
	var candidates []string
	single := dir + "/" + module + ".rs"
	if _, err := os.Stat(filepath.Join(r.root, filepath.FromSlash(single))); err == nil {
		candidates = []string{single}
	} else {
		files, err := r.dir(dir + "/" + module)
		if err != nil {
			return "", fmt.Errorf("no handler module %s under %s: %w", module, dir, err)
		}
		candidates = files
	}
	var found []string
	for _, file := range candidates {
		s, err := r.file(file)
		if err != nil {
			return "", err
		}
		if len(fnSpans(s, name)) > 0 {
			found = append(found, file)
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("handler %s::%s is defined in %d files of %s/%s, want 1: %v", module, name, len(found), dir, module, found)
	}
	return found[0], nil
}

// squeezeRust removes whitespace from Rust source, keeping one space only
// between two identifier characters, so that re-indenting or re-wrapping does
// not change a fingerprint.
func squeezeRust(s string) string {
	var b strings.Builder
	for _, f := range strings.Fields(s) {
		if b.Len() > 0 {
			last, _ := utf8.DecodeLastRuneInString(b.String())
			first, _ := utf8.DecodeRuneInString(f)
			if isIdentRune(last) && isIdentRune(first) {
				b.WriteByte(' ')
			}
		}
		b.WriteString(f)
	}
	return b.String()
}

func isIdentRune(c rune) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= utf8.RuneSelf
}

func isIdentByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// literalEnd returns the end of the string, byte string, raw string or
// character literal starting at s[i], or ok false when s[i] starts none (a
// lifetime's quote, for example).
func literalEnd(s string, i int) (end int, ok bool) {
	if i > 0 && isIdentByte(s[i-1]) {
		return 0, false // inside an identifier: r, b and br prefixes only start a token
	}
	j := i
	if s[j] == 'b' && j+1 < len(s) && (s[j+1] == '"' || s[j+1] == '\'' || s[j+1] == 'r') {
		j++
	}
	switch {
	case s[j] == 'r' && j+1 < len(s) && (s[j+1] == '"' || s[j+1] == '#'):
		k := j + 1
		hashes := 0
		for k < len(s) && s[k] == '#' {
			hashes++
			k++
		}
		if k >= len(s) || s[k] != '"' {
			return 0, false // a raw identifier such as r#type
		}
		closing := "\"" + strings.Repeat("#", hashes)
		n := strings.Index(s[k+1:], closing)
		if n < 0 {
			return len(s), true
		}
		return k + 1 + n + len(closing), true
	case s[j] == '"':
		for k := j + 1; k < len(s); k++ {
			switch s[k] {
			case '\\':
				k++
			case '"':
				return k + 1, true
			}
		}
		return len(s), true
	case s[j] == '\'':
		if j+2 < len(s) && s[j+1] == '\\' {
			// An escape: the escaped character itself may be a quote.
			n := strings.IndexByte(s[j+3:], '\'')
			if n < 0 {
				return 0, false
			}
			return j + 3 + n + 1, true
		}
		_, size := utf8.DecodeRuneInString(s[j+1:])
		if j+1+size < len(s) && s[j+1+size] == '\'' {
			return j + 1 + size + 1, true
		}
		return 0, false // a lifetime
	}
	return 0, false
}

// stripRustComments blanks out line and (nested) block comments, keeping
// newlines and leaving string and character literals untouched.
func stripRustComments(src string) (string, error) {
	b := []byte(src)
	for i := 0; i < len(b); {
		if end, ok := literalEnd(src, i); ok {
			i = end
			continue
		}
		switch {
		case strings.HasPrefix(src[i:], "//"):
			for i < len(b) && b[i] != '\n' {
				b[i] = ' '
				i++
			}
		case strings.HasPrefix(src[i:], "/*"):
			depth := 0
			for {
				if i >= len(b) {
					return "", fmt.Errorf("unterminated block comment")
				}
				switch {
				case strings.HasPrefix(src[i:], "/*"):
					depth++
					b[i], b[i+1] = ' ', ' '
					i += 2
				case strings.HasPrefix(src[i:], "*/"):
					depth--
					b[i], b[i+1] = ' ', ' '
					i += 2
				default:
					if b[i] != '\n' {
						b[i] = ' '
					}
					i++
				}
				if depth == 0 {
					break
				}
			}
		default:
			i++
		}
	}
	return string(b), nil
}

// inLiteral reports whether s[pos] is inside a literal of the
// comment-stripped source s.
func inLiteral(s string, pos int) bool {
	for i := 0; i < len(s) && i <= pos; {
		if end, ok := literalEnd(s, i); ok {
			if pos < end {
				return true
			}
			i = end
			continue
		}
		i++
	}
	return false
}

// itemBodyStart returns the index of the brace opening the body of the item
// whose header continues at s[from:], or ok false if the header ends with ;
// first (a declaration without a body).
func itemBodyStart(s string, from int) (int, bool) {
	depth := 0
	for i := from; i < len(s); {
		if end, ok := literalEnd(s, i); ok {
			i = end
			continue
		}
		switch s[i] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case '{':
			if depth == 0 {
				return i, true
			}
		case ';':
			if depth == 0 {
				return 0, false
			}
		}
		i++
	}
	return 0, false
}

// matchBrace returns the index just past the brace closing the one at
// s[open].
func matchBrace(s string, open int) (int, bool) {
	depth := 0
	for i := open; i < len(s); {
		if end, ok := literalEnd(s, i); ok {
			i = end
			continue
		}
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
		i++
	}
	return 0, false
}

var cfgTestRE = regexp.MustCompile(`#\[cfg\(test\)\]`)

// testSpans returns the spans of the items marked #[cfg(test)] in the
// comment-stripped source s.
func testSpans(s string) [][2]int {
	var out [][2]int
	for _, m := range cfgTestRE.FindAllStringIndex(s, -1) {
		if inLiteral(s, m[0]) {
			continue
		}
		open, ok := itemBodyStart(s, m[1])
		if !ok {
			continue
		}
		end, ok := matchBrace(s, open)
		if !ok {
			continue
		}
		out = append(out, [2]int{m[0], end})
	}
	return out
}

// writeRustTree writes files (upstream path -> source) under a temporary
// checkout root and returns a reader for it.
func writeRustTree(t *testing.T, files map[string]string) *rustSources {
	t.Helper()
	root := t.TempDir()
	for name, src := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return newRustSources(root)
}

// TestDispatchArms (WD-3): every method form the dispatch match can take is
// read, digits, capitals and alternations included, and an arm in any other
// form is reported rather than skipped.
func TestDispatchArms(t *testing.T) {
	const server = `
async fn handler(value: JsonRpcExtractor) -> Response {
    match value.method.as_str().split_once('.') {
        // Some(("old", method)) => match method {
        Some(("accounts", method)) => match method {
            "get_balances" => call_handler(context, value, token, accounts::handle_get_balances).await,
            "get_balances_v2" => call_handler(context, value, token, accounts::handle_get_balances_v2).await,
            "getBalance" | "get_balance" => call_handler(context, value, token, accounts::handle_get_balance).await,
            "transfer" => {
                call_handler(context, value, token, accounts::handle_transfer).await
            },
            _ => value.method_not_found(&value.method).into_response(),
        },
        Some(("wallet", "get_info_v2")) => call_handler(context, value, token, wallet::handle_get_info).await,
        Some(("webrtc", "start")) => webrtc::handle_start(context, value, token.as_ref(), addresses).into_response(),
        _ => value.method_not_found(&value.method).into_response(),
    }
}
`
	arms, problems, err := dispatchArms(writeRustTree(t, map[string]string{serverRS: server}))
	if err != nil || len(problems) != 0 {
		t.Fatalf("err %v, problems %q", err, problems)
	}
	var got []string
	for _, a := range arms {
		got = append(got, a.method+"="+a.module+"::"+a.fn)
	}
	want := []string{
		"accounts.get_balances=accounts::handle_get_balances",
		"accounts.get_balances_v2=accounts::handle_get_balances_v2",
		"accounts.getBalance=accounts::handle_get_balance",
		"accounts.get_balance=accounts::handle_get_balance",
		"accounts.transfer=accounts::handle_transfer",
		"wallet.get_info_v2=wallet::handle_get_info",
		"webrtc.start=webrtc::handle_start",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("arms:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	for name, arm := range map[string]string{
		"guard":         `"get" if admin => call_handler(context, value, token, accounts::handle_get).await,`,
		"other binding": `Some(("nfts", m)) => match m { _ => value.method_not_found(&value.method).into_response() },`,
		"no handler":    `"get" => value.method_not_found(&value.method).into_response(),`,
		"two handlers":  `"get" => call_handler(context, value, token, if x { accounts::handle_a } else { accounts::handle_b }).await,`,
	} {
		src := strings.Replace(server, `"get_balances" =>`, arm+"\n            \"get_balances\" =>", 1)
		_, problems, err := dispatchArms(writeRustTree(t, map[string]string{serverRS: src}))
		if err != nil || len(problems) == 0 {
			t.Errorf("%s: not reported (err %v)", name, err)
		}
	}
}

// TestRustFnFingerprint (WD-1): a function's fingerprint ignores comments and
// formatting, changes with its code, and the scanner is not misled by
// literals or test modules.
func TestRustFnFingerprint(t *testing.T) {
	const path = "src/h.rs"
	const base = `
/// Doc with a brace { and a quote ".
pub async fn handle_transfer<'a>(ctx: &'a Ctx) -> Result<(), anyhow::Error> {
    let url = "http://example/{"; // a } in a comment
    let c = '{';
    let q = '\'';
    let raw = r#"a "} raw"#;
    /* nested /* } */ comment */
    let finalized = wait_for_result(&mut events, tx_id).await?;
    Ok(())
}

#[cfg(test)]
mod tests {
    fn handle_transfer() {}
}
`
	fp := func(src string) string {
		t.Helper()
		got, err := writeRustTree(t, map[string]string{path: src}).fnFingerprint(path, "handle_transfer")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	want := fp(base)
	for name, src := range map[string]string{
		"comment added": strings.Replace(base, "    Ok(())", "    // done\n    Ok(())", 1),
		"rewrapped":     strings.Replace(base, "wait_for_result(&mut events, tx_id).await?", "wait_for_result(\n        &mut events,\n        tx_id\n    )\n    .await?", 1),
		"test changed":  strings.Replace(base, "fn handle_transfer() {}", "fn handle_transfer() { panic!() }", 1),
	} {
		if got := fp(src); got != want {
			t.Errorf("%s: fingerprint changed", name)
		}
	}
	for name, src := range map[string]string{
		"error mapped": strings.Replace(base, "tx_id).await?", "tx_id).await.map_err(|e| not_found(e))?", 1),
		"literal":      strings.Replace(base, `"http://example/{"`, `"http://example/}"`, 1),
		"tail":         strings.Replace(base, "    Ok(())\n}", "    still_pending(tx_id)?;\n    Ok(())\n}", 1),
	} {
		if got := fp(src); got == want {
			t.Errorf("%s: fingerprint unchanged", name)
		}
	}
	// The whole body is read: the scanner skipped the braces in literals
	// and comments.
	text, err := writeRustTree(t, map[string]string{path: base}).fnText(path, "handle_transfer")
	if err != nil || !strings.HasSuffix(strings.TrimSpace(text), "Ok(())\n}") {
		t.Errorf("fnText = %q, %v", text, err)
	}
	// A second definition outside tests is an error, not a guess.
	dup := base + "\nfn handle_transfer() {}\n"
	if _, err := writeRustTree(t, map[string]string{path: dup}).fnFingerprint(path, "handle_transfer"); err == nil {
		t.Error("two definitions accepted")
	}
}
