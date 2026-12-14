package jsonstream

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestSkipValue(t *testing.T) {
	dec := json.NewDecoder(strings.NewReader(`{"a":[1,{"b":[2,3]},"x"],"c":null} 7`))
	if err := SkipValue(dec); err != nil {
		t.Fatal(err)
	}
	var next int
	if err := dec.Decode(&next); err != nil || next != 7 {
		t.Errorf("after skipping, read %d, %v; want 7", next, err)
	}
	dec = json.NewDecoder(strings.NewReader(`"scalar" 8`))
	if err := SkipValue(dec); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&next); err != nil || next != 8 {
		t.Errorf("after skipping a scalar, read %d, %v; want 8", next, err)
	}
}

func TestArray(t *testing.T) {
	for doc, want := range map[string]int{`[1,2,3]`: 6, `[]`: 0, `null`: 0} {
		sum := 0
		err := Array(json.NewDecoder(strings.NewReader(doc)), func(dec *json.Decoder) error {
			var n int
			err := dec.Decode(&n)
			sum += n
			return err
		})
		if err != nil || sum != want {
			t.Errorf("Array(%s): sum %d, err %v; want %d", doc, sum, err, want)
		}
	}
	err := Array(json.NewDecoder(strings.NewReader(`{"a":1}`)), func(*json.Decoder) error { return nil })
	var tokErr *UnexpectedTokenError
	if !errors.As(err, &tokErr) {
		t.Errorf("Array of an object: %v, want *UnexpectedTokenError", err)
	}
}

func TestObject(t *testing.T) {
	got := map[string]int{}
	err := Object(json.NewDecoder(strings.NewReader(`{"a":1,"b":2}`)), func(key string, dec *json.Decoder) error {
		var n int
		err := dec.Decode(&n)
		got[key] = n
		return err
	})
	if err != nil || got["a"] != 1 || got["b"] != 2 || len(got) != 2 {
		t.Errorf("Object: %v, %v", got, err)
	}
	err = Object(json.NewDecoder(strings.NewReader(`[1]`)), func(string, *json.Decoder) error { return nil })
	var tokErr *UnexpectedTokenError
	if !errors.As(err, &tokErr) {
		t.Errorf("Object of an array: %v, want *UnexpectedTokenError", err)
	}
}

func TestObjectKeyRejectsNonKey(t *testing.T) {
	dec := json.NewDecoder(strings.NewReader(`[1]`))
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	_, err := ObjectKey(dec)
	var tokErr *UnexpectedTokenError
	if !errors.As(err, &tokErr) {
		t.Errorf("ObjectKey inside an array: %v, want *UnexpectedTokenError", err)
	}
}

func TestSkipValueDepth(t *testing.T) {
	nested := func(depth int) string {
		return strings.Repeat("[", depth) + strings.Repeat("]", depth) + " 7"
	}
	dec := json.NewDecoder(strings.NewReader(nested(MaxDepth)))
	if err := SkipValue(dec); err != nil {
		t.Fatalf("a value nested %d deep: %v", MaxDepth, err)
	}
	var next int
	if err := dec.Decode(&next); err != nil || next != 7 {
		t.Errorf("after skipping, read %d, %v; want 7", next, err)
	}
	for _, doc := range []string{nested(MaxDepth + 1), strings.Repeat(`{"a":[`, MaxDepth)} {
		if err := SkipValue(json.NewDecoder(strings.NewReader(doc))); !errors.Is(err, ErrTooDeep) {
			t.Errorf("a value nested past MaxDepth: %v, want ErrTooDeep", err)
		}
	}
}

// TestUnexpectedTokenNamesTheKind: the message never quotes the token, which
// is server text.
func TestUnexpectedTokenNamesTheKind(t *testing.T) {
	const secret = "Bearer secret-token-value"
	for doc, want := range map[string]string{
		`"` + secret + `"`: "a string",
		`12345678901`:      "a number",
		`true`:             "true",
		`null`:             "null",
		`{}`:               `"{"`,
	} {
		err := ExpectDelim(json.NewDecoder(strings.NewReader(doc)), '[')
		if err == nil {
			t.Fatalf("ExpectDelim('[') of %s succeeded", doc)
		}
		if got := err.Error(); got != `expected "[", got `+want || strings.Contains(got, "secret") || strings.Contains(got, "12345678901") {
			t.Errorf("ExpectDelim('[') of %s: %q, want it to end %q", doc, got, want)
		}
	}
	dec := json.NewDecoder(strings.NewReader(`1.5`))
	dec.UseNumber()
	if got := Describe(mustToken(t, dec)); got != "a number" {
		t.Errorf("Describe(json.Number) = %q", got)
	}
}

func mustToken(t *testing.T, dec *json.Decoder) json.Token {
	t.Helper()
	tok, err := dec.Token()
	if err != nil {
		t.Fatal(err)
	}
	return tok
}
