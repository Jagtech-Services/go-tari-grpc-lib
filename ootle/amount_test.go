package ootle

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strings"
	"testing"
)

const (
	maxU64Str  = "18446744073709551615"
	maxU128Str = "340282366920938463463374607431768211455"
	u128Plus1  = "340282366920938463463374607431768211456"
)

func bigOf(t testing.TB, s string) *big.Int {
	t.Helper()
	b, ok := new(big.Int).SetString(s, 10)
	if !ok {
		t.Fatalf("bad big %q", s)
	}
	return b
}

// The taripay gateway's parseAmount table (specs/consumer-taripay.md section
// 6), adapted to a string parser and extended to the u128 boundaries.
func TestParseAmount(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"0", "0"},
		{"1", "1"},
		{"1500000", "1500000"},
		{"000", "0"},
		{"0001500000", "1500000"},
		{maxU64Str, maxU64Str},
		{"18446744073709551616", "18446744073709551616"}, // max-u64+1: fine as a u128
		{"10000000000000000000", "10000000000000000000"}, // 10^19, the String chunk size
		{"99999999999999999999", "99999999999999999999"},
		{"100000000000000000000000000000000000000", "100000000000000000000000000000000000000"}, // 10^38
		{"340282366920938463463374607431768211454", "340282366920938463463374607431768211454"},
		{maxU128Str, maxU128Str},
		{"0" + maxU128Str, maxU128Str},
		{strings.Repeat("0", 100) + "7", "7"},
	} {
		a, err := ParseAmount(tc.in)
		if err != nil {
			t.Errorf("ParseAmount(%q) error = %v", tc.in, err)
			continue
		}
		if a.String() != tc.want {
			t.Errorf("ParseAmount(%q).String() = %q, want %q", tc.in, a.String(), tc.want)
		}
		if a.BigInt().Cmp(bigOf(t, tc.want)) != 0 {
			t.Errorf("ParseAmount(%q).BigInt() = %s", tc.in, a.BigInt())
		}
	}
	for _, in := range []string{
		"", " 7", "7 ", "+7", "-5", "-0", "1.0", "1e3", "0x10", "1_000", "1,000", "\u0661", // Arabic-Indic one
		u128Plus1, "340282366920938463463374607431768211460", maxU128Str + "0", strings.Repeat("9", 40),
		"\"7\"",
	} {
		if a, err := ParseAmount(in); !errors.Is(err, ErrInvalidAmount) || !a.IsZero() {
			t.Errorf("ParseAmount(%q) = %s, %v; want ErrInvalidAmount", in, a, err)
		}
	}
}

func TestAmount_StringMatchesBig(t *testing.T) {
	max := bigOf(t, maxU128Str)
	vals := []*big.Int{big.NewInt(0), big.NewInt(1), new(big.Int).SetUint64(math.MaxUint64), max}
	// Every power of two and power of ten in range, and their neighbours.
	for i := 0; i < 128; i++ {
		p := new(big.Int).Lsh(big.NewInt(1), uint(i))
		vals = append(vals, p, new(big.Int).Sub(p, big.NewInt(1)), new(big.Int).Add(p, big.NewInt(1)))
	}
	for p := big.NewInt(1); p.Cmp(max) <= 0; p = new(big.Int).Mul(p, big.NewInt(10)) {
		vals = append(vals, p, new(big.Int).Sub(p, big.NewInt(1)), new(big.Int).Add(p, big.NewInt(1)))
	}
	for _, v := range vals {
		if v.Cmp(max) > 0 {
			continue
		}
		a, err := ParseAmount(v.String())
		if err != nil {
			t.Fatalf("ParseAmount(%s) error = %v", v, err)
		}
		if a.String() != v.String() || a.BigInt().Cmp(v) != 0 {
			t.Errorf("%s: String %s BigInt %s", v, a, a.BigInt())
		}
		u, ok := a.Uint64()
		if fits := v.IsUint64(); ok != fits || (fits && u != v.Uint64()) {
			t.Errorf("%s: Uint64() = %d, %t", v, u, ok)
		}
	}
}

