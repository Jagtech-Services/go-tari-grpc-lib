package ootle

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Identifier prefixes (upstream crates/template_lib_types/src/address_prefixes.rs),
// each followed by "_" in the string form.
const (
	componentPrefix = "component_"
	resourcePrefix  = "resource_"
	vaultPrefix     = "vault_"
)

// NativeTariResourceAddress is the resource address of native Tari, upstream
// STEALTH_TARI_RESOURCE_ADDRESS (= TARI_TOKEN): "resource_" followed by 32 bytes
// of 0x01.
const NativeTariResourceAddress = "resource_0101010101010101010101010101010101010101010101010101010101010101"

// TariDivisibility is the number of decimal places of native Tari: an amount of
// it is in micro-Tari, and 1 Tari is 1,000,000 units (upstream TARI =
// 1_000_000, "a divisibility of 6").
const TariDivisibility = 6

var (
	// ErrInvalidComponentAddress is wrapped by every ComponentAddress parse error.
	ErrInvalidComponentAddress = errors.New("ootle: invalid component address")
	// ErrInvalidResourceAddress is wrapped by every ResourceAddress parse error,
	// including CanonicalResourceAddress's.
	ErrInvalidResourceAddress = errors.New("ootle: invalid resource address")
	// ErrInvalidVaultID is wrapped by every VaultID parse error.
	ErrInvalidVaultID = errors.New("ootle: invalid vault id")
)

// ComponentAddress is the address of a component (upstream ComponentAddress).
// Its string and JSON form is "component_" followed by 64 lower-case hex
// digits.
//
// Upstream: crates/template_lib_types/src/substates/component.rs#ComponentAddress
type ComponentAddress [32]byte

// ResourceAddress is the address of a resource (upstream ResourceAddress).
// Its string and JSON form is "resource_" followed by 64 lower-case hex
// digits.
//
// Upstream: crates/template_lib_types/src/substates/resource.rs#ResourceAddress
type ResourceAddress [32]byte

// VaultID is the address of a vault (upstream VaultId). Its string and JSON
// form is "vault_" followed by 64 lower-case hex digits.
//
// Upstream: crates/template_lib_types/src/substates/vault.rs#VaultId
type VaultID [32]byte

// parsePrefixedHex parses the typed-field form upstream's FromStr accepts:
// prefix stripped once if present (case-sensitive), then exactly 64 hex
// digits of either case. No whitespace, no "0x".
func parsePrefixedHex(s, prefix string) ([32]byte, bool) {
	var out [32]byte
	s = strings.TrimPrefix(s, prefix)
	if len(s) != 64 {
		return out, false
	}
	if _, err := hex.Decode(out[:], []byte(s)); err != nil {
		return out, false
	}
	return out, true
}

// ParseComponentAddress parses a component address as upstream
// ComponentAddress::from_str and its JSON form do: an optional "component_"
// prefix (case-sensitive, stripped once), then exactly 64 hex digits of either
// case.
func ParseComponentAddress(s string) (ComponentAddress, error) {
	b, ok := parsePrefixedHex(s, componentPrefix)
	if !ok {
		return ComponentAddress{}, fmt.Errorf("%w: want %s followed by 64 hex digits", ErrInvalidComponentAddress, componentPrefix)
	}
	return ComponentAddress(b), nil
}

// String returns "component_" followed by 64 lower-case hex digits.
func (c ComponentAddress) String() string {
	return componentPrefix + hex.EncodeToString(c[:])
}

// MarshalText returns String's form.
func (c ComponentAddress) MarshalText() ([]byte, error) {
	return []byte(c.String()), nil
}

// UnmarshalText parses text with ParseComponentAddress. On error the receiver
// is left unchanged.
func (c *ComponentAddress) UnmarshalText(text []byte) error {
	v, err := ParseComponentAddress(string(text))
	if err != nil {
		return err
	}
	*c = v
	return nil
}

// UnmarshalJSON decodes a JSON string with ParseComponentAddress. It refuses
// null and any other JSON type.
func (c *ComponentAddress) UnmarshalJSON(data []byte) error {
	s, err := jsonString(data)
	if err != nil {
		return fmt.Errorf("%w: value %w", ErrInvalidComponentAddress, err)
	}
	return c.UnmarshalText([]byte(s))
}

