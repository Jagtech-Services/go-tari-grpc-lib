package ootle

import (
	"encoding/json"
	"strings"
	"testing"
)

type spendAuthUTXO struct {
	ID   string             `json:"id"`
	Auth SpendAuthorization `json:"auth"`
}

// The taripay gateway's TestClient_ListOutputs_SpendAuthorization table
// (specs/consumer-taripay.md section 5), adapted to decoding: each row is a
// UTXO's "auth" field. The frozen and other-resource rows are about crediting,
// not decoding, and keep their Key authorization.
func TestSpendAuthorization_GatewayTable(t *testing.T) {
	key := strings.Repeat("ab", 32)
	k32 := mustHex32(t, key)
	for _, tc := range []struct {
		id, auth string // auth "" means the field is absent
		kind     SpendAuthKind
		spendKey bool // SpendKey is k32
		root     bool // ConditionRoot is k32
	}{
		{"key", `{"Key":"` + key + `"}`, SpendAuthKey, true, false},
		{"script", `{"Script":"` + key + `"}`, SpendAuthScript, false, true},
		{"key-and-script", `{"KeyAndScript":{"spend_key":"` + key + `","condition_root":"` + key + `"}}`, SpendAuthKeyAndScript, true, true},
		{"missing", ``, SpendAuthUnknown, false, false},
		{"null", `null`, SpendAuthUnknown, false, false},
		{"unknown-variant", `{"Multisig":"` + key + `"}`, SpendAuthUnknown, false, false},
		{"two-variants", `{"Key":"` + key + `","Script":"` + key + `"}`, SpendAuthUnknown, false, false},
		{"short-key", `{"Key":"abcd"}`, SpendAuthUnknown, false, false},
		{"not-hex-key", `{"Key":"` + strings.Repeat("z", 64) + `"}`, SpendAuthUnknown, false, false},
		{"key-as-bytes", `{"Key":[1,2,3]}`, SpendAuthUnknown, false, false},
		{"frozen", `{"Key":"` + key + `"}`, SpendAuthKey, true, false},
		{"other-resource", `{"Key":"` + key + `"}`, SpendAuthKey, true, false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			in := `{"id":"` + tc.id + `"}`
			if tc.auth != "" {
				in = `{"id":"` + tc.id + `","auth":` + tc.auth + `}`
			}
			var u spendAuthUTXO
			if err := json.Unmarshal([]byte(in), &u); err != nil {
				t.Fatalf("Unmarshal error = %v", err)
			}
			a := u.Auth
			if a.Kind != tc.kind {
				t.Errorf("Kind = %v, want %v", a.Kind, tc.kind)
			}
			if (a.SpendKey == k32) != tc.spendKey || (!tc.spendKey && a.SpendKey != [32]byte{}) {
				t.Errorf("SpendKey = %x", a.SpendKey)
			}
			if (a.ConditionRoot == k32) != tc.root || (!tc.root && a.ConditionRoot != [32]byte{}) {
				t.Errorf("ConditionRoot = %x", a.ConditionRoot)
			}
			if string(a.Raw) != tc.auth {
				t.Errorf("Raw = %s, want %s", a.Raw, tc.auth)
			}
			if tc.auth == "" && a.Raw != nil {
				t.Error("absent field: Raw is not nil")
			}
		})
	}
}

