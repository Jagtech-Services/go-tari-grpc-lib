package bech32m

import (
	"bytes"
	"encoding/hex"
	"errors"
	"runtime"
	"strings"
	"testing"
)

// The valid Bech32m strings of BIP-350. Each must decode (over 5-bit values)
// and re-encode to its lower-case form.
var bip350Valid = []string{
	"A1LQFN3A",
	"a1lqfn3a",
	"an83characterlonghumanreadablepartthatcontainsthetheexcludedcharactersbioandnumber11sg7hg6",
	"abcdef1l7aum6echk45nj3s0wdvt2fg8x9yrzpqzd3ryx",
	"11" + strings.Repeat("l", 83) + "udsr8", // 90 characters
	"split1checkupstagehandshakeupstreamerranterredcaperredlc445v",
	"?1v759aa",
}

func TestBIP350ValidVectors(t *testing.T) {
	for _, s := range bip350Valid {
		hrp, groups, err := DecodeGroups(s)
		if err != nil {
			t.Errorf("DecodeGroups(%q) error = %v", s, err)
			continue
		}
		got, err := EncodeGroups(hrp, groups)
		if err != nil {
			t.Errorf("EncodeGroups(%q) error = %v", s, err)
			continue
		}
		if want := strings.ToLower(s); got != want {
			t.Errorf("re-encode(%q) = %q, want %q", s, got, want)
		}
	}
}

// The four BIP-350 vectors the taripay gateway tests carry are whole bytes, so
// they also round-trip through the byte-level Decode and Encode.
func TestBIP350ByteAlignedVectorsRoundTripAsBytes(t *testing.T) {
	for _, s := range []string{
		"a1lqfn3a",
		"abcdef1l7aum6echk45nj3s0wdvt2fg8x9yrzpqzd3ryx",
		"split1checkupstagehandshakeupstreamerranterredcaperredlc445v",
		"?1v759aa",
	} {
		hrp, data, err := Decode(s)
		if err != nil {
			t.Errorf("Decode(%q) error = %v", s, err)
			continue
		}
		got, err := Encode(hrp, data)
		if err != nil || got != s {
			t.Errorf("Encode(Decode(%q)) = %q, %v", s, got, err)
		}
	}
}

func TestBIP350InvalidVectors(t *testing.T) {
	for _, tc := range []struct {
		s, why string
	}{
		{"\x201xj0phk", "HRP character out of range"},
		{"\x7f1g6xzxy", "HRP character out of range"},
		{"\x801vctc34", "HRP character out of range"},
		{"an84characterslonghumanreadablepartthatcontainsthetheexcludedcharactersbioandnumber11d6pts4", "HRP too long"},
		{"qyrz8wqd2c9m", "no separator"},
		{"1qyrz8wqd2c9m", "empty HRP"},
		{"y1b0jsk6g", "invalid data character"},
		{"lt1igcx5c0", "invalid data character"},
		{"in1muywd", "checksum too short"},
		{"mm1crxm3i", "invalid character in checksum"},
		{"au1s5cgom", "invalid character in checksum"},
		{"M1VUXWEZ", "checksum calculated with the upper-case HRP"},
		{"16plkw9", "empty HRP"},
		{"1p2gdwpf", "empty HRP"},
		// A legacy Bech32 (BIP-173) checksum is not a Bech32m checksum.
		{"a12uel5l", "bech32 (non-m) checksum"},
		{"A12UEL5L", "bech32 (non-m) checksum, upper case"},
		{"", "empty"},
		{"a1LQFN3A", "mixed case"},
	} {
		if _, _, err := DecodeGroups(tc.s); err == nil {
			t.Errorf("DecodeGroups(%q) (%s) succeeded, want an error", tc.s, tc.why)
		}
		if _, _, err := Decode(tc.s); err == nil {
			t.Errorf("Decode(%q) (%s) succeeded, want an error", tc.s, tc.why)
		}
	}
	if _, _, err := Decode("a12uel5l"); !errors.Is(err, ErrInvalidChecksum) {
		t.Errorf("Decode(bech32 checksum) error = %v, want ErrInvalidChecksum", err)
	}
	if _, _, err := Decode("a1LQFN3A"); !errors.Is(err, ErrMixedCase) {
		t.Errorf("Decode(mixed case) error = %v, want ErrMixedCase", err)
	}
}

// esmeraldaPayload is account key || view key of tari-ootle's
// crates/ootle_sdk_core/fixtures/address_codec/identity_esmeralda.json.
const esmeraldaPayload = "f6f89e316e6ba5f05e5250ddd4a5d3ed39dcd038cf812cc6a154b6ec0951d25f" +
	"06f832c34f9c91611d7e0b3eeb85a39f55e8f20798ae30adebec385e83983746"

