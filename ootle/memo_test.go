package ootle

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func memoJSON(kind string, body []byte) json.RawMessage {
	return json.RawMessage(`{"` + kind + `":"` + hex.EncodeToString(body) + `"}`)
}

func cat(parts ...[]byte) []byte {
	return bytes.Join(parts, nil)
}

func mustUnmarshalMemo(t testing.TB, s string) Memo {
	t.Helper()
	var m Memo
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("Unmarshal(%s) error = %v", s, err)
	}
	return m
}

func TestMemoKind_String(t *testing.T) {
	for k, want := range map[MemoKind]string{
		MemoU256: "U256", MemoMessage: "Message", MemoBytes: "Bytes",
		MemoDestinationTagAndBytes: "DestinationTagAndBytes", MemoSenderAddress: "SenderAddress",
		0: "MemoKind(0)", 6: "MemoKind(6)", -1: "MemoKind(-1)",
	} {
		if got := k.String(); got != want {
			t.Errorf("MemoKind(%d).String() = %q, want %q", int(k), got, want)
		}
	}
}

func TestMemo_Constructors(t *testing.T) {
	acct := mustHex32(t, fixtureAccount)
	view := mustHex32(t, fixtureView)

	// The JSON examples of specs/upstream-address.md section 4.
	m, err := NewDestinationTagMemo([]byte("inv-42"), []byte("hi"))
	if err != nil {
		t.Fatal(err)
	}
	assertMemoJSON(t, m, `{"DestinationTagAndBytes":"06696e762d34326869"}`)
	if tag, ok := m.DestinationTag(); !ok || string(tag) != "inv-42" {
		t.Errorf("DestinationTag() = %q, %t", tag, ok)
	}
	m, err = NewMessageMemo("Invoice 42")
	if err != nil {
		t.Fatal(err)
	}
	assertMemoJSON(t, m, `{"Message":"Invoice 42"}`)
	m = NewU256Memo([32]byte{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1})
	assertMemoJSON(t, m, `{"U256":"`+strings.Repeat("01", 32)+`"}`)
	m, err = NewSenderAddressMemo(acct, view, []byte("ab"))
	if err != nil {
		t.Fatal(err)
	}
	assertMemoJSON(t, m, `{"SenderAddress":"`+fixtureAccount+fixtureView+`026162"}`)
	m, err = NewBytesMemo([]byte{0xde, 0xad})
	if err != nil {
		t.Fatal(err)
	}
	assertMemoJSON(t, m, `{"Bytes":"dead"}`)

	// Boundaries.
	ok := func(m Memo, err error) {
		t.Helper()
		if err != nil || m.Validate() != nil {
			t.Errorf("constructor error = %v, Validate = %v", err, m.Validate())
		}
	}
	bad := func(m Memo, err error) {
		t.Helper()
		if !errors.Is(err, ErrInvalidMemo) || m != (Memo{}) {
			t.Errorf("constructor = %v, %v; want ErrInvalidMemo and the zero Memo", m.Kind(), err)
		}
	}
	ok(NewMessageMemo(""))
	ok(NewMessageMemo(strings.Repeat("x", MaxMemoLen)))
	ok(NewMessageMemo(strings.Repeat("x", MaxMemoLen-3) + "\u20ac")) // 253 bytes, ends in a 3-byte rune
	bad(NewMessageMemo(strings.Repeat("x", MaxMemoLen+1)))
	bad(NewMessageMemo(strings.Repeat("x", MaxMemoLen-2) + "\u20ac")) // 254 bytes
	bad(NewMessageMemo("bad \xff utf-8"))
	bad(NewMessageMemo("\xed\xa0\x80")) // a UTF-8-encoded surrogate
	ok(NewBytesMemo(nil))
	ok(NewBytesMemo(make([]byte, MaxMemoLen)))
	bad(NewBytesMemo(make([]byte, MaxMemoLen+1)))
	ok(NewDestinationTagMemo([]byte{0}, nil))
	ok(NewDestinationTagMemo(make([]byte, MaxDestinationTagLen), make([]byte, MaxMemoLen-1-MaxDestinationTagLen)))
	bad(NewDestinationTagMemo(nil, []byte("x")))
	bad(NewDestinationTagMemo(make([]byte, MaxDestinationTagLen+1), nil))
	bad(NewDestinationTagMemo(make([]byte, MaxDestinationTagLen), make([]byte, MaxMemoLen-MaxDestinationTagLen)))
	ok(NewSenderAddressMemo(acct, view, nil))
	ok(NewSenderAddressMemo(acct, view, make([]byte, MaxDestinationTagLen)))
	bad(NewSenderAddressMemo(acct, view, make([]byte, MaxDestinationTagLen+1)))
	// Keys are not checked: the memo is only carried.
	ok(NewSenderAddressMemo([32]byte{}, [32]byte{0xff}, nil))

	// Constructors copy their input.
	tag := []byte("tag")
	m, _ = NewDestinationTagMemo(tag, nil)
	tag[0] = 'X'
	if got, _ := m.DestinationTag(); string(got) != "tag" {
		t.Errorf("NewDestinationTagMemo kept a reference to its input: %q", got)
	}
}

