// Package drift compares this module's Ootle wire types with the tari-ootle
// source they mirror. It backs the TestUpstreamDrift tests of the Ootle
// packages, which run only when OOTLE_UPSTREAM_SRC names a tari-ootle checkout
// (scripts/check-ootle-drift.sh sets it up).
//
// A Go type declares what it mirrors with a line in its doc comment:
//
//	// Upstream: clients/wallet_daemon_client/src/types.rs#UtxoInfo
//
// (the path is relative to the tari-ootle repository root). For each marked
// type the check reports:
//
//   - a struct whose JSON field names differ from the Rust struct's serde
//     names, in either direction, when the Rust struct derives serde (one
//     with hand-written serde impls, such as OotleAddress, has no field names
//     on the wire and is covered by its fingerprint alone);
//   - a string type whose constants differ from a Rust enum's unit variants;
//   - any change to the Rust definition since the fingerprint recorded in the
//     package's testdata/upstream-fingerprints.txt, which catches changed field
//     types and serde attributes that names alone do not show.
//
// After reviewing a reported change and updating the Go type, re-record the
// fingerprints with OOTLE_DRIFT_UPDATE=1.
package drift

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/rustsrc"
)

const (
	// EnvSource names the environment variable holding the path of a
	// tari-ootle checkout.
	EnvSource = "OOTLE_UPSTREAM_SRC"
	// EnvUpdate, set to 1, makes the checks rewrite the recorded fingerprints
	// instead of comparing against them.
	EnvUpdate = "OOTLE_DRIFT_UPDATE"
	// FingerprintFile is where a package records the fingerprints of the
	// upstream definitions it mirrors, relative to the package directory.
	FingerprintFile = "testdata/upstream-fingerprints.txt"
)

// Ref names an upstream Rust definition.
type Ref struct {
	// Path is the source file, relative to the tari-ootle repository root.
	Path string
	// Name is the struct or enum name.
	Name string
}

func (r Ref) String() string { return r.Path + "#" + r.Name }

// Marked is a Go type that declares the upstream type it mirrors.
type Marked struct {
	GoName string
	Ref    Ref
	// IsStruct reports whether the Go type is a struct type.
	IsStruct bool
	// JSONFields are the JSON names of a struct's fields, with embedded
	// structs of the same package flattened. Nil for other types.
	JSONFields []string
	// Consts are the values of the string constants declared with the type.
	Consts []string
}

var markerRE = regexp.MustCompile(`(?m)^\s*Upstream:\s*(\S+)#([A-Za-z_][A-Za-z0-9_]*)\s*$`)

// serdeDeriveRE matches a derive list (possibly inside cfg_attr) naming
// serde's Serialize or Deserialize, with or without a path.
var serdeDeriveRE = regexp.MustCompile(`\bderive\([^)]*\b(?:Serialize|Deserialize)\b`)

// derivesSerde reports whether it derives serde's Serialize or Deserialize.
// Only then are a struct's field names its wire names.
func derivesSerde(it *rustsrc.Item) bool {
	for _, a := range it.Attrs {
		if serdeDeriveRE.MatchString(a) {
			return true
		}
	}
	return false
}

// ScanPackage reads the non-test Go files in dir and returns the types that
// carry an Upstream marker, sorted by Go name.
func ScanPackage(dir string) ([]Marked, error) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, dir, func(fi os.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	specs := map[string]*ast.TypeSpec{}
	docs := map[string]string{}
	consts := map[string][]string{}
	for _, pkg := range pkgs {
		for _, f := range pkg.Files {
			for _, decl := range f.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok {
					continue
				}
				switch gd.Tok {
				case token.TYPE:
					for _, s := range gd.Specs {
						ts := s.(*ast.TypeSpec)
						specs[ts.Name.Name] = ts
						doc := ts.Doc
						if doc == nil && len(gd.Specs) == 1 {
							doc = gd.Doc
						}
						if doc != nil {
							docs[ts.Name.Name] = doc.Text()
						}
					}
				case token.CONST:
					collectConsts(gd, consts)
				}
			}
		}
	}
	var out []Marked
	for name, doc := range docs {
		ms := markerRE.FindAllStringSubmatch(doc, -1)
		if len(ms) == 0 {
			continue
		}
		if len(ms) > 1 {
			return nil, fmt.Errorf("drift: %s has %d Upstream markers, want one", name, len(ms))
		}
		m := Marked{GoName: name, Ref: Ref{Path: ms[0][1], Name: ms[0][2]}}
		if st, ok := specs[name].Type.(*ast.StructType); ok {
			m.IsStruct = true
			fields, err := structJSONFields(st, specs, map[string]bool{name: true})
			if err != nil {
				return nil, fmt.Errorf("drift: %s: %w", name, err)
			}
			m.JSONFields = fields
		}
		m.Consts = consts[name]
		sort.Strings(m.Consts)
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GoName < out[j].GoName })
	return out, nil
}

