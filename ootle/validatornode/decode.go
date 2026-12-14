package validatornode

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Strict decoding.
//
// encoding/json zero-fills: a missing member, or a null for a non-pointer
// field, leaves the Go zero value without an error, and it matches member names
// case-insensitively (with Unicode simple folding, so "ſize" with U+017F is
// "size"). Upstream serde does neither. decodeStrict therefore checks a
// document's shape against the Go type first, then decodes it with
// encoding/json, then validates the values:
//
//   - the document itself must not be null, even when the target is a
//     pointer: no method of the node answers null;
//   - a non-pointer field is required: it must be present and not null;
//   - a pointer field, or one tagged vn:"optional", mirrors an upstream
//     Option: it may be absent or null (serde's derive reads a missing Option
//     as None). A null optional json.RawMessage is decoded as nil;
//   - a member that matches a field only as encoding/json folds names
//     (strings.EqualFold), and a duplicate member, are errors, so a document
//     can never carry two values for one field;
//   - a Go array must have exactly its length of elements;
//   - an integer map key must be a canonical decimal (no sign, no leading
//     zeros), so two keys can never name the same entry;
//   - unknown members are skipped (forward compatibility), unless the client
//     was built to reject them (this package's tests do, to catch drift);
//   - finally every value with a validate method is checked (enumerations,
//     shard group bounds, consistency rules).
//
// Types with their own UnmarshalJSON (identifiers, Decision, DateTime,
// FixedHash, Bytes) check their own shape.

var (
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
	rawMessageType      = reflect.TypeFor[json.RawMessage]()
)

// validator is implemented, with a value receiver, by the types whose decoded
// values need checks beyond their JSON shape.
type validator interface{ validate() error }

// decodeStrict decodes data into v, a non-nil pointer, as described above.
func decodeStrict(data []byte, v any, rejectUnknown bool) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errors.New("decode target is not a non-nil pointer")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	sc := shapeChecker{dec: dec, rejectUnknown: rejectUnknown}
	top := rv.Type().Elem()
	for top.Kind() == reflect.Pointer {
		top = top.Elem()
	}
	if err := sc.check(top, "", false); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data after the JSON value")
	}
	if err := json.Unmarshal(data, v); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			// Not err: its message quotes the number, which may be long.
			kind, _, _ := strings.Cut(typeErr.Value, " ")
			return fmt.Errorf("%s: %s out of range for %s", describe(truncate(typeErr.Field)), kind, typeErr.Type)
		}
		return err
	}
	return validateTree(rv, "")
}

