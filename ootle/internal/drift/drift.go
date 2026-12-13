// Package drift compares this module's Ootle wire types with the tari-ootle
// source they mirror. It backs the TestUpstreamDrift tests of the Ootle
// packages, which run only when OOTLE_UPSTREAM_SRC names a tari-ootle checkout
// (scripts/check-ootle-drift.sh sets it up).
//
// A Go type declares what it mirrors with a line in its doc comment:
//
//	// Upstream: clients/wallet_daemon_client/src/types.rs#UtxoInfo
//
// (the path is relative to the tari-ootle repository root; the name is a
// struct, enum or type alias). For each marked type the check reports:
//
//   - a struct whose JSON field names differ from the Rust struct's serde
//     names, in either direction, when the Rust struct derives serde;
//   - a string type whose constants differ from a Rust enum's unit variants;
//   - any change to the Rust definition since the fingerprint recorded in the
//     package's testdata/upstream-fingerprints.txt, which catches changed field
//     types and serde attributes that names alone do not show;
//   - a definition that is missing, or defined more than once outside tests
//     (the check cannot tell which one the daemon serves).
//
// A definition's fingerprint covers its own text only: attributes, generics
// and body. The JSON form of a type often depends on other code as well: a
// hand-written Serialize or Deserialize impl (OotleAddress, Amount), a macro
// that writes one (newtype_struct_serde_impl!), a helper module named by
// #[serde(with = ...)], or a field type that no Go type mirrors. Each
// package's drift test lists that code as Deps, selected by name (see
// rustsrc.File.Select for the forms), and its fingerprint is recorded and
// compared like a marked type's. The check fails when a marked type derives
// neither Serialize nor Deserialize, or names a serde helper (with,
// serialize_with, deserialize_with, from, try_from, into), and no Dep covers
// it. Code reached only from a Dep's code (a Display impl that a Serialize
// impl calls, a field type's own serde) is covered only if it is listed too.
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
	// Name is the struct, enum or type alias name, or (in a Dep) a selector
	// containing a colon: one of rustsrc.File.Select's, or crate:NAME, the
	// [[package]] entries of crate NAME in a Cargo.lock.
	Name string
}

// isSelector reports whether the name is a selector rather than a type name.
func (r Ref) isSelector() bool { return strings.Contains(r.Name, ":") }

