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
		// Struct fields, as "Type.Field".
		for _, spec := range ty.Decl.Specs {
			if st, ok := spec.(*ast.TypeSpec).Type.(*ast.StructType); ok {
				for _, f := range st.Fields.List {
					for _, n := range f.Names {
						if f.Doc != nil {
							docs[ty.Name+"."+n.Name] = f.Doc.Text()
						}
					}
				}
			}
		}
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
		{"F6", "OutcomeInvalidTransaction", []string{`"Expired:"`, "stopped tracking", "does not prove", "nor that no fee was charged"}},
		{"F6", "StatusInvalidTransaction", []string{`"Expired:"`, "not the network's"}},
		{"F6", "package", []string{"Outcome.Expired", "not proof that the network refused it"}},
		// No InvalidTransaction proves a refusal: the indexer's rejection
		// it comes from is not final.
		{"DOC-2", "OutcomeInvalidTransaction", []string{"Whatever the reason", "indexer.TransactionRejected", "a member tried earlier may have admitted the transaction", "spend the same inputs", "can pay twice"}},
		{"DOC-2", "StatusInvalidTransaction", []string{"not proof that the transaction cannot commit"}},
		{"DOC-2", "TransactionStatus.IsFinal", []string{"Rejected and InvalidTransaction are final only in the wallet's record, not settled network outcomes", "see OutcomeRejected and OutcomeInvalidTransaction"}},
		{"DOC-2", "Outcome.IsFinal", []string{"OutcomeRejected and OutcomeInvalidTransaction are final only in that sense, not settled network outcomes"}},
		{"DOC-2", "package", []string{"An InvalidTransaction, whatever its reason, is the wallet giving up", "which is not final"}},
		// An InvalidTransaction read without its reason is undecided.
		{"PAY-2", "Outcome.InvalidReason", []string{"Expired reads false even for an expired transaction"}},
		{"PAY-2", "Outcome.Expired", []string{"false when InvalidReason was not read", "A false Expired does not mean the network refused"}},
		{"PAY-2", "TransactionWaitResultResponse.Outcome", []string{"Expired is false even for an expired transaction"}},
		{"PAY-2", "TransactionGetResultResponse.Outcome", []string{"Expired is false even for an expired transaction"}},
		{"PAY-2", "Client.WaitTransactionOutcome", []string{"If the follow-up of an InvalidTransaction fails, the call fails"}},
		// Only an indexer's Finalized Commit or max_epoch passing settles an
		// InvalidTransaction; the balance and the outputs' status cannot
		// show that it will not commit.
		{"R2-DOC-2", "OutcomeInvalidTransaction", []string{"Only two answers settle it", "an indexer's Finalized Commit", "checked with a validator node, not the indexer", "can show that it committed, never that it will not", "they read Unspent until it commits", "Until it is settled, make the replacement spend the same inputs"}},
		{"R2-DOC-2", "package", []string{"Only an indexer's Finalized Commit", "checked with a validator node", "never that it will not", "must spend the same inputs"}},
		// A relayed JSON-RPC error does not show that the daemon refused the
		// probe's credentials.
		{"R2-AUTH-RELAYED", "Client.AnonymousAuthAccepted", []string{"the daemon's own answer (HTTP 200) refused the credentials", "jsonrpc.Error.Relayed", "whatever its code"}},
		// A Key output may carry the payer's key; Spent proves nothing.
		{"PAY-1", "OutputInvalid", []string{"spend key is not the account's", "the Key may be the payer's own", "value and memo are still shown", "Never credit it"}},
		{"PAY-1", "UTXO.CreditProblem", []string{"SpendAuthKey alone does not show whose key it is", "so Invalid is refused", "the wallet holds it as the account's own"}},
		{"PAY-1", "UTXO.Auth", []string{"the payer chooses that key", "OutputInvalid"}},
		{"PAY-1", "OutputStatus", []string{"UTXO.CreditProblem refuses it"}},
		// With indexer_trust "verify", a freeze or unfreeze re-adopts an
		// Invalid output as Unspent without validating it again.
		{"R2-PAY-READOPT", "UTXO.CreditProblem", []string{`indexer_trust "verify"`, "the payer can freeze or unfreeze it", "without validating it again", "settle_held_spent and store_found_utxo", "both states may last less than one poll", "no payer can freeze", "review them by hand"}},
		{"R2-PAY-READOPT", "OutputSpent", []string{"when a freeze or unfreeze re-versions it", "held Unspent again", "without being validated again"}},
		{"R2-PAY-READOPT", "OutputInvalid", []string{"turns it Spent and then Unspent", "without validating it again"}},
		{"R2-PAY-READOPT", "package", []string{"lists an Invalid output Unspent again", "accept only resources no payer can freeze"}},
		// Consensus sequences an aborted transaction again until max_epoch,
		// and a shard group that prepared it can still finalize it as COMMIT
		// up to two epochs later: nothing is settled before the network's
		// epoch is more than 3 past max_epoch (upstream's
		// TRANSACTION_EXPIRY_GRACE_EPOCHS).
		{"R2-DOC-4", "OutcomeRejected", []string{"more than 3 epochs past the transaction's max_epoch", "TRANSACTION_EXPIRY_GRACE_EPOCHS", "sequences an aborted transaction again", "finalize it as COMMIT up to two epochs later", "a replacement must spend the same inputs"}},
		{"R2-NODES-2", "OutcomeInvalidTransaction", []string{"more than 3 epochs past its max_epoch"}},
		{"R2-NODES-2", "StatusRejected", []string{"Final in the wallet's record only", "more than 3 past its max_epoch", "see OutcomeRejected"}},
		{"R2-NODES-2", "package", []string{"more than 3 epochs past the\n// transaction's max_epoch", "the same holds for Rejected"}},
		// The streamed lists cap each entry, and relayed codes are not the
		// daemon's.
		{"R2-DOC-4", "WithMaxResponseBytes", []string{"but each entry is"}},
		{"R2-DOC-4", "Client.ListStealthUTXOs", []string{"but each output is"}},
		{"R2-DOC-4", "Client.ListTransactions", []string{"but each record is"}},
		{"R2-DOC-4", "package", []string{"Each entry of those lists is still held to the limit", "comes with another status was written by a proxy", "jsonrpc.ErrorCode also reports a proxy's code"}},
		{"PAY-3", "OutputSpent", []string{"does not show that this wallet spent it"}},
		{"PAY-3", "UTXO.CreditProblem", []string{"Spent is refused too", "one first seen Spent or Invalid needs manual review", "do not call CreditProblem again to take the count back"}},
		{"PAY-1", "package", []string{"Invalid, as an output whose spend key the payer chose is", "first seen Unspent or LockedForSpend with no problem, and only once IsOnChain is set", "one first seen Spent or Invalid needs manual review"}},
		// A fee-intent commit does not prove that a payment was not made:
		// the wallet merges a native-XTR stealth transfer into the fee
		// intent, payments included, and leaves the main intent empty.
		{"R3-FEE-INTENT", "OutcomeOnlyFeeAccepted", []string{"this does not prove that a payment was not made", "is_allowed_in_fee_intent", "generate_merged_transfer_transaction", "merge_candidate check in StealthTransferApi::transfer", "decided after its inputs are selected", "no field of the request or the response says which shape was sent", "Result.Result.Diff", "do not send it again until then"}},
		{"R3-FEE-INTENT", "StatusOnlyFeeAccepted", []string{"this does not prove that a payment was not made", "see OutcomeOnlyFeeAccepted"}},
		{"R3-FEE-INTENT", "ResultAcceptFeeRejectRest", []string{"The fee intent may hold more than the fee", "see OutcomeOnlyFeeAccepted"}},
		{"R3-FEE-INTENT", "TransactionResult.Diff", []string{"which may include payments"}},
		{"R3-FEE-INTENT", "OutcomeInvalidTransaction", []string{"or only its fee intent, which may hold the payment: see OutcomeOnlyFeeAccepted"}},
		{"R3-FEE-INTENT", "package", []string{"the fee intent can hold a whole merged stealth transfer, so it does not prove that a payment was not made"}},
		// The balance is not a spendable or creditable figure.
		{"PAY-4", "BalanceEntry", []string{"frozen outputs", "condition tree a payer may still satisfy", "neither a spendable nor a creditable figure"}},
		{"PAY-4", "BalanceEntry.Total", []string{"It is not what the wallet can spend"}},
		// The daemon answers a wrong path with its web UI, not 404.
		{"DOC-8", "IsNotFound", []string{"HTTP 200 HTML page the daemon itself answers a wrong URL path with"}},
		{"DOC-8", "New", []string{"answers it with its web UI (HTTP 200, HTML)", "only a proxy answers it with 404"}},
		{"DOC-8", "package", []string{"(the daemon's web UI page), not as a 404"}},
		// The endpoint path rule.
		{"CF-3", "New", []string{"appended only when the URL has no path", `"https://host/walletd" posts to /walletd`, "/walletd/json_rpc"}},
		{"CF-3", "package", []string{`New appends /json_rpc only to a URL with no path (or only "/")`}},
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
			if !strings.Contains(flatDoc(text), flatDoc(phrase)) {
				t.Errorf("%s: the doc of %s no longer says %q", tc.finding, tc.decl, phrase)
			}
		}
	}

	// Claims review findings removed because they are false must not come
	// back, next to the corrected wording or anywhere else.
	src, err := os.ReadFile("doc.go")
	if err != nil {
		t.Fatal(err)
	}
	docs["package"] = string(src)
	for _, tc := range []struct{ finding, decl, phrase string }{
		// Whoever holds an output's Key may be the payer.
		{"PAY-1", "", "only the receiving account's key can spend it"},
		{"PAY-1", "", "leaves it to the receiving account alone"},
		{"R2-PAY-READOPT", "", "only the account's key could spend it"},
		// A fee-intent commit can hold the payment, and the network allows
		// most instructions, not any, in a fee intent.
		{"R3-FEE-INTENT", "", "nothing else was committed"},
		{"R3-FEE-INTENT", "", "only the fee instructions were"},
		{"R3-FEE-INTENT", "", "can put any instructions in its fee intent"},
		// The balance and the outputs' status do not settle an
		// InvalidTransaction.
		{"R2-DOC-2", "", "Settle it by the balance"},
		{"R2-DOC-2", "OutcomeInvalidTransaction", "check the account's balance"},
		{"R2-DOC-2", "OutcomeInvalidTransaction", "until it reports a final result"},
		// max_epoch passing does not settle an aborted or unanswered
		// transaction: a COMMIT can finalize up to two epochs past it.
		{"R2-NODES-2", "", "max_epoch has passed"},
		{"R2-NODES-2", "", "max_epoch passing"},
		{"R2-NODES-2", "", "(up to its max_epoch) having passed"},
	} {
		for decl, text := range docs {
			if tc.decl != "" && decl != tc.decl {
				continue
			}
			if strings.Contains(flatDoc(text), flatDoc(tc.phrase)) {
				t.Errorf("%s: the doc of %s says %q again", tc.finding, decl, tc.phrase)
			}
		}
	}
}

// flatDoc removes comment markers and collapses whitespace, so a pinned
// phrase matches however the comment is wrapped.
func flatDoc(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "//", " ")), " ")
}
