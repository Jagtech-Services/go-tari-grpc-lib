package ootle

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
)

// SpendAuthKind is the variant of a stealth output's SpendAuthorization.
type SpendAuthKind int

// The spend authorization variants (upstream
// crates/template_lib_types/src/stealth/unspent_output.rs SpendAuthorization,
// TIP-0006). SpendAuthUnknown, the zero value, stands for an authorization
// that was absent, null, or not one of the upstream shapes.
const (
	// SpendAuthUnknown is an absent, null or unrecognised authorization.
	SpendAuthUnknown SpendAuthKind = iota
	// SpendAuthKey is spendable only with the output's one-time key.
	SpendAuthKey
	// SpendAuthScript is spendable only by satisfying a committed condition
	// tree, which may name anyone.
	SpendAuthScript
	// SpendAuthKeyAndScript is spendable through either path.
	SpendAuthKeyAndScript
)

// String returns "Key", "Script" or "KeyAndScript" (the upstream variant
// names), or "unknown".
func (k SpendAuthKind) String() string {
	switch k {
	case SpendAuthKey:
		return "Key"
	case SpendAuthScript:
		return "Script"
	case SpendAuthKeyAndScript:
		return "KeyAndScript"
	default:
		return "unknown"
	}
}

// SpendAuthorization is how a stealth output may be spent, upstream
// SpendAuthorization. Its JSON form is serde's externally tagged enum:
//
//	{"Key":"<64 hex spend key>"}
//	{"Script":"<64 hex condition root>"}
//	{"KeyAndScript":{"spend_key":"<64 hex>","condition_root":"<64 hex>"}}
//
// Only SpendAuthKey leaves an output to its key holder alone: a condition tree
// may let someone else (for example the payer) take the output back.
//
// Decoding never fails: one odd output must not fail a whole list. Anything
// that is not exactly one of the shapes above (as serde would read them) has
// Kind SpendAuthUnknown, and Raw always keeps the JSON as received.
//
// Upstream: crates/template_lib_types/src/stealth/unspent_output.rs#SpendAuthorization
type SpendAuthorization struct {
	// Kind is the variant.
	Kind SpendAuthKind
	// SpendKey is the one-time public key of a Key or KeyAndScript
	// authorization (upstream spend_key()); zero otherwise.
	SpendKey [32]byte
	// ConditionRoot is the condition-tree root of a Script or KeyAndScript
	// authorization (upstream condition_root()); zero otherwise.
	ConditionRoot [32]byte
	// Raw is the JSON value exactly as received by UnmarshalJSON (nil if it
	// never ran, for example because the field was absent).
	Raw json.RawMessage
}

// UnmarshalJSON classifies the value and keeps a copy of it in Raw. It never
// returns an error. A variant is recognised only in the shape serde accepts: a
// one-member object with the exact variant name; for Key and Script a JSON
// string of exactly 64 hex digits (either case); for KeyAndScript an object
// with both spend_key and condition_root (each once, 64 hex digits; other
// members are ignored, as serde ignores unknown fields). null and every other
// shape are SpendAuthUnknown. (serde would also take KeyAndScript's fields as
// a two-element array; that form is SpendAuthUnknown here, which only ever
// errs on the side of treating an output as not key-spendable.)
func (s *SpendAuthorization) UnmarshalJSON(data []byte) error {
	*s = SpendAuthorization{Raw: append(json.RawMessage(nil), data...)}
	if isJSONNull(data) {
		return nil
	}
	key, value, err := singleMember(data)
	if err != nil {
		return nil
	}
	switch key {
	case "Key":
		if k, ok := hex32(value); ok {
			s.Kind, s.SpendKey = SpendAuthKey, k
		}
	case "Script":
		if root, ok := hex32(value); ok {
			s.Kind, s.ConditionRoot = SpendAuthScript, root
		}
	case "KeyAndScript":
		if k, root, ok := keyAndScript(value); ok {
			s.Kind, s.SpendKey, s.ConditionRoot = SpendAuthKeyAndScript, k, root
		}
	}
	return nil
}

// keyAndScript decodes the KeyAndScript struct variant's object.
func keyAndScript(data []byte) (spendKey, conditionRoot [32]byte, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return spendKey, conditionRoot, false
	}
	haveKey, haveRoot := false, false
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return spendKey, conditionRoot, false
		}
		name, _ := tok.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return spendKey, conditionRoot, false
		}
		switch name {
		case "spend_key":
			if haveKey {
				return spendKey, conditionRoot, false // serde: duplicate field
			}
			if spendKey, ok = hex32(value); !ok {
				return spendKey, conditionRoot, false
			}
			haveKey = true
		case "condition_root":
			if haveRoot {
				return spendKey, conditionRoot, false
			}
			if conditionRoot, ok = hex32(value); !ok {
				return spendKey, conditionRoot, false
			}
			haveRoot = true
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return spendKey, conditionRoot, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return spendKey, conditionRoot, false
	}
	return spendKey, conditionRoot, haveKey && haveRoot
}

// MarshalJSON writes a recognised authorization in upstream's JSON form, built
// from Kind, SpendKey and ConditionRoot (hex in lower case). A
// SpendAuthUnknown is written as Raw unchanged, or null when Raw is empty; it
// is an error if Raw is not valid JSON.
func (s SpendAuthorization) MarshalJSON() ([]byte, error) {
	switch s.Kind {
	case SpendAuthKey:
		return []byte(`{"Key":"` + hex.EncodeToString(s.SpendKey[:]) + `"}`), nil
	case SpendAuthScript:
		return []byte(`{"Script":"` + hex.EncodeToString(s.ConditionRoot[:]) + `"}`), nil
	case SpendAuthKeyAndScript:
		return []byte(`{"KeyAndScript":{"spend_key":"` + hex.EncodeToString(s.SpendKey[:]) +
			`","condition_root":"` + hex.EncodeToString(s.ConditionRoot[:]) + `"}}`), nil
	case SpendAuthUnknown:
		if len(bytes.TrimSpace(s.Raw)) == 0 {
			return []byte("null"), nil
		}
		if !json.Valid(s.Raw) {
			return nil, errors.New("ootle: spend authorization Raw is not valid JSON")
		}
		return append([]byte(nil), s.Raw...), nil
	default:
		return nil, errors.New("ootle: invalid spend authorization kind")
	}
}