// collectConsts records string constants by their declared type. As in Go
// itself, a spec with values but no type is untyped (it does not inherit the
// previous spec's type); only a spec with neither repeats the previous one.
func collectConsts(gd *ast.GenDecl, consts map[string][]string) {
	var typ string
	for _, s := range gd.Specs {
		vs := s.(*ast.ValueSpec)
		switch {
		case vs.Type != nil:
			typ = ""
			if id, ok := vs.Type.(*ast.Ident); ok {
				typ = id.Name
			}
		case len(vs.Values) > 0:
			typ = ""
		}
		if typ == "" || len(vs.Values) == 0 {
			continue
		}
		for _, v := range vs.Values {
			lit, ok := v.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			if s, err := strconv.Unquote(lit.Value); err == nil {
				consts[typ] = append(consts[typ], s)
			}
		}
	}
}

func structJSONFields(st *ast.StructType, specs map[string]*ast.TypeSpec, visiting map[string]bool) ([]string, error) {
	var out []string
	for _, f := range st.Fields.List {
		tag := ""
		if f.Tag != nil {
			if s, err := strconv.Unquote(f.Tag.Value); err == nil {
				tag = reflect.StructTag(s).Get("json")
			}
		}
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" && !strings.Contains(tag, ",") {
			continue
		}
		if len(f.Names) == 0 {
			// Embedded field.
			if name != "" {
				out = append(out, name)
				continue
			}
			typeName := embeddedName(f.Type)
			ts, ok := specs[typeName]
			if !ok {
				return nil, fmt.Errorf("embedded %s is not a struct of this package", typeName)
			}
			inner, ok := ts.Type.(*ast.StructType)
			if !ok || visiting[typeName] {
				return nil, fmt.Errorf("embedded %s cannot be flattened", typeName)
			}
			visiting[typeName] = true
			fields, err := structJSONFields(inner, specs, visiting)
			delete(visiting, typeName)
			if err != nil {
				return nil, err
			}
			out = append(out, fields...)
			continue
		}
		for _, id := range f.Names {
			if !id.IsExported() {
				continue
			}
			if name != "" {
				out = append(out, name)
			} else {
				out = append(out, id.Name)
			}
		}
	}
	return out, nil
}

func embeddedName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return embeddedName(t.X)
	}
	return ""
}

// Source returns the tari-ootle checkout named by OOTLE_UPSTREAM_SRC, skipping
// the test when it is not set.
func Source(t testing.TB) string {
	t.Helper()
	src := os.Getenv(EnvSource)
	if src == "" {
		t.Skipf("%s is not set; run scripts/check-ootle-drift.sh", EnvSource)
	}
	if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
		t.Fatalf("%s=%q is not a directory", EnvSource, src)
	}
	return src
}

// Upstream reads Rust sources from a tari-ootle checkout, parsing each file
// once.
type Upstream struct {
	root  string
	files map[string]*rustsrc.File
}

// NewUpstream returns a reader for the checkout at root.
func NewUpstream(root string) *Upstream {
	return &Upstream{root: root, files: map[string]*rustsrc.File{}}
}

// File parses one source file.
func (u *Upstream) File(path string) (*rustsrc.File, error) {
	if f, ok := u.files[path]; ok {
		return f, nil
	}
	b, err := os.ReadFile(filepath.Join(u.root, filepath.FromSlash(path)))
	if err != nil {
		return nil, err
	}
	f, err := rustsrc.Parse(string(b))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	u.files[path] = f
	return f, nil
}

// Item returns the first definition of ref (a later one is usually a test
// module's).
func (u *Upstream) Item(ref Ref) (*rustsrc.Item, error) {
	f, err := u.File(ref.Path)
	if err != nil {
		return nil, err
	}
	items := f.Lookup(ref.Name)
	if len(items) == 0 {
		return nil, fmt.Errorf("%s no longer defines %s", ref.Path, ref.Name)
	}
	return items[0], nil
}

// wireNames returns the serde names of a struct's fields, flattening
// #[serde(flatten)] fields whose type is defined in the same file.
func (u *Upstream) wireNames(path string, it *rustsrc.Item, depth int) ([]string, error) {
	var out []string
	for _, f := range it.Fields {
		switch {
		case f.Serde.Skip:
		case f.Serde.Flatten:
			if depth > 8 {
				return nil, fmt.Errorf("flatten nesting too deep in %s", it.Name)
			}
			inner, err := u.Item(Ref{Path: path, Name: baseType(f.Type)})
			if err != nil {
				return nil, fmt.Errorf("flattened field %s: %w", f.Name, err)
			}
			names, err := u.wireNames(path, inner, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, names...)
		case f.JSONName != "":
			out = append(out, f.JSONName)
		}
	}
	return out, nil
}