// Dep is upstream code, outside any marked definition, that decides the JSON
// form of a mirrored type: a hand-written serde impl, a serde helper module, a
// macro and its invocation, an unmarked field type or alias, a crate version.
// Its fingerprint is recorded with the marked types'.
type Dep struct {
	Ref Ref
	// Covers lists what the code decides, as written upstream: the names of
	// the types whose serde it writes and the serde helper paths (as in
	// #[serde(with = "...")]) it implements. CheckPackage requires every
	// marked type without derived serde, and every helper a marked type
	// names, to be covered.
	Covers []string
	// Review, if set, says what else in this module rests on the code and
	// must be reviewed when it changes, besides the Go types that mirror
	// what it decides (an error classification, a limit). Failures name it.
	Review string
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

// Item returns the definition of ref: the only module-level struct, enum or
// type alias of that name outside tests. A name defined twice (in two
// modules, or under different cfg conditions) is an error, since the check
// cannot tell which definition the daemon serves.
func (u *Upstream) Item(ref Ref) (*rustsrc.Item, error) {
	f, err := u.File(ref.Path)
	if err != nil {
		return nil, err
	}
	items := f.Definitions(ref.Name)
	switch len(items) {
	case 0:
		return nil, fmt.Errorf("%s no longer defines %s", ref.Path, ref.Name)
	case 1:
		return items[0], nil
	}
	return nil, fmt.Errorf("%s defines %s %d times outside tests; the check cannot tell which one the daemon serves", ref.Path, ref.Name, len(items))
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
// are part of its wire form. For a selector it is the fingerprint of the
// selected code.
func (u *Upstream) Fingerprint(ref Ref) (string, error) {
	if ref.isSelector() {
		return u.selectionFingerprint(ref)
	}
	return u.fingerprint(ref, 0)
}

// selectionFingerprint is a short digest of the code a selector names,
// comments and formatting (indentation, line wrapping, the trailing commas
// rustfmt adds; see rustsrc.Normalize) excluded. Everything else in the
// selection counts: a file:* selection changes with any code added to the
// file.
func (u *Upstream) selectionFingerprint(ref Ref) (string, error) {
	var texts []string
	if kind, name, _ := strings.Cut(ref.Name, ":"); kind == "crate" {
		b, err := os.ReadFile(filepath.Join(u.root, filepath.FromSlash(ref.Path)))
		if err != nil {
			return "", err
		}
		texts = lockPackages(string(b), name)
		if len(texts) == 0 {
			return "", fmt.Errorf("%s has no package %q", ref.Path, name)
		}
	} else {
		f, err := u.File(ref.Path)
		if err != nil {
			return "", err
		}
		if texts, err = f.Select(ref.Name); err != nil {
			return "", fmt.Errorf("%s: %w", ref.Path, err)
		}
		for i, t := range texts {
			texts[i] = rustsrc.Normalize(t)
		}
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", ref.Name)
	for _, t := range texts {
		fmt.Fprintf(h, "%s\x00", t)
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// lockPackages returns the [[package]] entries of a Cargo.lock that name
// crate name, each with its lines trimmed.
func lockPackages(lock, name string) []string {
	var out []string
	for _, entry := range strings.Split(lock, "[[package]]") {
		var lines []string
		for _, l := range strings.Split(entry, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				lines = append(lines, l)
			}
		}
		if len(lines) > 0 && lines[0] == "name = "+strconv.Quote(name) {
			out = append(out, strings.Join(lines, "\n"))
		}
	}
	return out
}

// serdeHelperRE matches the serde arguments that hand a field's or a type's
// (de)serialization to other code.
var serdeHelperRE = regexp.MustCompile(`^(with|serialize_with|deserialize_with|from|try_from|into)\s*=\s*"([^"]+)"$`)

// Uncovered returns what the JSON form of a marked type (or a Dep that names
// a type) depends on outside its definition that no Dep covers: the type
// itself when it derives neither Serialize nor Deserialize (its serde is
// hand-written or generated by a macro), and every serde helper that it or a
// type it flattens names.
func (u *Upstream) Uncovered(what string, ref Ref, deps []Dep) []string {
	covered := map[string]bool{}
	for _, d := range deps {
		for _, c := range d.Covers {
			covered[c] = true
		}
	}
	var out []string
	seen := map[string]bool{}
	var walk func(ref Ref, depth int)
	walk = func(ref Ref, depth int) {
		if seen[ref.Name] || depth > 8 {
			return
		}
		seen[ref.Name] = true
		it, err := u.Item(ref)
		if err != nil {
			return // reported by Compare or the fingerprint check
		}
		if it.Kind != "type" && !derivesSerde(it) && !covered[it.Name] {
			out = append(out, fmt.Sprintf("%s (%s) derives neither Serialize nor Deserialize: list the code that writes its JSON as a drift.Dep covering %q", ref, what, it.Name))
		}
		for _, arg := range it.SerdeArgs() {
			if m := serdeHelperRE.FindStringSubmatch(arg); m != nil && !covered[m[2]] {
				out = append(out, fmt.Sprintf("%s (%s) hands serde to %s = %q: list that code as a drift.Dep covering %q", ref, what, m[1], m[2], m[2]))
			}
		}
		for _, f := range it.Fields {
			if f.Serde.Flatten && it.Kind == "struct" {
				walk(Ref{Path: ref.Path, Name: baseType(f.Type)}, depth+1)
			}
		}
	}
	walk(ref, 0)
	sort.Strings(out)
	return out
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
	// Anything else (tagged enums, newtypes, aliases) is covered by the
	// fingerprint; hand-written serde and serde helpers by Deps (Uncovered).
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

// tracked is a recorded upstream definition: a marked type's or a Dep's.
type tracked struct {
	ref Ref
	// label says what depends on it, for messages.
	label string
	// marked reports a marked type's definition (Compare checks it).
	marked bool
	// review is the Dep's Review.
	review string
}

// todo says what to do about a change to tr before re-recording it.
func (tr tracked) todo() string {
	if tr.review != "" {
		return "review " + tr.review + " against it"
	}
	return "compare it with the Go types that depend on it"
}

// trackedRefs lists the marked types of a package followed by its deps, each
// ref once. It fails on a malformed Dep.
func trackedRefs(marked []Marked, deps []Dep) ([]tracked, error) {
	var out []tracked
	seen := map[Ref]bool{}
	for _, m := range marked {
		if !seen[m.Ref] {
			seen[m.Ref] = true
			out = append(out, tracked{ref: m.Ref, label: "mirrored by " + m.GoName, marked: true})
		}
	}
	for _, d := range deps {
		if d.Ref.Path == "" || d.Ref.Name == "" || strings.ContainsAny(d.Ref.Path+d.Ref.Name, " \t\n#") {
			return nil, fmt.Errorf("drift: malformed Dep %q", d.Ref)
		}
		if !seen[d.Ref] {
			seen[d.Ref] = true
			label := "a dependency"
			if len(d.Covers) > 0 {
				label += " covering " + strings.Join(d.Covers, ", ")
			}
			out = append(out, tracked{ref: d.Ref, label: label, review: d.Review})
		}
	}
	return out, nil
}

// CheckPackage runs every check for the Go package in dir (normally ".")
// against the checkout at src, reporting each difference as a test error:
// the marked types, the deps (code outside the marked definitions that
// decides their JSON form) and whether the deps cover every marked type
// without derived serde and every serde helper the marked types name. With
// OOTLE_DRIFT_UPDATE=1 it records the current fingerprints instead of
// comparing them (the other differences are still reported).
func CheckPackage(t testing.TB, src, dir string, deps ...Dep) {
	t.Helper()
	marked, err := ScanPackage(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(marked) == 0 {
		t.Fatalf("no Go type in %s carries an Upstream marker", dir)
	}
	all, err := trackedRefs(marked, deps)
	if err != nil {
		t.Fatal(err)
	}
	up := NewUpstream(src)
	for _, m := range marked {
		for _, d := range up.Compare(m) {
			t.Error(d)
		}
		for _, d := range up.Uncovered("mirrored by "+m.GoName, m.Ref, deps) {
			t.Error(d)
		}
	}
	current := map[Ref]string{}
	for _, tr := range all {
		fp, err := up.Fingerprint(tr.ref)
		if err != nil {
			if !tr.marked { // a marked type's error is reported by Compare
				t.Errorf("%s (%s): %v", tr.ref, tr.label, err)
			}
			continue
		}
		current[tr.ref] = fp
		if !tr.marked && !tr.ref.isSelector() {
			// A Dep that names a type: its own serde must be covered too.
			for _, d := range up.Uncovered(tr.label, tr.ref, deps) {
				t.Error(d)
			}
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
	known := map[Ref]bool{}
	for _, tr := range all {
		known[tr.ref] = true
		got, ok := current[tr.ref]
		if !ok {
			continue // already reported
		}
		want, ok := recorded[tr.ref]
		switch {
		case !ok:
			t.Errorf("%s (%s) has no recorded fingerprint; %s, then run with %s=1", tr.ref, tr.label, tr.todo(), EnvUpdate)
		case got != want:
			t.Errorf("%s (%s) changed upstream since it was last reviewed; %s, then run with %s=1", tr.ref, tr.label, tr.todo(), EnvUpdate)
		}
	}
	for r := range recorded {
		if !known[r] {
			t.Errorf("%s has a recorded fingerprint but no Go type mirrors it and no Dep lists it any more; run with %s=1", r, EnvUpdate)
		}
	}
}

// CheckFingerprintFile checks, without any upstream source, that the recorded
// fingerprints cover exactly the marked types in dir and deps. It runs in
// every test run, so a new marker or Dep cannot be committed without its
// fingerprint.
func CheckFingerprintFile(t testing.TB, dir string, deps ...Dep) {
	t.Helper()
	marked, err := ScanPackage(dir)
	if err != nil {
		t.Fatal(err)
	}
	all, err := trackedRefs(marked, deps)
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := ReadFingerprints(filepath.Join(dir, FingerprintFile))
	if err != nil {
		t.Fatal(err)
	}
	known := map[Ref]bool{}
	for _, tr := range all {
		known[tr.ref] = true
		if _, ok := recorded[tr.ref]; !ok {
			t.Errorf("%s (%s) has no recorded fingerprint; run scripts/check-ootle-drift.sh with %s=1", tr.ref, tr.label, EnvUpdate)
		}
	}
	for r := range recorded {
		if !known[r] {
			t.Errorf("%s has a recorded fingerprint but no Go type mirrors it and no Dep lists it", r)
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