func assertMemoJSON(t testing.TB, m Memo, want string) {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil || string(b) != want {
		t.Errorf("Marshal = %s, %v; want %s", b, err, want)
		return
	}
	if back := mustUnmarshalMemo(t, want); back != m {
		t.Errorf("Unmarshal(%s) = %v %q, want %v %q", want, back.Kind(), back.Bytes(), m.Kind(), m.Bytes())
	}
}

func TestMemo_JSONRoundTrip(t *testing.T) {
	acct := mustHex32(t, walletdAccount)
	view := mustHex32(t, walletdView)
	var memos []Memo
	add := func(m Memo, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		memos = append(memos, m)
	}
	add(NewMessageMemo(""))
	add(NewMessageMemo("thanks! \u00e9\u4e2d\U0001F600 \"quoted\" \\ \n\t <tag> &"))
	add(NewMessageMemo(strings.Repeat("\u00e9", MaxMemoLen/2)))
	add(NewBytesMemo(nil))
	add(NewBytesMemo(bytes.Repeat([]byte{0xab}, MaxMemoLen)))
	add(NewU256Memo([32]byte{0xff, 0, 0x10}), nil)
	add(NewDestinationTagMemo([]byte(invoiceTag), []byte("thanks!")))
	add(NewDestinationTagMemo(bytes.Repeat([]byte{7}, MaxDestinationTagLen), nil))
	add(NewSenderAddressMemo(acct, view, nil))
	add(NewSenderAddressMemo(acct, view, []byte(invoiceTag)))
	for _, m := range memos {
		b, err := json.Marshal(m)
		if err != nil {
			t.Errorf("%v: Marshal error = %v", m.Kind(), err)
			continue
		}
		back := mustUnmarshalMemo(t, string(b))
		if back != m {
			t.Errorf("%v: round trip of %s changed the memo", m.Kind(), b)
		}
		// Hex is written in lower case and read in either case.
		if m.Kind() != MemoMessage {
			kind := m.Kind().String()
			if want := `{"` + kind + `":"` + hex.EncodeToString(m.Bytes()) + `"}`; string(b) != want {
				t.Errorf("Marshal = %s, want lower-case hex %s", b, want)
			}
			upper := `{"` + kind + `":"` + strings.ToUpper(hex.EncodeToString(m.Bytes())) + `"}`
			if back := mustUnmarshalMemo(t, upper); back != m {
				t.Errorf("%v: upper-case hex decoded differently", m.Kind())
			}
		}
	}

	// Inside a struct, as in a UTXO; an absent memo is a nil *Memo.
	type utxo struct {
		Memo *Memo `json:"memo"`
	}
	var u utxo
	if err := json.Unmarshal([]byte(`{"memo":null}`), &u); err != nil || u.Memo != nil {
		t.Errorf("memo null = %v, %v", u.Memo, err)
	}
	if err := json.Unmarshal([]byte(`{"memo": {"DestinationTagAndBytes":"04696e7631"} }`), &u); err != nil || u.Memo == nil {
		t.Fatalf("memo = %v, %v", u.Memo, err)
	}
	if tag, ok := u.Memo.DestinationTag(); !ok || string(tag) != "inv1" {
		t.Errorf("DestinationTag() = %q, %t", tag, ok)
	}
	if b, err := json.Marshal(utxo{}); err != nil || string(b) != `{"memo":null}` {
		t.Errorf("Marshal(nil memo) = %s, %v", b, err)
	}
}