func TestSpendAuthorization_Shapes(t *testing.T) {
	key := strings.Repeat("ab", 32)
	root := strings.Repeat("cd", 32)
	for _, tc := range []struct {
		name, in string
		kind     SpendAuthKind
	}{
		{"upper-case hex", `{"Key":"` + strings.ToUpper(key) + `"}`, SpendAuthKey},
		{"whitespace", " {\n \"Script\" : \"" + root + "\" } ", SpendAuthScript},
		{"escaped hex", `{"Key":"\u0061` + key[1:] + `"}`, SpendAuthKey},
		{"fields reversed", `{"KeyAndScript":{"condition_root":"` + root + `","spend_key":"` + key + `"}}`, SpendAuthKeyAndScript},
		{"unknown field ignored", `{"KeyAndScript":{"spend_key":"` + key + `","extra":[1,{"a":2}],"condition_root":"` + root + `"}}`, SpendAuthKeyAndScript},
		// Not the shapes serde accepts.
		{"lower-case variant", `{"key":"` + key + `"}`, SpendAuthUnknown},
		{"empty object", `{}`, SpendAuthUnknown},
		{"bare string", `"Key"`, SpendAuthUnknown},
		{"number", `7`, SpendAuthUnknown},
		{"array", `[{"Key":"` + key + `"}]`, SpendAuthUnknown},
		{"key with 0x", `{"Key":"0x` + key[2:] + `"}`, SpendAuthUnknown},
		{"key too long", `{"Key":"` + key + `ab"}`, SpendAuthUnknown},
		{"key null", `{"Key":null}`, SpendAuthUnknown},
		{"script as object", `{"Script":{"root":"` + root + `"}}`, SpendAuthUnknown},
		{"key-and-script missing root", `{"KeyAndScript":{"spend_key":"` + key + `"}}`, SpendAuthUnknown},
		{"key-and-script missing key", `{"KeyAndScript":{"condition_root":"` + root + `"}}`, SpendAuthUnknown},
		{"key-and-script duplicate field", `{"KeyAndScript":{"spend_key":"` + key + `","spend_key":"` + key + `","condition_root":"` + root + `"}}`, SpendAuthUnknown},
		{"key-and-script bad root", `{"KeyAndScript":{"spend_key":"` + key + `","condition_root":"zz"}}`, SpendAuthUnknown},
		{"key-and-script as array", `{"KeyAndScript":["` + key + `","` + root + `"]}`, SpendAuthUnknown},
		{"key-and-script as string", `{"KeyAndScript":"` + key + `"}`, SpendAuthUnknown},
	} {
		var u spendAuthUTXO
		if err := json.Unmarshal([]byte(`{"auth":`+tc.in+`}`), &u); err != nil {
			t.Errorf("%s: Unmarshal error = %v", tc.name, err)
			continue
		}
		if u.Auth.Kind != tc.kind {
			t.Errorf("%s: Kind = %v, want %v", tc.name, u.Auth.Kind, tc.kind)
		}
		if string(u.Auth.Raw) != strings.TrimSpace(tc.in) && string(u.Auth.Raw) != tc.in {
			t.Errorf("%s: Raw = %q, want %q", tc.name, u.Auth.Raw, tc.in)
		}
		if tc.kind == SpendAuthUnknown && (u.Auth.SpendKey != [32]byte{} || u.Auth.ConditionRoot != [32]byte{}) {
			t.Errorf("%s: an unknown authorization kept key material", tc.name)
		}
	}
	k := mustHex32(t, key)
	r := mustHex32(t, root)
	var a SpendAuthorization
	if err := json.Unmarshal([]byte(`{"KeyAndScript":{"condition_root":"`+root+`","spend_key":"`+key+`"}}`), &a); err != nil ||
		a.SpendKey != k || a.ConditionRoot != r {
		t.Errorf("KeyAndScript = %x / %x, %v", a.SpendKey, a.ConditionRoot, err)
	}
	// Decoding resets every field, and Raw is a copy of the input.
	in := []byte(`{"Key":"` + key + `"}`)
	a = SpendAuthorization{Kind: SpendAuthScript, ConditionRoot: r, Raw: json.RawMessage("x")}
	if err := a.UnmarshalJSON(in); err != nil || a.Kind != SpendAuthKey || a.ConditionRoot != [32]byte{} || a.SpendKey != k {
		t.Errorf("UnmarshalJSON = %+v, %v", a, err)
	}
	in[2] = 'X'
	if string(a.Raw) != `{"Key":"`+key+`"}` {
		t.Error("Raw aliases the input buffer")
	}
	// Direct calls with malformed JSON still do not fail.
	for _, bad := range []string{``, `{`, `{"Key":"` + key + `"} trailing`, `nul`} {
		var a SpendAuthorization
		if err := a.UnmarshalJSON([]byte(bad)); err != nil || a.Kind != SpendAuthUnknown {
			t.Errorf("UnmarshalJSON(%q) = %v, %v", bad, a.Kind, err)
		}
	}
}