type shapeChecker struct {
	dec           *json.Decoder
	rejectUnknown bool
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

// check reads one value that will be decoded into type t and checks its
// shape. nullable allows a null whatever t is.
func (sc *shapeChecker) check(t reflect.Type, path string, nullable bool) error {
	tok, err := sc.dec.Token()
	if err != nil {
		return fmt.Errorf("%s: %w", describe(path), err)
	}
	if tok == nil {
		if nullable || t.Kind() == reflect.Pointer || t.Kind() == reflect.Interface {
			return nil
		}
		return fmt.Errorf("%s is null", describe(path))
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Implements(jsonUnmarshalerType) || reflect.PointerTo(t).Implements(jsonUnmarshalerType) {
		// json.RawMessage and this package's custom types check their own
		// shape when decoded.
		return sc.skipRest(tok)
	}
	if t.Implements(textUnmarshalerType) || reflect.PointerTo(t).Implements(textUnmarshalerType) {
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
	case reflect.Slice, reflect.Array:
		if tok != json.Delim('[') {
			return fmt.Errorf("%s is not an array", describe(path))
		}
		n := 0
		for ; sc.dec.More(); n++ {
			if err := sc.check(t.Elem(), fmt.Sprintf("%s[%d]", path, n), false); err != nil {
				return err
			}
		}
		if _, err := sc.dec.Token(); err != nil {
			return err
		}
		if t.Kind() == reflect.Array && n != t.Len() {
			return fmt.Errorf("%s has %d elements, want %d", describe(path), n, t.Len())
		}
	case reflect.String:
		if _, ok := tok.(string); !ok {
			return fmt.Errorf("%s is not a string", describe(path))
		}
	case reflect.Bool:
		if _, ok := tok.(bool); !ok {
			return fmt.Errorf("%s is not a boolean", describe(path))
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		// encoding/json then refuses fractions, exponents and values out
		// of range.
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

// skipRest skips the rest of a value whose first token was tok.
func (sc *shapeChecker) skipRest(tok json.Token) error {
	d, ok := tok.(json.Delim)
	if !ok || (d != '{' && d != '[') {
		return nil
	}
	for depth := 1; depth > 0; {
		tok, err := sc.dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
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
			return fmt.Errorf("%s: duplicate member %q", describe(path), truncate(key))
		}
		seen[key] = true
		f, ok := spec.fields[key]
		if !ok {
			if known, near := spec.foldMatch(key); near {
				return fmt.Errorf("%s: member %q is not %q", describe(path), truncate(key), known)
			}
			if sc.rejectUnknown {
				return fmt.Errorf("%s: unknown member %q", describe(path), truncate(key))
			}
			first, err := sc.dec.Token()
			if err != nil {
				return err
			}
			if err := sc.skipRest(first); err != nil {
				return err
			}
			continue
		}
		if err := sc.check(f.typ, join(path, key), f.optional); err != nil {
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
	var intKey bool
	switch t.Key().Kind() {
	case reflect.String:
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		intKey = true
	default:
		return fmt.Errorf("%s: unsupported map key type %s", describe(path), t.Key())
	}
	seen := map[string]bool{}
	for sc.dec.More() {
		kt, err := sc.dec.Token()
		if err != nil {
			return err
		}
		key, _ := kt.(string)
		if intKey {
			n, err := strconv.ParseUint(key, 10, t.Key().Bits())
			if err != nil || strconv.FormatUint(n, 10) != key {
				return fmt.Errorf("%s: key %q is not a canonical unsigned integer", describe(path), truncate(key))
			}
		}
		if seen[key] {
			return fmt.Errorf("%s: duplicate key %q", describe(path), truncate(key))
		}
		seen[key] = true
		if err := sc.check(t.Elem(), path+"["+truncate(key)+"]", false); err != nil {
			return err
		}
	}
	_, err := sc.dec.Token()
	return err
}

// truncate bounds a string a server chose before it goes into an error.
func truncate(s string) string {
	const max = 64
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

type fieldSpec struct {
	typ      reflect.Type
	optional bool
}

type structSpec struct {
	fields   map[string]fieldSpec
	names    []string // the keys of fields, sorted
	required []string
}

// foldMatch returns the field that encoding/json would decode key into
// although key is not its exact name. encoding/json matches names as
// strings.EqualFold does (Unicode simple folding).
func (s *structSpec) foldMatch(key string) (string, bool) {
	for _, name := range s.names {
		if strings.EqualFold(key, name) {
			return name, true
		}
	}
	return "", false
}

var structSpecs sync.Map // reflect.Type -> *structSpec

func structSpecFor(t reflect.Type) *structSpec {
	if s, ok := structSpecs.Load(t); ok {
		return s.(*structSpec)
	}
	spec := &structSpec{fields: map[string]fieldSpec{}}
	addFields(spec, t)
	for name := range spec.fields {
		spec.names = append(spec.names, name)
	}
	sort.Strings(spec.names)
	s, _ := structSpecs.LoadOrStore(t, spec)
	return s.(*structSpec)
}

// addFields adds t's JSON fields to spec, flattening embedded structs that
// have no JSON name (encoding/json does the same, mirroring serde's flatten).
func addFields(spec *structSpec, t reflect.Type) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, ok := jsonFieldName(f)
		if !ok {
			continue
		}
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct {
			addFields(spec, f.Type)
			continue
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		optional := f.Type.Kind() == reflect.Pointer || f.Tag.Get("vn") == "optional"
		spec.fields[name] = fieldSpec{typ: f.Type, optional: optional}
		if !optional {
			spec.required = append(spec.required, name)
		}
	}
}

// jsonFieldName returns a field's JSON name ("" for the Go name or a
// flattened embedded struct), and false for a field encoding/json skips.
func jsonFieldName(f reflect.StructField) (string, bool) {
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", false
	}
	name, _, _ := strings.Cut(tag, ",")
	return name, true
}

// validateTree walks a decoded value: it sets each null optional
// json.RawMessage to nil and calls validate on every value that has the
// method, innermost first.
func validateTree(v reflect.Value, path string) error {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return validateTree(v.Elem(), path)
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name, ok := jsonFieldName(f)
			if !ok {
				continue
			}
			fv := v.Field(i)
			if f.Type == rawMessageType && f.Tag.Get("vn") == "optional" && fv.CanSet() &&
				bytes.Equal(bytes.TrimSpace(fv.Bytes()), []byte("null")) {
				fv.SetBytes(nil)
			}
			sub := path
			if !(f.Anonymous && name == "") {
				if name == "" {
					name = f.Name
				}
				sub = join(path, name)
			}
			if err := validateTree(fv, sub); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() != reflect.Uint8 {
			for i := 0; i < v.Len(); i++ {
				if err := validateTree(v.Index(i), fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			if err := validateTree(iter.Value(), fmt.Sprintf("%s[%v]", path, iter.Key())); err != nil {
				return err
			}
		}
	}
	if v.IsValid() && v.CanInterface() {
		if val, ok := v.Interface().(validator); ok {
			if err := val.validate(); err != nil {
				return atPath(path, err)
			}
		}
	}
	return nil
}

// pathError is an error found at a field of a decoded value.
type pathError struct {
	path string
	err  error
}

func (e *pathError) Error() string { return describe(e.path) + ": " + unprefixed(e.err) }

func (e *pathError) Unwrap() error { return e.err }

// atPath returns err located at path; the document itself (path "") needs no
// location.
func atPath(path string, err error) error {
	if path == "" {
		return err
	}
	return &pathError{path: path, err: err}
}

// checkObject reports an error unless raw is a JSON object. It is used for
// the opaque upstream values this package passes through undecoded.
func checkObject(raw json.RawMessage) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return errors.New("is not a JSON object")
	}
	return nil
}
