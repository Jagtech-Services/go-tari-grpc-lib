// Package jsonstream has small helpers for decoding a JSON document a token at
// a time with encoding/json's Decoder, so that a long list can be read one
// element at a time instead of being held in memory whole.
package jsonstream

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// MaxDepth is the deepest nesting of arrays and objects SkipValue reads
// through: the limit encoding/json's Decode applies to a value. The decoder
// keeps a little state for every array or object Token opens, so without a
// limit a server could make it hold any amount by opening them without end.
const MaxDepth = 10000

// ErrTooDeep is returned by SkipValue for a value nested deeper than MaxDepth.
var ErrTooDeep = fmt.Errorf("value nested deeper than %d arrays and objects", MaxDepth)

// UnexpectedTokenError reports a token other than the one the document's
// expected shape calls for. Its message names the kind of token it got (see
// Describe), never its value, which is server text.
type UnexpectedTokenError struct {
	Want string
	Got  json.Token
}

func (e *UnexpectedTokenError) Error() string {
	return fmt.Sprintf("expected %s, got %s", e.Want, Describe(e.Got))
}

// Describe names the kind of tok for an error message ("a string", "a
// number", "null", or the delimiter) without its value: a string or number is
// server text, which may echo a credential and has no length limit.
func Describe(tok json.Token) string {
	switch v := tok.(type) {
	case nil:
		return "null"
	case json.Delim:
		return strconv.Quote(v.String())
	case string:
		return "a string"
	case float64, json.Number:
		return "a number"
	case bool:
		return strconv.FormatBool(v)
	}
	return fmt.Sprintf("a %T", tok)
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

// SkipValue reads past the next value in dec without keeping it. It fails
// with ErrTooDeep on a value nested deeper than MaxDepth.
func SkipValue(dec *json.Decoder) error {
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			if depth++; depth > MaxDepth {
				return ErrTooDeep
			}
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
