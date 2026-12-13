package ootle

import (
	"errors"
	"fmt"

	"github.com/gtank/ristretto255"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/bech32m"
)

// MaxDestinationTagLen is the longest destination tag an address can carry,
// upstream DestinationTag::MAX_LEN.
const MaxDestinationTagLen = 64

// keyLen is the length of a compressed Ristretto255 public key.
const keyLen = 32

// ErrInvalidAddress is wrapped by every error from ParseAddress, NewAddress,
// Address.UnmarshalText and Address.MarshalText.
var ErrInvalidAddress = errors.New("ootle: invalid address")

// Address is an Ootle address (upstream crates/ootle_address OotleAddress): a
// network, an account public key, a view-only public key and an optional
// destination tag of 1 to 64 bytes. Its text and JSON form is lower-case
// Bech32m, for example "otl_esm_1...":
//
//	HRP:     the network's prefix (Network.HRP)
//	payload: account key (32) || view key (32) || destination tag (0 or 1..64)
//
// There is no network byte, version byte or tag length in the payload.
//
// Every Address built by this package holds keys that are canonical
// Ristretto255 encodings and not the identity point. The zero Address is not
// valid: IsZero reports it, String returns "" and MarshalText fails.
//
// Address is comparable with ==, which compares the network, both keys and
// the tag (an address without a tag differs from every tagged one). To ask
// whether two addresses pay the same account, use SameAccount.
//
// Upstream: crates/ootle_address/src/ootle_address.rs#OotleAddress
type Address struct {
	network Network
	account [keyLen]byte
	view    [keyLen]byte
	tag     string // raw tag bytes; "" when there is none
}

// ParseAddress parses an Ootle address exactly as upstream
// OotleAddress::from_str (decode_bech32) does:
//
//   - Bech32m only; a legacy Bech32 checksum is refused.
//   - All lower case or all upper case; mixed case is refused.
//   - The trailing partial 5-bit group must be at most 4 bits, all zero.
//   - The prefix must be one of the six network HRPs.
//   - The payload must be 64 to 128 bytes: two keys and a tag of up to 64,
//     so no valid address is longer than 220 characters.
//   - The whole string may be at most 1023 characters, rust-bech32's Bech32m
//     code length; this is checked first, so an oversized input costs nothing.
//     (It changes no outcome: a longer string's payload is over 128 bytes.)
//   - No whitespace trimming (callers trim).
//
// It then applies two deliberate checks upstream defers to send time
// (OotleAddress::validate, called by walletd's stealth transfer): both keys
// must be canonical Ristretto255 encodings, and neither may be the identity
// point (all-zero encoding), since funds sent to an identity key are not
// private to the recipient. So a bad address fails before it is stored.
//
// Every error wraps ErrInvalidAddress with a short reason, and echoes at most
// the input's human-readable prefix.
func ParseAddress(s string) (Address, error) {
	hrp, payload, err := bech32m.Decode(s)
	if err != nil {
		return Address{}, fmt.Errorf("%w: %w", ErrInvalidAddress, err)
	}
	network, ok := networkFromHRP(hrp)
	if !ok {
		return Address{}, fmt.Errorf("%w: unrecognised prefix %q", ErrInvalidAddress, hrp)
	}
	if len(payload) < 2*keyLen {
		return Address{}, fmt.Errorf("%w: %d bytes, want at least %d", ErrInvalidAddress, len(payload), 2*keyLen)
	}
	if len(payload) > 2*keyLen+MaxDestinationTagLen {
		return Address{}, fmt.Errorf("%w: destination tag longer than %d bytes", ErrInvalidAddress, MaxDestinationTagLen)
	}
	var a Address
	a.network = network
	copy(a.account[:], payload[:keyLen])
	copy(a.view[:], payload[keyLen:2*keyLen])
	a.tag = string(payload[2*keyLen:])
	if err := checkKeys(a.account, a.view); err != nil {
		return Address{}, err
	}
	return a, nil
}

// NewAddress returns the untagged address of an account on network. It applies
// the same key checks as ParseAddress.
//
// Note the argument order: account key first, as in the encoding. Upstream's
// OotleAddress::new(network, view_only_key, account_key) takes the view key
// first.
func NewAddress(network Network, accountKey, viewKey [32]byte) (Address, error) {
	if !network.Valid() {
		return Address{}, fmt.Errorf("%w: unknown network byte 0x%02x", ErrInvalidAddress, uint8(network))
	}
	if err := checkKeys(accountKey, viewKey); err != nil {
		return Address{}, err
	}
	return Address{network: network, account: accountKey, view: viewKey}, nil
}

// checkKeys applies the key checks of ParseAddress and NewAddress.
func checkKeys(account, view [keyLen]byte) error {
	if err := checkKey("account", account); err != nil {
		return err
	}
	return checkKey("view", view)
}

