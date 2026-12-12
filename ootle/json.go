package ootle

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// isJSONNull reports whether data is the JSON literal null. json.Unmarshal
// treats null as "leave unchanged" for a string, so it must be caught first.
func isJSONNull(data []byte) bool {
	return string(bytes.TrimSpace(data)) == "null"
}

// errNull, errNotString and errNotObject describe a JSON value of the wrong
// kind; callers prefix them with the name of the value ("ootle: network is
// null").
var (
	errNull      = errors.New("is null")
	errNotString = errors.New("is not a JSON string")
	errNotObject = errors.New("is not a JSON object with exactly one member")
)

// jsonString decodes data as a JSON string. null and every non-string JSON
// type are refused.
func jsonString(data []byte) (string, error) {
	if isJSONNull(data) {
		return "", errNull
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return "", errNotString
	}
	return s, nil
}

// singleMember decodes data as a JSON object with exactly one member, the
// shape of a serde externally tagged enum value, and returns the member's name
// and raw value. Like serde_json it refuses an empty object, a second member
// (even a repeated name) and trailing data.
func singleMember(data []byte) (string, json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "", nil, errNotObject
	}
	tok, err := dec.Token()
	if err != nil {
		return "", nil, errNotObject
	}
	key, ok := tok.(string)
	if !ok {
		return "", nil, errNotObject // '}' of an empty object
	}
	var value json.RawMessage
	if err := dec.Decode(&value); err != nil {
		return "", nil, errNotObject
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return "", nil, errNotObject
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", nil, errNotObject
	}
	return key, value, nil
}

// hexBytes decodes a JSON string of hex digits (either case, even length) of
// at most maxLen bytes, as upstream's dynamic_hex::deserialize_max_len does for
// MaxBytes<maxLen>. The empty string is zero bytes.
func hexBytes(data []byte, maxLen int) ([]byte, error) {
	s, err := jsonString(data)
	if err != nil {
		return nil, err
	}
	if len(s) > 2*maxLen {
		return nil, errors.New("is longer than " + strconv.Itoa(maxLen) + " bytes")
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, errors.New("is not an even number of hex digits")
	}
	return b, nil
}

// hex32 decodes a JSON string of exactly 64 hex digits (either case), as
// upstream's fixed_hex deserializer does for a 32-byte key or hash.
func hex32(data []byte) ([32]byte, bool) {
	var out [32]byte
	s, err := jsonString(data)
	if err != nil || len(s) != 64 {
		return out, false
	}
	if _, err := hex.Decode(out[:], []byte(s)); err != nil {
		return out, false
	}
	return out, true
}

// strictJSONString decodes a JSON string literal the way serde_json does for a
// Rust String: the raw bytes must be valid UTF-8, a \u escape of a UTF-16
// surrogate must be half of a pair, and control characters must be escaped.
// encoding/json instead replaces invalid UTF-8 and lone surrogates with U+FFFD,
// which would silently change the text.
func strictJSONString(data []byte) (string, error) {
	data = bytes.TrimSpace(data)
	if isJSONNull(data) {
		return "", errNull
	}
	if len(data) < 2 || data[0] != '"' || data[len(data)-1] != '"' {
		return "", errNotString
	}
	in := data[1 : len(data)-1]
	errBad := errors.New("is not a well-formed JSON string of valid UTF-8")
	if !utf8.Valid(in) {
		return "", errBad
	}
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); i++ {
		c := in[i]
		switch {
		case c == '"' || c < 0x20:
			return "", errBad
		case c != '\\':
			out = append(out, c)
			continue
		}
		i++
		if i >= len(in) {
			return "", errBad
		}
		switch in[i] {
		case '"', '\\', '/':
			out = append(out, in[i])
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'u':
			r, ok := hex4(in, i+1)
			if !ok {
				return "", errBad
			}
			i += 4
			if utf16.IsSurrogate(r) {
				// Must be a high surrogate followed by \u and a low surrogate.
				if r >= 0xdc00 || i+6 >= len(in) || in[i+1] != '\\' || in[i+2] != 'u' {
					return "", errBad
				}
				r2, ok := hex4(in, i+3)
				if !ok {
					return "", errBad
				}
				r = utf16.DecodeRune(r, r2)
				if r == utf8.RuneError {
					return "", errBad
				}
				i += 6
			}
			out = utf8.AppendRune(out, r)
		default:
			return "", errBad
		}
	}
	return string(out), nil
}

// hex4 reads the four hex digits of a \u escape at in[i:i+4].
func hex4(in []byte, i int) (rune, bool) {
	if i+4 > len(in) {
		return 0, false
	}
	v, err := strconv.ParseUint(string(in[i:i+4]), 16, 32)
	if err != nil {
		return 0, false
	}
	return rune(v), true
}
