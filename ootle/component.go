package ootle

import (
	"encoding/binary"

	"golang.org/x/crypto/blake2b"
)

// componentAddressHashLabel is the domain-separation tag of upstream
// hasher32(EngineHashDomainLabel::ComponentAddress): "{domain}.v{version}.{label}"
// for hash_domain!(TariEngineHashDomain, "com.tari.ootle.engine", 0)
// (crates/engine_types/src/hashing.rs).
const componentAddressHashLabel = "com.tari.ootle.engine.v0.ComponentAddress"

// AccountComponentAddress returns the address of the account component that
// owns accountKey, as upstream walletd derives it when it creates an account
// (derive_component_address_from_public_key with ACCOUNT_TEMPLATE_ADDRESS,
// crates/engine_types/src/component.rs):
//
//	Blake2b-256(
//	    u64le(41) || "com.tari.ootle.engine.v0.ComponentAddress"  // domain tag
//	    || 32 zero bytes                                         // account template, borsh [u8;32]
//	    || u32le(32) || accountKey                               // borsh of RistrettoPublicKeyBytes
//	)
//
// The result depends on the account key alone: not on the network, the view
// key or a destination tag. Like upstream it does not check that accountKey
// is a valid point. An account created with another template or a custom
// public-key address has a different component address.
func AccountComponentAddress(accountKey [32]byte) ComponentAddress {
	h, err := blake2b.New256(nil)
	if err != nil {
		panic("ootle: blake2b.New256 without a key cannot fail: " + err.Error())
	}
	var u64 [8]byte
	binary.LittleEndian.PutUint64(u64[:], uint64(len(componentAddressHashLabel)))
	h.Write(u64[:])
	h.Write([]byte(componentAddressHashLabel))
	var accountTemplate [32]byte // ACCOUNT_TEMPLATE_ADDRESS = [0; 32]
	h.Write(accountTemplate[:])
	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], uint32(len(accountKey)))
	h.Write(u32[:])
	h.Write(accountKey[:])
	var out ComponentAddress
	copy(out[:], h.Sum(nil))
	return out
}
