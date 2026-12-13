package indexer

import (
	"bytes"
	"encoding"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

// Strict decoding.
//
// encoding/json zero-fills: a missing field, or a null for a non-pointer
// field, leaves the Go zero value without an error, and it matches member
// names case-insensitively. Upstream serde does neither. decodeResponse
// therefore checks a document's shape against the Go type first (checkShape),
// then decodes it with encoding/json:
//
//   - a non-pointer field is required unless its json tag has omitempty
//     (upstream skip_serializing_if) or it is tagged serde:"default"
//     (upstream #[serde(default)]); present, it must not be null;
//   - a pointer field is an upstream Option: absent or null is nil;
//   - a member that matches a field only case-insensitively, and a duplicate
//     member, are errors;
//   - a []byte is upstream's base64 (ootle_serde::base64, the STANDARD engine:
//     padded, canonical, no line breaks) and is checked strictly;
//   - unknown members are skipped (forward compatibility), except in this
//     package's tests, which set rejectUnknownFields to catch drift.
//
// Types with their own UnmarshalJSON check their inner shape themselves, with
// decodeStrict.

// rejectUnknownFields makes every decode refuse unknown members. Tests set it.
var rejectUnknownFields atomic.Bool

var (
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
)

// strictBase64 is upstream's base64 engine (STANDARD: padded, canonical).
var strictBase64 = base64.StdEncoding.Strict()

// decodeResponse decodes a response body into v (a pointer), wrapping every
// failure in ErrInvalidResponse.
func decodeResponse(data []byte, v any) error {
	if err := decodeStrict(data, v); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidResponse, unprefixed(err))
	}
	return nil
}

// decodeStrict checks data's shape against v's type, decodes it into v and,
// when v has a validate method, runs it.
func decodeStrict(data []byte, v any) error {
	return decodeWith(data, v, rejectUnknownFields.Load())
}

func decodeWith(data []byte, v any, rejectUnknown bool) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errors.New("decode target is not a pointer")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	sc := shapeChecker{dec: dec, rejectUnknown: rejectUnknown}
	if err := sc.check(rv.Type().Elem(), ""); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data after the JSON value")
	}
	if err := json.Unmarshal(data, v); err != nil {
		return err
	}
	if val, ok := v.(interface{ validate() error }); ok {
		return val.validate()
	}
	return nil
}

// maxNestingDepth is encoding/json's limit on nested arrays and objects: a
// document nested deeper fails json.Unmarshal anyway. The shape check
// enforces it itself, before json.Decoder.Token, which has no limit, has
// grown its stack for every '[' of a hostile document.
const maxNestingDepth = 10000

var errTooDeep = fmt.Errorf("nested deeper than %d arrays and objects", maxNestingDepth)

type shapeChecker struct {
	dec           *json.Decoder
	rejectUnknown bool
	depth         int // arrays and objects open at the current token
}

// open records that a value's first token tok opened an array or object.
func (sc *shapeChecker) open(tok json.Token) error {
	if d, ok := tok.(json.Delim); ok && (d == '{' || d == '[') {
		sc.depth++
		if sc.depth > maxNestingDepth {
			return errTooDeep
		}
	}
	return nil
}

