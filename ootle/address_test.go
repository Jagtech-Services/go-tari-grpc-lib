package ootle

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/bech32m"
)

// Address vectors. Sources:
//   - upstreamLocalnet*: tari-ootle crates/ootle_address/src/macros.rs (the
//     address), keys from bindings/test/ootleAddress.test.ts.
//   - fixture*: tari-ootle crates/ootle_sdk_core/fixtures/address_codec/*.json.
//   - walletd*: an address a real tari_ootle_walletd 0.57.0 created on
//     Esmeralda (taripay-gateway internal/ootle/address_test.go), with its keys.
//
// All keys here are valid Ristretto255 points.
const (
	upstreamLocalnetAddress = "otl_loc_1nsy5c5mfn7jgmg5nm3s3m4vr829tgpeehmymkme6k5wszde6wc7zcfwtyyxwn62tqefqyfyjangalt4zrygzwyf8c6c2jtfqyd8dk0gtwcv5x"
	upstreamLocalnetAccount = "9c094c53699fa48da293dc611dd5833a8ab40739bec9bb6f3ab51d01373a763c"
	upstreamLocalnetView    = "2c25cb210ce9e94b0652022492ecd1dfaea21910271127c6b0a92d20234edb3d"

	fixtureAccount        = "f6f89e316e6ba5f05e5250ddd4a5d3ed39dcd038cf812cc6a154b6ec0951d25f"
	fixtureView           = "06f832c34f9c91611d7e0b3eeb85a39f55e8f20798ae30adebec385e83983746"
	fixtureEsmeralda      = "otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sep2qlu"
	fixtureMainnet        = "otl_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3secjh6l"
	fixtureLocalnetTag    = "00112233445566778899aabbccddeeff"
	fixtureLocalnetTagged = "otl_loc_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sqzy3rx3z4vemc3xd2h0xdmmhl0ah4xh"

	walletdAddress = "otl_esm_18ptyr4z8zsqrmwj3hqfyy7r29q6dl629ennm9d245sqc49qyh4amyevtufsueguhjt0x6zncau52nysx6307227knfng2ejfr80r7pslxnqwf"
	walletdAccount = "385641d44714003dba51b81242786a2834dfe945cce7b2b555a4018a9404bd7b"
	walletdView    = "b2658be261cca39792de6d0a78ef28a99206d45fe52bd69a6685664919de3f06"

	// invoiceTag is the taripay gateway's invoice tag shape (a UUID, 36 bytes).
	invoiceTag = "0d8f7a0e-6f0b-4c53-9d0e-2f1f5f7f1a11"
)

// Non-canonical key encodings (RFC 9496 section 4.3.1: s must be below p and
// non-negative). Each was checked with an independent Python decoder. A
// decoder that ignored bit 255, or reduced s modulo p, would accept them.
const (
	// fixtureAccount with bit 255 set.
	keyHighBit = "f6f89e316e6ba5f05e5250ddd4a5d3ed39dcd038cf812cc6a154b6ec0951d2df"
	// p = 2^255 - 19: the identity point (s = 0) written unreduced.
	keyIdentityPlusP = "edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"
	// s = 4 and s = 6 are valid points (keySmall4, keySmall6); s + p is the
	// same s unreduced.
	keySmall4      = "0400000000000000000000000000000000000000000000000000000000000000"
	keySmall6      = "0600000000000000000000000000000000000000000000000000000000000000"
	keySmall4PlusP = "f1ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"
	keySmall6PlusP = "f3ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"
	// p - s for s = 4 and s = fixtureAccount: the negative (odd) root.
	keySmall4Negated  = "e9ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"
	keyAccountNegated = "f70661ce91945a0fa1adaf222b5a2c12c6232fc7307ed3395eab4913f6ae2d20"
)

func mustHex32(t testing.TB, s string) [32]byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		t.Fatalf("bad 32-byte hex %q", s)
	}
	var out [32]byte
	copy(out[:], b)
	return out
}

func mustParse(t testing.TB, s string) Address {
	t.Helper()
	a, err := ParseAddress(s)
	if err != nil {
		t.Fatalf("ParseAddress(%q) error = %v", s, err)
	}
	return a
}