func TestMemo_UnmarshalJSON(t *testing.T) {
	// Accepted: serde's rules only, Validate is not applied.
	for _, tc := range []struct {
		in   string
		kind MemoKind
		body []byte
	}{
		{`{"Bytes":""}`, MemoBytes, []byte{}},
		{`{"U256":"01"}`, MemoU256, []byte{1}}, // short: serde accepts, Validate refuses
		{`{"U256":""}`, MemoU256, []byte{}},
		{`{"DestinationTagAndBytes":""}`, MemoDestinationTagAndBytes, []byte{}},
		{`{"DestinationTagAndBytes":"0a6162"}`, MemoDestinationTagAndBytes, []byte{10, 'a', 'b'}},
		{`{"SenderAddress":"00"}`, MemoSenderAddress, []byte{0}},
		{` { "Message" : "a\u00e9\ud83d\ude00\n" } `, MemoMessage, []byte("a\u00e9\U0001F600\n")},
		{`{"Message":"` + strings.Repeat("\u00e9", 126) + `x"}`, MemoMessage, []byte(strings.Repeat("\u00e9", 126) + "x")}, // 253 bytes
		{`{"Bytes":"` + strings.Repeat("Ab", MaxMemoLen) + `"}`, MemoBytes, bytes.Repeat([]byte{0xab}, MaxMemoLen)},
		{`{"SenderAddress":"` + strings.Repeat("00", 129) + `"}`, MemoSenderAddress, make([]byte, 129)},
	} {
		var m Memo
		if err := json.Unmarshal([]byte(tc.in), &m); err != nil {
			t.Errorf("Unmarshal(%s) error = %v", tc.in, err)
			continue
		}
		if m.Kind() != tc.kind || !bytes.Equal(m.Bytes(), tc.body) {
			t.Errorf("Unmarshal(%s) = %v %x, want %v %x", tc.in, m.Kind(), m.Bytes(), tc.kind, tc.body)
		}
	}

	// Refused, as serde refuses them.
	for _, in := range []string{
		`null`, `{}`, `[]`, `"Message"`, `42`, `true`,
		`{"Message":"a","Bytes":"00"}`, // two variants
		`{"Bytes":"00","Bytes":"00"}`,  // duplicate key
		`{"message":"x"}`, `{"BYTES":"00"}`, `{"Multisig":"00"}`, `{"":"00"}`,
		`{"Bytes":"0"}`, `{"Bytes":"zz"}`, `{"Bytes":"0x00"}`, `{"Bytes":" 00"}`, `{"Bytes":null}`, `{"Bytes":[1,2]}`, `{"Bytes":5}`,
		`{"U256":"` + strings.Repeat("00", 33) + `"}`,
		`{"Bytes":"` + strings.Repeat("00", MaxMemoLen+1) + `"}`,
		`{"DestinationTagAndBytes":"` + strings.Repeat("00", MaxMemoLen+1) + `"}`,
		`{"SenderAddress":"` + strings.Repeat("00", 130) + `"}`,
		`{"Message":"` + strings.Repeat("x", MaxMemoLen+1) + `"}`,
		`{"Message":"` + strings.Repeat("\u00e9", 127) + `"}`, // 254 bytes
		`{"Message":"\ud800"}`,       // lone surrogate
		`{"Message":"\udc00x"}`,      // lone trailing surrogate
		`{"Message":"\ud800\u0041"}`, // high surrogate without its pair
		`{"Message":5}`, `{"Message":null}`, `{"Message":["a"]}`,
		"{\"Message\":\"a\xffb\"}",       // invalid UTF-8 in the JSON text
		"{\"Message\":\"\xed\xa0\x80\"}", // a UTF-8-encoded surrogate in the JSON text
	} {
		before := Memo{kind: MemoBytes, body: "keep"}
		m := before
		err := json.Unmarshal([]byte(in), &m)
		if err == nil {
			t.Errorf("Unmarshal(%s) succeeded: %v %q", in, m.Kind(), m.Bytes())
			continue
		}
		if m != before {
			t.Errorf("Unmarshal(%s) changed the receiver", in)
		}
		// encoding/json checks the syntax first; everything that gets to
		// UnmarshalJSON must fail with ErrInvalidMemo.
		if json.Valid([]byte(in)) && !errors.Is(err, ErrInvalidMemo) {
			t.Errorf("Unmarshal(%s) error = %v, want ErrInvalidMemo", in, err)
		}
	}
	// Direct calls with trailing data.
	var m Memo
	if err := m.UnmarshalJSON([]byte(`{"Bytes":""} {}`)); !errors.Is(err, ErrInvalidMemo) {
		t.Errorf("trailing data: error = %v", err)
	}
	// The error does not echo a long unknown variant name in full.
	err := m.UnmarshalJSON([]byte(`{"` + strings.Repeat("s3cret", 50) + `":""}`))
	if err == nil || len(err.Error()) > 120 {
		t.Errorf("unknown kind error = %v", err)
	}
}

