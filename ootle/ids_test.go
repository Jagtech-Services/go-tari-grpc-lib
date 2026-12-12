package ootle

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestComponentAddress_String(t *testing.T) {
	// The go-tari-ootle-faucet's TestComponentAddress_String vector.
	var c ComponentAddress
	for i := range c {
		c[i] = byte(i)
	}
	const want = "component_000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	if c.String() != want {
		t.Errorf("String() = %q, want %q", c.String(), want)
	}
	if b, err := c.MarshalText(); err != nil || string(b) != want {
		t.Errorf("MarshalText() = %q, %v", b, err)
	}
	if got, err := ParseComponentAddress(want); err != nil || got != c {
		t.Errorf("ParseComponentAddress(String()) = %v, %v", got, err)
	}
}

// Upstream fixtures address_codec/parse_component.json and parse_resource.json.
func TestParseIDs_UpstreamFixtures(t *testing.T) {
	const comp = "component_2222222222222222222222222222222222222222222222222222222222222222"
	if c, err := ParseComponentAddress(comp); err != nil || c.String() != comp {
		t.Errorf("ParseComponentAddress(%q) = %v, %v", comp, c, err)
	}
	const res = "resource_1111111111111111111111111111111111111111111111111111111111111111"
	if r, err := ParseResourceAddress(res); err != nil || r.String() != res {
		t.Errorf("ParseResourceAddress(%q) = %v, %v", res, r, err)
	}
}

func TestParseIDs_Table(t *testing.T) {
	key := strings.Repeat("ab", 32)
	type parser func(string) (string, error)
	kinds := []struct {
		prefix   string
		sentinel error
		parse    parser
	}{
		{"component_", ErrInvalidComponentAddress, func(s string) (string, error) {
			c, err := ParseComponentAddress(s)
			return c.String(), err
		}},
		{"resource_", ErrInvalidResourceAddress, func(s string) (string, error) {
			r, err := ParseResourceAddress(s)
			return r.String(), err
		}},
		{"vault_", ErrInvalidVaultID, func(s string) (string, error) {
			v, err := ParseVaultID(s)
			return v.String(), err
		}},
	}
	for _, k := range kinds {
		canonical := k.prefix + key
		for _, in := range []string{canonical, key, strings.ToUpper(key), k.prefix + strings.ToUpper(key), strings.Repeat("Ab", 32)} {
			if got, err := k.parse(in); err != nil || got != canonical {
				t.Errorf("parse(%q) = %q, %v; want %q", in, got, err, canonical)
			}
		}
		for _, in := range []string{
			"", k.prefix, k.prefix + "ff", canonical + "ab", k.prefix + strings.Repeat("g0", 32),
			strings.ToUpper(k.prefix) + key, " " + canonical, canonical + "\n", k.prefix + k.prefix + key,
			k.prefix + "0x" + key[2:], "0x" + key, k.prefix + key[:63] + "\u00e9",
		} {
			_, err := k.parse(in)
			if !errors.Is(err, k.sentinel) {
				t.Errorf("parse(%q) error = %v, want %v", in, err, k.sentinel)
			} else if !strings.Contains(err.Error(), "want "+k.prefix+" followed by 64 hex digits") {
				t.Errorf("parse(%q) error = %q", in, err)
			}
		}
		// Another kind's prefix is not accepted.
		for _, other := range kinds {
			if other.prefix != k.prefix {
				if _, err := k.parse(other.prefix + key); err == nil {
					t.Errorf("parse(%q) accepted another kind", other.prefix+key)
				}
			}
		}
	}
}

// The taripay gateway's TestCanonicalResourceAddress table.
func TestCanonicalResourceAddress(t *testing.T) {
	key := strings.Repeat("ab", 32)
	canonical := "resource_" + key
	for _, in := range []string{canonical, key, strings.ToUpper(key), "resource_" + strings.ToUpper(key), strings.Repeat("Ab", 32)} {
		if got, err := CanonicalResourceAddress(in); err != nil || got != canonical {
			t.Errorf("CanonicalResourceAddress(%q) = %q, %v; want %q", in, got, err, canonical)
		}
	}
	if got, err := CanonicalResourceAddress(NativeTariResourceAddress); err != nil || got != NativeTariResourceAddress {
		t.Errorf("CanonicalResourceAddress(native) = %q, %v", got, err)
	}
	for _, in := range []string{
		"", "resource_", "resource_ff", "resource_" + key + "ab", "resource_" + strings.Repeat("g0", 32),
		"RESOURCE_" + key, "Resource_" + key, "component_" + key, " " + canonical, canonical + "\n",
		"resource_resource_" + key,
	} {
		if got, err := CanonicalResourceAddress(in); !errors.Is(err, ErrInvalidResourceAddress) || got != "" {
			t.Errorf("CanonicalResourceAddress(%q) = %q, %v; want ErrInvalidResourceAddress", in, got, err)
		}
	}
}