// ParseResourceAddress parses a resource address as upstream
// ResourceAddress::from_str and its JSON form do: an optional "resource_"
// prefix (case-sensitive, stripped once), then exactly 64 hex digits of either
// case.
func ParseResourceAddress(s string) (ResourceAddress, error) {
	b, ok := parsePrefixedHex(s, resourcePrefix)
	if !ok {
		return ResourceAddress{}, fmt.Errorf("%w: want %s followed by 64 hex digits", ErrInvalidResourceAddress, resourcePrefix)
	}
	return ResourceAddress(b), nil
}

// String returns "resource_" followed by 64 lower-case hex digits: the form
// walletd writes in every result.
func (r ResourceAddress) String() string {
	return resourcePrefix + hex.EncodeToString(r[:])
}

// MarshalText returns String's form.
func (r ResourceAddress) MarshalText() ([]byte, error) {
	return []byte(r.String()), nil
}

// UnmarshalText parses text with ParseResourceAddress. On error the receiver is
// left unchanged.
func (r *ResourceAddress) UnmarshalText(text []byte) error {
	v, err := ParseResourceAddress(string(text))
	if err != nil {
		return err
	}
	*r = v
	return nil
}

// UnmarshalJSON decodes a JSON string with ParseResourceAddress. It refuses
// null and any other JSON type.
func (r *ResourceAddress) UnmarshalJSON(data []byte) error {
	s, err := jsonString(data)
	if err != nil {
		return fmt.Errorf("%w: value %w", ErrInvalidResourceAddress, err)
	}
	return r.UnmarshalText([]byte(s))
}

// ParseVaultID parses a vault id as upstream VaultId::from_str and its JSON
// form do: an optional "vault_" prefix (case-sensitive, stripped once), then
// exactly 64 hex digits of either case.
func ParseVaultID(s string) (VaultID, error) {
	b, ok := parsePrefixedHex(s, vaultPrefix)
	if !ok {
		return VaultID{}, fmt.Errorf("%w: want %s followed by 64 hex digits", ErrInvalidVaultID, vaultPrefix)
	}
	return VaultID(b), nil
}

// String returns "vault_" followed by 64 lower-case hex digits.
func (v VaultID) String() string {
	return vaultPrefix + hex.EncodeToString(v[:])
}

// MarshalText returns String's form.
func (v VaultID) MarshalText() ([]byte, error) {
	return []byte(v.String()), nil
}

// UnmarshalText parses text with ParseVaultID. On error the receiver is left
// unchanged.
func (v *VaultID) UnmarshalText(text []byte) error {
	id, err := ParseVaultID(string(text))
	if err != nil {
		return err
	}
	*v = id
	return nil
}

// UnmarshalJSON decodes a JSON string with ParseVaultID. It refuses null and
// any other JSON type.
func (v *VaultID) UnmarshalJSON(data []byte) error {
	s, err := jsonString(data)
	if err != nil {
		return fmt.Errorf("%w: value %w", ErrInvalidVaultID, err)
	}
	return v.UnmarshalText([]byte(s))
}

// CanonicalResourceAddress returns the canonical spelling of a resource
// address, "resource_" followed by 64 lower-case hex digits, accepting what
// upstream ResourceAddress::from_str accepts (see ParseResourceAddress).
// Anything else, including surrounding whitespace, "0x", "RESOURCE_" or
// another identifier kind, is an error wrapping ErrInvalidResourceAddress.
func CanonicalResourceAddress(s string) (string, error) {
	r, err := ParseResourceAddress(s)
	if err != nil {
		return "", err
	}
	return r.String(), nil
}

// SameResource reports whether a and b name the same resource. It is true only
// if both parse as resource addresses (CanonicalResourceAddress) and are equal;
// two equal strings that are not resource addresses are not the same resource.
func SameResource(a, b string) bool {
	ra, err := ParseResourceAddress(a)
	if err != nil {
		return false
	}
	rb, err := ParseResourceAddress(b)
	if err != nil {
		return false
	}
	return ra == rb
}
