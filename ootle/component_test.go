package ootle

import "testing"

// TestAccountComponentAddress checks the derivation against upstream's golden
// vectors (crates/ootle_sdk_core/fixtures/address_derive/*.json) and against
// values computed by an independent Python implementation (hashlib.blake2b
// over the borsh preimage, written from the Rust source, not from this Go
// code). Reproduce the Python values from the repository root with:
//
//	python3 -I ootle/testdata/crosscheck.py
//
// The 0x07 key is not a valid Ristretto255 point; the derivation hashes the
// 32 bytes without checking them, as upstream does.
func TestAccountComponentAddress(t *testing.T) {
	for _, tc := range []struct {
		name, key, want string
	}{
		{"fixture from_curve_pk", "44f53520926ec81fbd5a387845beb7df85a96a24ece18738bdcfa6a7822a176d",
			"component_23e5679a3e55e58e32318b94e258b73e72e3164b658f187fe5de833a861e2d45"},
		{"fixture from_recipient_pk", "0707070707070707070707070707070707070707070707070707070707070707",
			"component_0f987d031de55aee41a7233426059b1c3506408832f3283eb2bdaed15a314021"},
		{"fixture from_seed_account_pk", fixtureAccount,
			"component_26cf65a80010d961aa64950a5677fd9d3852adcf3618aa7fe171f6dda8b961ae"},
		{"python: walletd 0.57.0 account", walletdAccount,
			"component_066beff582e1f7eebe63968f552d0f63f7643366c1474c34b60ea6165e34f31c"},
		{"python: localnet literal account", upstreamLocalnetAccount,
			"component_0c8dd19afb03632926373d1e7f9b028fd68c9c05e8f3d45ee6344db207646fcf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := mustHex32(t, tc.key)
			got := AccountComponentAddress(key)
			if got.String() != tc.want {
				t.Errorf("AccountComponentAddress(%s) = %s, want %s", tc.key, got, tc.want)
			}
			if again := AccountComponentAddress(key); again != got {
				t.Error("derivation is not deterministic")
			}
		})
	}
}

func TestAccountComponentAddress_DistinctKeys(t *testing.T) {
	seen := map[ComponentAddress][32]byte{}
	for i := 0; i < 256; i++ {
		var k [32]byte
		k[i%32] = byte(i)
		k[31-i%32] ^= 0x5a
		c := AccountComponentAddress(k)
		if prev, dup := seen[c]; dup && prev != k {
			t.Fatalf("keys %x and %x derive the same component", prev, k)
		}
		seen[c] = k
	}
	if AccountComponentAddress([32]byte{}) == (ComponentAddress{}) {
		t.Error("the zero key derives the zero component")
	}
}

func TestAddress_AccountComponentAddressMatchesKey(t *testing.T) {
	a := mustParse(t, walletdAddress)
	tagged, err := a.WithDestinationTag([]byte(invoiceTag))
	if err != nil {
		t.Fatal(err)
	}
	want := AccountComponentAddress(mustHex32(t, walletdAccount))
	for _, x := range []Address{a, tagged} {
		if got := x.AccountComponentAddress(); got != want {
			t.Errorf("%s: AccountComponentAddress() = %s, want %s", x, got, want)
		}
	}
}