func describe(path string) string {
	if path == "" {
		return "the value"
	}
	return "field " + path
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// check reads one value of type t and checks its shape.
func (sc *shapeChecker) check(t reflect.Type, path string) error {
	tok, err := sc.dec.Token()
	if err != nil {
		return fmt.Errorf("%s: %w", describe(path), err)
	}
	if tok == nil {
		if t.Kind() == reflect.Pointer || t.Kind() == reflect.Interface {
			return nil
		}
		return fmt.Errorf("%s is null", describe(path))
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if err := sc.open(tok); err != nil {
		return fmt.Errorf("%s: %w", describe(path), err)
	}
	if d, ok := tok.(json.Delim); ok && (d == '{' || d == '[') {
		// Every branch below that accepts an array or object reads it to
		// its end; one that refuses it fails the whole check.
		defer func() { sc.depth-- }()
	}
	pt := reflect.PointerTo(t)
	switch {
	case t.Implements(jsonUnmarshalerType) || pt.Implements(jsonUnmarshalerType):
		// json.RawMessage and this package's custom types: the type checks
		// its own shape.
		return sc.skipRest(tok)
	case t.Implements(textUnmarshalerType) || pt.Implements(textUnmarshalerType):
		if _, ok := tok.(string); !ok {
			return fmt.Errorf("%s is not a string", describe(path))
		}
		return nil
	}
	switch t.Kind() {
	case reflect.Struct:
		return sc.checkStruct(t, tok, path)
	case reflect.Map:
		return sc.checkMap(t, tok, path)
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			s, ok := tok.(string)
			if !ok {
				return fmt.Errorf("%s is not a base64 string", describe(path))
			}
			return checkBase64(s, path)
		}
		fallthrough
	case reflect.Array:
		if tok != json.Delim('[') {
			return fmt.Errorf("%s is not an array", describe(path))
		}
		for i := 0; sc.dec.More(); i++ {
			if err := sc.check(t.Elem(), fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		_, err := sc.dec.Token()
		return err
	case reflect.String:
		if _, ok := tok.(string); !ok {
			return fmt.Errorf("%s is not a string", describe(path))
		}
	case reflect.Bool:
		if _, ok := tok.(bool); !ok {
			return fmt.Errorf("%s is not a boolean", describe(path))
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		if _, ok := tok.(json.Number); !ok {
			return fmt.Errorf("%s is not a number", describe(path))
		}
	case reflect.Interface:
		return sc.skipRest(tok)
	default:
		return fmt.Errorf("%s: unsupported Go type %s", describe(path), t)
	}
	return nil
}

// skipRest skips the rest of a value whose first token was tok, which the
// caller has already passed to open. It fails once the document nests deeper
// than maxNestingDepth in all.
func (sc *shapeChecker) skipRest(tok json.Token) error {
	d, ok := tok.(json.Delim)
	if !ok || (d != '{' && d != '[') {
		return nil
	}
	base := sc.depth
	for depth := 1; depth > 0; {
		tok, err := sc.dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
			if base+depth-1 > maxNestingDepth {
				return errTooDeep
			}
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
	return nil
}

func checkBase64(s, path string) error {
	if strings.ContainsAny(s, "\r\n") {
		return fmt.Errorf("%s is not canonical base64", describe(path))
	}
	if _, err := strictBase64.DecodeString(s); err != nil {
		return fmt.Errorf("%s is not canonical base64", describe(path))
	}
	return nil
}

func (sc *shapeChecker) checkStruct(t reflect.Type, tok json.Token, path string) error {
	if tok != json.Delim('{') {
		return fmt.Errorf("%s is not an object", describe(path))
	}
	spec := structSpecFor(t)
	seen := make(map[string]bool, len(spec.fields))
	for sc.dec.More() {
		kt, err := sc.dec.Token()
		if err != nil {
			return err
		}
		key, _ := kt.(string)
		if seen[key] {
			return fmt.Errorf("%s: duplicate member %q", describe(path), key)
		}
		seen[key] = true
		f, ok := spec.fields[key]
		if !ok {
			if known, near := spec.folded[foldName(key)]; near {
				return fmt.Errorf("%s: member %q is not %q", describe(path), key, known)
			}
			if sc.rejectUnknown {
				return fmt.Errorf("%s: unknown member %q", describe(path), key)
			}
			first, err := sc.dec.Token()
			if err != nil {
				return err
			}
			if err := sc.open(first); err != nil {
				return fmt.Errorf("%s: %w", describe(join(path, key)), err)
			}
			err = sc.skipRest(first)
			if d, ok := first.(json.Delim); ok && (d == '{' || d == '[') {
				sc.depth--
			}
			if err != nil {
				return fmt.Errorf("%s: %w", describe(join(path, key)), err)
			}
			continue
		}
		if err := sc.check(f.typ, join(path, key)); err != nil {
			return err
		}
	}
	if _, err := sc.dec.Token(); err != nil {
		return err
	}
	for _, name := range spec.required {
		if !seen[name] {
			return fmt.Errorf("%s is missing", describe(join(path, name)))
		}
	}
	return nil
}

func (sc *shapeChecker) checkMap(t reflect.Type, tok json.Token, path string) error {
	if tok != json.Delim('{') {
		return fmt.Errorf("%s is not an object", describe(path))
	}
	kt := t.Key()
	textKey := reflect.PointerTo(kt).Implements(textUnmarshalerType)
	seen := map[any]bool{}
	for sc.dec.More() {
		ktok, err := sc.dec.Token()
		if err != nil {
			return err
		}
		key, _ := ktok.(string)
		var id any = key
		if textKey {
			kv := reflect.New(kt)
			if err := kv.Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(key)); err != nil {
				return fmt.Errorf("%s: key: %w", describe(path), err)
			}
			id = kv.Elem().Interface()
		}
		if seen[id] {
			return fmt.Errorf("%s: duplicate key", describe(path))
		}
		seen[id] = true
		if err := sc.check(t.Elem(), path+"[]"); err != nil {
			return err
		}
	}
	_, err := sc.dec.Token()
	return err
}

type fieldSpec struct {
	typ reflect.Type
}

type structSpec struct {
	fields   map[string]fieldSpec
	folded   map[string]string // foldName(name) -> name
	required []string
}

var structSpecs sync.Map // reflect.Type -> *structSpec

func structSpecFor(t reflect.Type) *structSpec {
	if s, ok := structSpecs.Load(t); ok {
		return s.(*structSpec)
	}
	spec := &structSpec{fields: map[string]fieldSpec{}, folded: map[string]string{}}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if name == "" {
			name = f.Name
		}
		spec.fields[name] = fieldSpec{typ: f.Type}
		spec.folded[foldName(name)] = name
		optional := f.Type.Kind() == reflect.Pointer ||
			hasOpt(opts, "omitempty") || f.Tag.Get("serde") == "default"
		if !optional {
			spec.required = append(spec.required, name)
		}
	}
	actual, _ := structSpecs.LoadOrStore(t, spec)
	return actual.(*structSpec)
}

// foldName folds a member name exactly as encoding/json does to match a
// member to a field case-insensitively (encoding/json fold.go,
// appendFoldedName): ASCII letters to upper case, any other rune to the
// smallest rune of its unicode.SimpleFold orbit. So "ſ" (U+017F) and "K"
// (U+212A, the Kelvin sign) fold like "s" and "k", and a member named with
// them is caught as a near miss instead of being skipped unchecked and then
// applied by json.Unmarshal.
func foldName(name string) string {
	out := make([]byte, 0, len(name))
	for i := 0; i < len(name); {
		if c := name[i]; c < utf8.RuneSelf {
			if 'a' <= c && c <= 'z' {
				c -= 'a' - 'A'
			}
			out = append(out, c)
			i++
			continue
		}
		r, n := utf8.DecodeRuneInString(name[i:])
		out = utf8.AppendRune(out, foldRune(r))
		i += n
	}
	return string(out)
}

func foldRune(r rune) rune {
	for {
		r2 := unicode.SimpleFold(r)
		if r2 <= r {
			return r2
		}
		r = r2
	}
}

func hasOpt(opts, want string) bool {
	for opts != "" {
		var o string
		o, opts, _ = strings.Cut(opts, ",")
		if o == want {
			return true
		}
	}
	return false
}

// decodeTuple decodes a JSON array of exactly len(elems) elements, each
// strictly into the matching pointer. Upstream serializes Rust tuples so.
func decodeTuple(data []byte, elems ...any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('[') {
		return fmt.Errorf("want a %d-element array", len(elems))
	}
	for i, e := range elems {
		if !dec.More() {
			return fmt.Errorf("want a %d-element array, got %d elements", len(elems), i)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		if err := decodeStrict(raw, e); err != nil {
			return fmt.Errorf("element %d: %w", i, err)
		}
	}
	if dec.More() {
		return fmt.Errorf("want a %d-element array, got more", len(elems))
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data after the JSON value")
	}
	return nil
}

// jsonString reads a JSON string, refusing null and every other type.
func jsonString(data []byte) (string, error) {
	var s *string
	if err := json.Unmarshal(data, &s); err != nil || s == nil {
		return "", errors.New("is not a string")
	}
	return *s, nil
}
