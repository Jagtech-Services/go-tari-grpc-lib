package walletd

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// otherAccountJSON is a view-only account (payer's key and address) whose key
// id has its number as a string, as upstream's str_number accepts.
const otherAccountJSON = `{"account":{"name":null,"component_address":"` + payerComponent + `",` +
	`"view_only_key_id":{"Imported":{"local_key_id":"3"}},"owner_key_id":null,` +
	`"owner_public_key":"` + payerKey + `","birthday_epoch":0,"is_confirmed_on_chain":false,"is_default":false},` +
	`"address":"` + payerAddr + `"}`

func TestGetAccount(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{MethodAccountsGet: rawResult(accountJSON)})
	resp, err := f.client(t, WithAPIKey("k")).GetAccount(context.Background(), AccountByName("payments"))
	if err != nil {
		t.Fatal(err)
	}
	a := resp.Account
	if a.Name == nil || *a.Name != "payments" || a.ComponentAddress.String() != walletComponent ||
		a.OwnerPublicKey.String() != walletOwnerKey || a.BirthdayEpoch != 1234 || !a.IsConfirmedOnChain || !a.IsDefault || a.IsViewOnly() {
		t.Errorf("account = %+v", a)
	}
	if a.ViewOnlyKeyID != (KeyID{Branch: KeyBranchViewOnlyKey}) || a.OwnerKeyID == nil || *a.OwnerKeyID != (KeyID{Branch: KeyBranchAccount}) {
		t.Errorf("key ids = %+v %+v", a.ViewOnlyKeyID, a.OwnerKeyID)
	}
	if resp.Address.String() != walletAddr || resp.Address.Network() != ootle.Esmeralda {
		t.Errorf("address = %s", resp.Address)
	}
	// The wallet's account component is derived from its owner key.
	if resp.Address.AccountComponentAddress() != a.ComponentAddress {
		t.Errorf("component %s, derived %s", a.ComponentAddress, resp.Address.AccountComponentAddress())
	}

	// A view-only account with string numbers decodes too.
	f.setHandler(MethodAccountsGet, rawResult(otherAccountJSON))
	resp, err = f.client(t, WithAPIKey("k")).GetAccount(context.Background(), AccountByAddress(mustComponent(t, payerComponent)))
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Account.IsViewOnly() || resp.Account.Name != nil || resp.Account.ViewOnlyKeyID != (KeyID{Imported: true, LocalKeyID: 3}) {
		t.Errorf("account = %+v", resp.Account)
	}
}

