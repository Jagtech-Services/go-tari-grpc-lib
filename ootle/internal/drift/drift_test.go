package drift

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const goSrc = `package sample

// Base holds shared fields.
type Base struct {
	Version uint64 ` + "`json:\"version\"`" + `
}

// Utxo mirrors an output.
//
// Upstream: types.rs#UtxoInfo
type Utxo struct {
	Base
	Address string ` + "`json:\"address\"`" + `
	Value   string ` + "`json:\"value,omitempty\"`" + `
	Ignored string ` + "`json:\"-\"`" + `
	Dash    string ` + "`json:\"-,\"`" + `
	NoTag   int
	private int
}

// Status is an output status.
//
// Upstream: types.rs#OutputStatus
type Status string

const (
	StatusUnspent Status = "Unspent"
	StatusSpent   Status = "Spent"
	notAStatus           = "x"
)

// Unmarked has no marker.
type Unmarked struct{ A int }
`

const rustSrc = `
#[derive(Serialize)]
pub struct UtxoInfo {
    pub address: UtxoAddress,
    #[serde(flatten)]
    pub base: Base,
    pub value: Amount,
    #[serde(rename = "-,")]
    pub dash: String,
    #[serde(rename = "NoTag")]
    pub no_tag: i32,
    #[serde(skip)]
    pub cache: u8,
}

#[derive(Serialize)]
pub struct Base { pub version: u64 }

#[derive(Serialize)]
pub enum OutputStatus { Unspent, Spent }
`

func setup(t *testing.T, rust string) (pkgDir, srcDir string) {
	t.Helper()
	pkgDir = t.TempDir()
	srcDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(pkgDir, "sample.go"), []byte(goSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "sample_test.go"), []byte("package sample\n\n// Upstream: types.rs#Ignored\ntype T struct{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "types.rs"), []byte(rust), 0o644); err != nil {
		t.Fatal(err)
	}
	return pkgDir, srcDir
}

func TestScanPackage(t *testing.T) {
	pkgDir, _ := setup(t, rustSrc)
	marked, err := ScanPackage(pkgDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(marked) != 2 {
		t.Fatalf("marked = %+v, want Status and Utxo", marked)
	}
	status, utxo := marked[0], marked[1]
	if status.GoName != "Status" || status.IsStruct || !reflect.DeepEqual(status.Consts, []string{"Spent", "Unspent"}) {
		t.Errorf("Status = %+v", status)
	}
	if utxo.Ref != (Ref{Path: "types.rs", Name: "UtxoInfo"}) {
		t.Errorf("Utxo ref = %v", utxo.Ref)
	}
	if want := []string{"version", "address", "value", "-", "NoTag"}; !reflect.DeepEqual(utxo.JSONFields, want) {
		t.Errorf("Utxo fields = %v, want %v", utxo.JSONFields, want)
	}
}

func TestCompareMatching(t *testing.T) {
	// "-," is how encoding/json names a field "-"; the Rust side renames to it.
	rust := strings.Replace(rustSrc, `"-,"`, `"-"`, 1)
	pkgDir, srcDir := setup(t, rust)
	marked, err := ScanPackage(pkgDir)
	if err != nil {
		t.Fatal(err)
	}
	up := NewUpstream(srcDir)
	for _, m := range marked {
		if d := up.Compare(m); len(d) > 0 {
			t.Errorf("%s: unexpected differences %q", m.GoName, d)
		}
	}
}

func TestCompareReportsDifferences(t *testing.T) {
	rust := strings.NewReplacer(
		`"-,"`, `"-"`,
		`pub value: Amount,`, `pub amount: Amount,`,
		`Unspent, Spent`, `Unspent, Spent, Burnt`,
	).Replace(rustSrc)
	pkgDir, srcDir := setup(t, rust)
	marked, err := ScanPackage(pkgDir)
	if err != nil {
		t.Fatal(err)
	}
	up := NewUpstream(srcDir)
	var all []string
	for _, m := range marked {
		all = append(all, up.Compare(m)...)
	}
	joined := strings.Join(all, "\n")
	for _, want := range []string{
		`upstream has field "amount"`,
		`the Go type has field "value"`,
		`upstream has variant "Burnt"`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("differences lack %q:\n%s", want, joined)
		}
	}
}

