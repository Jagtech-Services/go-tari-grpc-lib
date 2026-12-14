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
		// A Finalized Abort is not final until the network's epoch is more
		// than 3 past max_epoch (a COMMIT can finalize up to two epochs
		// past it: R2-NODES-2), and the indexer keeps answering a
		// remembered Abort.
		{"NODES-1", "ErrAmbiguousSubmit", []string{
			"Commit settles it, and only as far as its execution result says",
			"does not settle it until the network's\ncurrent epoch is more than 3 epochs past the transaction's max_epoch",
			"TRANSACTION_EXPIRY_GRACE_EPOCHS",
			"commits nothing, and\nconsensus sequences the same transaction again when",
			"finalize as COMMIT up to two epochs past its max_epoch",
			"Until the transaction has a Finalized Commit or the network's epoch is\nmore than 3 past its max_epoch",
			"does\nnot drop one when the transaction is sequenced again",
			"confirm an Abort with a validator node of a\ncommittee the transaction involves",
			"before then, a validator node's Abort is not final either",
		}},
		{"NODES-1", "Client.SubmitTransaction", []string{"a Finalized Abort is not final\nuntil the network's epoch is more than 3 epochs past"}},
		{"NODES-1", "Client.GetTransactionResult", []string{
			"A Finalized Abort is final only once the\nnetwork's current epoch is more than 3 epochs past",
			"it may commit (up to two epochs\npast it)",
			"remembers, aborts included, without asking the committee again",
			"once the network's epoch is more\nthan 3 past max_epoch, confirm an Abort with a validator node",
		}},
		{"NODES-1", "IndexerTransactionFinalizedResult", []string{"an Abort only once the network's epoch is more than 3 epochs past the\ntransaction's max_epoch"}},
		{"NODES-1", "TransactionFinalized", []string{
			"An Abort is not final until the network's epoch is more than 3 epochs\npast the transaction's max_epoch",
			"finalize as COMMIT up to two epochs past its max_epoch",
			"a replacement must spend the same inputs as\nthe aborted transaction",
			"can keep\nanswering Abort after a later attempt committed",
		}},
		{"NODES-1", "TransactionRejected", []string{"Until the network's epoch is more than 3 epochs past the transaction's\nmax_epoch"}},
		{"NODES-1", "Decision", []string{"Abort is not final until the network's epoch is more than 3 epochs past\nthe transaction's max_epoch"}},
		{"NODES-1", "package", []string{
			"only a Finalized Commit settles it",
			"is final only once the network's current epoch is more than 3 epochs past\n// the transaction's max_epoch",
			"finalize it as COMMIT up to two epochs past it",
			"confirm an Abort with a\n// validator node (see ErrAmbiguousSubmit)",
		}},
		// A fee-intent commit does not prove that a payment was not made:
		// the wallet merges a native-XTR stealth transfer into the fee
		// intent, payments included, and leaves the main intent empty.
		{"R3-FEE-INTENT", "TransactionFinalized", []string{
			"that a payment happened, and a fee-intent commit is not proof that none",
			"generate_merged_transfer_transaction). Read what was committed from the",
		}},
		{"R3-FEE-INTENT", "OutcomeFeeIntentCommit", []string{"(see TransactionFinalized), so this does not prove that a payment was"}},
		{"R3-FEE-INTENT", "Decision", []string{"fee-intent commit does not prove that a payment was not made either (see"}},
		{"R3-FEE-INTENT", "Decision.IsCommit", []string{"rejected (the fee intent may hold the payment: see TransactionFinalized)."}},
		{"R3-FEE-INTENT", "Client.GetTransactionResult", []string{"as not made from a fee-intent commit, whose fee intent may hold the payment"}},
		{"R3-FEE-INTENT", "ErrAmbiguousSubmit", []string{
			"payment: the fee intent may hold the payment (see TransactionFinalized), so",
			"read what it committed before sending a replacement.",
		}},
		{"R3-FEE-INTENT", "package", []string{"can hold the payment itself (the wallet daemon puts a merged stealth"}},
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
		// VerifyNetwork does not compare versions, and decoding does not
		// detect what a newer indexer added or changed the meaning of; the
		// version it reports has no v, so CheckCompatible compares it.
		{"R4-VERSION", "Client.VerifyNetwork", []string{
			"It does not compare versions",
			"But added members are skipped,\na lost or renamed optional member reads as absent",
			"the other enums\n(AbortReason and TransactionSource among them) keep an unknown value as\nreceived",
			"template's definition, and every CBOR value, are passed on unchecked",
			"a member whose meaning changed is read as before: none of these is\ndetected",
			"Call CheckCompatible on the returned info",
			"should refuse, or alert on, an indexer it rejects",
		}},
		{"R4-VERSION", "GetIndexerInfoResponse.CheckCompatible", []string{
			"wrapping ErrIncompatibleVersion",
			"without a leading v",
			"VerifyNetwork does\nnot call it",
		}},
		{"R4-VERSION", "package", []string{"Neither compares versions", "GetIndexerInfoResponse.CheckCompatible checks the\n// release."}},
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

	// Claims review findings removed because they are false must not come
	// back, in any declaration's doc or the package's.
	flat := func(s string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(s, "//", " ")), " ")
	}
	src, err := os.ReadFile("doc.go")
	if err != nil {
		t.Fatal(err)
	}
	docs["package"] = string(src)
	for _, tc := range []struct{ finding, phrase string }{
		// A Finalized Abort is not final before the network's epoch is
		// more than 3 past max_epoch.
		{"NODES-1", "Only a Finalized answer is final"},
		{"R2-NODES-2", "max_epoch has passed"},
		{"R2-NODES-2", "max_epoch passing"},
		{"R2-NODES-2", "epoch is past the transaction's max_epoch"},
		{"R2-NODES-2", "epoch is past its max_epoch"},
		// A fee-intent commit can hold the payment.
		{"R3-FEE-INTENT", "fee-only"},
		{"R3-FEE-INTENT", "only the fee was charged"},
		// Decoding does not catch every change of a newer indexer, and the
		// version it reports never equals ootle.UpstreamVersion's string.
		{"R4-VERSION", "a route whose answer changed then fails on its own"},
		{"R4-VERSION", "compare the returned Version with ootle.UpstreamVersion"},
		{"R4-VERSION", "VerifyNetwork tells an indexer of another version apart"},
		// Neither a retyped member (a raw JSON or CBOR one is not looked
		// into) nor an unknown variant of most enums fails decoding.
		{"L4-VERSION", "retyped a member or holds an unknown enum variant"},
	} {
		for decl, text := range docs {
			if strings.Contains(flat(text), flat(tc.phrase)) {
				t.Errorf("%s: the doc of %s says %q again", tc.finding, decl, tc.phrase)
			}
		}
	}
}
