package walletd

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPermission_Forms(t *testing.T) {
	comp := mustComponent(t, walletComponent)
	res := mustResource(t, otherRes)
	key, err := ParsePublicKey(claimKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		p       Permission
		json    string
		grammar string
	}{
		{PermAdmin(), `"Admin"`, "admin"},
		{PermWebrtc(), `"Webrtc"`, "webrtc"},
		{PermAccounts(CrudRead, nil), `{"Accounts":["Read",null]}`, "accounts:read"},
		{PermAccounts(CrudUpdate, &comp), `{"Accounts":["Update","` + walletComponent + `"]}`, "accounts:update:" + walletComponent},
		{PermKeys(CrudCreate), `{"Keys":"Create"}`, "keys:create"},
		{PermTransactions(CrudRead), `{"Transactions":"Read"}`, "transactions:read"},
		{PermTransactionRequests(TxRequestApprove), `{"TransactionRequests":"Approve"}`, "transaction_requests:approve"},
		{PermSigningRequests(TxRequestCreate), `{"SigningRequests":"Create"}`, "signing_requests:create"},
		{PermTransfer(CrudCreate, nil), `{"Transfer":["Create",null]}`, "transfer:create"},
		{PermTransfer(CrudCreate, &comp), `{"Transfer":["Create","` + walletComponent + `"]}`, "transfer:create:" + walletComponent},
		{PermTemplates(CrudDelete), `{"Templates":"Delete"}`, "templates:delete"},
		{PermNfts(CrudRead, &res), `{"Nfts":["Read","` + otherRes + `"]}`, "nfts:read:" + otherRes},
		{PermConfidential(CrudRead, nil), `{"Confidential":["Read",null]}`, "confidential:read"},
		{PermStealthUtxos(CrudRead, nil), `{"StealthUtxos":["Read",null]}`, "stealth_utxos:read"},
		{PermStealthUtxos(CrudRead, &comp), `{"StealthUtxos":["Read","` + walletComponent + `"]}`, "stealth_utxos:read:" + walletComponent},
		{PermVnFees(VnFeesClaim, nil), `{"VnFees":["Claim",null]}`, "vn_fees:claim"},
		{PermVnFees(VnFeesRead, &key), `{"VnFees":["Read","` + claimKey + `"]}`, "vn_fees:read:" + claimKey},
		{PermSettings(CrudUpdate), `{"Settings":"Update"}`, "settings:update"},
		{PermAddressBook(CrudRead), `{"AddressBook":"Read"}`, "address_book:read"},
		{PermSubstates(), `{"Substates":"Read"}`, "substates:read"},
		{PermBurnProofs(), `{"BurnProofs":"Read"}`, "burn_proofs:read"},
		{PermSwapPools(), `{"SwapPools":"Read"}`, "swap_pools:read"},
		{PermResources(), `{"Resources":"Read"}`, "resources:read"},
	} {
		got, err := json.Marshal(tc.p)
		if err != nil || string(got) != tc.json {
			t.Errorf("Marshal(%s) = %s, %v; want %s", tc.grammar, got, err, tc.json)
		}
		var back Permission
		if err := json.Unmarshal([]byte(tc.json), &back); err != nil || back != tc.p {
			t.Errorf("Unmarshal(%s) = %#v, %v", tc.json, back, err)
		}
		if s := tc.p.String(); s != tc.grammar {
			t.Errorf("String() = %q, want %q", s, tc.grammar)
		}
		parsed, err := ParsePermission(tc.grammar)
		if err != nil || parsed != tc.p {
			t.Errorf("ParsePermission(%q) = %#v, %v", tc.grammar, parsed, err)
		}
		if tc.p.IsZero() {
			t.Errorf("%s IsZero", tc.grammar)
		}
	}
}

func TestPermission_Accessors(t *testing.T) {
	comp := mustComponent(t, walletComponent)
	p := PermStealthUtxos(CrudRead, &comp)
	if p.Variant() != "StealthUtxos" || p.Action() != "Read" || p.Scope() != walletComponent {
		t.Errorf("accessors = %q %q %q", p.Variant(), p.Action(), p.Scope())
	}
	if a := PermAdmin(); a.Action() != "" || a.Scope() != "" {
		t.Errorf("Admin accessors = %q %q", a.Action(), a.Scope())
	}
}