// TestEncodeMatchesUpstreamFixture checks Encode against the upstream address
// fixture. The same string was also produced by an independent Python
// implementation of the BIP-350 reference code; from the repository root:
//
//	python3 -I ootle/testdata/crosscheck.py
func TestEncodeMatchesUpstreamFixture(t *testing.T) {
	const want = "otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sep2qlu"
	payload, _ := hex.DecodeString(esmeraldaPayload)
	got, err := Encode("otl_esm_", payload)
	if err != nil || got != want {
		t.Fatalf("Encode() = %q, %v; want %q", got, err, want)
	}
	hrp, data, err := Decode(strings.ToUpper(want))
	if err != nil || hrp != "otl_esm_" || !bytes.Equal(data, payload) {
		t.Fatalf("Decode(upper case) = %q, %x, %v", hrp, data, err)
	}
}

// TestPaddingRule reproduces upstream's it_rejects_non_zero_padding_bits and
// it_rejects_a_trailing_character_of_pure_padding: both strings carry a valid
// Bech32m checksum over the same payload, but only the canonical one decodes.
func TestPaddingRule(t *testing.T) {
	payload, _ := hex.DecodeString(esmeraldaPayload)
	groups := toGroups(payload)
	if len(groups) != 103 { // 512 bits: 102 full groups and one with 3 padding bits
		t.Fatalf("len(groups) = %d, want 103", len(groups))
	}

	nonZero := append([]byte(nil), groups...)
	nonZero[len(nonZero)-1] |= 1
	s, err := EncodeGroups("otl_esm_", nonZero)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Decode(s); !errors.Is(err, ErrInvalidPadding) {
		t.Errorf("non-zero padding: Decode error = %v, want ErrInvalidPadding", err)
	}

	// 65 bytes fill 104 groups exactly; a 105th all-zero group is 5 bits of
	// padding, more than the 4 BIP-173 allows.
	tagged := append(append([]byte(nil), payload...), 7)
	extra := append(toGroups(tagged), 0)
	s, err = EncodeGroups("otl_esm_", extra)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Decode(s); !errors.Is(err, ErrInvalidPadding) {
		t.Errorf("extra padding group: Decode error = %v, want ErrInvalidPadding", err)
	}
	if _, _, err := DecodeGroups(s); err != nil {
		t.Errorf("extra padding group: DecodeGroups (no padding rule) error = %v", err)
	}
}

// TestRoundTripEveryPaddingLength covers every payload length mod 5 (each
// leaves a different amount of padding), like upstream's
// it_decodes_the_canonical_encoding_for_every_tag_length.
func TestRoundTripEveryPaddingLength(t *testing.T) {
	for n := 0; n <= 130; n++ {
		data := bytes.Repeat([]byte{0xa5}, n)
		s, err := Encode("otl_loc_", data)
		if err != nil {
			t.Fatalf("Encode(%d bytes) error = %v", n, err)
		}
		if want := len("otl_loc_") + 1 + (n*8+4)/5 + 6; len(s) != want {
			t.Errorf("Encode(%d bytes) length = %d, want %d", n, len(s), want)
		}
		for _, in := range []string{s, strings.ToUpper(s)} {
			hrp, got, err := Decode(in)
			if err != nil || hrp != "otl_loc_" || !bytes.Equal(got, data) {
				t.Errorf("Decode(Encode(%d bytes)) = %q, %d bytes, %v", n, hrp, len(got), err)
			}
		}
	}
}

func TestEncodeRejectsBadInput(t *testing.T) {
	for _, hrp := range []string{"", strings.Repeat("a", MaxHRPLen+1), "a b", "caf\u00e9"} {
		if _, err := Encode(hrp, []byte{1}); !errors.Is(err, ErrInvalidFormat) {
			t.Errorf("Encode(hrp %q) error = %v, want ErrInvalidFormat", hrp, err)
		}
	}
	if _, err := EncodeGroups("a", []byte{32}); !errors.Is(err, ErrInvalidFormat) {
		t.Errorf("EncodeGroups(value 32) error = %v, want ErrInvalidFormat", err)
	}
	s, err := Encode("ABC", []byte{0xff})
	if err != nil || s != strings.ToLower(s) || !strings.HasPrefix(s, "abc1") {
		t.Errorf("Encode(upper-case HRP) = %q, %v; want a lower-case string", s, err)
	}
	if hrp, data, err := Decode(s); err != nil || hrp != "abc" || !bytes.Equal(data, []byte{0xff}) {
		t.Errorf("Decode(Encode(upper-case HRP)) = %q, %x, %v", hrp, data, err)
	}
}

