package walletd

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// isJSONNull reports whether data is the JSON literal null.
func isJSONNull(data []byte) bool {
	return string(bytes.TrimSpace(data)) == "null"
}

// decodeRequired decodes the JSON object data into v, which must be a pointer
// to a type without an UnmarshalJSON method of its own (normally a local
// alias of the type being decoded), after checking that each required member
// is present and not null. what names the type in errors.
//
// Unknown members are ignored, so a newer daemon's additions do not break
// decoding; a missing or null required member is an error, never a zero
// value.
func decodeRequired(what string, data []byte, v any, required ...string) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return fmt.Errorf("walletd: %s: %w", what, trimPrefix(err))
	}
	if members == nil {
		return fmt.Errorf("walletd: %s is null", what)
	}
	for _, name := range required {
		raw, ok := members[name]
		if !ok {
			return fmt.Errorf("walletd: %s is missing %q", what, name)
		}
		if isJSONNull(raw) {
			return fmt.Errorf("walletd: %s has a null %q", what, name)
		}
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("walletd: %s: %w", what, trimPrefix(err))
	}
	return nil
}

// nullToNil turns a json.RawMessage holding null into nil, so an absent and a
// null optional value read the same.
func nullToNil(m json.RawMessage) json.RawMessage {
	if m == nil || isJSONNull(m) {
		return nil
	}
	return m
}

// jsonString decodes a JSON string, refusing null and every other type.
func jsonString(what string, data []byte) (string, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '"' {
		return "", fmt.Errorf("walletd: %s must be a JSON string", what)
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return "", fmt.Errorf("walletd: %s: %w", what, trimPrefix(err))
	}
	return s, nil
}

// strNumber decodes a u64 the way upstream ootle_serde::str_number does: a
// JSON number or a string of decimal digits. Unlike upstream it refuses a
// leading '+'.
func strNumber(what string, data []byte) (uint64, error) {
	data = bytes.TrimSpace(data)
	s := string(data)
	if len(data) > 0 && data[0] == '"' {
		var err error
		if s, err = jsonString(what, data); err != nil {
			return 0, err
		}
	}
	if s == "" || s[0] < '0' || s[0] > '9' {
		return 0, fmt.Errorf("walletd: %s must be an unsigned integer", what)
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("walletd: %s must be an unsigned integer that fits in 64 bits", what)
	}
	return n, nil
}

// parseHex32 parses exactly 64 hex characters (either case).
func parseHex32(s string) ([32]byte, bool) {
	var out [32]byte
	if len(s) != 64 {
		return out, false
	}
	if _, err := hex.Decode(out[:], []byte(s)); err != nil {
		return out, false
	}
	return out, true
}

// ErrInvalidHex is wrapped into the error of a PublicKey, TransactionID or
// UTXOID that is not 64 hex characters.
var ErrInvalidHex = errors.New("walletd: not 64 hex characters")

// PublicKey is a Ristretto255 public key as the daemon writes it: 64 hex
// characters. It is not checked to be a valid curve point. JSON decoding
// refuses null; use *PublicKey for an optional key.
//
// Upstream: crates/template_lib_types/src/crypto/ristretto.rs#RistrettoPublicKeyBytes
type PublicKey [32]byte

// ParsePublicKey parses 64 hex characters.
func ParsePublicKey(s string) (PublicKey, error) {
	b, ok := parseHex32(s)
	if !ok {
		return PublicKey{}, fmt.Errorf("%w: public key", ErrInvalidHex)
	}
	return PublicKey(b), nil
}

// String returns the key as 64 lowercase hex characters.
func (k PublicKey) String() string { return hex.EncodeToString(k[:]) }

// IsZero reports whether every byte of k is zero.
func (k PublicKey) IsZero() bool { return k == PublicKey{} }

// MarshalText returns String.
func (k PublicKey) MarshalText() ([]byte, error) { return []byte(k.String()), nil }

// UnmarshalText parses 64 hex characters.
func (k *PublicKey) UnmarshalText(text []byte) error {
	v, err := ParsePublicKey(string(text))
	if err != nil {
		return err
	}
	*k = v
	return nil
}

// UnmarshalJSON decodes a JSON string with UnmarshalText, refusing null.
func (k *PublicKey) UnmarshalJSON(data []byte) error {
	s, err := jsonString("public key", data)
	if err != nil {
		return err
	}
	return k.UnmarshalText([]byte(s))
}

// TransactionID identifies a transaction: 64 hex characters on the wire, with
// no prefix. JSON decoding refuses null; use *TransactionID for an optional id.
//
// Upstream: crates/transaction/src/transaction_id.rs#TransactionId
type TransactionID [32]byte