func TestParsePermission_Legacy(t *testing.T) {
	for in, want := range map[string]Permission{
		"validators:read":    PermVnFees(VnFeesRead, nil),
		"validators:create":  PermVnFees(VnFeesRead, nil),
		"validators:delete":  PermVnFees(VnFeesRead, nil),
		"validators:update":  PermVnFees(VnFeesClaim, nil),
		"  accounts:read  ":  PermAccounts(CrudRead, nil),
		"stealth_utxos:read": PermStealthUtxos(CrudRead, nil),
	} {
		got, err := ParsePermission(in)
		if err != nil || got != want {
			t.Errorf("ParsePermission(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
}

func TestParsePermission_Invalid(t *testing.T) {
	for _, in := range []string{
		"", "accounts", "admin:read", "webrtc:read", "nope:read", "accounts:write",
		"keys:read:" + walletComponent, // unscoped resource
		"transaction_requests:approve:" + walletComponent,
		"transaction_requests:update",
		"signing_requests:delete",
		"vn_fees:update",
		"vn_fees:read:not_a_key",
		"accounts:read:not_a_component",
		"nfts:read:" + walletComponent, // a component is not a resource
		"substates:create",
		"substates:read:" + walletComponent,
		"validators:unknown",
		"validators:read:" + claimKey,
		"Accounts:Read",
	} {
		if p, err := ParsePermission(in); err == nil {
			t.Errorf("ParsePermission(%q) = %v, want an error", in, p)
		} else if !strings.HasPrefix(err.Error(), "walletd: ") {
			t.Errorf("error %q lacks the package prefix", err)
		}
	}
}

func TestPermission_InvalidJSON(t *testing.T) {
	for _, in := range []string{
		`null`, `""`, `"Accounts"`, `"Nope"`, `{}`, `[]`, `1`,
		`{"Admin":"Read"}`,
		`{"Accounts":"Read"}`,
		`{"Accounts":["Read"]}`,
		`{"Accounts":["Read",null,null]}`,
		`{"Accounts":[null,null]}`,
		`{"Accounts":["Write",null]}`,
		`{"Accounts":["Read","component_zz"]}`,
		`{"Accounts":["Read",1]}`,
		`{"Keys":["Read",null]}`,
		`{"Keys":null}`,
		`{"Keys":"Approve"}`,
		`{"Substates":"Create"}`,
		`{"TransactionRequests":"Update"}`,
		`{"Keys":"Read","Settings":"Read"}`,
	} {
		var p Permission
		if err := json.Unmarshal([]byte(in), &p); err == nil {
			t.Errorf("Unmarshal(%s) = %#v, want an error", in, p)
		}
	}
}

func TestPermission_ZeroDoesNotMarshal(t *testing.T) {
	var zero Permission
	if !zero.IsZero() || zero.String() != "invalid" {
		t.Errorf("zero = %q", zero.String())
	}
	if _, err := json.Marshal(zero); err == nil {
		t.Error("the zero Permission marshalled")
	}
	if _, err := json.Marshal([]Permission{PermAdmin(), {}}); err == nil {
		t.Error("a list holding the zero Permission marshalled")
	}
}

func TestPermissionsKey(t *testing.T) {
	a := permissionsKey([]Permission{PermStealthUtxos(CrudRead, nil), PermAccounts(CrudRead, nil)})
	b := permissionsKey([]Permission{PermAccounts(CrudRead, nil), PermStealthUtxos(CrudRead, nil)})
	c := permissionsKey([]Permission{PermStealthUtxos(CrudRead, nil)})
	if a == b || a == c || b == c {
		t.Errorf("keys collide: %q %q %q", a, b, c)
	}
	if a != "stealth_utxos:read\naccounts:read" {
		t.Errorf("key = %q", a)
	}
}