func TestGetAccount_Refused(t *testing.T) {
	// The address of another account.
	mismatch := strings.Replace(accountJSON, walletAddr, payerAddr, 1)
	for _, tc := range []struct {
		name, result, want string
	}{
		{"address of another account", mismatch, "does not carry its owner public key"},
		// The owner key matches the address, but the component is another
		// account's: payments to the address would land elsewhere.
		{"component of another account", strings.Replace(accountJSON, walletComponent, payerComponent, 1),
			"account " + payerComponent + " is not the component its owner public key derives (" + walletComponent + ")"},
		{"no address", strings.Replace(accountJSON, `"address":"`+walletAddr+`"`, `"address":null`, 1), `null "address"`},
		{"invalid address", strings.Replace(accountJSON, walletAddr, "otl_esm_1nope", 1), "decode result"},
		{"no owner key", strings.Replace(accountJSON, `"owner_public_key":"`+walletOwnerKey+`",`, "", 1), `missing "owner_public_key"`},
		{"short owner key", strings.Replace(accountJSON, walletOwnerKey, "abcd", 1), "decode result"},
		{"bad component", strings.Replace(accountJSON, walletComponent, "component_ab", 1), "decode result"},
		{"no view key id", strings.Replace(accountJSON, `"view_only_key_id":{"Derived":{"key_branch":"view_only_key","index":0}},`, "", 1), `missing "view_only_key_id"`},
		{"bad key id", strings.Replace(accountJSON, `{"Derived":{"key_branch":"view_only_key","index":0}}`, `{"Derived":{"index":0}}`, 1), "key_branch"},
		{"no account", `{"address":"` + walletAddr + `"}`, `missing "account"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{MethodAccountsGet: rawResult(tc.result)})
			_, err := f.client(t, WithAPIKey("k")).GetAccount(context.Background(), AccountByName("payments"))
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "walletd: accounts.get") {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}

	f := newFakeWalletd(t, map[string]handler{MethodAccountsGet: rpcError(404, "Account not found")})
	if _, err := f.client(t, WithAPIKey("k")).GetAccount(context.Background(), AccountByName("nope")); !IsNotFound(err) {
		t.Errorf("err = %v", err)
	}
}

func TestAccounts_OtherMethods(t *testing.T) {
	ctx := context.Background()
	f := newFakeWalletd(t, map[string]handler{
		MethodAccountsGetDefault:  rawResult(accountJSON),
		MethodAccountsList:        rawResult(`{"accounts":[` + accountJSON + `,` + otherAccountJSON + `],"total":2}`),
		MethodAccountsCreate:      rawResult(otherAccountJSON),
		MethodAccountsCreateOrGet: rawResult(strings.TrimSuffix(accountJSON, "}") + `,"created":false}`),
	})
	c := f.client(t, WithAPIKey("k"))

	if _, err := c.GetDefaultAccount(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := c.ListAccounts(ctx, 5, 10)
	if err != nil || len(list.Accounts) != 2 || list.Total != 2 || list.Accounts[1].Address.String() != payerAddr {
		t.Fatalf("ListAccounts = %+v, %v", list, err)
	}
	if got := f.paramsOf(t, MethodAccountsList); got != `{"offset":5,"limit":10}` {
		t.Errorf("params = %s", got)
	}

	name := "savings"
	isDefault := false
	index := uint64(7)
	created, err := c.CreateAccount(ctx, AccountsCreateRequest{AccountName: &name, IsDefault: &isDefault, KeyIndex: &index})
	if err != nil || created.Account.ComponentAddress.String() != payerComponent {
		t.Fatalf("CreateAccount = %+v, %v", created, err)
	}
	if got := f.paramsOf(t, MethodAccountsCreate); got != `{"account_name":"savings","is_default":false,"key_index":7}` {
		t.Errorf("params = %s", got)
	}
	if _, err := c.CreateAccount(ctx, AccountsCreateRequest{}); err != nil {
		t.Fatal(err)
	}
	if got := f.paramsOf(t, MethodAccountsCreate); got != `{"account_name":null,"is_default":null,"key_index":null}` {
		t.Errorf("params = %s", got)
	}

	ref := AccountByName("payments")
	got, err := c.CreateOrGetAccount(ctx, AccountsCreateOrGetRequest{Account: &ref})
	if err != nil || got.Created || got.Account.ComponentAddress.String() != walletComponent {
		t.Fatalf("CreateOrGetAccount = %+v, %v", got, err)
	}
	if got := f.paramsOf(t, MethodAccountsCreateOrGet); got != `{"account":{"Name":"payments"},"is_default":null,"key_index":null}` {
		t.Errorf("params = %s", got)
	}

	// A list entry whose address is not its account's fails the list.
	f.setHandler(MethodAccountsList, rawResult(`{"accounts":[`+strings.Replace(accountJSON, walletAddr, payerAddr, 1)+`],"total":1}`))
	if _, err := c.ListAccounts(ctx, 0, 10); err == nil {
		t.Error("a mismatched account was listed")
	}
	// created is required.
	f.setHandler(MethodAccountsCreateOrGet, rawResult(accountJSON))
	if _, err := c.CreateOrGetAccount(ctx, AccountsCreateOrGetRequest{}); err == nil || !strings.Contains(err.Error(), `"created"`) {
		t.Errorf("err = %v", err)
	}
	if got := f.paramsOf(t, MethodAccountsCreateOrGet); got != `{"account":null,"is_default":null,"key_index":null}` {
		t.Errorf("params = %s", got)
	}
}

func TestKeyID_JSON(t *testing.T) {
	for _, tc := range []struct {
		in, out string
		want    KeyID
	}{
		{`{"Derived":{"key_branch":"account","index":0}}`, `{"Derived":{"key_branch":"account","index":0}}`, KeyID{Branch: KeyBranchAccount}},
		{`{"Derived":{"key_branch":"stealth_mask","index":"18446744073709551615"}}`, `{"Derived":{"key_branch":"stealth_mask","index":18446744073709551615}}`, KeyID{Branch: KeyBranchStealthMask, Index: 1<<64 - 1}},
		{`{"Imported":{"local_key_id":42}}`, `{"Imported":{"local_key_id":42}}`, KeyID{Imported: true, LocalKeyID: 42}},
	} {
		var k KeyID
		if err := json.Unmarshal([]byte(tc.in), &k); err != nil || k != tc.want {
			t.Errorf("Unmarshal(%s) = %+v, %v", tc.in, k, err)
		}
		if out, err := json.Marshal(k); err != nil || string(out) != tc.out {
			t.Errorf("Marshal(%+v) = %s, %v", k, out, err)
		}
	}
	for _, bad := range []string{`null`, `{}`, `"account"`, `{"Derived":null}`, `{"Derived":{"key_branch":"account"}}`,
		`{"Derived":{"key_branch":"account","index":-1}}`, `{"Imported":{}}`, `{"Derived":{},"Imported":{}}`, `{"Other":{}}`} {
		var k KeyID
		if err := json.Unmarshal([]byte(bad), &k); err == nil {
			t.Errorf("Unmarshal(%s) = %+v", bad, k)
		}
	}
	if _, err := json.Marshal(KeyID{}); err == nil {
		t.Error("a derived key id without a branch marshalled")
	}
}

// The faucet's balance fixture: the native resource with its whole balance
// blinded.
const faucetBalances = `{"address":"` + walletComponent + `","balances":[` +
	`{"vault_address":"` + vaultID1 + `","resource_address":"` + nativeRes + `","balance":"0","resource_type":"Stealth",` +
	`"confidential_balance":"1000000000","token_symbol":"tXTR","divisibility":6},` +
	`{"vault_address":null,"resource_address":"` + otherRes + `","balance":"25","resource_type":"Fungible",` +
	`"confidential_balance":"0","token_symbol":null,"divisibility":2}]}`

func TestGetBalances(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{MethodAccountsGetBalances: rawResult(faucetBalances)})
	c := f.client(t, WithAPIKey("k"))
	ctx := context.Background()
	ref := AccountByName("faucet-operator")
	resp, err := c.GetBalances(ctx, AccountsGetBalancesRequest{Account: &ref})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.paramsOf(t, MethodAccountsGetBalances); got != `{"account":{"Name":"faucet-operator"},"refresh":false}` {
		t.Errorf("params = %s", got)
	}
	native, ok := resp.Find(mustResource(t, nativeRes))
	if !ok {
		t.Fatal("no native balance")
	}
	// The spendable stealth balance is the confidential one.
	if native.Balance.String() != "0" || native.ConfidentialBalance.String() != "1000000000" || native.ResourceType != ResourceStealth ||
		native.TokenSymbol == nil || *native.TokenSymbol != "tXTR" || native.Divisibility != 6 || native.VaultAddress == nil {
		t.Errorf("native = %+v", native)
	}
	if total, ok := native.Total(); !ok || total.String() != "1000000000" {
		t.Errorf("Total = %s, %v", total, ok)
	}
	other, ok := resp.Find(mustResource(t, otherRes))
	if !ok || other.VaultAddress != nil || other.TokenSymbol != nil || other.ResourceType != ResourceFungible {
		t.Errorf("other = %+v", other)
	}

	// The default account, refreshed.
	if _, err := c.GetBalances(ctx, AccountsGetBalancesRequest{Refresh: true}); err != nil {
		t.Fatal(err)
	}
	if got := f.paramsOf(t, MethodAccountsGetBalances); got != `{"account":null,"refresh":true}` {
		t.Errorf("params = %s", got)
	}

	// No entry for a resource the account never held.
	f.setHandler(MethodAccountsGetBalances, rawResult(`{"address":"`+walletComponent+`","balances":[]}`))
	resp, err = c.GetBalances(ctx, AccountsGetBalancesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp.Find(mustResource(t, nativeRes)); ok {
		t.Error("found a native balance in an empty list")
	}

	// Malformed entries fail.
	for _, bad := range []string{
		`{"address":"` + walletComponent + `"}`,
		`{"address":"` + walletComponent + `","balances":[{"resource_address":"` + nativeRes + `","balance":"0","resource_type":"Stealth","divisibility":6}]}`,
		`{"address":"` + walletComponent + `","balances":[{"resource_address":"` + nativeRes + `","balance":"-1","resource_type":"Stealth","confidential_balance":"0","divisibility":6}]}`,
	} {
		f.setHandler(MethodAccountsGetBalances, rawResult(bad))
		if _, err := c.GetBalances(ctx, AccountsGetBalancesRequest{}); err == nil {
			t.Errorf("decoded %s", bad)
		}
	}
	empty := ComponentAddressOrName{}
	if _, err := c.GetBalances(ctx, AccountsGetBalancesRequest{Account: &empty}); err == nil {
		t.Error("an empty account reference was sent")
	}
}

func TestGetBalanceChanges(t *testing.T) {
	change := `{"id":9,"account_address":"` + walletComponent + `","vault_address":"` + vaultID1 + `","resource_address":"` + nativeRes + `",` +
		`"token_symbol":"tXTR","divisibility":6,"revealed_before":"0","revealed_after":"0","confidential_before":"10","confidential_after":"1000010",` +
		`"revealed_delta":"0","confidential_delta":"1000000","source":{"type":"Transaction","transaction_id":"` + txID1 + `"},` +
		`"transaction_id":"` + txID1 + `","created_at":"2026-12-01 10:11:12.123456"}`
	scan := strings.Replace(strings.Replace(change, `{"type":"Transaction","transaction_id":"`+txID1+`"}`, `{"type":"Scan"}`, 1),
		`"transaction_id":"`+txID1+`"`, `"transaction_id":null`, 1)
	f := newFakeWalletd(t, map[string]handler{MethodAccountsGetBalanceChanges: rawResult(`{"changes":[` + change + `,` + scan + `],"total":40}`)})
	c := f.client(t, WithAPIKey("k"))
	ctx := context.Background()
	res := mustResource(t, nativeRes)
	src := BalanceChangeTransaction
	resp, err := c.GetBalanceChanges(ctx, AccountsGetBalanceChangesRequest{
		Account: AccountByAddress(mustComponent(t, walletComponent)), Offset: 0, Limit: 2, ResourceAddress: &res, SourceType: &src,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.paramsOf(t, MethodAccountsGetBalanceChanges); got != `{"account":{"ComponentAddress":"`+walletComponent+`"},"offset":0,"limit":2,"resource_address":"`+nativeRes+`","transaction_id":null,"source_type":"Transaction"}` {
		t.Errorf("params = %s", got)
	}
	if resp.Total != 40 || len(resp.Changes) != 2 {
		t.Fatalf("resp = %+v", resp)
	}
	c0 := resp.Changes[0]
	if c0.ID != 9 || c0.ConfidentialDelta != "1000000" || c0.Source.Type != BalanceChangeTransaction || c0.Source.TransactionID == nil ||
		c0.Source.TransactionID.String() != txID1 || c0.CreatedAt != "2026-12-01 10:11:12.123456" || c0.ConfidentialAfter.String() != "1000010" {
		t.Errorf("change = %+v", c0)
	}
	if c1 := resp.Changes[1]; c1.Source.Type != BalanceChangeScan || c1.Source.TransactionID != nil || c1.TransactionID != nil {
		t.Errorf("scan = %+v", c1)
	}
	out, _ := json.Marshal(resp.Changes[1].Source)
	if string(out) != `{"type":"Scan"}` {
		t.Errorf("source = %s", out)
	}

	bad := strings.Replace(change, `{"type":"Transaction","transaction_id":"`+txID1+`"}`, `{"type":"Transaction"}`, 1)
	f.setHandler(MethodAccountsGetBalanceChanges, rawResult(`{"changes":[`+bad+`],"total":1}`))
	if _, err := c.GetBalanceChanges(ctx, AccountsGetBalanceChangesRequest{Account: AccountByName("x")}); err == nil {
		t.Error("a Transaction source without an id decoded")
	}
	if _, err := c.GetBalanceChanges(ctx, AccountsGetBalanceChangesRequest{}); err == nil {
		t.Error("an empty account reference was sent")
	}
}

func TestWalletInfo(t *testing.T) {
	for _, tc := range []struct {
		result     string
		network    ootle.Network
		networkErr bool
		compatible bool
	}{
		{`{"version":"0.57.0","network":"esmeralda","network_byte":38}`, ootle.Esmeralda, false, true},
		{`{"version":"0.57.3","network":"mainnet","network_byte":0}`, ootle.MainNet, false, true},
		{`{"version":"v0.57.1-rc.1","network":"Esmeralda","network_byte":38}`, ootle.Esmeralda, false, true},
		{`{"version":"0.58.0","network":"localnet","network_byte":16}`, ootle.LocalNet, false, false},
		{`{"version":"0.56.9","network":"igor","network_byte":36}`, ootle.Igor, false, false},
		{`{"version":"1.57.0","network":"igor","network_byte":36}`, ootle.Igor, false, false},
		{`{"version":"unknown","network":"esmeralda","network_byte":38}`, ootle.Esmeralda, false, false},
		{`{"version":"0.57.0","network":"mainnet","network_byte":38}`, 0, true, true},
		{`{"version":"0.57.0","network":"moon","network_byte":200}`, 0, true, true},
	} {
		f := newFakeWalletd(t, map[string]handler{MethodWalletGetInfo: rawResult(tc.result)})
		info, err := f.client(t).WalletInfo(context.Background())
		if err != nil {
			t.Fatalf("%s: %v", tc.result, err)
		}
		n, err := info.NetworkID()
		if (err != nil) != tc.networkErr || (!tc.networkErr && n != tc.network) {
			t.Errorf("%s: NetworkID = %v, %v", tc.result, n, err)
		}
		err = info.CheckCompatible()
		if (err == nil) != tc.compatible || (err != nil && !errors.Is(err, ErrIncompatibleVersion)) {
			t.Errorf("%s: CheckCompatible = %v", tc.result, err)
		}
		if err != nil && !strings.Contains(err.Error(), "daemon reports version "+strconv.Quote(info.Version)+", want 0.57.x") {
			t.Errorf("%s: CheckCompatible = %q, want it to name the version", tc.result, err)
		}
		if call := f.Calls()[0]; call.Auth != "" || compactJSON(t, call.Params) != `{}` {
			t.Errorf("call = %+v", call)
		}
	}
	for _, bad := range []string{`{"version":"0.57.0","network":"esmeralda"}`, `{"version":null,"network":"esmeralda","network_byte":38}`, `{"version":"0.57.0","network":"esmeralda","network_byte":300}`} {
		f := newFakeWalletd(t, map[string]handler{MethodWalletGetInfo: rawResult(bad)})
		if _, err := f.client(t).WalletInfo(context.Background()); err == nil {
			t.Errorf("decoded %s", bad)
		}
	}
}

func TestGetResource(t *testing.T) {
	const resource = `{"resource":{"resource_type":"Stealth","owner_rule":"None","access_rules":{"mintable":"DenyAll"},` +
		`"metadata":{"token_symbol":"tXTR"},"total_supply":"1000","view_key":null,"auth_hook":null,"divisibility":6}}`
	f := newFakeWalletd(t, map[string]handler{MethodResourcesGet: rawResult(resource)})
	r, err := f.client(t, WithAPIKey("k")).GetResource(context.Background(), mustResource(t, nativeRes))
	if err != nil {
		t.Fatal(err)
	}
	if r.ResourceType != ResourceStealth || string(r.OwnerRule) != `"None"` || r.TotalSupply == nil || r.TotalSupply.String() != "1000" ||
		r.ViewKey != nil || r.AuthHook != nil || r.Divisibility != 6 || string(r.Metadata) != `{"token_symbol":"tXTR"}` {
		t.Errorf("resource = %+v", r)
	}
	if got := f.paramsOf(t, MethodResourcesGet); got != `{"address":"`+nativeRes+`"}` {
		t.Errorf("params = %s", got)
	}
	f.setHandler(MethodResourcesGet, rawResult(`{"resource":{"resource_type":"Stealth"}}`))
	if _, err := f.client(t, WithAPIKey("k")).GetResource(context.Background(), mustResource(t, nativeRes)); err == nil {
		t.Error("a resource without its rules decoded")
	}
	f.setHandler(MethodResourcesGet, rpcError(404, "Resource not found"))
	if _, err := f.client(t, WithAPIKey("k")).GetResource(context.Background(), mustResource(t, otherRes)); !IsNotFound(err) {
		t.Errorf("err = %v", err)
	}
}

// TestAccount_Equal: two decodes of the same answer are Equal (never ==,
// since Name and OwnerKeyID are pointers), and SameAccount ignores what the
// wallet may change about an account while telling another account apart.
func TestAccount_Equal(t *testing.T) {
	decode := func(s string) AccountGetResponse {
		t.Helper()
		var r AccountGetResponse
		if err := json.Unmarshal([]byte(s), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	a, b := decode(accountJSON), decode(accountJSON)
	if !a.Equal(b) || !a.Account.Equal(b.Account) || !a.SameAccount(b) {
		t.Errorf("two decodes of one answer differ: %+v %+v", a, b)
	}
	renamed := decode(strings.Replace(accountJSON, `"name":"payments"`, `"name":"till"`, 1))
	if renamed.Equal(a) || !renamed.SameAccount(a) {
		t.Errorf("renamed: Equal %v, SameAccount %v", renamed.Equal(a), renamed.SameAccount(a))
	}
	notDefault := decode(strings.Replace(accountJSON, `"is_default":true`, `"is_default":false`, 1))
	if notDefault.Equal(a) || !notDefault.SameAccount(a) {
		t.Errorf("no longer default: Equal %v, SameAccount %v", notDefault.Equal(a), notDefault.SameAccount(a))
	}
	other := decode(otherAccountJSON)
	if other.Equal(a) || other.SameAccount(a) {
		t.Errorf("another account: Equal %v, SameAccount %v", other.Equal(a), other.SameAccount(a))
	}
	viewOnly := b
	viewOnly.Account.OwnerKeyID = nil
	if viewOnly.Equal(a) {
		t.Error("a view-only copy is Equal")
	}
	var zero Account
	if !zero.Equal(Account{}) || zero.Equal(a.Account) {
		t.Error("zero accounts")
	}
}

// TestParseComponentAddressOrName mirrors upstream's FromStr for
// ComponentAddressOrName: an address if ComponentAddress::from_str parses s
// (an optional "component_" prefix, then 64 hex digits of either case),
// otherwise a name.
func TestParseComponentAddressOrName(t *testing.T) {
	hexOnly := strings.TrimPrefix(walletComponent, "component_")
	for _, tc := range []struct {
		in, address, name string
	}{
		{walletComponent, walletComponent, ""},
		{hexOnly, walletComponent, ""},
		{"component_" + strings.ToUpper(hexOnly), walletComponent, ""},
		{"payments", "", "payments"},
		{"component_" + hexOnly[:62], "", "component_" + hexOnly[:62]},
		{"Component_" + hexOnly, "", "Component_" + hexOnly},
		{" " + walletComponent, "", " " + walletComponent},
		{"", "", ""},
	} {
		got := ParseComponentAddressOrName(tc.in)
		if a, ok := got.Address(); ok != (tc.address != "") || (ok && a.String() != tc.address) {
			t.Errorf("%q: address %v, %v; want %q", tc.in, a, ok, tc.address)
		}
		if n, ok := got.Name(); ok != (tc.address == "") || n != tc.name {
			t.Errorf("%q: name %q, %v; want %q", tc.in, n, ok, tc.name)
		}
	}
	// What GetAccount sends for each.
	f := newFakeWalletd(t, map[string]handler{MethodAccountsGet: rawResult(accountJSON)})
	c := f.client(t, WithAPIKey("k"))
	for in, want := range map[string]string{
		hexOnly:    `{"name_or_address":{"ComponentAddress":"` + walletComponent + `"}}`,
		"payments": `{"name_or_address":{"Name":"payments"}}`,
	} {
		if _, err := c.GetAccount(context.Background(), ParseComponentAddressOrName(in)); err != nil {
			t.Fatal(err)
		}
		if got := f.paramsOf(t, MethodAccountsGet); got != want {
			t.Errorf("%q: params = %s, want %s", in, got, want)
		}
	}
}

// TestWalletInfoErrorsAreRedacted: the version and network the daemon
// reports are text it chose, so the errors that quote them replace anything
// shaped like a token the wallet daemon issues, also one that a cut splits.
func TestWalletInfoErrorsAreRedacted(t *testing.T) {
	const secret = "s3cr3tT0kenBody"
	for _, info := range []WalletGetInfoResponse{
		{Version: "0.58.0-tw_" + secret, Network: "esmeralda tc_" + secret, NetworkByte: 0x26},
		{Version: "0.58.0-" + strings.Repeat("x", 46) + "-tw_" + secret + secret, Network: strings.Repeat("x", 20) + "-tw_" + secret + secret, NetworkByte: 0x26},
	} {
		if err := info.CheckCompatible(); !errors.Is(err, ErrIncompatibleVersion) || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "[redacted]") {
			t.Errorf("CheckCompatible(%q) = %v", info.Version, err)
		}
		if _, err := info.NetworkID(); err == nil || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "[redacted]") {
			t.Errorf("NetworkID(%q) = %v", info.Network, err)
		}
	}
}
