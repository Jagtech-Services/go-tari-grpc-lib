package walletd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// The golden fixtures in testdata/golden hold, for each typed method, the
// params it must send (requests/<method>.json) and a result as the daemon
// writes it (responses/<method>.json). They follow the upstream Rust types at
// ootle.UpstreamVersion field for field and in declaration order (serde's
// output order), with valid ids, keys and addresses.

type goldenCase struct {
	method string
	// call invokes the typed method with the values of the request fixture.
	call func(t *testing.T, c *Client) error
	// result, if not nil, returns a new value of the result's Go type for
	// the decode and re-encode round trip.
	result func() any
}

func goldenCases(t *testing.T) []goldenCase {
	ctx := context.Background()
	comp := mustComponent(t, walletComponent)
	claim, _ := ParsePublicKey(claimKey)
	tx1, _ := ParseTransactionID(txID1)
	id1, _ := ParseUTXOID(utxoID1)
	id2, _ := ParseUTXOID(utxoID2)
	payerPub, _ := ParsePublicKey(payerKey)
	native := mustResource(t, nativeRes)
	ptr := func(s string) *string { return &s }
	msg, _ := ootle.NewMessageMemo("thanks!")
	return []goldenCase{
		{MethodAuthRequest, func(t *testing.T, c *Client) error {
			_, err := c.RequestToken(ctx, PermStealthUtxos(CrudRead, nil), PermAccounts(CrudRead, &comp), PermAdmin(),
				PermVnFees(VnFeesClaim, &claim), PermSubstates(), PermTransactionRequests(TxRequestApprove), PermWebrtc())
			return err
		}, func() any { return new(authLoginResponse) }},
		{MethodAuthMethod, func(t *testing.T, c *Client) error {
			_, err := c.AuthMethod(ctx)
			return err
		}, func() any { return new(authGetMethodResponse) }},
		{MethodAuthCreateAPIKey, func(t *testing.T, c *Client) error {
			exp := int64(1900000000)
			_, err := c.CreateAPIKey(ctx, AuthCreateAPIKeyRequest{
				Name:        "gateway",
				Permissions: []string{PermStealthUtxos(CrudRead, nil).String(), PermAccounts(CrudRead, &comp).String()},
				ExpiresAt:   &exp,
			})
			return err
		}, func() any { return new(AuthCreateAPIKeyResponse) }},
		{MethodAuthListAPIKeys, func(t *testing.T, c *Client) error {
			_, err := c.ListAPIKeys(ctx, true)
			return err
		}, func() any { return new(AuthListAPIKeysResponse) }},
		{MethodAuthRevokeAPIKey, func(t *testing.T, c *Client) error {
			return c.RevokeAPIKey(ctx, 7)
		}, nil},
		{MethodWalletGetInfo, func(t *testing.T, c *Client) error {
			_, err := c.WalletInfo(ctx)
			return err
		}, func() any { return new(WalletGetInfoResponse) }},
		{MethodAccountsGet, func(t *testing.T, c *Client) error {
			_, err := c.GetAccount(ctx, AccountByAddress(comp))
			return err
		}, func() any { return new(AccountGetResponse) }},
		{MethodAccountsGetDefault, func(t *testing.T, c *Client) error {
			_, err := c.GetDefaultAccount(ctx)
			return err
		}, func() any { return new(AccountGetResponse) }},
		{MethodAccountsList, func(t *testing.T, c *Client) error {
			_, err := c.ListAccounts(ctx, 0, 20)
			return err
		}, func() any { return new(AccountsListResponse) }},
		{MethodAccountsCreate, func(t *testing.T, c *Client) error {
			isDefault, index := false, uint64(7)
			_, err := c.CreateAccount(ctx, AccountsCreateRequest{AccountName: ptr("savings"), IsDefault: &isDefault, KeyIndex: &index})
			return err
		}, func() any { return new(AccountsCreateResponse) }},
		{MethodAccountsCreateOrGet, func(t *testing.T, c *Client) error {
			ref, isDefault := AccountByName("payments"), true
			_, err := c.CreateOrGetAccount(ctx, AccountsCreateOrGetRequest{Account: &ref, IsDefault: &isDefault})
			return err
		}, func() any { return new(AccountsCreateOrGetResponse) }},
		{MethodAccountsGetBalances, func(t *testing.T, c *Client) error {
			ref := AccountByName("faucet-operator")
			_, err := c.GetBalances(ctx, AccountsGetBalancesRequest{Account: &ref})
			return err
		}, func() any { return new(AccountsGetBalancesResponse) }},
		{MethodAccountsGetBalanceChanges, func(t *testing.T, c *Client) error {
			src := BalanceChangeTransaction
			_, err := c.GetBalanceChanges(ctx, AccountsGetBalanceChangesRequest{
				Account: AccountByAddress(comp), Limit: 50, ResourceAddress: &native, TransactionID: &tx1, SourceType: &src,
			})
			return err
		}, func() any { return new(AccountsGetBalanceChangesResponse) }},
		{MethodAccountsTransfer, func(t *testing.T, c *Client) error {
			ref := AccountByName("payments")
			_, err := c.Transfer(ctx, AccountsTransferRequest{
				Account: &ref, Amount: mustAmount(t, "1000"), ResourceAddress: native, DestinationPublicKey: payerPub, MaxFee: 2000,
			})
			return err
		}, func() any { return new(AccountsTransferResponse) }},
		{MethodAccountsStealthTransfer, func(t *testing.T, c *Client) error {
			_, err := c.StealthTransfer(ctx, StealthTransferRequest{
				OwnerAccount:    AccountByName("payments"),
				FeeParams:       TransferFeeParams{InputSelection: InputsPreferRevealed},
				InputSelection:  InputsConfidentialOnly,
				Inputs:          []UTXOAddress{{ResourceAddress: native, ID: id1}, {ResourceAddress: native, ID: id2}},
				ResourceAddress: native,
				BadgeUsage:      BadgeResource(mustResource(t, otherRes)),
				Transfers: []StealthTransfer{
					{DestinationAddress: mustAddress(t, payerAddr), BlindedOutputAmount: 1500000, OutputMemo: &msg, DestinationTag: ptr(invoiceTag)},
					{DestinationAddress: mustAddress(t, walletAddr), BlindedOutputAmount: 250, RevealedOutputAmount: mustAmount(t, "10"), AttachSenderAddress: true},
				},
				MaxFee: 87654,
			})
			return err
		}, func() any { return new(StealthTransferResponse) }},
		{MethodStealthUTXOsList, func(t *testing.T, c *Client) error {
			status := OutputUnspent
			utxos, err := c.ListStealthUTXOs(ctx, StealthUTXOsListRequest{ResourceAddress: native, AccountAddress: &comp, FilterByStatus: &status}, nil)
			if err == nil && len(utxos) != 3 {
				t.Errorf("%d utxos", len(utxos))
			}
			return err
		}, func() any { return new(StealthUTXOsListResponse) }},
		{MethodResourcesGet, func(t *testing.T, c *Client) error {
			_, err := c.GetResource(ctx, mustResource(t, otherRes))
			return err
		}, func() any { return new(resourcesGetResponse) }},
		{MethodTransactionsSubmit, func(t *testing.T, c *Client) error {
			resp, err := c.SubmitTransaction(ctx, TransactionSubmitRequest{
				Transaction:  goldenTransaction(t, MethodTransactionsSubmit),
				SealSigner:   KeyID{Branch: KeyBranchAccount, Index: 0},
				DetectInputs: true,
				LockIDs:      []int32{7},
			})
			if err == nil && resp.TransactionID != tx1 {
				t.Errorf("transaction id %s", resp.TransactionID)
			}
			return err
		}, func() any { return new(TransactionSubmitResponse) }},
		{MethodTransactionsSubmitDryRun, func(t *testing.T, c *Client) error {
			no := false
			sig, _ := ParseSr25519Signature(strings.Repeat("5c", 32) + strings.Repeat("0a", 32))
			resp, err := c.DryRun(ctx, TransactionSubmitRequest{
				Transaction:                goldenTransaction(t, MethodTransactionsSubmitDryRun),
				SealSigner:                 KeyID{Branch: KeyBranchAccount, Index: 0},
				OtherSigners:               []KeyID{{Imported: true, LocalKeyID: 3}},
				Signatures:                 []TransactionSignature{{PublicKey: payerPub, Signature: sig}},
				DetectInputsUseUnversioned: &no,
			})
			if err == nil && (resp.RequiredFees != 1235 || resp.Result.Finalize.Result.Kind != ResultAccept || len(resp.UpgradableComponents) != 1) {
				t.Errorf("dry run = %+v", resp)
			}
			return err
		}, func() any { return new(TransactionSubmitDryRunResponse) }},
		{MethodTransactionsSubmitManifest, func(t *testing.T, c *Client) error {
			resp, err := c.SubmitManifest(ctx, TransactionSubmitManifestRequest{
				Manifest:      "fn main() {\n    let account = var![\"account\"];\n    account.deposit_all();\n}\n",
				Variables:     map[string]string{"account": walletComponent},
				SigningKeyIDs: []KeyID{{Branch: KeyBranchAccount, Index: 1}},
				MaxFee:        2000,
				Blobs:         map[string][]byte{"logo": {0, 'a', 's', 'm', 1, 0, 0, 0}},
			})
			if err == nil && (resp.TransactionID.String() != txID2 || resp.Result != nil) {
				t.Errorf("manifest = %+v", resp)
			}
			return err
		}, func() any { return new(TransactionSubmitManifestResponse) }},
		{MethodTransactionsGet, func(t *testing.T, c *Client) error {
			resp, err := c.GetTransaction(ctx, tx1)
			if err == nil {
				if o, oerr := resp.Outcome(); oerr != nil || o.Kind != OutcomeAccepted || o.FinalFee != 1234 {
					t.Errorf("outcome = %+v, %v", o, oerr)
				}
			}
			return err
		}, func() any { return new(TransactionGetResponse) }},
		{MethodTransactionsGetResult, func(t *testing.T, c *Client) error {
			resp, err := c.GetTransactionResult(ctx, tx1)
			if err == nil {
				if o, oerr := resp.Outcome(); oerr != nil || o.Kind != OutcomeAccepted || o.FinalFee != 1234 {
					t.Errorf("outcome = %+v, %v", o, oerr)
				}
			}
			return err
		}, func() any { return new(TransactionGetResultResponse) }},
		{MethodTransactionsWaitResult, func(t *testing.T, c *Client) error {
			_, err := c.WaitTransactionResult(ctx, tx1, 30*time.Second)
			return err
		}, func() any { return new(TransactionWaitResultResponse) }},
		{MethodTransactionsList, func(t *testing.T, c *Client) error {
			status := StatusAccepted
			txs, err := c.ListTransactions(ctx, TransactionGetAllRequest{Status: &status, Account: &comp}, nil)
			if err == nil && len(txs) != 2 {
				t.Errorf("%d transactions", len(txs))
			}
			return err
		}, func() any { return new(TransactionGetAllResponse) }},
		{MethodSubstatesGet, func(t *testing.T, c *Client) error {
			resp, err := c.GetSubstate(ctx, SubstateID(walletComponent))
			if err == nil && (resp.LocalRecord == nil || resp.SubstateFromRemote == nil || resp.SubstateFromRemote.ValueType() != "Component") {
				t.Errorf("substate = %+v", resp)
			}
			return err
		}, func() any { return new(SubstatesGetResponse) }},
		{MethodSubstatesList, func(t *testing.T, c *Client) error {
			typ, limit, offset := SubstateComponent, uint64(50), uint64(100)
			var zero Hash32
			resp, err := c.ListSubstates(ctx, SubstatesListRequest{FilterByTemplate: &zero, FilterByType: &typ, Limit: &limit, Offset: &offset})
			if err == nil && len(resp.Substates) != 2 {
				t.Errorf("%d substates", len(resp.Substates))
			}
			return err
		}, func() any { return new(SubstatesListResponse) }},
	}
}