func checkKey(which string, key [keyLen]byte) error {
	// The identity's only canonical encoding is all zeros.
	if key == ([keyLen]byte{}) {
		return fmt.Errorf("%w: %s key is the identity point", ErrInvalidAddress, which)
	}
	var e ristretto255.Element
	if _, err := e.SetCanonicalBytes(key[:]); err != nil {
		return fmt.Errorf("%w: %s key is not a canonical Ristretto255 point", ErrInvalidAddress, which)
	}
	return nil
}

// networkFromHRP returns the network whose address prefix is hrp (lower case).
func networkFromHRP(hrp string) (Network, bool) {
	for n, info := range networkInfos {
		if info.hrp == hrp {
			return n, true
		}
	}
	return 0, false
}

// Network returns the address's network.
func (a Address) Network() Network {
	return a.network
}

// AccountKey returns the account public key: the key funds sent to the address
// are locked to, and the key its account component address derives from.
func (a Address) AccountKey() [32]byte {
	return a.account
}

// ViewKey returns the view-only public key.
func (a Address) ViewKey() [32]byte {
	return a.view
}

// DestinationTag returns a copy of the address's destination tag, or nil when
// it has none. A tag is arbitrary bytes, not necessarily UTF-8.
func (a Address) DestinationTag() []byte {
	if a.tag == "" {
		return nil
	}
	return []byte(a.tag)
}

// HasDestinationTag reports whether the address carries a destination tag.
func (a Address) HasDestinationTag() bool {
	return a.tag != ""
}

// WithDestinationTag returns the address with its destination tag replaced by
// tag, which must be 1 to 64 bytes. The receiver is not modified.
func (a Address) WithDestinationTag(tag []byte) (Address, error) {
	if len(tag) < 1 || len(tag) > MaxDestinationTagLen {
		return Address{}, fmt.Errorf("ootle: destination tag must be 1 to %d bytes, got %d", MaxDestinationTagLen, len(tag))
	}
	if a.IsZero() {
		return Address{}, fmt.Errorf("%w: the zero Address cannot be tagged", ErrInvalidAddress)
	}
	a.tag = string(tag)
	return a, nil
}

// WithoutDestinationTag returns the address without a destination tag.
func (a Address) WithoutDestinationTag() Address {
	a.tag = ""
	return a
}

// SameAccount reports whether a and b are addresses of the same account: the
// same network, account key and view key. Destination tags are ignored, as
// upstream walletd's find_account_paid_by ignores them ("a destination tag does
// not change who can spend the output"). It is false if either is the zero
// Address.
func (a Address) SameAccount(b Address) bool {
	if a.IsZero() || b.IsZero() {
		return false
	}
	return a.network == b.network && a.account == b.account && a.view == b.view
}

// AccountComponentAddress returns the component address of the account the
// address belongs to (see AccountComponentAddress). It depends on the account
// key only: not on the network, view key or tag.
func (a Address) AccountComponentAddress() ComponentAddress {
	return AccountComponentAddress(a.account)
}

// IsZero reports whether a is the zero Address, which no constructor returns.
func (a Address) IsZero() bool {
	return a == Address{}
}

// String returns the address in its canonical form, lower-case Bech32m, or ""
// for the zero Address.
func (a Address) String() string {
	if a.IsZero() {
		return ""
	}
	payload := make([]byte, 0, 2*keyLen+len(a.tag))
	payload = append(payload, a.account[:]...)
	payload = append(payload, a.view[:]...)
	payload = append(payload, a.tag...)
	s, err := bech32m.Encode(a.network.HRP(), payload)
	if err != nil {
		// Unreachable for an Address built by this package: the HRP is valid.
		return ""
	}
	return s
}

// MarshalText returns String's form. It fails for the zero Address.
func (a Address) MarshalText() ([]byte, error) {
	if a.IsZero() {
		return nil, fmt.Errorf("%w: cannot marshal the zero Address", ErrInvalidAddress)
	}
	s := a.String()
	if s == "" {
		return nil, fmt.Errorf("%w: invalid network byte 0x%02x", ErrInvalidAddress, uint8(a.network))
	}
	return []byte(s), nil
}

// UnmarshalText parses text with ParseAddress. On error the receiver is left
// unchanged.
func (a *Address) UnmarshalText(text []byte) error {
	parsed, err := ParseAddress(string(text))
	if err != nil {
		return err
	}
	*a = parsed
	return nil
}

// UnmarshalJSON decodes a JSON string with ParseAddress. It refuses null and
// any other JSON type; use *Address for an optional address
// (Option<OotleAddress>), which JSON null leaves nil.
func (a *Address) UnmarshalJSON(data []byte) error {
	s, err := jsonString(data)
	if err != nil {
		return fmt.Errorf("%w: value %w", ErrInvalidAddress, err)
	}
	return a.UnmarshalText([]byte(s))
}