func TestMemo_Validate(t *testing.T) {
	keys := make([]byte, 64)
	for _, tc := range []struct {
		name   string
		m      Memo
		reason string // "" means valid
	}{
		{"zero memo", Memo{}, "no memo kind"},
		{"unknown kind", Memo{kind: 9}, "no memo kind"},
		// U256: exactly 32 bytes.
		{"U256 32", Memo{kind: MemoU256, body: string(make([]byte, 32))}, ""},
		{"U256 short", Memo{kind: MemoU256, body: "\x01"}, "exactly 32 bytes, got 1"},
		{"U256 empty", Memo{kind: MemoU256}, "exactly 32 bytes, got 0"},
		{"U256 long", Memo{kind: MemoU256, body: string(make([]byte, 33))}, "exactly 32 bytes, got 33"},
		// Message: UTF-8, at most 253 bytes.
		{"Message empty", Memo{kind: MemoMessage}, ""},
		{"Message invalid UTF-8", Memo{kind: MemoMessage, body: "a\xffb"}, "not valid UTF-8"},
		{"Message too long", Memo{kind: MemoMessage, body: strings.Repeat("x", 254)}, "254 bytes, more than 253"},
		// Bytes: at most 253.
		{"Bytes empty", Memo{kind: MemoBytes}, ""},
		{"Bytes too long", Memo{kind: MemoBytes, body: string(make([]byte, 254))}, "254 bytes, more than 253"},
		// DestinationTagAndBytes: not empty, tag fits, at most 253.
		{"DTB tag only", Memo{kind: MemoDestinationTagAndBytes, body: "\x02ab"}, ""},
		{"DTB zero-length tag", Memo{kind: MemoDestinationTagAndBytes, body: "\x00a"}, ""},
		{"DTB only a zero length", Memo{kind: MemoDestinationTagAndBytes, body: "\x00"}, ""},
		{"DTB empty", Memo{kind: MemoDestinationTagAndBytes}, "does not hold its tag length and tag"},
		{"DTB truncated tag", Memo{kind: MemoDestinationTagAndBytes, body: "\x0aab"}, "does not hold its tag length and tag"},
		{"DTB too long", Memo{kind: MemoDestinationTagAndBytes, body: "\x01" + string(make([]byte, 253))}, "254 bytes, more than 253"},
		// SenderAddress: 65 + tag length bytes, tag length at most 64.
		{"SenderAddress no tag", Memo{kind: MemoSenderAddress, body: string(keys) + "\x00"}, ""},
		{"SenderAddress tag", Memo{kind: MemoSenderAddress, body: string(keys) + "\x02ab"}, ""},
		{"SenderAddress 64-byte tag", Memo{kind: MemoSenderAddress, body: string(keys) + "\x40" + string(make([]byte, 64))}, ""},
		{"SenderAddress keys only", Memo{kind: MemoSenderAddress, body: string(keys)}, "64 bytes, want at least 65"},
		{"SenderAddress short", Memo{kind: MemoSenderAddress, body: string(keys[:40])}, "40 bytes, want at least 65"},
		{"SenderAddress tag length 65", Memo{kind: MemoSenderAddress, body: string(keys) + "\x41" + string(make([]byte, 64))}, "tag length 65 is more than 64"},
		{"SenderAddress truncated tag", Memo{kind: MemoSenderAddress, body: string(keys) + "\x02a"}, "66 bytes, its tag length says 67"},
		{"SenderAddress trailing bytes", Memo{kind: MemoSenderAddress, body: string(keys) + "\x00x"}, "66 bytes, its tag length says 65"},
		{"SenderAddress too long", Memo{kind: MemoSenderAddress, body: string(keys) + "\x40" + string(make([]byte, 65))}, "130 bytes, more than 129"},
	} {
		err := tc.m.Validate()
		if tc.reason == "" {
			if err != nil {
				t.Errorf("%s: Validate() = %v", tc.name, err)
			}
			if _, err := json.Marshal(tc.m); err != nil {
				t.Errorf("%s: Marshal error = %v", tc.name, err)
			}
			continue
		}
		if !errors.Is(err, ErrInvalidMemo) || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s: Validate() = %v, want %q", tc.name, err, tc.reason)
		}
		if b, err := json.Marshal(tc.m); !errors.Is(err, ErrInvalidMemo) {
			t.Errorf("%s: Marshal = %s, %v; want ErrInvalidMemo", tc.name, b, err)
		}
	}
	// The same rules apply to memos read from JSON.
	for _, in := range []string{`{"U256":"01"}`, `{"DestinationTagAndBytes":""}`, `{"SenderAddress":"00"}`} {
		if err := mustUnmarshalMemo(t, in).Validate(); !errors.Is(err, ErrInvalidMemo) {
			t.Errorf("Validate(%s) = %v", in, err)
		}
	}
}