func TestAmount_Arithmetic(t *testing.T) {
	max, _ := ParseAmount(maxU128Str)
	one := AmountFromUint64(1)
	u64max := AmountFromUint64(math.MaxUint64)
	two64, _ := ParseAmount("18446744073709551616")

	if s, ok := u64max.Add(one); !ok || s != two64 {
		t.Errorf("maxU64+1 = %s, %t", s, ok)
	}
	if d, ok := two64.Sub(one); !ok || d != u64max {
		t.Errorf("2^64-1 = %s, %t", d, ok)
	}
	if s, ok := max.Add(Amount{}); !ok || s != max {
		t.Errorf("max+0 = %s, %t", s, ok)
	}
	if s, ok := max.Add(one); ok || !s.IsZero() {
		t.Errorf("max+1 = %s, %t; want overflow", s, ok)
	}
	if s, ok := max.Add(max); ok || !s.IsZero() {
		t.Errorf("max+max = %s, %t; want overflow", s, ok)
	}
	if d, ok := (Amount{}).Sub(one); ok || !d.IsZero() {
		t.Errorf("0-1 = %s, %t; want underflow", d, ok)
	}
	if d, ok := u64max.Sub(two64); ok || !d.IsZero() {
		t.Errorf("(2^64-1)-2^64 = %s, %t; want underflow", d, ok)
	}
	if d, ok := max.Sub(max); !ok || !d.IsZero() {
		t.Errorf("max-max = %s, %t", d, ok)
	}
	for _, tc := range []struct {
		a, b Amount
		want int
	}{
		{Amount{}, Amount{}, 0}, {one, Amount{}, 1}, {Amount{}, one, -1},
		{u64max, two64, -1}, {two64, u64max, 1}, {max, max, 0}, {max, two64, 1},
	} {
		if got := tc.a.Cmp(tc.b); got != tc.want {
			t.Errorf("Cmp(%s, %s) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
	if !(Amount{}).IsZero() || one.IsZero() || two64.IsZero() {
		t.Error("IsZero")
	}
	if u, ok := two64.Uint64(); ok {
		t.Errorf("2^64 Uint64() = %d, true", u)
	}
}

func TestAmount_JSON(t *testing.T) {
	type output struct {
		Value Amount `json:"value"`
	}
	for _, tc := range []struct {
		in, want string
	}{
		// The gateway's accepted rows.
		{`"1500000"`, "1500000"},
		{`1500000`, "1500000"},
		{maxU64Str, maxU64Str},
		{`"` + maxU64Str + `"`, maxU64Str},
		// Strings carry the full u128 range.
		{`"18446744073709551616"`, "18446744073709551616"},
		{`"` + maxU128Str + `"`, maxU128Str},
		{`"007"`, "7"},
		{`0`, "0"},
		{`"0"`, "0"},
		{` 42 `, "42"},
		{`"\u0031\u0032"`, "12"}, // escapes are decoded before parsing, as in serde_json
	} {
		var o output
		if err := json.Unmarshal([]byte(`{"value":`+tc.in+`}`), &o); err != nil {
			t.Errorf("Unmarshal(%s) error = %v", tc.in, err)
			continue
		}
		if o.Value.String() != tc.want {
			t.Errorf("Unmarshal(%s) = %s, want %s", tc.in, o.Value, tc.want)
		}
	}
	for _, in := range []string{
		// The gateway's rejected rows.
		`" 7"`, `"+7"`, `18446744073709551616`, `"1.0"`, `1.0`, `"1e3"`, `1e3`, `"-5"`, `-5`,
		// More.
		`null`, `""`, `-0`, `0.0`, `1E3`, `340282366920938463463374607431768211455`,
		`"` + u128Plus1 + `"`, `true`, `[]`, `[1,0]`, `{}`, `{"value":1}`, `"7 "`,
	} {
		o := output{Value: AmountFromUint64(99)}
		err := json.Unmarshal([]byte(`{"value":`+in+`}`), &o)
		if !errors.Is(err, ErrInvalidAmount) {
			t.Errorf("Unmarshal(%s) error = %v, want ErrInvalidAmount", in, err)
		}
		if o.Value != AmountFromUint64(99) {
			t.Errorf("Unmarshal(%s) changed the value to %s", in, o.Value)
		}
	}
	// Direct calls with input json.Unmarshal would refuse first.
	for _, in := range []string{``, `01`, `00`, `"unterminated`, `+1`} {
		var a Amount
		if err := a.UnmarshalJSON([]byte(in)); !errors.Is(err, ErrInvalidAmount) {
			t.Errorf("UnmarshalJSON(%s) error = %v", in, err)
		}
	}

	// Marshal is always a decimal string, as upstream writes it.
	for _, s := range []string{"0", "1500000", maxU64Str, maxU128Str} {
		a, _ := ParseAmount(s)
		b, err := json.Marshal(output{Value: a})
		if err != nil || string(b) != `{"value":"`+s+`"}` {
			t.Errorf("Marshal(%s) = %s, %v", s, b, err)
		}
		var back output
		if err := json.Unmarshal(b, &back); err != nil || back.Value != a {
			t.Errorf("round trip %s = %s, %v", s, back.Value, err)
		}
	}
	// An optional amount is a pointer.
	var opt struct{ V *Amount }
	if err := json.Unmarshal([]byte(`{"V":null}`), &opt); err != nil || opt.V != nil {
		t.Errorf("*Amount null = %v, %v", opt.V, err)
	}
}
