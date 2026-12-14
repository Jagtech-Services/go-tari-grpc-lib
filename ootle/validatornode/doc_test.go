package validatornode

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// declDocs returns the doc comments of the package's non-test declarations by
// name ("Type.Method" for methods, "Type.Field" for struct fields, the package
// doc under "package"); a grouped const or var gets its group's doc followed
// by its own.
func declDocs(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	docs := map[string]string{}
	text := func(cgs ...*ast.CommentGroup) string {
		var b strings.Builder
		for _, cg := range cgs {
			if cg != nil {
				b.WriteString(cg.Text())
			}
		}
		return b.String()
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		if f.Doc != nil {
			docs["package"] += f.Doc.Text()
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				key := d.Name.Name
				if d.Recv != nil && len(d.Recv.List) == 1 {
					recv := d.Recv.List[0].Type
					if star, ok := recv.(*ast.StarExpr); ok {
						recv = star.X
					}
					if id, ok := recv.(*ast.Ident); ok {
						key = id.Name + "." + key
					}
				}
				docs[key] = text(d.Doc)
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						docs[s.Name.Name] = text(d.Doc, s.Doc)
						// Struct fields, as "Type.Field".
						if st, ok := s.Type.(*ast.StructType); ok {
							for _, field := range st.Fields.List {
								for _, n := range field.Names {
									if field.Doc != nil {
										docs[s.Name.Name+"."+n.Name] = field.Doc.Text()
									}
								}
							}
						}
					case *ast.ValueSpec:
						for _, n := range s.Names {
							docs[n.Name] = text(d.Doc, s.Doc)
						}
					}
				}
			}
		}
	}
	return docs
}

// flat collapses every run of whitespace to one space.
func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

// TestDocs_SafetyGuidance pins the guidance that review findings added to the
// documentation, where the fix is the documentation itself, and keeps the
// claims they removed from coming back.
func TestDocs_SafetyGuidance(t *testing.T) {
	docs := declDocs(t)
	for _, tc := range []struct {
		finding, decl string
		phrases       []string
	}{
		// An Abort, or no result, does not settle a submission until the
		// network's epoch is more than 3 past max_epoch: a COMMIT can
		// finalize up to two epochs past it, and a node can still serve an
		// earlier attempt's Abort.
		{"R2-NODES-3", "ErrAmbiguousSubmit", []string{
			"Neither it nor OutcomeRejected (an Abort) settles the submission until the network's current epoch is more than 3 epochs past the transaction's max_epoch",
			"TRANSACTION_EXPIRY_GRACE_EPOCHS",
			"finalize as COMMIT up to two epochs past its max_epoch",
			"OutcomeRejected can be stale while a new attempt is under way",
			"An indexer can keep answering a cached Abort",
			"Until the transaction has an accepted Outcome (OutcomeAccepted or OutcomeOnlyFeeAccepted) or the network's epoch is more than 3 past its max_epoch, a replacement must spend the same inputs",
		}},
		{"R2-NODES-3", "OutcomeRejected", []string{
			"This is not final until the network's current epoch is more than 3 epochs past the transaction's max_epoch",
			"TRANSACTION_EXPIRY_GRACE_EPOCHS",
			"finalize as COMMIT up to two epochs past its max_epoch",
			"Rejected can be stale while a new attempt is under way",
			"a replacement must spend the same inputs",
		}},
		// A fee-intent commit does not prove that a payment was not made:
		// the wallet merges a native-XTR stealth transfer into the fee
		// intent, payments included, and leaves the main intent empty.
		{"R3-FEE-INTENT", "OutcomeOnlyFeeAccepted", []string{"this does not prove that a payment was not made", "generate_merged_transfer_transaction", "Read what the fee intent committed before treating a payment as not made"}},
		{"R3-FEE-INTENT", "ErrAmbiguousSubmit", []string{"OutcomeOnlyFeeAccepted settles the transaction, not the payment", "read what it committed before sending a replacement", "whose fee intent may hold the payment"}},
		{"R3-FEE-INTENT", "GetTransactionResultResponse.FinalDecision", []string{"Nor does a fee-intent commit mean that no payment was made"}},
		{"R3-FEE-INTENT", "Decision.IsCommit", []string{"OutcomeOnlyFeeAccepted"}},
		{"R3-FEE-INTENT", "package", []string{"OnlyFeeAccepted does not prove that a payment was not made either"}},
		// The drift check fingerprints the submission path, not only where
		// the mempool validates.
		{"R2-DRIFT-3", "submitOutcomeUnknown", []string{"testdata/upstream-submit-fingerprints.txt", "propagation and the hand-over to consensus", "keep it complete"}},
		// list_blocks lists the blocks after the first one in the index of
		// the locked block's epoch, which is not a parent chain, and an
		// empty page is not the end of the chain.
		{"R4-LIST-BLOCKS", "Client.ListBlocks", []string{
			"The node does not walk parents",
			"in its index of the epoch of its current locked block, ordered by height and then block id, both descending",
			"That is not a parent chain: forks and other blocks of the same height are listed too",
			"An empty list means only that the first block is not in that epoch",
			"not that the chain ends there",
			"read its header's parent and call GetBlock",
			"A node that has no locked block yet answers CodeInternalError",
		}},
		{"R4-LIST-BLOCKS", "ListBlocksRequest.FromID", []string{"is the first block listed", "not its parents"}},
	} {
		text, ok := docs[tc.decl]
		if !ok {
			t.Errorf("%s: no declaration %s", tc.finding, tc.decl)
			continue
		}
		for _, phrase := range tc.phrases {
			if !strings.Contains(flat(text), flat(phrase)) {
				t.Errorf("%s: the doc of %s no longer says %q", tc.finding, tc.decl, phrase)
			}
		}
	}

	// Claims review findings removed because they are false.
	for _, tc := range []struct{ finding, phrase string }{
		// Past max_epoch a COMMIT can still finalize (R2-NODES-3).
		{"R2-NODES-3", "before the transaction's max_epoch has passed"},
		{"R2-NODES-3", "until the network's epoch is past max_epoch"},
		// The drift check is not limited to where the mempool validates
		// (R2-DRIFT-3).
		{"R2-DRIFT-3", "where the mempool validates a transaction"},
		// A fee-intent commit can hold the payment (R3-FEE-INTENT).
		{"R3-FEE-INTENT", "fee-only"},
		{"R3-FEE-INTENT", "main instructions"},
		// list_blocks does not walk parents (R4-LIST-BLOCKS).
		{"R4-LIST-BLOCKS", "back through their parents"},
		{"R4-LIST-BLOCKS", "back through its parents"},
	} {
		for decl, text := range docs {
			if strings.Contains(flat(text), flat(tc.phrase)) {
				t.Errorf("%s: the doc of %s says %q again", tc.finding, decl, tc.phrase)
			}
		}
	}
}