func TestMemo_Accessors(t *testing.T) {
	msg, _ := NewMessageMemo("hello")
	if s, ok := msg.Message(); !ok || s != "hello" || msg.Kind() != MemoMessage || string(msg.Bytes()) != "hello" {
		t.Errorf("Message memo: %q %t %v %q", s, ok, msg.Kind(), msg.Bytes())
	}
	if _, ok := msg.DestinationTag(); ok {
		t.Error("Message memo has a destination tag")
	}
	b, _ := NewBytesMemo([]byte("hello"))
	if s, ok := b.Message(); ok || s != "" {
		t.Errorf("Bytes memo Message() = %q, %t", s, ok)
	}
	// Bytes returns a copy.
	got := b.Bytes()
	got[0] = 'X'
	if string(b.Bytes()) != "hello" {
		t.Error("Bytes() exposed internal state")
	}
	var zero Memo
	if zero.Kind() != 0 || zero.Bytes() != nil {
		t.Errorf("zero memo: %v %v", zero.Kind(), zero.Bytes())
	}
	if _, ok := zero.Message(); ok {
		t.Error("zero memo Message() ok")
	}
	if _, ok := zero.SenderAddress(MainNet); ok {
		t.Error("zero memo SenderAddress() ok")
	}

	// DestinationTag: 1 to 64 bytes that fit, DestinationTagAndBytes only.
	for _, tc := range []struct {
		body []byte
		want []byte
	}{
		{cat([]byte{6}, []byte("inv-42hi")), []byte("inv-42")},
		{cat([]byte{1}, []byte("x")), []byte("x")},
		{cat([]byte{64}, make([]byte, 64)), make([]byte, 64)},
		{cat([]byte{0}, []byte("a")), nil},
		{cat([]byte{65}, make([]byte, 65)), nil},
		{[]byte{10, 'a', 'b'}, nil},
		{nil, nil},
	} {
		m := Memo{kind: MemoDestinationTagAndBytes, body: string(tc.body)}
		tag, ok := m.DestinationTag()
		if ok != (tc.want != nil) || !bytes.Equal(tag, tc.want) {
			t.Errorf("DestinationTag(%x) = %x, %t; want %x", tc.body, tag, ok, tc.want)
		}
	}
	sa, _ := NewSenderAddressMemo([32]byte{}, [32]byte{}, []byte("tag"))
	if _, ok := sa.DestinationTag(); ok {
		t.Error("SenderAddress memo has a DestinationTag (upstream as_destination_tag reads DestinationTagAndBytes only)")
	}
}