// The taripay gateway's TestSameResource table. Row 7 differs on purpose: two
// equal strings that are not resource addresses are not the same resource
// (DESIGN.md; the gateway short-circuited on textual equality).
func TestSameResource(t *testing.T) {
	key := strings.Repeat("cd", 32)
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"resource_" + key, "resource_" + key, true},
		{"resource_" + key, key, true},
		{"resource_" + key, strings.ToUpper(key), true},
		{"resource_" + strings.ToUpper(key), key, true},
		{"resource_" + key, NativeTariResourceAddress, false},
		{"resource_" + key, "", false},
		{"not a resource", "not a resource", false},
		{"not a resource", "NOT A RESOURCE", false},
		{"", "", false},
		{NativeTariResourceAddress, strings.Repeat("01", 32), true},
	} {
		if got := SameResource(tc.a, tc.b); got != tc.want {
			t.Errorf("SameResource(%q, %q) = %t, want %t", tc.a, tc.b, got, tc.want)
		}
		if got := SameResource(tc.b, tc.a); got != tc.want {
			t.Errorf("SameResource(%q, %q) = %t, want %t", tc.b, tc.a, got, tc.want)
		}
	}
}

func TestIDConstants(t *testing.T) {
	r, err := ParseResourceAddress(NativeTariResourceAddress)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range r {
		if b != 0x01 {
			t.Fatalf("NativeTariResourceAddress bytes = %x, want 32 x 0x01", r)
		}
	}
	if TariDivisibility != 6 {
		t.Errorf("TariDivisibility = %d", TariDivisibility)
	}
}

func TestIDs_JSON(t *testing.T) {
	type row struct {
		Component ComponentAddress   `json:"component"`
		Resource  ResourceAddress    `json:"resource"`
		Vault     VaultID            `json:"vault"`
		Optional  *ResourceAddress   `json:"optional"`
		Map       map[string]VaultID `json:"map,omitempty"`
	}
	key := strings.Repeat("Ab", 32)
	in := `{"component":"component_` + key + `","resource":"` + key + `","vault":"vault_` + strings.ToUpper(key) + `","optional":null}`
	var r row
	if err := json.Unmarshal([]byte(in), &r); err != nil {
		t.Fatal(err)
	}
	if r.Optional != nil {
		t.Error("null *ResourceAddress is not nil")
	}
	out, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(key)
	want := `{"component":"component_` + lower + `","resource":"resource_` + lower + `","vault":"vault_` + lower + `","optional":null}`
	if string(out) != want {
		t.Errorf("Marshal = %s, want %s", out, want)
	}

	for _, tc := range []struct {
		field    string
		sentinel error
	}{
		{"component", ErrInvalidComponentAddress},
		{"resource", ErrInvalidResourceAddress},
		{"vault", ErrInvalidVaultID},
	} {
		for _, v := range []string{`null`, `""`, `42`, `["` + lower + `"]`, `"resource_resource_` + lower + `"`} {
			var r row
			err := json.Unmarshal([]byte(`{"`+tc.field+`":`+v+`}`), &r)
			if !errors.Is(err, tc.sentinel) {
				t.Errorf("%s = %s: error %v, want %v", tc.field, v, err, tc.sentinel)
			}
		}
	}

	// A failed UnmarshalText leaves the receiver unchanged.
	c := ComponentAddress{1}
	if err := c.UnmarshalText([]byte("component_zz")); err == nil || c != (ComponentAddress{1}) {
		t.Errorf("UnmarshalText(bad) = %v, receiver %v", err, c)
	}
	v := VaultID{2}
	if err := v.UnmarshalJSON([]byte(`null`)); err == nil || v != (VaultID{2}) {
		t.Errorf("UnmarshalJSON(null) = %v, receiver %v", err, v)
	}
	// Map keys use the text form.
	m := map[ResourceAddress]int{{1}: 1}
	if b, err := json.Marshal(m); err != nil || !strings.HasPrefix(string(b), `{"resource_01000000`) {
		t.Errorf("Marshal(map) = %s, %v", b, err)
	}
}