// ParseTransactionID parses 64 hex characters.
func ParseTransactionID(s string) (TransactionID, error) {
	b, ok := parseHex32(s)
	if !ok {
		return TransactionID{}, fmt.Errorf("%w: transaction id", ErrInvalidHex)
	}
	return TransactionID(b), nil
}

// String returns the id as 64 lowercase hex characters.
func (id TransactionID) String() string { return hex.EncodeToString(id[:]) }

// IsZero reports whether every byte of id is zero.
func (id TransactionID) IsZero() bool { return id == TransactionID{} }

// MarshalText returns String.
func (id TransactionID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

// UnmarshalText parses 64 hex characters.
func (id *TransactionID) UnmarshalText(text []byte) error {
	v, err := ParseTransactionID(string(text))
	if err != nil {
		return err
	}
	*id = v
	return nil
}

// UnmarshalJSON decodes a JSON string with UnmarshalText, refusing null.
func (id *TransactionID) UnmarshalJSON(data []byte) error {
	s, err := jsonString("transaction id", data)
	if err != nil {
		return err
	}
	return id.UnmarshalText([]byte(s))
}

// UTXOID is the 32-byte id of a stealth output within its resource: 64 hex
// characters on the wire. JSON decoding refuses null.
//
// Upstream: crates/template_lib_types/src/substates/utxo.rs#UtxoId
type UTXOID [32]byte

// ParseUTXOID parses 64 hex characters.
func ParseUTXOID(s string) (UTXOID, error) {
	b, ok := parseHex32(s)
	if !ok {
		return UTXOID{}, fmt.Errorf("%w: utxo id", ErrInvalidHex)
	}
	return UTXOID(b), nil
}

// String returns the id as 64 lowercase hex characters.
func (id UTXOID) String() string { return hex.EncodeToString(id[:]) }

// MarshalText returns String.
func (id UTXOID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

// UnmarshalText parses 64 hex characters.
func (id *UTXOID) UnmarshalText(text []byte) error {
	v, err := ParseUTXOID(string(text))
	if err != nil {
		return err
	}
	*id = v
	return nil
}

// UnmarshalJSON decodes a JSON string with UnmarshalText, refusing null.
func (id *UTXOID) UnmarshalJSON(data []byte) error {
	s, err := jsonString("utxo id", data)
	if err != nil {
		return err
	}
	return id.UnmarshalText([]byte(s))
}

// UTXOAddress is the address of a stealth output (UTXO): its resource and its
// id. Upstream's UtxoAddress is a transparent wrapper around these contents,
// so on the wire it is the object {"resource_address": ..., "id": ...}.
//
// Upstream: crates/template_lib_types/src/substates/utxo.rs#UtxoAddressContents
type UTXOAddress struct {
	ResourceAddress ootle.ResourceAddress `json:"resource_address"`
	ID              UTXOID                `json:"id"`
}

// String returns the daemon's display form, "utxo_<resource hex>_<id hex>",
// which is also the form of the output's substate id.
func (a UTXOAddress) String() string {
	return "utxo_" + strings.TrimPrefix(a.ResourceAddress.String(), "resource_") + "_" + a.ID.String()
}

// UnmarshalJSON decodes the object form, requiring both members. It decodes
// in one pass (it is on the path of every listed stealth output).
func (a *UTXOAddress) UnmarshalJSON(data []byte) error {
	if isJSONNull(data) {
		return errors.New("walletd: UTXOAddress is null")
	}
	var w struct {
		ResourceAddress *ootle.ResourceAddress `json:"resource_address"`
		ID              *UTXOID                `json:"id"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return fmt.Errorf("walletd: UTXOAddress: %w", trimPrefix(err))
	}
	switch {
	case w.ResourceAddress == nil:
		return errors.New(`walletd: UTXOAddress is missing "resource_address", or it is null`)
	case w.ID == nil:
		return errors.New(`walletd: UTXOAddress is missing "id", or it is null`)
	}
	*a = UTXOAddress{ResourceAddress: *w.ResourceAddress, ID: *w.ID}
	return nil
}

// ComponentAddressOrName names a wallet account by its component address or by
// its name. Build one with AccountByAddress or AccountByName; the zero value is
// invalid and does not marshal.
//
// Its JSON form is serde's externally tagged enum, {"ComponentAddress":
// "component_..."} or {"Name": "..."}. Some daemon fields also accept a bare
// string, which the daemon reads as an address when it parses as one and as a
// name otherwise; this package always sends the tagged form, so an account
// whose name looks like an address is never mistaken for another account.
//
// Upstream: clients/wallet_daemon_client/src/component_address.rs#ComponentAddressOrName
type ComponentAddressOrName struct {
	isAddress bool
	isName    bool
	address   ootle.ComponentAddress
	name      string
}

// AccountByAddress names the account whose component address is a.
func AccountByAddress(a ootle.ComponentAddress) ComponentAddressOrName {
	return ComponentAddressOrName{isAddress: true, address: a}
}

// ParseComponentAddressOrName reads s as upstream's FromStr for
// ComponentAddressOrName does (clients/wallet_daemon_client/src/
// component_address.rs), and so as the daemon reads a bare string where it
// accepts one (accounts.get): an address when ootle.ParseComponentAddress
// parses it (an optional "component_" prefix, then 64 hex digits of either
// case), otherwise a name. Use it to port a setting that held either. It
// never fails. An empty s gives AccountByName(""), which names no account:
// call GetDefaultAccount instead when an empty setting means the default
// account.
func ParseComponentAddressOrName(s string) ComponentAddressOrName {
	if a, err := ootle.ParseComponentAddress(s); err == nil {
		return AccountByAddress(a)
	}
	return AccountByName(s)
}

// AccountByName names the account called name.
func AccountByName(name string) ComponentAddressOrName {
	return ComponentAddressOrName{isName: true, name: name}
}

// Address returns the component address, if r names an account by address.
func (r ComponentAddressOrName) Address() (ootle.ComponentAddress, bool) {
	return r.address, r.isAddress
}

// Name returns the name, if r names an account by name.
func (r ComponentAddressOrName) Name() (string, bool) { return r.name, r.isName }

// IsZero reports whether r is the zero (invalid) value.
func (r ComponentAddressOrName) IsZero() bool { return !r.isAddress && !r.isName }

// String returns the address or the name, or "" for the zero value.
func (r ComponentAddressOrName) String() string {
	if r.isAddress {
		return r.address.String()
	}
	return r.name
}

// validate refuses the zero value and a name that is not valid UTF-8, which
// encoding/json would send altered (each invalid byte replaced by U+FFFD), so
// the daemon would look up another name.
func (r ComponentAddressOrName) validate() error {
	switch {
	case r.IsZero():
		return errors.New("walletd: account reference is empty: use AccountByAddress or AccountByName")
	case r.isName && !utf8.ValidString(r.name):
		return errors.New("walletd: account name is not valid UTF-8")
	}
	return nil
}

// MarshalJSON returns the externally tagged form. It refuses the zero value
// and a name that is not valid UTF-8.
func (r ComponentAddressOrName) MarshalJSON() ([]byte, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if r.isAddress {
		return json.Marshal(map[string]ootle.ComponentAddress{"ComponentAddress": r.address})
	}
	return json.Marshal(map[string]string{"Name": r.name})
}

// UnmarshalJSON decodes the externally tagged form, refusing null and the bare
// string form (which only some daemon fields accept).
func (r *ComponentAddressOrName) UnmarshalJSON(data []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || len(obj) != 1 {
		return errors.New("walletd: account reference must be {\"ComponentAddress\": ...} or {\"Name\": ...}")
	}
	if raw, ok := obj["ComponentAddress"]; ok {
		var a ootle.ComponentAddress
		if err := json.Unmarshal(raw, &a); err != nil {
			return fmt.Errorf("walletd: account reference: %w", trimPrefix(err))
		}
		*r = AccountByAddress(a)
		return nil
	}
	if raw, ok := obj["Name"]; ok {
		name, err := jsonString("account name", raw)
		if err != nil {
			return err
		}
		*r = AccountByName(name)
		return nil
	}
	return errors.New("walletd: account reference must be {\"ComponentAddress\": ...} or {\"Name\": ...}")
}

// ResourceType is the kind of a resource.
//
// Upstream: crates/template_lib_types/src/resource_type.rs#ResourceType
type ResourceType string

// The resource types.
const (
	// ResourceFungible tokens are interchangeable and publicly counted.
	ResourceFungible ResourceType = "Fungible"
	// ResourceNonFungible is a collection of individually identified tokens.
	ResourceNonFungible ResourceType = "NonFungible"
	// ResourceConfidential is fungible with confidential balances kept in
	// vaults.
	ResourceConfidential ResourceType = "Confidential"
	// ResourceStealth is fungible with every output an independent
	// confidential substate (a stealth UTXO), not held in a vault.
	ResourceStealth ResourceType = "Stealth"
)