func TestMemo_SenderAddress(t *testing.T) {
	acct := mustHex32(t, walletdAccount)
	view := mustHex32(t, walletdView)
	plain := mustParse(t, walletdAddress)
	tagged, _ := plain.WithDestinationTag([]byte(invoiceTag))

	m, _ := NewSenderAddressMemo(acct, view, nil)
	if a, ok := m.SenderAddress(Esmeralda); !ok || a != plain || a.String() != walletdAddress {
		t.Errorf("SenderAddress() = %q, %t; want %q", a.String(), ok, walletdAddress)
	}
	m, _ = NewSenderAddressMemo(acct, view, []byte(invoiceTag))
	if a, ok := m.SenderAddress(Esmeralda); !ok || a != tagged {
		t.Errorf("SenderAddress() = %q, %t; want %q", a.String(), ok, tagged.String())
	}
	// The network comes from the caller (walletd uses its own).
	if a, ok := m.SenderAddress(LocalNet); !ok || a.Network() != LocalNet || a.AccountKey() != acct || a.ViewKey() != view ||
		!bytes.Equal(a.DestinationTag(), []byte(invoiceTag)) {
		t.Errorf("SenderAddress(LocalNet) = %q, %t", a.String(), ok)
	}
	// From walletd's JSON.
	j := `{"SenderAddress":"` + walletdAccount + walletdView + `00"}`
	if a, ok := mustUnmarshalMemo(t, j).SenderAddress(Esmeralda); !ok || a != plain {
		t.Errorf("SenderAddress(%s) = %q, %t", j, a.String(), ok)
	}
	// Trailing bytes are ignored, as upstream split_sender_address ignores them
	// (Validate refuses such a memo).
	trailing := Memo{kind: MemoSenderAddress, body: string(cat(acct[:], view[:], []byte{0}, []byte("xyz")))}
	if a, ok := trailing.SenderAddress(Esmeralda); !ok || a != plain {
		t.Errorf("trailing bytes: %q, %t", a.String(), ok)
	}

	for _, tc := range []struct {
		name    string
		m       Memo
		network Network
	}{
		{"identity keys", Memo{kind: MemoSenderAddress, body: string(make([]byte, 65))}, Esmeralda},
		{"non-point view key", Memo{kind: MemoSenderAddress, body: string(cat(acct[:], bytes.Repeat([]byte{0xff}, 32), []byte{0}))}, Esmeralda},
		{"invalid network", Memo{kind: MemoSenderAddress, body: string(cat(acct[:], view[:], []byte{0}))}, Network(0x03)},
		{"short", Memo{kind: MemoSenderAddress, body: string(cat(acct[:], view[:]))}, Esmeralda},
		{"truncated tag", Memo{kind: MemoSenderAddress, body: string(cat(acct[:], view[:], []byte{5}, []byte("ab")))}, Esmeralda},
		{"tag longer than 64", Memo{kind: MemoSenderAddress, body: string(cat(acct[:], view[:], []byte{65}, make([]byte, 65)))}, Esmeralda},
		{"another kind", Memo{kind: MemoBytes, body: string(cat(acct[:], view[:], []byte{0}))}, Esmeralda},
	} {
		if a, ok := tc.m.SenderAddress(tc.network); ok || !a.IsZero() {
			t.Errorf("%s: SenderAddress() = %q, %t", tc.name, a.String(), ok)
		}
	}
}