// goldenTransaction returns the transaction of method's request fixture.
func goldenTransaction(t *testing.T, method string) json.RawMessage {
	t.Helper()
	var req struct {
		Transaction json.RawMessage `json:"transaction"`
	}
	if err := json.Unmarshal(readGolden(t, "requests", method), &req); err != nil {
		t.Fatal(err)
	}
	return req.Transaction
}

func readGolden(t *testing.T, kind, method string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "golden", kind, method+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestGolden_Requests: each typed method sends exactly the request fixture's
// JSON (same members, same order) and decodes the response fixture.
func TestGolden_Requests(t *testing.T) {
	for _, gc := range goldenCases(t) {
		t.Run(gc.method, func(t *testing.T) {
			want := compactJSON(t, readGolden(t, "requests", gc.method))
			f := newFakeWalletd(t, map[string]handler{gc.method: rawResult(string(readGolden(t, "responses", gc.method)))})
			if err := gc.call(t, f.client(t, WithAPIKey("tw_key"), WithNetwork(ootle.Esmeralda))); err != nil {
				t.Fatal(err)
			}
			if got := f.paramsOf(t, gc.method); got != want {
				t.Errorf("params =\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// TestGolden_Responses: each result type decodes its fixture and encodes it
// back to the same JSON.
func TestGolden_Responses(t *testing.T) {
	for _, gc := range goldenCases(t) {
		if gc.result == nil {
			continue
		}
		t.Run(gc.method, func(t *testing.T) {
			data := readGolden(t, "responses", gc.method)
			v := gc.result()
			if err := json.Unmarshal(data, v); err != nil {
				t.Fatal(err)
			}
			out, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := compactJSON(t, out), compactJSON(t, data); got != want {
				t.Errorf("round trip =\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// TestGolden_Coverage: every typed method has a case and fixtures, and every
// fixture belongs to a case.
func TestGolden_Coverage(t *testing.T) {
	cases := map[string]bool{}
	for _, gc := range goldenCases(t) {
		cases[gc.method] = true
	}
	for method := range typedMethods {
		if !cases[method] {
			t.Errorf("typed method %s has no golden case", method)
		}
	}
	for _, kind := range []string{"requests", "responses"} {
		entries, err := os.ReadDir(filepath.Join("testdata", "golden", kind))
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, e := range entries {
			method := strings.TrimSuffix(e.Name(), ".json")
			seen[method] = true
			if !cases[method] {
				t.Errorf("%s/%s belongs to no case", kind, e.Name())
			}
		}
		for method := range cases {
			if !seen[method] {
				t.Errorf("no %s fixture for %s", kind, method)
			}
		}
	}
}

// TestGolden_UTXOs checks what the stealth_utxos.list fixture's outputs mean.
func TestGolden_UTXOs(t *testing.T) {
	var resp StealthUTXOsListResponse
	if err := json.Unmarshal(readGolden(t, "responses", MethodStealthUTXOsList), &resp); err != nil {
		t.Fatal(err)
	}
	u := resp.UTXOs
	if len(u) != 3 {
		t.Fatalf("%d utxos", len(u))
	}
	if string(u[0].DestinationTag()) != invoiceTag || u[0].CreditProblem(nativeRes) != "" {
		t.Errorf("utxo 0: tag %q, problem %q", u[0].DestinationTag(), u[0].CreditProblem(nativeRes))
	}
	sender, err := u[1].Sender()
	if err != nil {
		t.Fatal(err)
	}
	fromMemo, ok := u[1].Memo.SenderAddress(ootle.Esmeralda)
	if !ok || fromMemo != sender || sender.String() != payerAddr {
		t.Errorf("utxo 1: sender %s, memo names %s", sender, fromMemo)
	}
	if u[1].Auth.Kind != ootle.SpendAuthKeyAndScript || !strings.Contains(u[1].CreditProblem(nativeRes), "KeyAndScript") {
		t.Errorf("utxo 1: %q", u[1].CreditProblem(nativeRes))
	}
	if !u[2].IsBurnt || !strings.Contains(u[2].CreditProblem(nativeRes), "burnt") {
		t.Errorf("utxo 2: %q", u[2].CreditProblem(nativeRes))
	}
}