func TestCompareMissingDefinition(t *testing.T) {
	pkgDir, srcDir := setup(t, "pub enum OutputStatus { Unspent, Spent }")
	marked, err := ScanPackage(pkgDir)
	if err != nil {
		t.Fatal(err)
	}
	d := NewUpstream(srcDir).Compare(marked[1])
	if len(d) != 1 || !strings.Contains(d[0], "no longer defines UtxoInfo") {
		t.Errorf("differences = %q", d)
	}
}

func TestEnumWithDataIsReported(t *testing.T) {
	pkgDir, srcDir := setup(t, rustSrc+"\n")
	if err := os.WriteFile(filepath.Join(srcDir, "types.rs"), []byte(strings.Replace(rustSrc, "Unspent, Spent }", "Unspent, Spent, Other(u8) }", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	marked, err := ScanPackage(pkgDir)
	if err != nil {
		t.Fatal(err)
	}
	d := strings.Join(NewUpstream(srcDir).Compare(marked[0]), "\n")
	if !strings.Contains(d, "variants with data") {
		t.Errorf("differences = %q", d)
	}
}

func TestFingerprintRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "testdata", "fp.txt")
	in := map[Ref]string{
		{Path: "a/b.rs", Name: "X"}: "0123456789abcdef",
		{Path: "a/c.rs", Name: "Y"}: "fedcba9876543210",
	}
	if err := WriteFingerprints(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := ReadFingerprints(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Errorf("round trip = %v, want %v", out, in)
	}
	if err := os.WriteFile(path, []byte("not a fingerprint line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFingerprints(path); err == nil {
		t.Error("a malformed line was accepted")
	}
	if got, err := ReadFingerprints(filepath.Join(t.TempDir(), "missing.txt")); err != nil || len(got) != 0 {
		t.Errorf("missing file = %v, %v; want empty", got, err)
	}
}

// fakeT records errors so CheckPackage's reporting can be tested.
type fakeT struct {
	testing.TB
	errors []string
}

func (f *fakeT) Helper() {}
func (f *fakeT) Error(args ...any) {
	f.errors = append(f.errors, strings.TrimSpace(fmt.Sprint(args...)))
}
func (f *fakeT) Errorf(format string, args ...any) {
	f.errors = append(f.errors, fmt.Sprintf(format, args...))
}
func (f *fakeT) Logf(string, ...any) {}
func (f *fakeT) Fatal(args ...any)   { panic(fmt.Sprint(args...)) }

func TestCheckPackageFingerprints(t *testing.T) {
	rust := strings.Replace(rustSrc, `"-,"`, `"-"`, 1)
	pkgDir, srcDir := setup(t, rust)

	// No fingerprints recorded yet: every marked type is reported.
	ft := &fakeT{TB: t}
	CheckPackage(ft, srcDir, pkgDir)
	if len(ft.errors) != 2 {
		t.Fatalf("errors = %q, want 2 missing fingerprints", ft.errors)
	}

	// Record them, then a clean run.
	t.Setenv(EnvUpdate, "1")
	CheckPackage(&fakeT{TB: t}, srcDir, pkgDir)
	t.Setenv(EnvUpdate, "")
	ft = &fakeT{TB: t}
	CheckPackage(ft, srcDir, pkgDir)
	if len(ft.errors) != 0 {
		t.Fatalf("errors after recording = %q", ft.errors)
	}
	CheckFingerprintFile(t, pkgDir)

	// An upstream change that keeps every name (a type change) is caught by
	// the fingerprint alone.
	if err := os.WriteFile(filepath.Join(srcDir, "types.rs"), []byte(strings.Replace(rust, "pub version: u64", "pub version: u32", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	ft = &fakeT{TB: t}
	CheckPackage(ft, srcDir, pkgDir)
	if len(ft.errors) != 1 || !strings.Contains(ft.errors[0], "types.rs#UtxoInfo") || !strings.Contains(ft.errors[0], "changed upstream") {
		t.Fatalf("errors = %q", ft.errors)
	}
}

func TestStrings(t *testing.T) {
	dir := t.TempDir()
	src := `match method {
        "accounts.get" => a(),
        // "accounts.old" => b(),
        "wallet.get_info" => c(),
    }`
	if err := os.WriteFile(filepath.Join(dir, "server.rs"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := NewUpstream(dir).Strings("server.rs", `"([a-z_]+\.[a-z_]+)"\s*=>`)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"accounts.get", "wallet.get_info"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Strings = %v, want %v", got, want)
	}
	d := CompareSets("method", []string{"accounts.get", "extra"}, got)
	want := []string{`this library has method "extra", upstream does not`, `upstream has method "wallet.get_info", this library does not`}
	if !reflect.DeepEqual(d, want) {
		t.Errorf("CompareSets = %q, want %q", d, want)
	}
}

// A Rust struct with hand-written serde impls (tari-ootle's OotleAddress is
// written as a bech32m string) has no field names on the wire, so its fields
// are not compared (its fingerprint and Deps are). One that derives serde,
// directly or under cfg_attr, still has its fields compared.
func TestCompareFieldsOnlyWhenSerdeIsDerived(t *testing.T) {
	const goAddr = "package sample\n\n// Addr is opaque.\n//\n// Upstream: addr.rs#OotleAddress\ntype Addr struct {\n\tnetwork int\n}\n"
	const rustStruct = "pub struct OotleAddress {\n    network: Network,\n    account_key: [u8; 32],\n}\n"
	for _, tc := range []struct {
		name  string
		attrs string
		diffs int
	}{
		{"hand-written impls", "#[derive(Debug, Clone, PartialEq, Eq, Hash)]\n#[cfg_attr(feature = \"ts\", derive(ts_rs::TS), ts(export, type = \"string\"))]\n", 0},
		{"borsh only", "#[derive(Debug, borsh::BorshSerialize, BorshDeserialize)]\n", 0},
		{"derive", "#[derive(Debug, Serialize, Deserialize)]\n", 2},
		{"cfg_attr derive", "#[derive(Debug)]\n#[cfg_attr(feature = \"serde\", derive(serde::Serialize, serde::Deserialize))]\n", 2},
		{"deserialize only", "#[derive(serde::Deserialize)]\n", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkgDir, srcDir := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(pkgDir, "addr.go"), []byte(goAddr), 0o644); err != nil {
				t.Fatal(err)
			}
			rust := tc.attrs + rustStruct + "impl Serialize for OotleAddress {}\n"
			if err := os.WriteFile(filepath.Join(srcDir, "addr.rs"), []byte(rust), 0o644); err != nil {
				t.Fatal(err)
			}
			marked, err := ScanPackage(pkgDir)
			if err != nil || len(marked) != 1 {
				t.Fatalf("ScanPackage = %+v, %v", marked, err)
			}
			if d := NewUpstream(srcDir).Compare(marked[0]); len(d) != tc.diffs {
				t.Errorf("differences = %q, want %d", d, tc.diffs)
			}
		})
	}
}

// TestItemRefusesDuplicates (TOOL-2): an earlier copy of a definition (kept
// in a legacy module, or under another cfg) must not stand in for the one the
// daemon serves. A copy in a #[cfg(test)] module is not a definition.
func TestItemRefusesDuplicates(t *testing.T) {
	rust := strings.Replace(rustSrc, `"-,"`, `"-"`, 1)
	legacy := "pub mod legacy {\n    #[derive(Serialize)]\n    pub struct UtxoInfo { pub address: UtxoAddress }\n}\n"
	for _, tc := range []struct {
		name, src string
		want      string // "" for no difference
	}{
		{"one definition", rust, ""},
		{"test module copy", rust + "#[cfg(test)]\nmod tests {\n    pub struct UtxoInfo { pub other: u8 }\n}\n", ""},
		{"local helper type", rust + "fn f() { struct UtxoInfo; }\n", ""},
		{"legacy module first", legacy + strings.Replace(rust, "pub no_tag: i32,", "pub no_tag: i32,\n    pub confirmations: u64,", 1), "defines UtxoInfo 2 times outside tests"},
		{"cfg alternatives", strings.Replace(rust, "pub struct Base", "#[cfg(feature = \"x\")]\npub struct UtxoInfo { pub a: u8 }\n#[derive(Serialize)]\npub struct Base", 1), "defines UtxoInfo 2 times outside tests"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkgDir, srcDir := setup(t, tc.src)
			marked, err := ScanPackage(pkgDir)
			if err != nil {
				t.Fatal(err)
			}
			up := NewUpstream(srcDir)
			d := strings.Join(up.Compare(marked[1]), "\n")
			_, fpErr := up.Fingerprint(marked[1].Ref)
			if tc.want == "" {
				if d != "" || fpErr != nil {
					t.Errorf("differences %q, fingerprint error %v", d, fpErr)
				}
				return
			}
			if !strings.Contains(d, tc.want) || fpErr == nil {
				t.Errorf("differences %q, fingerprint error %v; want %q from both", d, fpErr, tc.want)
			}
		})
	}
}

// TestCheckPackageDeps (TOOL-1): a type whose JSON form is decided by code
// outside its definition (a hand-written serde impl, a serde helper) is
// reported until a Dep covers that code; the Dep's fingerprint is recorded and
// a change to the code is then reported like a change to a marked type.
func TestCheckPackageDeps(t *testing.T) {
	const goSrc = "package sample\n\n// Amount is a decimal string.\n//\n// Upstream: amount.rs#Amount\ntype Amount string\n\n" +
		"// Hash is hex.\n//\n// Upstream: hash.rs#Hash32\ntype Hash [32]byte\n\n" +
		"// Pair is a tuple.\n//\n// Upstream: hash.rs#Pair\ntype Pair struct{ A, B uint64 }\n"
	files := map[string]string{
		"amount.rs":  "#[derive(Debug, Clone)]\npub struct Amount(u128);\n",
		"serde.rs":   "impl Serialize for Amount {\n    fn serialize<S: Serializer>(&self, s: S) -> Result<S::Ok, S::Error> { s.serialize_str(&self.to_string()) }\n}\n",
		"hash.rs":    "#[derive(Serialize, Deserialize)]\npub struct Hash32(#[serde(with = \"crate::serde_helpers::fixed_hex\")] [u8; 32]);\npub type Pair = (Shard, StateVersion);\n",
		"helpers.rs": "pub mod fixed_hex {\n    pub fn serialize() { bytes_to_hex() }\n}\n",
		"Cargo.lock": "version = 4\n\n[[package]]\nname = \"time\"\nversion = \"0.3.47\"\n\n[[package]]\nname = \"timer\"\nversion = \"1.0.0\"\n",
	}
	pkgDir, srcDir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(pkgDir, "sample.go"), []byte(goSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(srcDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range files {
		write(name, content)
	}
	check := func(deps ...Dep) []string {
		t.Helper()
		ft := &fakeT{TB: t}
		CheckPackage(ft, srcDir, pkgDir, deps...)
		return ft.errors
	}
	record := func(deps ...Dep) {
		t.Helper()
		t.Setenv(EnvUpdate, "1")
		check(deps...)
		t.Setenv(EnvUpdate, "")
	}

	// Without deps: the hand-written serde and the helper are reported.
	record()
	errs := strings.Join(check(), "\n")
	for _, want := range []string{
		`amount.rs#Amount (mirrored by Amount) derives neither Serialize nor Deserialize`,
		`hash.rs#Hash32 (mirrored by Hash) hands serde to with = "crate::serde_helpers::fixed_hex"`,
	} {
		if !strings.Contains(errs, want) {
			t.Errorf("errors lack %q:\n%s", want, errs)
		}
	}

	deps := []Dep{
		{Ref: Ref{Path: "serde.rs", Name: "impl:Serialize:Amount"}, Covers: []string{"Amount"}},
		{Ref: Ref{Path: "helpers.rs", Name: "mod:fixed_hex"}, Covers: []string{"crate::serde_helpers::fixed_hex"}},
		{Ref: Ref{Path: "Cargo.lock", Name: "crate:time"}, Review: "parseDateTime"},
	}
	if errs := check(deps...); len(errs) != 3 || !strings.Contains(strings.Join(errs, "\n"), "has no recorded fingerprint") ||
		!strings.Contains(strings.Join(errs, "\n"), "Cargo.lock#crate:time (a dependency) has no recorded fingerprint; review parseDateTime against it, then run with") {
		t.Fatalf("deps before recording: %q, want 3 missing fingerprints", errs)
	}
	record(deps...)
	if errs := check(deps...); len(errs) != 0 {
		t.Fatalf("errors after recording: %q", errs)
	}
	CheckFingerprintFile(t, pkgDir, deps...)
	ft := &fakeT{TB: t}
	CheckFingerprintFile(ft, pkgDir)
	if len(ft.errors) != 3 {
		t.Errorf("CheckFingerprintFile without the deps: %q, want 3 stale records", ft.errors)
	}

	// A change to any dependency, or to an alias, is reported.
	for _, tc := range []struct{ file, old, new, want string }{
		{"serde.rs", "s.serialize_str(&self.to_string())", "s.serialize_str(&format!(\"{:#x}\", self.0))", "serde.rs#impl:Serialize:Amount (a dependency covering Amount) changed upstream"},
		{"helpers.rs", "bytes_to_hex()", "bytes_to_base64()", "helpers.rs#mod:fixed_hex (a dependency covering crate::serde_helpers::fixed_hex) changed upstream"},
		{"Cargo.lock", "version = \"0.3.47\"", "version = \"0.4.0\"", "Cargo.lock#crate:time (a dependency) changed upstream since it was last reviewed; review parseDateTime against it, then run with"},
		{"hash.rs", "(Shard, StateVersion)", "(Shard, StateVersion, Epoch)", "hash.rs#Pair (mirrored by Pair) changed upstream"},
		{"serde.rs", "impl Serialize for Amount", "impl Serialize for Other", "serde.rs#impl:Serialize:Amount (a dependency covering Amount): serde.rs: nothing matches"},
	} {
		write(tc.file, strings.Replace(files[tc.file], tc.old, tc.new, 1))
		errs := check(deps...)
		if len(errs) != 1 || !strings.Contains(errs[0], tc.want) {
			t.Errorf("%s changed: errors %q, want one containing %q", tc.file, errs, tc.want)
		}
		write(tc.file, files[tc.file])
	}

	// R2-DRIFT-8: re-wrapping a dependency (as rustfmt does) is not a change.
	write("serde.rs", strings.Replace(files["serde.rs"], "s.serialize_str(&self.to_string())", "s\n            .serialize_str(\n                &self.to_string(),\n            )", 1))
	if errs := check(deps...); len(errs) != 0 {
		t.Errorf("a re-wrapped dependency was reported: %q", errs)
	}
	write("serde.rs", files["serde.rs"])

	// A dependency no longer listed is a stale record.
	if errs := check(deps[:2]...); len(errs) != 1 || !strings.Contains(errs[0], "Cargo.lock#crate:time has a recorded fingerprint but no Go type mirrors it and no Dep lists it") {
		t.Errorf("dropped dep: %q", errs)
	}
}

// TestCheckPackageUncovered (R2-DOC-5): the serde code a type's JSON form
// depends on outside its definition must be covered by a Dep also when it is
// reached through a Dep that names a type or through a flattened field, and a
// malformed Dep is refused.
func TestCheckPackageUncovered(t *testing.T) {
	const goSrc = "package sample\n\n// Outer flattens Base.\n//\n// Upstream: types.rs#Outer\n" +
		"type Outer struct {\n\tKey string `json:\"key\"`\n\tID  string `json:\"id\"`\n}\n"
	const rust = `#[derive(Serialize)]
pub struct Outer {
    pub key: Hash32,
    #[serde(flatten)]
    pub base: Base,
}

#[derive(Serialize)]
pub struct Base {
    #[serde(with = "crate::hex")]
    pub id: Vec<u8>,
}
`
	const hash = "#[derive(Serialize, Deserialize)]\npub struct Hash32(#[serde(with = \"crate::serde_helpers::fixed_hex\")] [u8; 32]);\n"
	pkgDir, srcDir := t.TempDir(), t.TempDir()
	for dir, files := range map[string]map[string]string{
		pkgDir: {"sample.go": goSrc},
		srcDir: {"types.rs": rust, "hash.rs": hash, "helpers.rs": "pub mod fixed_hex {}\npub mod hex {}\n"},
	} {
		for name, content := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(deps ...Dep) string {
		t.Helper()
		ft := &fakeT{TB: t}
		CheckPackage(ft, srcDir, pkgDir, deps...)
		return strings.Join(ft.errors, "\n")
	}
	hashDep := Dep{Ref: Ref{Path: "hash.rs", Name: "Hash32"}}
	hexDep := Dep{Ref: Ref{Path: "helpers.rs", Name: "mod:hex"}, Covers: []string{"crate::hex"}}
	fixedHexDep := Dep{Ref: Ref{Path: "helpers.rs", Name: "mod:fixed_hex"}, Covers: []string{"crate::serde_helpers::fixed_hex"}}

	errs := check(hashDep)
	for _, want := range []string{
		// A Dep that names a type: its own serde helper.
		`hash.rs#Hash32 (a dependency) hands serde to with = "crate::serde_helpers::fixed_hex"`,
		// A flattened type's serde helper.
		`types.rs#Base (mirrored by Outer) hands serde to with = "crate::hex"`,
	} {
		if !strings.Contains(errs, want) {
			t.Errorf("errors lack %q:\n%s", want, errs)
		}
	}
	if errs := check(hashDep, hexDep, fixedHexDep); strings.Contains(errs, "hands serde to") {
		t.Errorf("covered helpers still reported:\n%s", errs)
	}

	for _, bad := range []Dep{
		{Ref: Ref{Path: "", Name: "Hash32"}},
		{Ref: Ref{Path: "hash.rs", Name: ""}},
		{Ref: Ref{Path: "hash.rs", Name: "fn:a#b"}},
		{Ref: Ref{Path: "hash.rs", Name: "fn:a b"}},
		{Ref: Ref{Path: "hash rs", Name: "Hash32"}},
	} {
		for name, run := range map[string]func(tb testing.TB){
			"CheckPackage":         func(tb testing.TB) { CheckPackage(tb, srcDir, pkgDir, bad) },
			"CheckFingerprintFile": func(tb testing.TB) { CheckFingerprintFile(tb, pkgDir, bad) },
		} {
			func() {
				defer func() {
					if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "malformed Dep") {
						t.Errorf("%s accepted the malformed Dep %q (%v)", name, bad.Ref, r)
					}
				}()
				run(&fakeT{TB: t})
			}()
		}
	}
}

// TestUpstreamTestsRunInDriftScript (DOC-7): every test that needs a
// tari-ootle checkout (it calls drift.Source or reads OOTLE_UPSTREAM_SRC)
// runs in scripts/check-ootle-drift.sh, which is the only place that sets
// one: its name matches the script's -run pattern, or a test that does
// refers to it. Otherwise it is skipped everywhere and checks nothing.
func TestUpstreamTestsRunInDriftScript(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "..", "scripts", "check-ootle-drift.sh"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`go test [^\n]*-run '([^']+)'[^\n]*\./ootle/\.\.\.`).FindSubmatch(script)
	if m == nil {
		t.Fatal("scripts/check-ootle-drift.sh: no `go test -run '...' ./ootle/...` line")
	}
	run := regexp.MustCompile(string(m[1]))
	needing := 0
	missed := upstreamTestsNotRun(t, filepath.Join("..", ".."), run, &needing)
	if needing < 4 {
		t.Fatalf("found only %d tests that need a checkout; the scan is broken", needing)
	}
	for _, name := range missed {
		t.Errorf("%s needs a tari-ootle checkout but scripts/check-ootle-drift.sh never runs it: call it from the package's TestUpstreamDrift, or rename it to match %q", name, run)
	}
}

// upstreamTestsNotRun returns the test functions under root that need a
// tari-ootle checkout and that no test matching run reaches (by referring to
// it, directly or through another function of its package), counting in
// *needing those that need one.
func upstreamTestsNotRun(t *testing.T, root string, run *regexp.Regexp, needing *int) []string {
	t.Helper()
	var missed []string
	err := filepath.WalkDir(root, func(dir string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		pkgs, err := parseTestFiles(dir)
		if err != nil {
			return err
		}
		for _, pkg := range pkgs {
			funcs := map[string]*ast.FuncDecl{}
			for _, f := range pkg.Files {
				for _, decl := range f.Decls {
					if fd, ok := decl.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Body != nil {
						funcs[fd.Name.Name] = fd
					}
				}
			}
			reached := map[string]bool{}
			var reach func(name string)
			reach = func(name string) {
				fd, ok := funcs[name]
				if !ok || reached[name] {
					return
				}
				reached[name] = true
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok {
						reach(id.Name)
					}
					return true
				})
			}
			for name := range funcs {
				if strings.HasPrefix(name, "Test") && run.MatchString(name) {
					reach(name)
				}
			}
			for name, fd := range funcs {
				if needsUpstream(fd) {
					*needing++
					if !reached[name] {
						rel, _ := filepath.Rel(root, dir)
						missed = append(missed, "ootle/"+filepath.ToSlash(rel)+": "+name)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(missed)
	return missed
}

// parseTestFiles parses the _test.go files of dir that a plain `go test`
// compiles: a file excluded by a build constraint (//go:build sometag) or a
// GOOS/GOARCH suffix never runs in scripts/check-ootle-drift.sh, so its tests
// neither need nor reach anything there.
func parseTestFiles(dir string) (map[string]*ast.Package, error) {
	fset := token.NewFileSet()
	var matchErr error
	pkgs, err := parser.ParseDir(fset, dir, func(fi os.FileInfo) bool {
		if !strings.HasSuffix(fi.Name(), "_test.go") {
			return false
		}
		ok, err := build.Default.MatchFile(dir, fi.Name())
		if err != nil && matchErr == nil {
			matchErr = err
		}
		return ok
	}, 0)
	if err == nil {
		err = matchErr
	}
	return pkgs, err
}

// needsUpstream reports whether a function calls drift.Source or reads
// OOTLE_UPSTREAM_SRC.
func needsUpstream(fd *ast.FuncDecl) bool {
	found := false
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && x.Name == "drift" && (n.Sel.Name == "Source" || n.Sel.Name == "EnvSource") {
				found = true
			}
		case *ast.BasicLit:
			if n.Kind == token.STRING && strings.Contains(n.Value, EnvSource) {
				found = true
			}
		}
		return !found
	})
	return found
}