// The taripay gateway's TestMemoDestinationTag table (specs/consumer-taripay.md
// section 5), with the executed literal and further rows.
func TestMemoDestinationTag(t *testing.T) {
	tag := []byte(invoiceTag)
	keys := make([]byte, 64)
	for _, tc := range []struct {
		name string
		raw  json.RawMessage
		want []byte
	}{
		{"tag and message", memoJSON("DestinationTagAndBytes", cat([]byte{byte(len(tag))}, tag, []byte("thanks!"))), tag},
		{"sender address with tag", memoJSON("SenderAddress", cat(keys, []byte{byte(len(tag))}, tag)), tag},
		{"sender address, no tag", memoJSON("SenderAddress", cat(keys, []byte{0})), nil},
		{"plain message", json.RawMessage(`{"Message":"hello"}`), nil},
		{"bytes", memoJSON("Bytes", tag), nil},
		{"null", json.RawMessage(`null`), nil},
		{"absent", nil, nil},
		{"truncated tag", memoJSON("DestinationTagAndBytes", []byte{10, 'a', 'b'}), nil},
		{"zero-length tag", memoJSON("DestinationTagAndBytes", []byte{0, 'a'}), nil},
		{"empty body", memoJSON("DestinationTagAndBytes", nil), nil},
		{"sender address too short", memoJSON("SenderAddress", keys[:40]), nil},
		{"not hex", json.RawMessage(`{"DestinationTagAndBytes":"zz"}`), nil},
		{"two kinds", json.RawMessage(`{"Message":"a","Bytes":"00"}`), nil},
		{"tag longer than permitted", memoJSON("DestinationTagAndBytes", cat([]byte{65}, make([]byte, 65))), nil},
		// The executed literal from the notes.
		{"executed literal", json.RawMessage(`{"DestinationTagAndBytes":"2430643866376130652d366630622d346335332d396430652d3266316635663766316131317468616e6b7321"}`), tag},
		// More.
		{"upper-case variant name", json.RawMessage(strings.ToUpper(string(memoJSON("DestinationTagAndBytes", cat([]byte{3}, []byte("abc")))))), nil},
		{"upper-case hex body", json.RawMessage(`{"DestinationTagAndBytes":"` + strings.ToUpper(hex.EncodeToString(cat([]byte{3}, []byte("abc")))) + `"}`), []byte("abc")},
		{"tag only", memoJSON("DestinationTagAndBytes", cat([]byte{3}, []byte("abc"))), []byte("abc")},
		{"64-byte tag", memoJSON("DestinationTagAndBytes", cat([]byte{64}, bytes.Repeat([]byte{'t'}, 64))), bytes.Repeat([]byte{'t'}, 64)},
		{"sender address tag with trailing bytes", memoJSON("SenderAddress", cat(keys, []byte{3}, []byte("abcxx"))), []byte("abc")},
		{"sender address truncated tag", memoJSON("SenderAddress", cat(keys, []byte{5}, []byte("abc"))), nil},
		{"sender address 65-byte tag", memoJSON("SenderAddress", cat(keys, []byte{65}, make([]byte, 64))), nil},
		{"sender address over 129 bytes", memoJSON("SenderAddress", cat(keys, []byte{64}, make([]byte, 65))), nil},
		{"DTB body over 253 bytes", memoJSON("DestinationTagAndBytes", cat([]byte{3}, []byte("abc"), make([]byte, 250))), nil},
		{"duplicate key", json.RawMessage(`{"DestinationTagAndBytes":"03616263","DestinationTagAndBytes":"03616263"}`), nil},
		{"U256", memoJSON("U256", cat([]byte{3}, []byte("abc"), make([]byte, 28))), nil},
		{"whitespace only", json.RawMessage(" \n"), nil},
		{"not an object", json.RawMessage(`"03616263"`), nil},
		{"broken JSON", json.RawMessage(`{"DestinationTagAndBytes":"03616263"`), nil},
	} {
		got := MemoDestinationTag(tc.raw)
		if !bytes.Equal(got, tc.want) || (tc.want == nil) != (got == nil) {
			t.Errorf("%s: MemoDestinationTag(%s) = %q, want %q", tc.name, tc.raw, got, tc.want)
		}
	}
}

// strictJSONString is the Message decoder: serde_json's string rules.
func TestStrictJSONString(t *testing.T) {
	for in, want := range map[string]string{
		`""`:                     "",
		`"plain"`:                "plain",
		`"\"\\\/\b\f\n\r\t"`:     "\"\\/\b\f\n\r\t",
		`"\u0000\u001f\u00e9"`:   "\x00\x1f\u00e9",
		`"\uD83D\uDE00"`:         "\U0001F600",
		` "x" `:                  "x",
		"\"\u00e9\u4e2d\"":       "\u00e9\u4e2d",
		`"a\u0041\ud83d\ude00b"`: "aA\U0001F600b",
		`"\u20ac\u20AC"`:         "\u20ac\u20ac",
		`"\u0022quoted\u0022"`:   `"quoted"`,
		`"\/\/"`:                 "//",
	} {
		got, err := strictJSONString([]byte(in))
		if err != nil || got != want {
			t.Errorf("strictJSONString(%s) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		``, `"`, `x`, `null`, `5`, `"abc`, `abc"`, `"a"b"`, `"\"`, `"\x41"`, `"\a"`, `"\u12"`, `"\u12g4"`, `"\u+123"`,
		"\"tab\there\"", "\"nl\nhere\"", "\"a\xffb\"", "\"\xed\xa0\x80\"",
		`"\ud800"`, `"\udfff"`, `"\ud800\ud800"`, `"\ud800\u0041"`, `"\ud800x\udc00"`, `"\ud800\udc0"`, `"\ud800\\\udc00"`,
	} {
		if got, err := strictJSONString([]byte(in)); err == nil {
			t.Errorf("strictJSONString(%q) = %q, want an error", in, got)
		}
	}
}
