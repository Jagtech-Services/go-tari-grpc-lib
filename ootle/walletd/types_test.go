package walletd

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestHexIDs(t *testing.T) {
	upper := strings.ToUpper(txID1)
	for _, in := range []string{txID1, upper} {
		k, err := ParsePublicKey(in)
		if err != nil || k.String() != txID1 || k.IsZero() {
			t.Errorf("ParsePublicKey(%q) = %s, %v", in, k, err)
		}
		id, err := ParseTransactionID(in)
		if err != nil || id.String() != txID1 || id.IsZero() {
			t.Errorf("ParseTransactionID(%q) = %s, %v", in, id, err)
		}
		u, err := ParseUTXOID(in)
		if err != nil || u.String() != txID1 {
			t.Errorf("ParseUTXOID(%q) = %s, %v", in, u, err)
		}
	}
	for _, bad := range []string{"", "abcd", txID1 + "00", "0x" + txID1[2:], strings.Repeat("zz", 32), " " + txID1[1:]} {
		if _, err := ParsePublicKey(bad); !errors.Is(err, ErrInvalidHex) {
			t.Errorf("ParsePublicKey(%q): %v", bad, err)
		}
		if _, err := ParseTransactionID(bad); !errors.Is(err, ErrInvalidHex) {
			t.Errorf("ParseTransactionID(%q): %v", bad, err)
		}
		if _, err := ParseUTXOID(bad); !errors.Is(err, ErrInvalidHex) {
			t.Errorf("ParseUTXOID(%q): %v", bad, err)
		}
	}

	var s struct {
		Key  PublicKey     `json:"key"`
		Tx   TransactionID `json:"tx"`
		UTXO UTXOID        `json:"utxo"`
	}
	in := `{"key":"` + upper + `","tx":"` + txID1 + `","utxo":"` + utxoID1 + `"}`
	if err := json.Unmarshal([]byte(in), &s); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(s)
	if string(out) != `{"key":"`+txID1+`","tx":"`+txID1+`","utxo":"`+utxoID1+`"}` {
		t.Errorf("Marshal = %s", out)
	}
	for _, bad := range []string{`{"key":null}`, `{"tx":null}`, `{"utxo":null}`, `{"key":1}`, `{"tx":"abcd"}`, `{"utxo":[1]}`} {
		if err := json.Unmarshal([]byte(bad), &s); err == nil {
			t.Errorf("Unmarshal(%s) succeeded", bad)
		}
	}
	// Optional ids take null.
	var opt struct {
		Key *PublicKey     `json:"key"`
		Tx  *TransactionID `json:"tx"`
	}
	if err := json.Unmarshal([]byte(`{"key":null,"tx":null}`), &opt); err != nil || opt.Key != nil || opt.Tx != nil {
		t.Errorf("optional: %+v, %v", opt, err)
	}
}

func TestUTXOAddress_JSON(t *testing.T) {
	in := `{"resource_address":"` + nativeRes + `","id":"` + utxoID1 + `"}`
	var a UTXOAddress
	if err := json.Unmarshal([]byte(in), &a); err != nil {
		t.Fatal(err)
	}
	if out, _ := json.Marshal(a); string(out) != in {
		t.Errorf("Marshal = %s", out)
	}
	for _, bad := range []string{`null`, `"utxo_01_02"`, `{"id":"` + utxoID1 + `"}`, `{"resource_address":"` + nativeRes + `"}`,
		`{"resource_address":"` + nativeRes + `","id":null}`} {
		if err := json.Unmarshal([]byte(bad), &a); err == nil {
			t.Errorf("Unmarshal(%s) succeeded", bad)
		}
	}
}

func TestComponentAddressOrName(t *testing.T) {
	comp := mustComponent(t, walletComponent)
	for _, tc := range []struct {
		ref  ComponentAddressOrName
		json string
	}{
		{AccountByAddress(comp), `{"ComponentAddress":"` + walletComponent + `"}`},
		{AccountByName("payments"), `{"Name":"payments"}`},
		// A name that looks like an address stays a name.
		{AccountByName(walletComponent), `{"Name":"` + walletComponent + `"}`},
		{AccountByName(""), `{"Name":""}`},
	} {
		out, err := json.Marshal(tc.ref)
		if err != nil || string(out) != tc.json {
			t.Errorf("Marshal(%v) = %s, %v", tc.ref, out, err)
		}
		var back ComponentAddressOrName
		if err := json.Unmarshal([]byte(tc.json), &back); err != nil || back != tc.ref {
			t.Errorf("Unmarshal(%s) = %+v, %v", tc.json, back, err)
		}
		if tc.ref.IsZero() {
			t.Errorf("%v IsZero", tc.ref)
		}
	}
	if a, ok := AccountByAddress(comp).Address(); !ok || a != comp {
		t.Error("Address()")
	}
	if n, ok := AccountByName("x").Name(); !ok || n != "x" {
		t.Error("Name()")
	}
	if _, ok := AccountByName("x").Address(); ok {
		t.Error("a name has an address")
	}
	if AccountByAddress(comp).String() != walletComponent || AccountByName("x").String() != "x" {
		t.Error("String()")
	}
	var zero ComponentAddressOrName
	if !zero.IsZero() {
		t.Error("zero is not IsZero")
	}
	if _, err := json.Marshal(zero); err == nil {
		t.Error("the zero reference marshalled")
	}
	for _, bad := range []string{`null`, `"payments"`, `{}`, `{"Name":null}`, `{"Name":1}`, `{"ComponentAddress":"component_ab"}`,
		`{"Name":"a","ComponentAddress":"` + walletComponent + `"}`, `{"Other":"x"}`} {
		var r ComponentAddressOrName
		if err := json.Unmarshal([]byte(bad), &r); err == nil {
			t.Errorf("Unmarshal(%s) = %+v", bad, r)
		}
	}
}

func TestStrNumber(t *testing.T) {
	for in, want := range map[string]uint64{`0`: 0, `"0"`: 0, `7`: 7, `"18446744073709551615"`: 1<<64 - 1, ` 5 `: 5} {
		if got, err := strNumber("n", []byte(in)); err != nil || got != want {
			t.Errorf("strNumber(%s) = %d, %v", in, got, err)
		}
	}
	for _, bad := range []string{`""`, `"+7"`, `-1`, `"-1"`, `1.5`, `1e3`, `"18446744073709551616"`, `null`, `true`, `" 7"`} {
		if got, err := strNumber("n", []byte(bad)); err == nil {
			t.Errorf("strNumber(%s) = %d", bad, got)
		}
	}
}

func TestDecodeRequired(t *testing.T) {
	type plain struct {
		A string  `json:"a"`
		B *string `json:"b"`
	}
	var p plain
	if err := decodeRequired("T", []byte(`{"a":"x","b":null,"c":1}`), &p, "a"); err != nil || p.A != "x" || p.B != nil {
		t.Errorf("p = %+v, %v", p, err)
	}
	for in, want := range map[string]string{
		`{"b":"y"}`:  `walletd: T is missing "a"`,
		`{"a":null}`: `walletd: T has a null "a"`,
		`null`:       `walletd: T is null`,
		`[]`:         `walletd: T: `,
	} {
		if err := decodeRequired("T", []byte(in), &p, "a"); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("decodeRequired(%s) = %v, want %q", in, err, want)
		}
	}
}
