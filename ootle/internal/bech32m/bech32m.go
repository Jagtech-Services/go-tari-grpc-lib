// Package bech32m is the Bech32m codec (BIP-350) behind Ootle addresses.
//
// It implements exactly what tari-ootle's OotleAddress codec asks of the
// rust-bech32 crate:
//
//   - Only the Bech32m checksum (constant 0x2bc830a3) is accepted; a string
//     with a legacy Bech32 (BIP-173) checksum is rejected.
//   - A string is all lower case or all upper case; mixed case is rejected.
//     The human-readable part (HRP) is returned in lower case.
//   - The separator is the last '1'. The HRP is 1 to 83 characters in the
//     ASCII range 33..126; the data part is in the Bech32 alphabet and holds at
//     least the 6 checksum characters.
//   - A string is at most 1023 characters (MaxLen, rust-bech32's
//     Bech32m::CODE_LENGTH). Decode checks this before any other work, and
//     Encode refuses to produce a longer string. BIP-173's 90-character limit
//     is a segwit rule and does not apply: every Ootle address is longer.
//   - Decode converts the 5-bit groups to bytes and requires the trailing
//     partial group to be at most 4 bits, all zero (BIP-173 padding), so every
//     byte string has exactly one encoding up to letter case.
//
// There is no segwit witness version. Errors never contain the input.
package bech32m

import (
	"errors"
	"fmt"
	"strings"
)

// charset is the Bech32 alphabet: the character for each 5-bit value.
const charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"

// checksumConst is the Bech32m checksum constant (BIP-350). Legacy Bech32 uses 1.
const checksumConst = 0x2bc830a3

// checksumLen is the number of checksum characters at the end of the data part.
const checksumLen = 6

// MaxHRPLen is the longest human-readable part BIP-173 allows.
const MaxHRPLen = 83

// MaxLen is the longest string Decode accepts and Encode produces: the code
// length of the Bech32m checksum (rust-bech32 0.11 Bech32m::CODE_LENGTH),
// counting the HRP, the separator and the checksum. rust-bech32 refuses a
// longer string in validate_checksum, before computing the checksum.
const MaxLen = 1023

var (
	// ErrMixedCase is wrapped by Decode for a string with both upper- and
	// lower-case letters.
	ErrMixedCase = errors.New("bech32m: mixed case")
	// ErrInvalidChecksum is wrapped by Decode for a string whose checksum is not
	// a valid Bech32m checksum (this includes a legacy Bech32 checksum).
	ErrInvalidChecksum = errors.New("bech32m: invalid checksum")
	// ErrInvalidPadding is wrapped by Decode for a data part whose trailing
	// partial group is longer than 4 bits or not all zero.
	ErrInvalidPadding = errors.New("bech32m: non-canonical padding")
	// ErrInvalidFormat is wrapped by Decode and Encode for any other malformed
	// input: more than MaxLen characters, no separator, a bad HRP, a character
	// outside the alphabet, or a data part shorter than the checksum.
	ErrInvalidFormat = errors.New("bech32m: invalid format")
)

// Encode returns the lower-case Bech32m string for hrp and the bytes in data,
// regrouped into 5-bit values with zero padding. The HRP is lower-cased; it
// must be 1 to 83 characters in the ASCII range 33..126.
func Encode(hrp string, data []byte) (string, error) {
	return EncodeGroups(hrp, toGroups(data))
}

// Decode parses a Bech32m string and returns its HRP (lower case) and data
// bytes. It applies every rule in the package documentation, including the
// BIP-173 padding rule.
func Decode(s string) (hrp string, data []byte, err error) {
	hrp, groups, err := DecodeGroups(s)
	if err != nil {
		return "", nil, err
	}
	data, err = fromGroups(groups)
	if err != nil {
		return "", nil, err
	}
	return hrp, data, nil
}

// EncodeGroups is Encode for data already split into 5-bit values (each
// 0..31). It exists for test vectors whose data is not whole bytes.
func EncodeGroups(hrp string, groups []byte) (string, error) {
	lower, err := checkHRP(hrp)
	if err != nil {
		return "", err
	}
	for _, g := range groups {
		if g > 31 {
			return "", fmt.Errorf("%w: data value out of range", ErrInvalidFormat)
		}
	}
	if n := len(lower) + 1 + len(groups) + checksumLen; n > MaxLen {
		return "", fmt.Errorf("%w: encoding would be %d characters, more than %d", ErrInvalidFormat, n, MaxLen)
	}
	return encode(lower, groups), nil
}

// encode is EncodeGroups without its checks: lower is a valid lower-case HRP
// and every group is 0..31.
func encode(lower string, groups []byte) string {
	values := append(hrpExpand(lower), groups...)
	values = append(values, make([]byte, checksumLen)...)
	mod := polymod(values) ^ checksumConst

	var sb strings.Builder
	sb.Grow(len(lower) + 1 + len(groups) + checksumLen)
	sb.WriteString(lower)
	sb.WriteByte('1')
	for _, g := range groups {
		sb.WriteByte(charset[g])
	}
	for i := 0; i < checksumLen; i++ {
		sb.WriteByte(charset[(mod>>uint(5*(checksumLen-1-i)))&31])
	}
	return sb.String()
}