// Fingerprint returns the fingerprint of ref's definition, combined with those
// of the #[serde(flatten)] fields it pulls in from the same file, whose fields
// are part of its wire form.
func (u *Upstream) Fingerprint(ref Ref) (string, error) {
	return u.fingerprint(ref, 0)
}

func (u *Upstream) fingerprint(ref Ref, depth int) (string, error) {
	it, err := u.Item(ref)
	if err != nil {
		return "", err
	}
	fp := it.Fingerprint()
	if it.Kind != "struct" {
		return fp, nil
	}
	for _, f := range it.Fields {
		if !f.Serde.Flatten {
			continue
		}
		if depth > 8 {
			return "", fmt.Errorf("flatten nesting too deep in %s", it.Name)
		}
		inner, err := u.fingerprint(Ref{Path: ref.Path, Name: baseType(f.Type)}, depth+1)
		if err != nil {
			// Defined elsewhere: Compare reports it; the definition's own
			// fingerprint still covers the field's type name.
			continue
		}
		fp = combine(fp, inner)
	}
	return fp, nil
}

func combine(a, b string) string {
	h := sha256.Sum256([]byte(a + "+" + b))
	return hex.EncodeToString(h[:])[:16]
}

// baseType strips generic arguments and a path from a type: Option<foo::Bar>
// stays as is, foo::Bar<T> becomes Bar.
func baseType(t string) string {
	if i := strings.IndexByte(t, '<'); i >= 0 {
		t = t[:i]
	}
	if i := strings.LastIndex(t, "::"); i >= 0 {
		t = t[i+2:]
	}
	return strings.TrimSpace(t)
}

// Compare returns the differences between a marked Go type and its upstream
// definition, as human-readable lines.
func (u *Upstream) Compare(m Marked) []string {
	it, err := u.Item(m.Ref)
	if err != nil {
		return []string{fmt.Sprintf("%s mirrors %s: %v", m.GoName, m.Ref, err)}
	}
	var diffs []string
	switch {
	case m.IsStruct && it.Kind == "struct" && it.Shape == "named" && !it.Serde.Transparent && derivesSerde(it):
		names, err := u.wireNames(m.Ref.Path, it, 0)
		if err != nil {
			return []string{fmt.Sprintf("%s mirrors %s: %v", m.GoName, m.Ref, err)}
		}
		diffs = append(diffs, setDiff(m.GoName, m.Ref, "field", m.JSONFields, names)...)
	case !m.IsStruct && len(m.Consts) > 0 && it.Kind == "enum" && !it.Serde.Untagged && it.Serde.Tag == "":
		var units []string
		for _, f := range it.Fields {
			if f.Type == "" && !f.Serde.Skip {
				units = append(units, f.JSONName)
			}
		}
		if len(units) != len(it.Fields) {
			diffs = append(diffs, fmt.Sprintf("%s mirrors %s: the enum now has variants with data; a string type cannot hold them", m.GoName, m.Ref))
		}
		diffs = append(diffs, setDiff(m.GoName, m.Ref, "variant", m.Consts, units)...)
	}
	// Anything else (hand-written serde, tagged enums, newtypes) is covered by
	// the fingerprint.
	return diffs
}

func setDiff(goName string, ref Ref, what string, goNames, rustNames []string) []string {
	have := map[string]bool{}
	for _, n := range goNames {
		have[n] = true
	}
	want := map[string]bool{}
	for _, n := range rustNames {
		want[n] = true
	}
	var out []string
	for _, n := range rustNames {
		if !have[n] {
			out = append(out, fmt.Sprintf("%s mirrors %s: upstream has %s %q, the Go type does not", goName, ref, what, n))
		}
	}
	for _, n := range goNames {
		if !want[n] {
			out = append(out, fmt.Sprintf("%s mirrors %s: the Go type has %s %q, upstream does not", goName, ref, what, n))
		}
	}
	return out
}

// ReadFingerprints reads a fingerprint file: lines of "<path>#<Name> <digest>",
// with blank lines and #-comments ignored. A missing file reads as empty.
func ReadFingerprints(path string) (map[Ref]string, error) {
	out := map[Ref]string{}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for line := 1; sc.Scan(); line++ {
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		key, digest, ok := strings.Cut(text, " ")
		refPath, name, ok2 := strings.Cut(key, "#")
		if !ok || !ok2 || refPath == "" || name == "" {
			return nil, fmt.Errorf("%s:%d: want \"<path>#<Name> <digest>\"", path, line)
		}
		out[Ref{Path: refPath, Name: name}] = strings.TrimSpace(digest)
	}
	return out, sc.Err()
}