func TestParseAddress_Vectors(t *testing.T) {
	for _, tc := range []struct {
		name          string
		s             string
		network       Network
		account, view string
		tag           []byte // nil: no tag
	}{
		{"upstream localnet literal", upstreamLocalnetAddress, LocalNet, upstreamLocalnetAccount, upstreamLocalnetView, nil},
		{"fixture esmeralda", fixtureEsmeralda, Esmeralda, fixtureAccount, fixtureView, nil},
		{"fixture mainnet", fixtureMainnet, MainNet, fixtureAccount, fixtureView, nil},
		{"fixture localnet tagged", fixtureLocalnetTagged, LocalNet, fixtureAccount, fixtureView, mustHexBytes(t, fixtureLocalnetTag)},
		{"walletd 0.57.0 esmeralda", walletdAddress, Esmeralda, walletdAccount, walletdView, nil},
		// Tagged vectors from specs/consumer-taripay.md section 4.5 (the gateway's encoder).
		{"localnet literal + invoice tag",
			"otl_loc_1nsy5c5mfn7jgmg5nm3s3m4vr829tgpeehmymkme6k5wszde6wc7zcfwtyyxwn62tqefqyfyjangalt4zrygzwyf8c6c2jtfqyd8dk0fsvsuxvdmpxpjj6dnxxp3z6drrx5ej6wtyxpjj6vnxx9nr2e3hvcckzvf3yghc7a",
			LocalNet, upstreamLocalnetAccount, upstreamLocalnetView, []byte(invoiceTag)},
		{"walletd esmeralda + invoice tag",
			"otl_esm_18ptyr4z8zsqrmwj3hqfyy7r29q6dl629ennm9d245sqc49qyh4amyevtufsueguhjt0x6zncau52nysx6307227knfng2ejfr80r7p3svsuxvdmpxpjj6dnxxp3z6drrx5ej6wtyxpjj6vnxx9nr2e3hvcckzvf3u7ez5l",
			Esmeralda, walletdAccount, walletdView, []byte(invoiceTag)},
		// Computed vectors from specs/upstream-address.md section 1.8 (fixture keys).
		{"stagenet", "otl_stg_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3s53pavp", StageNet, fixtureAccount, fixtureView, nil},
		{"nextnet", "otl_nxt_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3ssuvkg0", NextNet, fixtureAccount, fixtureView, nil},
		{"igor", "otl_igr_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sllq25v", Igor, fixtureAccount, fixtureView, nil},
		{"esmeralda tag 01", "otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3spywwfkk", Esmeralda, fixtureAccount, fixtureView, []byte{0x01}},
		// A one-byte zero tag is a tag, not padding.
		{"esmeralda tag 00", "otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sqec6uty", Esmeralda, fixtureAccount, fixtureView, []byte{0x00}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := mustParse(t, tc.s)
			if a.Network() != tc.network {
				t.Errorf("Network() = %v, want %v", a.Network(), tc.network)
			}
			if a.AccountKey() != mustHex32(t, tc.account) {
				t.Errorf("AccountKey() = %x, want %s", a.AccountKey(), tc.account)
			}
			if a.ViewKey() != mustHex32(t, tc.view) {
				t.Errorf("ViewKey() = %x, want %s", a.ViewKey(), tc.view)
			}
			if !bytes.Equal(a.DestinationTag(), tc.tag) || a.HasDestinationTag() != (tc.tag != nil) {
				t.Errorf("DestinationTag() = %x (has %t), want %x", a.DestinationTag(), a.HasDestinationTag(), tc.tag)
			}
			if a.String() != tc.s {
				t.Errorf("String() = %q, want the input back", a.String())
			}
			// Building the same address from its parts gives the same string
			// (NewAddress takes the account key first).
			b, err := NewAddress(tc.network, mustHex32(t, tc.account), mustHex32(t, tc.view))
			if err != nil {
				t.Fatalf("NewAddress error = %v", err)
			}
			if tc.tag != nil {
				if b, err = b.WithDestinationTag(tc.tag); err != nil {
					t.Fatalf("WithDestinationTag error = %v", err)
				}
			}
			if b != a || b.String() != tc.s {
				t.Errorf("NewAddress(...) = %q, want %q", b.String(), tc.s)
			}
			// The whole string in upper case is the same address.
			if u := mustParse(t, strings.ToUpper(tc.s)); u != a {
				t.Errorf("upper case parsed to %q", u.String())
			}
		})
	}
	if len(upstreamLocalnetAddress) != 118 { // upstream it_encodes_to_bech32
		t.Errorf("untagged localnet address is %d characters, want 118", len(upstreamLocalnetAddress))
	}
}

// hexKey is mustHex32 as a slice, for encodeRaw.
func hexKey(t testing.TB, s string) []byte {
	t.Helper()
	k := mustHex32(t, s)
	return k[:]
}