// DecodeGroups is Decode without the conversion to bytes: it returns the data
// part's 5-bit values (checksum removed) and does not apply the padding rule.
func DecodeGroups(s string) (hrp string, groups []byte, err error) {
	// First, so an oversized input costs nothing (rust-bech32 also refuses it
	// whatever else is wrong with it).
	if len(s) > MaxLen {
		return "", nil, fmt.Errorf("%w: longer than %d characters", ErrInvalidFormat, MaxLen)
	}
	hasLower, hasUpper := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 33 || c > 126 {
			return "", nil, fmt.Errorf("%w: character at position %d is outside ASCII 33..126", ErrInvalidFormat, i)
		}
		if c >= 'a' && c <= 'z' {
			hasLower = true
		}
		if c >= 'A' && c <= 'Z' {
			hasUpper = true
		}
	}
	if hasLower && hasUpper {
		return "", nil, ErrMixedCase
	}
	s = strings.ToLower(s) // ASCII only: every byte was checked above

	sep := strings.LastIndexByte(s, '1')
	if sep < 0 {
		return "", nil, fmt.Errorf("%w: no separator", ErrInvalidFormat)
	}
	hrp = s[:sep]
	if _, err := checkHRP(hrp); err != nil {
		return "", nil, err
	}
	dataPart := s[sep+1:]
	if len(dataPart) < checksumLen {
		return "", nil, fmt.Errorf("%w: data part shorter than the checksum", ErrInvalidFormat)
	}
	values := make([]byte, len(dataPart))
	for i := 0; i < len(dataPart); i++ {
		v := strings.IndexByte(charset, dataPart[i])
		if v < 0 {
			return "", nil, fmt.Errorf("%w: character at position %d is not in the bech32 alphabet", ErrInvalidFormat, sep+1+i)
		}
		values[i] = byte(v)
	}
	if polymod(append(hrpExpand(hrp), values...)) != checksumConst {
		return "", nil, ErrInvalidChecksum
	}
	return hrp, values[:len(values)-checksumLen], nil
}

// checkHRP validates an HRP for encoding or decoding and returns it lower-cased.
func checkHRP(hrp string) (string, error) {
	if len(hrp) < 1 || len(hrp) > MaxHRPLen {
		return "", fmt.Errorf("%w: human-readable part must be 1 to %d characters", ErrInvalidFormat, MaxHRPLen)
	}
	for i := 0; i < len(hrp); i++ {
		if c := hrp[i]; c < 33 || c > 126 {
			return "", fmt.Errorf("%w: human-readable part has a character outside ASCII 33..126", ErrInvalidFormat)
		}
	}
	return strings.ToLower(hrp), nil
}

// polymod is the BCH checksum function of BIP-173.
func polymod(values []byte) uint32 {
	gen := [5]uint32{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3}
	chk := uint32(1)
	for _, v := range values {
		top := chk >> 25
		chk = (chk&0x1ffffff)<<5 ^ uint32(v)
		for i := 0; i < 5; i++ {
			if (top>>uint(i))&1 == 1 {
				chk ^= gen[i]
			}
		}
	}
	return chk
}

// hrpExpand is the HRP expansion fed to the checksum (BIP-173).
func hrpExpand(hrp string) []byte {
	out := make([]byte, 0, 2*len(hrp)+1)
	for i := 0; i < len(hrp); i++ {
		out = append(out, hrp[i]>>5)
	}
	out = append(out, 0)
	for i := 0; i < len(hrp); i++ {
		out = append(out, hrp[i]&31)
	}
	return out
}

// toGroups regroups bytes into 5-bit values, most significant bit first,
// zero-padding the last group.
func toGroups(data []byte) []byte {
	out := make([]byte, 0, (len(data)*8+4)/5)
	var acc uint32
	bits := uint(0)
	for _, b := range data {
		acc = acc<<8 | uint32(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			out = append(out, byte(acc>>bits)&31)
		}
	}
	if bits > 0 {
		out = append(out, byte(acc<<(5-bits))&31)
	}
	return out
}

// fromGroups regroups 5-bit values into bytes. The trailing partial group must
// be at most 4 bits and all zero.
func fromGroups(groups []byte) ([]byte, error) {
	out := make([]byte, 0, len(groups)*5/8)
	var acc uint32
	bits := uint(0)
	for _, g := range groups {
		acc = acc<<5 | uint32(g)
		bits += 5
		if bits >= 8 {
			bits -= 8
			out = append(out, byte(acc>>bits))
		}
		acc &= 1<<bits - 1
	}
	if bits >= 5 {
		return nil, fmt.Errorf("%w: %d bits of padding, at most 4 allowed", ErrInvalidPadding, bits)
	}
	if acc != 0 {
		return nil, fmt.Errorf("%w: padding bits are not zero", ErrInvalidPadding)
	}
	return out, nil
}
