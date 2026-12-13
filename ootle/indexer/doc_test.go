package indexer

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
// ("Type.Method" for methods, "Type.Field" for struct fields, each name of a
// grouped const or var).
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
	p, err := doc.NewFromFiles(fset, files, "github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/indexer", doc.AllDecls)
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
		for _, spec := range ty.Decl.Specs {
			st, ok := spec.(*ast.TypeSpec).Type.(*ast.StructType)
			if !ok {
				continue
			}
			for _, f := range st.Fields.List {
				for _, n := range f.Names {
					docs[ty.Name+"."+n.Name] = f.Doc.Text()
				}
			}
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
		// A Finalized Abort is not final before max_epoch, and the indexer
		// keeps answering a remembered Abort.
		{"NODES-1", "ErrAmbiguousSubmit", []string{
			"Commit settles it, and only as far as its execution result says",
			"does not settle it before the transaction's max_epoch has passed",
			"commits nothing, and consensus sequences the same transaction again when",
			"Until the transaction has a Finalized Commit or its max_epoch has",
			"does\nnot drop one when the transaction is sequenced again",
			"confirm an Abort with a validator node of a committee the",
		}},
		{"NODES-1", "Client.SubmitTransaction", []string{"a Finalized Abort is not final"}},
		{"NODES-1", "Client.GetTransactionResult", []string{
			"A Finalized Abort is final only once the",
			"remembers, aborts included, without asking the committee again",
			"confirm an Abort with a validator node of a committee the transaction",
		}},
		{"NODES-1", "IndexerTransactionFinalizedResult", []string{"an Abort only once the transaction's max_epoch has passed"}},
		{"NODES-1", "TransactionFinalized", []string{
			"An Abort is not final before the transaction's max_epoch has passed",
			"a replacement must spend the same inputs as the aborted transaction",
			"can keep answering Abort after a later attempt committed",
		}},
		{"NODES-1", "Decision", []string{"Abort is not final before the transaction's max_epoch has passed"}},
		{"NODES-1", "package", []string{
			"only a Finalized Commit settles it",
			"is final only once the network's current epoch is past the transaction's",
			"confirm an Abort with a validator node (see ErrAmbiguousSubmit)",
		}},
		// A local-only 404 is a cache miss.
		{"NODES-4", "Client.GetSubstate", []string{
			"With req.LocalSearchOnly, IsNotFound means less",
			"holds no cached copy",
			"never read it as the substate being absent, spent or destroyed",
		}},
		{"NODES-4", "GetSubstateRequest.LocalSearchOnly", []string{
			"then means only that this indexer holds no cached",
			"not that the substate does not exist",
		}},
		// Event ids must increase.
		{"NODES-3", "Client.StreamTransactionEvents", []string{"its id must be greater than", "decreasing id is never delivered"}},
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
