// Package jsonstream has small helpers for decoding a JSON document a token at
// a time with encoding/json's Decoder, so that a long list can be read one
// element at a time instead of being held in memory whole.
package jsonstream

import (
	"encoding/json"
	"fmt"
)

// UnexpectedTokenError reports a token other than the one the document's
// expected shape calls for.
type UnexpectedTokenError struct {
	Want string
	Got  json.Token
}

func (e *UnexpectedTokenError) Error() string {
	return fmt.Sprintf("expected %s, got %v", e.Want, e.Got)
}

// ExpectDelim reads the next token from dec and fails unless it is want.
func ExpectDelim(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != want {
		return &UnexpectedTokenError{Want: fmt.Sprintf("%q", want.String()), Got: tok}
	}
	return nil
}

// ObjectKey reads the next member name of the object dec is in.
func ObjectKey(dec *json.Decoder) (string, error) {
	tok, err := dec.Token()
	if err != nil {
		return "", err
	}
	key, ok := tok.(string)
	if !ok {
		return "", &UnexpectedTokenError{Want: "a member name", Got: tok}
	}
	return key, nil
}

// SkipValue reads past the next value in dec, however deeply nested, without
// keeping it.
func SkipValue(dec *json.Decoder) error {
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
	}
}

// Array reads a JSON array from dec, calling each for every element with the
// decoder positioned at that element. each must consume exactly one value (for
// example with dec.Decode). A JSON null is read as an empty array.
func Array(dec *json.Decoder, each func(*json.Decoder) error) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok == nil {
		return nil
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return &UnexpectedTokenError{Want: "an array", Got: tok}
	}
	for dec.More() {
		if err := each(dec); err != nil {
			return err
		}
	}
	return ExpectDelim(dec, ']')
}

// Object reads a JSON object from dec, calling member for every member with
// the decoder positioned at the member's value. member must consume exactly
// that value, for example with dec.Decode or SkipValue.
func Object(dec *json.Decoder, member func(key string, dec *json.Decoder) error) error {
	if err := ExpectDelim(dec, '{'); err != nil {
		return err
	}
	return ObjectMembers(dec, member)
}

// ObjectMembers is Object for a decoder that has already read the object's
// opening '{'. It reads the members and the closing '}'.
func ObjectMembers(dec *json.Decoder, member func(key string, dec *json.Decoder) error) error {
	for dec.More() {
		key, err := ObjectKey(dec)
		if err != nil {
			return err
		}
		if err := member(key, dec); err != nil {
			return err
		}
	}
	return ExpectDelim(dec, '}')
}
