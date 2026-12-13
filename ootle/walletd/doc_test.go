package walletd

import (
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// packageDocs returns the doc comments of the package's non-test files: the
// package doc under "package", and each declaration's under its name
// ("Type.Method" for methods, each name of a grouped const or var).
func packageDocs(t *testing.T) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	p, err := doc.NewFromFiles(fset, files, "github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/walletd", doc.AllDecls)
	if err != nil {
		t.Fatal(err)
	}
	docs := map[string]string{"package": p.Doc}
	values := func(vs []*doc.Value) {
		for _, v := range vs {
			for _, spec := range v.Decl.Specs {
				vs := spec.(*ast.ValueSpec)
				text := v.Doc
				if vs.Doc != nil {
					text += vs.Doc.Text()
				}
				for _, n := range vs.Names {
					docs[n.Name] = text
				}
			}
		}
	}
	values(p.Consts)
	values(p.Vars)
	for _, f := range p.Funcs {
		docs[f.Name] = f.Doc
	}
	for _, ty := range p.Types {
		docs[ty.Name] = ty.Doc
		values(ty.Consts)
		values(ty.Vars)
		for _, f := range ty.Funcs {
			docs[f.Name] = f.Doc
		}
		for _, m := range ty.Methods {
			docs[ty.Name+"."+m.Name] = m.Doc
		}
	}
	return docs
}

// TestDocs_SafetyGuidance pins the guidance that review findings added to the
// documentation, where the fix is the documentation itself (behaviour the
// package cannot change, or that callers must act on).
func TestDocs_SafetyGuidance(t *testing.T) {
	docs := packageDocs(t)
	for _, tc := range []struct {
		finding, decl string
		phrases       []string
	}{
		// An ambiguous submission's absence soon after proves nothing.
		{"F3", "ErrAmbiguousSubmit", []string{"Not finding the transaction soon after such an error proves nothing", "runs to completion even when the HTTP caller", "submitted again by the", "several minutes", "reconcile by state, not by absence", "StealthTransferRequest.Inputs set to the dry"}},
		{"F3", "Client.SubmitTransaction", []string{"ErrAmbiguousSubmit"}},
		{"F3", "package", []string{"do not take its absence from the", "see\n//     ErrAmbiguousSubmit"}},
		// An expired InvalidTransaction is not proof of refusal.
		{"F6", "OutcomeInvalidTransaction", []string{`"Expired:"`, "stopped tracking", "does not prove", "nor that no fee was charged", "check the account's balance"}},
		{"F6", "StatusInvalidTransaction", []string{`"Expired:"`, "not one the network"}},
		{"F6", "package", []string{"Outcome.Expired", "not\n// proof that the network refused it"}},
		// The endpoint path rule.
		{"CF-3", "New", []string{"appended only when the URL has no path", `"https://host/walletd" posts to /walletd`, "/walletd/json_rpc"}},
		{"CF-3", "package", []string{"New appends /json_rpc only to a URL with no path"}},
		// The change output counts against the 16.
		{"CF-5", "Client.StealthTransfer", []string{"The daemon counts the change output too", "Send at most 15", "reported as ambiguous"}},
		{"CF-5", "maxBlindedOutputs", []string{"It is not the whole limit", "change output", "bullet_proof.rs"}},
		{"CF-5", "package", []string{"Send at most 15 when there may be change"}},
		// A rate-limit retry must settle the ambiguous outcome first.
		{"CF-7", "package", []string{"HTTP\n//     429", "settle\n//     the ambiguous outcome first", "jsonrpc.ErrorCode"}},
		// The prefix statement and the changed error texts.
		{"CF-8", "package", []string{`start with "walletd: "`, "once, however deeply the failure was nested", "daemon error <code>: <message>", `"wallet daemon error <code>"`}},
		// Default account and bare-string references.
		{"CF-6", "Client.GetAccount", []string{"ParseComponentAddressOrName", "GetDefaultAccount"}},
		{"CF-6", "package", []string{"ParseComponentAddressOrName(setting)", "GetDefaultAccount"}},
		// == on accounts compares pointers.
		{"CF-4", "Account.Equal", []string{"not with ==", "pointers"}},
		{"CF-4", "package", []string{"never with ==, which is false for two"}},
	} {
		text, ok := docs[tc.decl]
		if !ok {
			t.Errorf("%s: no declaration %s", tc.finding, tc.decl)
			continue
		}
		if tc.decl == "package" {
			// Match the source form, so that phrases split across lines
			// can be pinned where the wording matters.
			src, err := os.ReadFile("doc.go")
			if err != nil {
				t.Fatal(err)
			}
			text = string(src)
		}
		for _, phrase := range tc.phrases {
			if !strings.Contains(text, phrase) {
				t.Errorf("%s: the doc of %s no longer says %q", tc.finding, tc.decl, phrase)
			}
		}
	}
}