// WriteFingerprints writes a fingerprint file, sorted.
func WriteFingerprints(path string, fps map[Ref]string) error {
	refs := make([]Ref, 0, len(fps))
	for r := range fps {
		refs = append(refs, r)
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].String() < refs[j].String() })
	var b strings.Builder
	b.WriteString("# Fingerprints of the tari-ootle definitions this package mirrors.\n")
	b.WriteString("# Generated by the TestUpstreamDrift test with OOTLE_DRIFT_UPDATE=1; do not edit.\n")
	for _, r := range refs {
		fmt.Fprintf(&b, "%s %s\n", r, fps[r])
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// CheckPackage runs every check for the Go package in dir (normally ".")
// against the checkout at src, reporting each difference as a test error. With
// OOTLE_DRIFT_UPDATE=1 it records the current fingerprints instead of
// comparing them (field and variant differences are still reported).
func CheckPackage(t testing.TB, src, dir string) {
	t.Helper()
	marked, err := ScanPackage(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(marked) == 0 {
		t.Fatalf("no Go type in %s carries an Upstream marker", dir)
	}
	up := NewUpstream(src)
	current := map[Ref]string{}
	for _, m := range marked {
		for _, d := range up.Compare(m) {
			t.Error(d)
		}
		if fp, err := up.Fingerprint(m.Ref); err == nil {
			current[m.Ref] = fp
		}
	}
	fpPath := filepath.Join(dir, FingerprintFile)
	if os.Getenv(EnvUpdate) == "1" {
		if err := WriteFingerprints(fpPath, current); err != nil {
			t.Fatal(err)
		}
		t.Logf("recorded %d fingerprints in %s", len(current), fpPath)
		return
	}
	recorded, err := ReadFingerprints(fpPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range marked {
		got, ok := current[m.Ref]
		if !ok {
			continue // already reported by Compare
		}
		want, ok := recorded[m.Ref]
		switch {
		case !ok:
			t.Errorf("%s (mirrored by %s) has no recorded fingerprint; review it and run with %s=1", m.Ref, m.GoName, EnvUpdate)
		case got != want:
			t.Errorf("%s (mirrored by %s) changed upstream since it was last reviewed; compare its definition with the Go type, then run with %s=1", m.Ref, m.GoName, EnvUpdate)
		}
	}
	marks := map[Ref]bool{}
	for _, m := range marked {
		marks[m.Ref] = true
	}
	for r := range recorded {
		if !marks[r] {
			t.Errorf("%s has a recorded fingerprint but no Go type mirrors it any more; run with %s=1", r, EnvUpdate)
		}
	}
}

// CheckFingerprintFile checks, without any upstream source, that the recorded
// fingerprints cover exactly the marked types in dir. It runs in every test
// run, so a new marker cannot be committed without its fingerprint.
func CheckFingerprintFile(t testing.TB, dir string) {
	t.Helper()
	marked, err := ScanPackage(dir)
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := ReadFingerprints(filepath.Join(dir, FingerprintFile))
	if err != nil {
		t.Fatal(err)
	}
	marks := map[Ref]bool{}
	for _, m := range marked {
		marks[m.Ref] = true
		if _, ok := recorded[m.Ref]; !ok {
			t.Errorf("%s (mirrored by %s) has no recorded fingerprint; run scripts/check-ootle-drift.sh with %s=1", m.Ref, m.GoName, EnvUpdate)
		}
	}
	for r := range recorded {
		if !marks[r] {
			t.Errorf("%s has a recorded fingerprint but no Go type mirrors it", r)
		}
	}
}

// Strings extracts every first submatch of pattern from an upstream file, in
// order, for example the method names of a JSON-RPC dispatch table.
func (u *Upstream) Strings(path, pattern string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(u.root, filepath.FromSlash(path)))
	if err != nil {
		return nil, err
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "//") {
			continue // a commented-out entry is not dispatched
		}
		for _, m := range re.FindAllStringSubmatch(line, -1) {
			out = append(out, m[1])
		}
	}
	return out, nil
}

// CompareSets reports the names in want (upstream) missing from have (this
// library) and the reverse, labelled with what.
func CompareSets(what string, have, want []string) []string {
	h := map[string]bool{}
	for _, n := range have {
		h[n] = true
	}
	w := map[string]bool{}
	for _, n := range want {
		w[n] = true
	}
	var out []string
	for _, n := range want {
		if !h[n] {
			out = append(out, fmt.Sprintf("upstream has %s %q, this library does not", what, n))
		}
	}
	for _, n := range have {
		if !w[n] {
			out = append(out, fmt.Sprintf("this library has %s %q, upstream does not", what, n))
		}
	}
	sort.Strings(out)
	return out
}
