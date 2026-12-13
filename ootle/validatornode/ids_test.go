package validatornode

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// hexCase parses and unmarshals one hex identifier type.
type hexCase struct {
	name   string
	digits int
	parse  func(string) (string, error)
	decode func([]byte) (string, error)
}

func hexCaseOf[T fmt.Stringer](name string, digits int, parse func(string) (T, error)) hexCase {
	return hexCase{
		name:   name,
		digits: digits,
		parse: func(s string) (string, error) {
			v, err := parse(s)
			return v.String(), err
		},
		decode: func(b []byte) (string, error) {
			var v T
			err := json.Unmarshal(b, &v)
			return v.String(), err
		},
	}
}

func TestHexIdentifiers(t *testing.T) {
	parsers := []hexCase{
		hexCaseOf("PublicKey", 64, ParsePublicKey),
		hexCaseOf("TransactionID", 64, ParseTransactionID),
		hexCaseOf("BlockID", 64, ParseBlockID),
		hexCaseOf("TemplateAddress", 64, ParseTemplateAddress),
		hexCaseOf("SubstateAddress", 80, ParseSubstateAddress),
	}
	good := strings.Repeat("0123456789abcdef", 5)
	for _, p := range parsers {
		t.Run(p.name, func(t *testing.T) {
			hexs := good[:p.digits]
			got, err := p.parse(hexs)
			if err != nil || got != hexs {
				t.Fatalf("parse: %q, %v", got, err)
			}
			if got, err := p.parse(strings.ToUpper(hexs)); err != nil || got != hexs {
				t.Errorf("upper case: %q, %v", got, err)
			}
			if got, err := p.decode([]byte(`"` + hexs + `"`)); err != nil || got != hexs {
				t.Errorf("unmarshal: %q, %v", got, err)
			}
			secret := "s3cret" + hexs[6:]
			for _, bad := range []string{"", hexs[:p.digits-2], hexs + "00", "0x" + hexs[2:], "zz" + hexs[2:], secret, "component_" + hexs} {
				_, err := p.parse(bad)
				if !errors.Is(err, ErrInvalidValue) {
					t.Errorf("parse %q: %v", bad, err)
				} else if strings.Contains(err.Error(), "s3cret") {
					t.Errorf("error %q echoes the input", err)
				}
			}
			for _, bad := range []string{`null`, `5`, `["` + hexs + `"]`, `"` + hexs[:p.digits-2] + `"`} {
				if _, err := p.decode([]byte(bad)); err == nil {
					t.Errorf("unmarshal %s succeeded", bad)
				}
			}
		})
	}
}

func TestIdentifierJSON(t *testing.T) {
	type doc struct {
		Key   PublicKey       `json:"key"`
		Addr  SubstateAddress `json:"addr"`
		Tx    TransactionID   `json:"tx"`
		Block BlockID         `json:"block"`
		Tmpl  TemplateAddress `json:"tmpl"`
	}
	in := doc{
		Key:   mustParse(t, ParsePublicKey, pk1),
		Addr:  mustParse(t, ParseSubstateAddress, saV3),
		Tx:    mustParse(t, ParseTransactionID, txID),
		Block: mustParse(t, ParseBlockID, blockID),
		Tmpl:  mustParse(t, ParseTemplateAddress, template),
	}
	want := `{"key":"` + pk1 + `","addr":"` + saV3 + `","tx":"` + txID + `","block":"` + blockID + `","tmpl":"` + template + `"}`
	if got := string(mustJSON(t, in)); got != want {
		t.Errorf("marshal:\n got %s\nwant %s", got, want)
	}
	var out doc
	if err := decodeStrict([]byte(want), &out, true); err != nil || out != in {
		t.Errorf("round trip: %+v, %v", out, err)
	}
}

func TestSubstateAddress(t *testing.T) {
	var key [32]byte
	for i := range key {
		key[i] = byte(i)
	}
	a := NewSubstateAddress(key, 0x0102030405060708)
	if a.ObjectKey() != key || a.Version() != 0x0102030405060708 {
		t.Errorf("parts: %x %d", a.ObjectKey(), a.Version())
	}
	if !strings.HasSuffix(a.String(), "0102030405060708") || len(a.String()) != 80 {
		t.Errorf("String = %s", a)
	}
	parsed := mustParse(t, ParseSubstateAddress, saV3)
	if parsed.Version() != 3 || parsed.String()[:64] != objectKey {
		t.Errorf("parsed %s: version %d", parsed, parsed.Version())
	}
	if NewSubstateAddress(parsed.ObjectKey(), parsed.Version()) != parsed {
		t.Error("NewSubstateAddress does not invert ObjectKey and Version")
	}
}

func TestFixedHash(t *testing.T) {
	var h FixedHash
	for i := range h {
		h[i] = byte(255 - i)
	}
	b := mustJSON(t, h)
	if !strings.HasPrefix(string(b), "[255,254,253,") || strings.Count(string(b), ",") != 31 {
		t.Errorf("marshal = %s", b)
	}
	var back FixedHash
	if err := json.Unmarshal(b, &back); err != nil || back != h {
		t.Errorf("round trip: %v, %v", back, err)
	}
	if h.String() != "fffefdfcfbfaf9f8f7f6f5f4f3f2f1f0efeeedecebeae9e8e7e6e5e4e3e2e1e0" {
		t.Errorf("String = %s", h)
	}
	for _, bad := range []string{`null`, `"` + pk1 + `"`, `[]`, zeros32[:len(zeros32)-1] + `,0]`, `[1.5` + zeros32[2:], `[` + zeros32 + `]`, zeros32 + `x`} {
		if err := json.Unmarshal([]byte(bad), &back); err == nil {
			t.Errorf("unmarshal %.40s succeeded", bad)
		}
	}
}

func TestBytes(t *testing.T) {
	if got := string(mustJSON(t, Bytes(nil))); got != `[]` {
		t.Errorf("nil marshals as %s", got)
	}
	if got := string(mustJSON(t, Bytes{0, 7, 255})); got != `[0,7,255]` {
		t.Errorf("marshal = %s", got)
	}
	var b Bytes
	if err := json.Unmarshal([]byte(` [ 1 , 2 ] `), &b); err != nil || string(b) != "\x01\x02" {
		t.Errorf("unmarshal = %v, %v", b, err)
	}
	if err := json.Unmarshal([]byte(`[]`), &b); err != nil || b == nil || len(b) != 0 {
		t.Errorf("empty array = %#v, %v", b, err)
	}
	for _, bad := range []string{`null`, `"AQI="`, `[256]`, `[-1]`, `[1,null]`, `["1"]`, `[1e0]`, `{}`} {
		if err := json.Unmarshal([]byte(bad), &b); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("unmarshal %s: %v", bad, err)
		}
	}
}