func mustHexBytes(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseAddress_UpperCaseVector(t *testing.T) {
	const upper = "OTL_ESM_17MUFUVTWDWJLQHJJ2RWAFFWNA5UAE5PCE7QJE34P2JMWCZ236F0SD7PJCD8EEYTPR4LQK0HTSK3E740G7GRE3T3S4H47CWZ7SWVRW3SEP2QLU"
	if a := mustParse(t, upper); a.String() != fixtureEsmeralda {
		t.Errorf("String() = %q, want %q", a.String(), fixtureEsmeralda)
	}
	if a := mustParse(t, strings.ToUpper(upstreamLocalnetAddress)); a.String() != upstreamLocalnetAddress {
		t.Errorf("String() = %q, want %q", a.String(), upstreamLocalnetAddress)
	}
}

// encodeRaw builds a Bech32m string over an arbitrary payload, bypassing the
// Address checks.
func encodeRaw(t testing.TB, hrp string, payload ...[]byte) string {
	t.Helper()
	s, err := bech32m.Encode(hrp, bytes.Join(payload, nil))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestParseAddress_Rejects(t *testing.T) {
	acct := mustHex32(t, fixtureAccount)
	view := mustHex32(t, fixtureView)
	keys := append(acct[:], view[:]...)
	flipped := []byte(upstreamLocalnetAddress)
	if flipped[20] == 'q' {
		flipped[20] = 'p'
	} else {
		flipped[20] = 'q'
	}
	var seq1, seq21 [32]byte // keys 0x01..0x20 and 0x21..0x40: not Ristretto255 points
	for i := range seq1 {
		seq1[i], seq21[i] = byte(1+i), byte(0x21+i)
	}

	for _, tc := range []struct {
		name, s, reason string
	}{
		// The taripay gateway's TestParseAddress_RejectsBadInput.
		{"empty", "", "no separator"},
		{"not bech32", "hello world", "outside ASCII"},
		{"corrupted", string(flipped), "checksum"},
		{"unknown prefix", encodeRaw(t, "btc_", keys), `unrecognised prefix "btc_"`},
		{"too short", encodeRaw(t, "otl_", keys[:63]), "63 bytes, want at least 64"},
		{"tag too long", encodeRaw(t, "otl_", keys, make([]byte, MaxDestinationTagLen+1)), "longer than 64"},
		{"mixed case", strings.ToUpper(upstreamLocalnetAddress[:30]) + upstreamLocalnetAddress[30:], "mixed case"},
		{"layer-1 address", "f2Rv5mjJ7k8Tn3", "mixed case"},
		// Case is checked over the whole string, the HRP included (rust-bech32 check_characters).
		{"upper-case HRP only", strings.ToUpper(fixtureEsmeralda[:8]) + fixtureEsmeralda[8:], "mixed case"},
		{"component string", "component_0101010101010101010101010101010101010101010101010101010101010101", "shorter than the checksum"},
		// The negative vectors of specs/upstream-address.md section 1.8.
		{"legacy bech32 checksum", "otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sva6v67", "checksum"},
		{"non-zero padding bit", "otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw33yh74zw", "padding"},
		{"extra all-zero group", "otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3spq04fjcz", "padding"},
		{"mixed case vector", "otl_esm_17Mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sep2qlu", "mixed case"},
		{"63-byte payload", "otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrwctdvca", "63 bytes"},
		{"unknown HRP otl_xyz_", "otl_xyz_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3s2pewkt", `unrecognised prefix "otl_xyz_"`},
		{"65-byte tag", "otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sqqypqxpq9qcrsszg2pvxq6rs0zqg3yyc5z5tpwxqergd3c8g7ruszzg3rysjjvfeg9y4zktpd9chnqvfjxv6r2d3h8qun5weu85lr7sqskyyzq", "longer than 64"},
		// rust-bech32's Bech32m code length, checked before anything else.
		{"over 1023 characters", "otl_1" + strings.Repeat("q", 1019), "longer than 1023 characters"},
		{"over 1023 characters, also malformed", "otl_esm_1" + strings.Repeat("Q", 4096) + "b ", "longer than 1023 characters"},
		// Upstream FromStr does not trim, and neither does ParseAddress.
		{"leading space", " " + fixtureEsmeralda, "outside ASCII"},
		{"trailing newline", fixtureEsmeralda + "\n", "outside ASCII"},
		// HRP matching is on the whole prefix, not a prefix match.
		{"mainnet HRP prefix of a testnet one", encodeRaw(t, "otl_es", keys), "unrecognised prefix"},
		// Key checks (stricter than upstream decode_bech32, which accepts any 32 bytes).
		{"identity keys", encodeRaw(t, "otl_", make([]byte, 64)), "account key is the identity point"},
		{"identity view key", encodeRaw(t, "otl_", acct[:], make([]byte, 32)), "view key is the identity point"},
		{"0xff keys", encodeRaw(t, "otl_", bytes.Repeat([]byte{0xff}, 64)), "account key is not a canonical Ristretto255 point"},
		{"non-point view key", encodeRaw(t, "otl_", acct[:], seq21[:]), "view key is not a canonical Ristretto255 point"},
		{"non-point account key", encodeRaw(t, "otl_loc_", seq1[:], view[:]), "account key is not a canonical Ristretto255 point"},
		// Canonicity: the identity check (all-zero bytes) relies on these.
		{"account key with bit 255 set", encodeRaw(t, "otl_", hexKey(t, keyHighBit), view[:]), "account key is not a canonical Ristretto255 point"},
		{"view key with bit 255 set", encodeRaw(t, "otl_", acct[:], hexKey(t, keyHighBit)), "view key is not a canonical Ristretto255 point"},
		{"unreduced identity account key", encodeRaw(t, "otl_", hexKey(t, keyIdentityPlusP), view[:]), "account key is not a canonical Ristretto255 point"},
		{"unreduced identity view key", encodeRaw(t, "otl_esm_", acct[:], hexKey(t, keyIdentityPlusP)), "view key is not a canonical Ristretto255 point"},
		{"unreduced account key", encodeRaw(t, "otl_", hexKey(t, keySmall4PlusP), view[:]), "account key is not a canonical Ristretto255 point"},
		{"unreduced view key", encodeRaw(t, "otl_", acct[:], hexKey(t, keySmall6PlusP)), "view key is not a canonical Ristretto255 point"},
		{"negative account key", encodeRaw(t, "otl_", hexKey(t, keyAccountNegated), view[:]), "account key is not a canonical Ristretto255 point"},
		{"negative view key", encodeRaw(t, "otl_", acct[:], hexKey(t, keySmall4Negated)), "view key is not a canonical Ristretto255 point"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := ParseAddress(tc.s)
			if !errors.Is(err, ErrInvalidAddress) {
				t.Fatalf("ParseAddress() = %q, %v; want ErrInvalidAddress", a.String(), err)
			}
			if !strings.Contains(err.Error(), tc.reason) {
				t.Errorf("error %q does not give the reason %q", err, tc.reason)
			}
			if !a.IsZero() {
				t.Errorf("ParseAddress returned a non-zero Address with its error")
			}
		})
	}
}

// The notes' negative vectors must be well-formed Bech32m apart from the one
// flaw each names, or the test above would pass for the wrong reason.
func TestParseAddress_NegativeVectorsAreOtherwiseWellFormed(t *testing.T) {
	for _, s := range []string{
		"otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw33yh74zw",
		"otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3spq04fjcz",
	} {
		if _, _, err := bech32m.DecodeGroups(s); err != nil {
			t.Errorf("DecodeGroups(%q) error = %v; want a valid checksum", s, err)
		}
	}
	const xyz = "otl_xyz_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3s2pewkt"
	if hrp, payload, err := bech32m.Decode(xyz); err != nil || hrp != "otl_xyz_" || len(payload) != 64 {
		t.Errorf("Decode(%q) = %q, %d bytes, %v", xyz, hrp, len(payload), err)
	}
	for s, n := range map[string]int{
		"otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrwctdvca":                                                                                                           63,
		"otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sqqypqxpq9qcrsszg2pvxq6rs0zqg3yyc5z5tpwxqergd3c8g7ruszzg3rysjjvfeg9y4zktpd9chnqvfjxv6r2d3h8qun5weu85lr7sqskyyzq": 129,
	} {
		if _, payload, err := bech32m.Decode(s); err != nil || len(payload) != n {
			t.Errorf("Decode(%q) = %d bytes, %v; want %d bytes", s, len(payload), err, n)
		}
	}
}

// Vectors built from keys 0x01..0x20 (account) and 0x21..0x40 (view), and
// upstream's test sample(1) (view [1;32], account [2;32]), use keys that are
// NOT valid Ristretto255 points, so ParseAddress refuses them. They are tested
// here at the codec level only: the payload layout (account || view || tag)
// and the Bech32m encoding.
func TestAddressCodec_NonPointVectors(t *testing.T) {
	var acct, view [32]byte
	for i := range acct {
		acct[i], view[i] = byte(1+i), byte(0x21+i)
	}
	ones := bytes.Repeat([]byte{1}, 32)
	twos := bytes.Repeat([]byte{2}, 32)
	for _, tc := range []struct {
		name, s, hrp string
		payload      []byte
	}{
		{"gateway localnet", "otl_loc_1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc5z5tpwxqergd3c8g7ruszzg3rysjjvfeg9y4zktpd9chnqvfjxv6r2d3h8qun5weu85lr7sqhqhtcx",
			"otl_loc_", bytes.Join([][]byte{acct[:], view[:]}, nil)},
		{"gateway localnet + invoice tag", "otl_loc_1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc5z5tpwxqergd3c8g7ruszzg3rysjjvfeg9y4zktpd9chnqvfjxv6r2d3h8qun5weu85lr7spsvsuxvdmpxpjj6dnxxp3z6drrx5ej6wtyxpjj6vnxx9nr2e3hvcckzvf35m5x0v",
			"otl_loc_", bytes.Join([][]byte{acct[:], view[:], []byte(invoiceTag)}, nil)},
		{"gateway mainnet", "otl_1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc5z5tpwxqergd3c8g7ruszzg3rysjjvfeg9y4zktpd9chnqvfjxv6r2d3h8qun5weu85lr7sq7edyav",
			"otl_", bytes.Join([][]byte{acct[:], view[:]}, nil)},
		{"gateway mainnet + payment-1", "otl_1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc5z5tpwxqergd3c8g7ruszzg3rysjjvfeg9y4zktpd9chnqvfjxv6r2d3h8qun5weu85lr7srsv9uk6etwwsknz802g4m",
			"otl_", bytes.Join([][]byte{acct[:], view[:], []byte("payment-1")}, nil)},
		{"upstream sample(1)", "otl_loc_1qgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqzqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgx0flw2",
			"otl_loc_", bytes.Join([][]byte{twos, ones}, nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hrp, payload, err := bech32m.Decode(tc.s)
			if err != nil || hrp != tc.hrp || !bytes.Equal(payload, tc.payload) {
				t.Fatalf("Decode = %q, %x, %v; want %q, %x", hrp, payload, err, tc.hrp, tc.payload)
			}
			if s := encodeRaw(t, tc.hrp, tc.payload); s != tc.s {
				t.Errorf("Encode = %q, want %q", s, tc.s)
			}
			if _, err := ParseAddress(tc.s); !errors.Is(err, ErrInvalidAddress) || !strings.Contains(err.Error(), "Ristretto255") {
				t.Errorf("ParseAddress error = %v; want a key error", err)
			}
		})
	}
	if _, err := NewAddress(LocalNet, acct, view); !errors.Is(err, ErrInvalidAddress) {
		t.Errorf("NewAddress(non-point keys) error = %v", err)
	}
}

// Upstream it_decodes_the_canonical_encoding_for_every_tag_length, plus the
// length table of specs/upstream-address.md section 1.5.
func TestAddress_EveryTagLength(t *testing.T) {
	base, err := NewAddress(LocalNet, mustHex32(t, fixtureAccount), mustHex32(t, fixtureView))
	if err != nil {
		t.Fatal(err)
	}
	main, _ := NewAddress(MainNet, base.AccountKey(), base.ViewKey())
	for n := 0; n <= MaxDestinationTagLen; n++ {
		for _, a := range []Address{base, main} {
			if n > 0 {
				if a, err = a.WithDestinationTag(bytes.Repeat([]byte{0xa5}, n)); err != nil {
					t.Fatal(err)
				}
			}
			s := a.String()
			wantLen := len(a.Network().HRP()) + 1 + ((64+n)*8+4)/5 + 6
			if len(s) != wantLen {
				t.Errorf("%v tag %d: length %d, want %d", a.Network(), n, len(s), wantLen)
			}
			for _, in := range []string{s, strings.ToUpper(s)} {
				if got, err := ParseAddress(in); err != nil || got != a {
					t.Errorf("%v tag %d: ParseAddress = %q, %v", a.Network(), n, got.String(), err)
				}
			}
		}
	}
	tagged, _ := base.WithDestinationTag(bytes.Repeat([]byte{1}, 64))
	mainTagged, _ := main.WithDestinationTag(bytes.Repeat([]byte{1}, 64))
	for _, tc := range []struct {
		a    Address
		want int
	}{{main, 114}, {base, 118}, {mainTagged, 216}, {tagged, 220}} {
		if got := len(tc.a.String()); got != tc.want {
			t.Errorf("length = %d, want %d", got, tc.want)
		}
	}
}

// The taripay gateway's TestAddress_WithDestinationTag.
func TestAddress_WithDestinationTag(t *testing.T) {
	base := mustParse(t, upstreamLocalnetAddress)
	tag := []byte(invoiceTag)
	tagged, err := base.WithDestinationTag(tag)
	if err != nil {
		t.Fatalf("WithDestinationTag() error = %v", err)
	}
	s := tagged.String()
	if s == upstreamLocalnetAddress || !strings.HasPrefix(s, "otl_loc_1") {
		t.Fatalf("tagged address = %q", s)
	}
	back := mustParse(t, s)
	if !bytes.Equal(back.DestinationTag(), tag) {
		t.Errorf("DestinationTag() = %q, want %q", back.DestinationTag(), tag)
	}
	if back.AccountKey() != base.AccountKey() || back.ViewKey() != base.ViewKey() || back.Network() != base.Network() {
		t.Error("tagging changed the network or keys")
	}
	if base.DestinationTag() != nil || base.HasDestinationTag() || base.String() != upstreamLocalnetAddress {
		t.Error("WithDestinationTag modified the receiver")
	}
	// The returned tag is a copy.
	got := back.DestinationTag()
	got[0] ^= 0xff
	if !bytes.Equal(back.DestinationTag(), tag) {
		t.Error("DestinationTag() exposed internal state")
	}
	if untagged := back.WithoutDestinationTag(); untagged != base || untagged.String() != upstreamLocalnetAddress {
		t.Errorf("WithoutDestinationTag() = %q", untagged.String())
	}

	for _, bad := range [][]byte{nil, {}, bytes.Repeat([]byte{'x'}, MaxDestinationTagLen+1)} {
		_, err := base.WithDestinationTag(bad)
		want := "ootle: destination tag must be 1 to 64 bytes, got " + itoa(len(bad))
		if err == nil || err.Error() != want {
			t.Errorf("WithDestinationTag(%d bytes) error = %v, want %q", len(bad), err, want)
		}
	}
	if _, err := base.WithDestinationTag(bytes.Repeat([]byte{'x'}, MaxDestinationTagLen)); err != nil {
		t.Errorf("WithDestinationTag(max length) error = %v", err)
	}
	if _, err := (Address{}).WithDestinationTag([]byte("x")); !errors.Is(err, ErrInvalidAddress) {
		t.Errorf("zero Address WithDestinationTag error = %v", err)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// The taripay gateway's TestAddress_SameAccount, with valid keys for the
// "other" rows instead of flipped bits (which need not be points).
func TestAddress_SameAccount(t *testing.T) {
	base := mustParse(t, upstreamLocalnetAddress)
	tagged, err := base.WithDestinationTag([]byte("payment-1"))
	if err != nil {
		t.Fatal(err)
	}
	otherTag, _ := base.WithDestinationTag([]byte("payment-2"))
	otherAccount, err := NewAddress(LocalNet, mustHex32(t, walletdAccount), base.ViewKey())
	if err != nil {
		t.Fatal(err)
	}
	otherView, err := NewAddress(LocalNet, base.AccountKey(), mustHex32(t, walletdView))
	if err != nil {
		t.Fatal(err)
	}
	otherNetwork, err := NewAddress(MainNet, base.AccountKey(), base.ViewKey())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		b    Address
		want bool
	}{
		{"itself", base, true},
		{"tagged", tagged, true},
		{"another tag", otherTag, true},
		{"another account key", otherAccount, false},
		{"another view key", otherView, false},
		{"another network", otherNetwork, false},
		{"the zero Address", Address{}, false},
	} {
		if got := tagged.SameAccount(tc.b); got != tc.want {
			t.Errorf("%s: SameAccount() = %t, want %t", tc.name, got, tc.want)
		}
		if got := tc.b.SameAccount(tagged); got != tc.want {
			t.Errorf("%s (reversed): SameAccount() = %t, want %t", tc.name, got, tc.want)
		}
	}
	if (Address{}).SameAccount(Address{}) {
		t.Error("two zero Addresses are the same account")
	}
	// == compares the tag too: no tag differs from every tag, including 0x00.
	zeroTag, _ := base.WithDestinationTag([]byte{0})
	if zeroTag == base || tagged == otherTag || tagged != mustParse(t, tagged.String()) {
		t.Error("== does not compare tags")
	}
}

func TestNewAddress_Rejects(t *testing.T) {
	acct := mustHex32(t, fixtureAccount)
	view := mustHex32(t, fixtureView)
	const notCanonical = "not a canonical Ristretto255 point"
	for _, tc := range []struct {
		name    string
		network Network
		a, v    [32]byte
		reason  string
	}{
		{"invalid network", Network(0x03), acct, view, "unknown network byte 0x03"},
		{"identity account", MainNet, [32]byte{}, view, "account key is the identity point"},
		{"identity view", MainNet, acct, [32]byte{}, "view key is the identity point"},
		{"0xff account", MainNet, mustHex32(t, strings.Repeat("ff", 32)), view, "account key is " + notCanonical},
		{"account bit 255 set", MainNet, mustHex32(t, keyHighBit), view, "account key is " + notCanonical},
		{"view bit 255 set", MainNet, acct, mustHex32(t, keyHighBit), "view key is " + notCanonical},
		{"account unreduced identity", MainNet, mustHex32(t, keyIdentityPlusP), view, "account key is " + notCanonical},
		{"view unreduced identity", MainNet, acct, mustHex32(t, keyIdentityPlusP), "view key is " + notCanonical},
		{"account s+p", MainNet, mustHex32(t, keySmall4PlusP), view, "account key is " + notCanonical},
		{"view s+p", Esmeralda, acct, mustHex32(t, keySmall6PlusP), "view key is " + notCanonical},
		{"account p-s", MainNet, mustHex32(t, keyAccountNegated), view, "account key is " + notCanonical},
		{"view p-s", MainNet, acct, mustHex32(t, keySmall4Negated), "view key is " + notCanonical},
	} {
		a, err := NewAddress(tc.network, tc.a, tc.v)
		if !errors.Is(err, ErrInvalidAddress) || !a.IsZero() {
			t.Errorf("%s: NewAddress = %q, %v", tc.name, a.String(), err)
			continue
		}
		if !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s: error %q does not give the reason %q", tc.name, err, tc.reason)
		}
	}
	// Controls: the reduced forms of the unreduced and negated keys are valid
	// points, so the rows above fail for their encoding alone.
	for _, k := range []string{keySmall4, keySmall6, fixtureAccount} {
		if _, err := NewAddress(MainNet, mustHex32(t, k), mustHex32(t, k)); err != nil {
			t.Errorf("NewAddress(key %s) = %v; want the valid point accepted", k, err)
		}
		if _, err := ParseAddress(encodeRaw(t, "otl_", hexKey(t, k), hexKey(t, k))); err != nil {
			t.Errorf("ParseAddress(key %s) = %v; want the valid point accepted", k, err)
		}
	}
	// The key order is account first: swapping the keys gives another address.
	swapped, err := NewAddress(Esmeralda, view, acct)
	if err != nil || swapped.String() == fixtureEsmeralda {
		t.Errorf("swapped keys gave %q, %v", swapped.String(), err)
	}
}

func TestAddress_Zero(t *testing.T) {
	var a Address
	if !a.IsZero() || a.String() != "" || a.HasDestinationTag() || a.DestinationTag() != nil {
		t.Errorf("zero Address: IsZero %t String %q", a.IsZero(), a.String())
	}
	if _, err := a.MarshalText(); !errors.Is(err, ErrInvalidAddress) {
		t.Errorf("zero MarshalText error = %v", err)
	}
	if _, err := json.Marshal(struct{ A Address }{}); err == nil {
		t.Error("json.Marshal of a zero Address succeeded")
	}
	if mustParse(t, fixtureMainnet).IsZero() {
		t.Error("a parsed mainnet Address reports IsZero")
	}
}

func TestAddress_AccountComponentAddress(t *testing.T) {
	// specs/upstream-address.md section 2.3: every network and tag variant of
	// the fixture keys belongs to the same account component.
	const want = "component_26cf65a80010d961aa64950a5677fd9d3852adcf3618aa7fe171f6dda8b961ae"
	for _, s := range []string{fixtureEsmeralda, fixtureMainnet, fixtureLocalnetTagged} {
		if got := mustParse(t, s).AccountComponentAddress().String(); got != want {
			t.Errorf("%s: AccountComponentAddress() = %s, want %s", s, got, want)
		}
	}
	// The view key does not matter either.
	other, _ := NewAddress(Esmeralda, mustHex32(t, fixtureAccount), mustHex32(t, walletdView))
	if got := other.AccountComponentAddress().String(); got != want {
		t.Errorf("other view key: %s", got)
	}
}

func TestAddress_JSON(t *testing.T) {
	type utxo struct {
		Destination Address  `json:"destination_address"`
		Sender      *Address `json:"sender_address"`
	}
	tagged, _ := mustParse(t, walletdAddress).WithDestinationTag([]byte(invoiceTag))
	in := utxo{Destination: tagged}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"destination_address":"` + tagged.String() + `","sender_address":null}`
	if string(b) != want {
		t.Fatalf("Marshal = %s, want %s", b, want)
	}
	var out utxo
	if err := json.Unmarshal(b, &out); err != nil || out.Destination != tagged || out.Sender != nil {
		t.Fatalf("Unmarshal = %+v, %v", out, err)
	}
	upper := `{"destination_address":"` + strings.ToUpper(fixtureMainnet) + `","sender_address":"` + upstreamLocalnetAddress + `"}`
	if err := json.Unmarshal([]byte(upper), &out); err != nil || out.Destination.String() != fixtureMainnet || out.Sender.String() != upstreamLocalnetAddress {
		t.Fatalf("Unmarshal(upper) = %+v, %v", out, err)
	}
	for _, bad := range []string{
		`{"destination_address":null}`,
		`{"destination_address":""}`,
		`{"destination_address":42}`,
		`{"destination_address":" ` + fixtureMainnet + `"}`,
		`{"destination_address":"` + fixtureMainnet[:len(fixtureMainnet)-1] + `"}`,
	} {
		var out utxo
		if err := json.Unmarshal([]byte(bad), &out); err == nil {
			t.Errorf("Unmarshal(%s) succeeded", bad)
		} else if !errors.Is(err, ErrInvalidAddress) {
			t.Errorf("Unmarshal(%s) error = %v, want ErrInvalidAddress", bad, err)
		}
	}
	// A failed UnmarshalText leaves the receiver unchanged.
	a := tagged
	if err := a.UnmarshalText([]byte("nope")); err == nil || a != tagged {
		t.Errorf("UnmarshalText(bad) = %v, receiver %q", err, a.String())
	}
}

// Errors echo at most the human-readable prefix of the input.
func TestParseAddress_ErrorsDoNotEchoInput(t *testing.T) {
	for _, s := range []string{
		"otl_esm_1s3crets3crets3crets3crets3crets3crets3crets3crets3crets3crets3crets3crets3crets3crets3crets3crets3crets3crets3crets3cr",
		"zzz_1s3crets3crets3crets3cret",
		encodeRaw(t, "zzz_", []byte("s3cret s3cret s3cret s3cret s3cret s3cret s3cret s3cret s3cret s3cret s3cret s3cret")),
		"s3cret",
	} {
		_, err := ParseAddress(s)
		if err == nil {
			t.Fatalf("ParseAddress(%q) succeeded", s)
		}
		data := s
		if i := strings.LastIndexByte(s, '1'); i >= 0 {
			data = s[i+1:]
		}
		if strings.Contains(err.Error(), "s3cret") || (len(data) > 6 && strings.Contains(err.Error(), data[:6])) {
			t.Errorf("ParseAddress(%q) error %q echoes the input", s, err)
		}
	}
}

// The go-tari-ootle-faucet's mainnet test destination (faucet address_test.go
// and specs/consumer-faucet-explorer.md section 1.6).
func TestParseAddress_FaucetVector(t *testing.T) {
	const s = "otl_1eg0fvvc8kng4p8lq0yamd86tsuxaph0zy3gqdcdnkphg2actsg3av66dqtyr6d29jn59fyh4dvcnwpue34pm0ztk7vwhkcnlt6dukrs207ahw"
	hrp, payload, err := bech32m.Decode(s)
	if err != nil || hrp != "otl_" || len(payload) != 64 {
		t.Fatalf("Decode = %q, %d bytes, %v", hrp, len(payload), err)
	}
	if !strings.HasPrefix(hex.EncodeToString(payload[:32]), "ca1e9633") || !strings.HasPrefix(hex.EncodeToString(payload[32:]), "d66b4d02") {
		t.Errorf("keys = %x / %x", payload[:32], payload[32:])
	}
	a := mustParse(t, s)
	if a.Network() != MainNet || a.HasDestinationTag() || a.String() != s {
		t.Errorf("ParseAddress = %v %q", a.Network(), a.String())
	}
}
