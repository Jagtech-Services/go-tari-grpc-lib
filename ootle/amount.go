package ootle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"strconv"
)

// ErrInvalidAmount is wrapped by every ParseAmount and Amount.UnmarshalJSON
// error.
var ErrInvalidAmount = errors.New("ootle: invalid amount")

// Amount is an unsigned 128-bit amount in a resource's smallest unit
// (upstream template_lib_types Amount, a u128). For native Tari the unit is
// micro-Tari (see TariDivisibility).
//
// JSON: upstream always writes an Amount as a decimal string ("1500000"), and
// MarshalJSON does the same. UnmarshalJSON accepts a decimal string or a JSON
// integer, see its documentation for the exact rules.
//
// The zero value is 0. Amount is comparable with ==.
//
// Upstream: crates/template_lib_types/src/amount/amount.rs#Amount
type Amount struct {
	hi, lo uint64
}

// tenPow19 is the largest power of ten that fits a uint64.
const tenPow19 = 10_000_000_000_000_000_000

// AmountFromUint64 returns v as an Amount.
func AmountFromUint64(v uint64) Amount {
	return Amount{lo: v}
}

// ParseAmount parses a decimal amount: one or more ASCII digits (leading zeros
// allowed) with a value of at most 2^128-1. There is no sign, whitespace,
// fraction, exponent or digit separator.
//
// Upstream's FromStr (u128::from_str) also accepts a leading '+'; ParseAmount
// does not, as no upstream serializer writes one.
func ParseAmount(s string) (Amount, error) {
	if s == "" {
		return Amount{}, fmt.Errorf("%w: empty", ErrInvalidAmount)
	}
	var a Amount
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return Amount{}, fmt.Errorf("%w: not a string of decimal digits", ErrInvalidAmount)
		}
		var ok bool
		if a, ok = a.mulAdd10(uint64(c - '0')); !ok {
			return Amount{}, fmt.Errorf("%w: larger than the 128-bit maximum", ErrInvalidAmount)
		}
	}
	return a, nil
}

// mulAdd10 returns a*10 + d, or false on overflow.
func (a Amount) mulAdd10(d uint64) (Amount, bool) {
	hiOverflow, hi := bits.Mul64(a.hi, 10)
	if hiOverflow != 0 {
		return Amount{}, false
	}
	loCarry, lo := bits.Mul64(a.lo, 10)
	hi, carry := bits.Add64(hi, loCarry, 0)
	if carry != 0 {
		return Amount{}, false
	}
	lo, carry = bits.Add64(lo, d, 0)
	hi, carry = bits.Add64(hi, 0, carry)
	if carry != 0 {
		return Amount{}, false
	}
	return Amount{hi: hi, lo: lo}, true
}

// String returns the amount in decimal, without leading zeros.
func (a Amount) String() string {
	if a.hi == 0 {
		return strconv.FormatUint(a.lo, 10)
	}
	// Peel off 19-digit chunks, least significant first. 2^128 has 39 digits,
	// so at most two chunks come off before the rest fits a uint64.
	var chunks []uint64
	hi, lo := a.hi, a.lo
	for hi != 0 {
		qHi, r := bits.Div64(0, hi, tenPow19)
		qLo, rem := bits.Div64(r, lo, tenPow19)
		chunks = append(chunks, rem)
		hi, lo = qHi, qLo
	}
	s := strconv.FormatUint(lo, 10)
	for i := len(chunks) - 1; i >= 0; i-- {
		s += fmt.Sprintf("%019d", chunks[i])
	}
	return s
}

// Uint64 returns the amount as a uint64, and false if it does not fit.
func (a Amount) Uint64() (uint64, bool) {
	return a.lo, a.hi == 0
}

// BigInt returns the amount as a new big.Int.
func (a Amount) BigInt() *big.Int {
	b := new(big.Int).SetUint64(a.hi)
	b.Lsh(b, 64)
	return b.Or(b, new(big.Int).SetUint64(a.lo))
}

// Cmp compares a and b and returns -1, 0 or +1.
func (a Amount) Cmp(b Amount) int {
	switch {
	case a.hi < b.hi:
		return -1
	case a.hi > b.hi:
		return 1
	case a.lo < b.lo:
		return -1
	case a.lo > b.lo:
		return 1
	}
	return 0
}

// IsZero reports whether the amount is 0.
func (a Amount) IsZero() bool {
	return a == Amount{}
}

// Add returns a+b, and false (with a zero Amount) if the sum overflows 128
// bits.
func (a Amount) Add(b Amount) (Amount, bool) {
	lo, carry := bits.Add64(a.lo, b.lo, 0)
	hi, carry := bits.Add64(a.hi, b.hi, carry)
	if carry != 0 {
		return Amount{}, false
	}
	return Amount{hi: hi, lo: lo}, true
}

// Sub returns a-b, and false (with a zero Amount) if b is larger than a.
func (a Amount) Sub(b Amount) (Amount, bool) {
	lo, borrow := bits.Sub64(a.lo, b.lo, 0)
	hi, borrow := bits.Sub64(a.hi, b.hi, borrow)
	if borrow != 0 {
		return Amount{}, false
	}
	return Amount{hi: hi, lo: lo}, true
}

// MarshalJSON writes the amount as upstream does: a JSON string of decimal
// digits, for example "1500000".
func (a Amount) MarshalJSON() ([]byte, error) {
	return []byte(`"` + a.String() + `"`), nil
}

// UnmarshalJSON reads an amount the way upstream's Amount deserializer does in
// JSON, except where noted:
//
//   - A JSON string is parsed with ParseAmount: digits only, up to 2^128-1.
//     (Upstream also takes a leading '+'.)
//   - A JSON number must be a non-negative integer literal up to 2^64-1: no
//     fraction, exponent or minus sign. Upstream reaches the same limit through
//     serde_json, which reads larger integers, fractions and exponents as
//     floats and refuses them. ("-0" is refused here; upstream refuses it
//     unless serde_json's arbitrary_precision feature is on, as it is in
//     walletd.)
//   - null is refused, as upstream refuses it; use *Amount for an optional
//     amount. Every other JSON type is refused, including the [lo, hi] array
//     of u64 digits upstream accepts (no upstream serializer writes it in JSON).
//
// On error the receiver is left unchanged.
func (a *Amount) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return fmt.Errorf("%w: empty JSON value", ErrInvalidAmount)
	}
	switch c := data[0]; {
	case c == 'n':
		return fmt.Errorf("%w: value %w", ErrInvalidAmount, errNull)
	case c == '"':
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return fmt.Errorf("%w: malformed JSON string", ErrInvalidAmount)
		}
		v, err := ParseAmount(s)
		if err != nil {
			return err
		}
		*a = v
		return nil
	case c >= '0' && c <= '9':
		if len(data) > 1 && data[0] == '0' {
			return fmt.Errorf("%w: JSON number must be a non-negative integer", ErrInvalidAmount)
		}
		v, err := strconv.ParseUint(string(data), 10, 64)
		if err != nil {
			// A fraction, an exponent or a value above 2^64-1.
			return fmt.Errorf("%w: JSON number must be a non-negative integer of at most 64 bits", ErrInvalidAmount)
		}
		*a = AmountFromUint64(v)
		return nil
	case c == '-':
		return fmt.Errorf("%w: negative", ErrInvalidAmount)
	default:
		return fmt.Errorf("%w: must be a JSON string or number", ErrInvalidAmount)
	}
}