func TestErrorsDoNotEchoInput(t *testing.T) {
	secret := "s3cret1qqqqqqqqqqqqqqqqqqbzzzzzzz"
	_, _, err := Decode(secret)
	if err == nil {
		t.Fatal("Decode succeeded")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error %q echoes the input", err)
	}
}

// rust-bech32 0.11.1 (the version tari-ootle locks) refuses a Bech32m string
// longer than Bech32m::CODE_LENGTH = 1023 characters in validate_checksum
// (src/primitives/decode.rs), and refuses to encode one (encoded_length in
// src/lib.rs). The codec matches it at the boundary, in both directions.
func TestCodeLengthLimit(t *testing.T) {
	// "a" + "1" + 1015 data values + 6 checksum characters = 1023.
	groups := make([]byte, MaxLen-1-1-checksumLen)
	for i := range groups {
		groups[i] = byte(i % 32)
	}
	s, err := EncodeGroups("a", groups)
	if err != nil || len(s) != MaxLen {
		t.Fatalf("EncodeGroups(1015 values) = %d characters, %v; want %d", len(s), err, MaxLen)
	}
	for _, in := range []string{s, strings.ToUpper(s)} {
		hrp, got, err := DecodeGroups(in)
		if err != nil || hrp != "a" || !bytes.Equal(got, groups) {
			t.Errorf("DecodeGroups(%d characters) = %q, %d values, %v", len(in), hrp, len(got), err)
		}
	}

	// One more value: Encode refuses, and the same string built without the
	// check, whose checksum is valid, does not decode.
	groups = append(groups, 7)
	if _, err := EncodeGroups("a", groups); !errors.Is(err, ErrInvalidFormat) {
		t.Errorf("EncodeGroups(1016 values) error = %v, want ErrInvalidFormat", err)
	}
	long := encode("a", groups)
	if len(long) != MaxLen+1 {
		t.Fatalf("encode gave %d characters, want %d", len(long), MaxLen+1)
	}
	values := make([]byte, 0, len(long))
	for i := len("a1"); i < len(long); i++ {
		values = append(values, byte(strings.IndexByte(charset, long[i])))
	}
	if polymod(append(hrpExpand("a"), values...)) != checksumConst {
		t.Fatal("the 1024-character string does not have a valid checksum; the test would pass for the wrong reason")
	}
	for _, in := range []string{long, strings.ToUpper(long)} {
		if _, _, err := DecodeGroups(in); !errors.Is(err, ErrInvalidFormat) || !strings.Contains(err.Error(), "longer than 1023") {
			t.Errorf("DecodeGroups(1024 characters) error = %v, want the code length error", err)
		}
		if _, _, err := Decode(in); !errors.Is(err, ErrInvalidFormat) {
			t.Errorf("Decode(1024 characters) error = %v, want ErrInvalidFormat", err)
		}
	}

	// The same boundary in bytes: 634 bytes are 1015 values, 635 are 1016.
	data := bytes.Repeat([]byte{0xa5}, 634)
	s, err = Encode("a", data)
	if err != nil || len(s) != MaxLen {
		t.Fatalf("Encode(634 bytes) = %d characters, %v", len(s), err)
	}
	if _, got, err := Decode(s); err != nil || !bytes.Equal(got, data) {
		t.Errorf("Decode(Encode(634 bytes)) = %d bytes, %v", len(got), err)
	}
	if _, err := Encode("a", append(data, 0xa5)); !errors.Is(err, ErrInvalidFormat) {
		t.Errorf("Encode(635 bytes) error = %v, want ErrInvalidFormat", err)
	}
}

// The length check comes before any other work, so a huge input is refused
// without being scanned, lower-cased or copied.
func TestHugeInputRefusedFirst(t *testing.T) {
	huge := "a1" + strings.Repeat("q", 4<<20) + " " // also has a bad character
	_, _, err := Decode(huge)
	if !errors.Is(err, ErrInvalidFormat) || !strings.Contains(err.Error(), "longer than 1023") {
		t.Fatalf("Decode(4 MiB) error = %v, want the code length error", err)
	}
	// Measured in bytes, not allocations: a copy or a lower-cased version of
	// the input would cost 4 MiB, while the error costs a few hundred bytes.
	// (The allocation count is not stable under the race detector.)
	if n := bytesPerRun(5, func() { _, _, _ = Decode(huge) }); n > 16<<10 {
		t.Errorf("Decode(4 MiB) allocated %d bytes per call, want only the error's", n)
	}
}

// bytesPerRun is testing.AllocsPerRun in bytes: the average number of bytes
// f allocates per call over runs calls, after one warm-up call.
func bytesPerRun(runs int, f func()) uint64 {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	f()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < runs; i++ {
		f()
	}
	runtime.ReadMemStats(&after)
	return (after.TotalAlloc - before.TotalAlloc) / uint64(runs)
}