// One odd output must not fail a whole list.
func TestSpendAuthorization_ListDecodes(t *testing.T) {
	key := strings.Repeat("ab", 32)
	in := `[{"id":"a","auth":{"Key":"` + key + `"}},{"id":"b","auth":{"Future":{"x":1}}},{"id":"c","auth":null},{"id":"d"},{"id":"e","auth":{"Script":"` + key + `"}}]`
	var list []spendAuthUTXO
	if err := json.Unmarshal([]byte(in), &list); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	want := []SpendAuthKind{SpendAuthKey, SpendAuthUnknown, SpendAuthUnknown, SpendAuthUnknown, SpendAuthScript}
	if len(list) != len(want) {
		t.Fatalf("decoded %d outputs", len(list))
	}
	for i, u := range list {
		if u.Auth.Kind != want[i] {
			t.Errorf("%s: Kind = %v, want %v", u.ID, u.Auth.Kind, want[i])
		}
	}
	if string(list[1].Auth.Raw) != `{"Future":{"x":1}}` {
		t.Errorf("unknown variant Raw = %s", list[1].Auth.Raw)
	}
}

func TestSpendAuthorization_MarshalJSON(t *testing.T) {
	key := strings.Repeat("ab", 32)
	root := strings.Repeat("cd", 32)
	k := mustHex32(t, key)
	r := mustHex32(t, root)
	for _, tc := range []struct {
		a    SpendAuthorization
		want string
	}{
		{SpendAuthorization{Kind: SpendAuthKey, SpendKey: k}, `{"Key":"` + key + `"}`},
		{SpendAuthorization{Kind: SpendAuthScript, ConditionRoot: r}, `{"Script":"` + root + `"}`},
		{SpendAuthorization{Kind: SpendAuthKeyAndScript, SpendKey: k, ConditionRoot: r},
			`{"KeyAndScript":{"spend_key":"` + key + `","condition_root":"` + root + `"}}`},
		// Known kinds are written canonically, whatever Raw holds.
		{SpendAuthorization{Kind: SpendAuthKey, SpendKey: k, Raw: json.RawMessage(`{"Key":"` + strings.ToUpper(key) + `"}`)}, `{"Key":"` + key + `"}`},
		{SpendAuthorization{}, `null`},
		{SpendAuthorization{Raw: json.RawMessage(`{"Future":{"x":1}}`)}, `{"Future":{"x":1}}`},
		{SpendAuthorization{Raw: json.RawMessage(`null`)}, `null`},
	} {
		b, err := json.Marshal(tc.a)
		if err != nil || string(b) != tc.want {
			t.Errorf("Marshal(%v) = %s, %v; want %s", tc.a.Kind, b, err, tc.want)
			continue
		}
		var back SpendAuthorization
		if err := json.Unmarshal(b, &back); err != nil || back.Kind != tc.a.Kind || back.SpendKey != tc.a.SpendKey || back.ConditionRoot != tc.a.ConditionRoot {
			t.Errorf("round trip of %s = %+v, %v", b, back, err)
		}
	}
	for _, a := range []SpendAuthorization{
		{Raw: json.RawMessage(`{"broken`)},
		{Kind: SpendAuthKind(9)},
	} {
		if b, err := a.MarshalJSON(); err == nil {
			t.Errorf("MarshalJSON(%v, %q) = %s, want an error", a.Kind, a.Raw, b)
		}
	}
}

func TestSpendAuthKind_String(t *testing.T) {
	for k, want := range map[SpendAuthKind]string{
		SpendAuthUnknown: "unknown", SpendAuthKey: "Key", SpendAuthScript: "Script",
		SpendAuthKeyAndScript: "KeyAndScript", SpendAuthKind(9): "unknown",
	} {
		if got := k.String(); got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	}
}
