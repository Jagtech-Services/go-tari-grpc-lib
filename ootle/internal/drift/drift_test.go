package drift

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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

pub struct Base { pub version: u64 }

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
// written as a bech32m string) has no field names on the wire, so only its
// fingerprint is compared. One that derives serde, directly or under
// cfg_attr, still has its fields compared.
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
