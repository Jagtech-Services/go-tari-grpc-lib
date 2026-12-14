package ootle

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"
)

// ErrInvalidMemo is wrapped by every error from the New*Memo constructors,
// Memo.Validate, Memo.MarshalJSON and Memo.UnmarshalJSON.
var ErrInvalidMemo = errors.New("ootle: invalid memo")

// Limits of upstream crates/wallet/crypto/src/memo.rs.
const (
	// MaxMemoLen is the longest body of a Message, Bytes or
	// DestinationTagAndBytes memo (upstream Memo::MAX_BYTES_LENGTH, 253).
	MaxMemoLen = 253
	// memoU256Len is the body length of a U256 memo.
	memoU256Len = 32
	// senderAddressKeysLen is account key (32) + view key (32).
	senderAddressKeysLen = 2 * keyLen
	// senderAddressMaxLen is keys (64) + tag length (1) + tag (<= 64).
	senderAddressMaxLen = senderAddressKeysLen + 1 + MaxDestinationTagLen
)

// MemoKind is the variant of a Memo. Its String is the variant's JSON name.
type MemoKind int

// The memo variants, upstream Memo. The zero MemoKind is none of them: it is
// the kind of the zero Memo, which is invalid.
const (
	// MemoU256 is a fixed 32-byte value, for compatibility with layer-1 U256 memos.
	MemoU256 MemoKind = iota + 1
	// MemoMessage is a UTF-8 text of at most 253 bytes.
	MemoMessage
	// MemoBytes is arbitrary bytes, at most 253.
	MemoBytes
	// MemoDestinationTagAndBytes is tag length (1) || tag || bytes, at most 253
	// bytes in all. walletd builds it when a payment is sent to a tagged address.
	MemoDestinationTagAndBytes
	// MemoSenderAddress is the sender's account key (32) || view key (32) ||
	// tag length (1) || tag (0..64), so the recipient can identify the sender.
	MemoSenderAddress
)

var memoKindNames = map[MemoKind]string{
	MemoU256:                   "U256",
	MemoMessage:                "Message",
	MemoBytes:                  "Bytes",
	MemoDestinationTagAndBytes: "DestinationTagAndBytes",
	MemoSenderAddress:          "SenderAddress",
}

// String returns the variant's name as it appears in JSON ("U256",
// "Message", "Bytes", "DestinationTagAndBytes", "SenderAddress"), or
// "MemoKind(n)" for any other value.
func (k MemoKind) String() string {
	if name, ok := memoKindNames[k]; ok {
		return name
	}
	return "MemoKind(" + strconv.Itoa(int(k)) + ")"
}

// Memo is the memo of a stealth output (upstream
// crates/wallet/crypto/src/memo.rs Memo). Its JSON form is serde's externally
// tagged enum, a one-member object naming the variant:
//
//	{"U256":"<64 hex>"}
//	{"Message":"Invoice 42"}
//	{"Bytes":"<hex>"}
//	{"DestinationTagAndBytes":"<hex>"}
//	{"SenderAddress":"<hex>"}
//
// Byte bodies are hex: written in lower case, read in either case.
//
// The sender's wallet encodes the memo into the output's encrypted data, and
// the recipient's wallet decodes it when it scans for its outputs. A body that
// the recipient cannot decode makes the whole output look like someone else's
// (upstream's scanners treat any decryption error as "not mine"), and some
// malformed bodies decode as different data. serde does not check these
// structural rules, so walletd passes such a memo through: Validate checks
// them, the constructors only build valid memos, and MarshalJSON refuses an
// invalid one. UnmarshalJSON applies only serde's own rules, so a memo received
// from a daemon always decodes.
//
// The zero Memo has no kind and is invalid. Memo is comparable with ==.
//
// Upstream: crates/wallet/crypto/src/memo.rs#Memo
type Memo struct {
	kind MemoKind
	body string // the raw body bytes (UTF-8 text for MemoMessage)
}

// NewMessageMemo returns a Message memo. msg must be valid UTF-8 of at most
// 253 bytes (MaxMemoLen); the empty message is allowed.
func NewMessageMemo(msg string) (Memo, error) {
	m := Memo{kind: MemoMessage, body: msg}
	if err := m.Validate(); err != nil {
		return Memo{}, err
	}
	return m, nil
}

// NewBytesMemo returns a Bytes memo of at most 253 bytes (MaxMemoLen).
func NewBytesMemo(b []byte) (Memo, error) {
	m := Memo{kind: MemoBytes, body: string(b)}
	if err := m.Validate(); err != nil {
		return Memo{}, err
	}
	return m, nil
}

// NewU256Memo returns a U256 memo.
func NewU256Memo(b [32]byte) Memo {
	return Memo{kind: MemoU256, body: string(b[:])}
}

// NewDestinationTagMemo returns a DestinationTagAndBytes memo carrying tag and
// msg (typically UTF-8 text). tag must be 1 to 64 bytes and 1+len(tag)+len(msg)
// at most 253. Unlike walletd, which truncates msg to fit, an over-long memo is
// an error.
func NewDestinationTagMemo(tag, msg []byte) (Memo, error) {
	if len(tag) < 1 || len(tag) > MaxDestinationTagLen {
		return Memo{}, fmt.Errorf("%w: destination tag must be 1 to %d bytes, got %d", ErrInvalidMemo, MaxDestinationTagLen, len(tag))
	}
	if 1+len(tag)+len(msg) > MaxMemoLen {
		return Memo{}, fmt.Errorf("%w: destination tag and message are %d bytes, more than %d", ErrInvalidMemo, 1+len(tag)+len(msg), MaxMemoLen)
	}
	body := make([]byte, 0, 1+len(tag)+len(msg))
	body = append(body, byte(len(tag)))
	body = append(body, tag...)
	body = append(body, msg...)
	return Memo{kind: MemoDestinationTagAndBytes, body: string(body)}, nil
}

// NewSenderAddressMemo returns a SenderAddress memo naming the sender's
// account and view keys and an optional destination tag of 0 to 64 bytes, as
// upstream Memo::new_sender_address (account key first). The keys are not
// checked.
func NewSenderAddressMemo(account, view [32]byte, tag []byte) (Memo, error) {
	if len(tag) > MaxDestinationTagLen {
		return Memo{}, fmt.Errorf("%w: destination tag must be at most %d bytes, got %d", ErrInvalidMemo, MaxDestinationTagLen, len(tag))
	}
	body := make([]byte, 0, senderAddressKeysLen+1+len(tag))
	body = append(body, account[:]...)
	body = append(body, view[:]...)
	body = append(body, byte(len(tag)))
	body = append(body, tag...)
	return Memo{kind: MemoSenderAddress, body: string(body)}, nil
}

// Kind returns the memo's variant (0 for the zero Memo).
func (m Memo) Kind() MemoKind {
	return m.kind
}

// Message returns the text of a Message memo, and false for any other kind.
func (m Memo) Message() (string, bool) {
	if m.kind != MemoMessage {
		return "", false
	}
	return m.body, true
}

// Bytes returns a copy of the memo's raw body: the UTF-8 bytes of a Message,
// or the bytes of any other kind. It is nil for the zero Memo.
func (m Memo) Bytes() []byte {
	if m.kind == 0 {
		return nil
	}
	return []byte(m.body)
}

// DestinationTag returns a copy of the destination tag of a
// DestinationTagAndBytes memo (upstream Memo::as_destination_tag), and false
// for any other kind or a malformed body. It is stricter than upstream, which
// returns any tag length from 0 to 252: the tag must be 1 to 64 bytes, the
// range a destination tag can have.
//
// A SenderAddress memo also carries a tag, but upstream does not treat it as
// this memo's destination tag; see MemoDestinationTag. Every tag is chosen by
// the payer and proves nothing about who paid.
func (m Memo) DestinationTag() ([]byte, bool) {
	if m.kind != MemoDestinationTagAndBytes {
		return nil, false
	}
	tag, _, ok := splitLenPrefixed(m.body)
	if !ok || len(tag) < 1 || len(tag) > MaxDestinationTagLen {
		return nil, false
	}
	return []byte(tag), true
}

// SenderAddress returns the address a SenderAddress memo names on network, as
// walletd's resolve_sender_address builds a UTXO's sender_address: account key
// = body[0:32], view key = body[32:64], with the memo's tag (if any) as the
// address's destination tag. It is false for any other kind, a body upstream
// cannot split, an invalid network, or keys that are not valid Ristretto255
// points other than the identity (NewAddress's checks; upstream skips them).
//
// Upstream fills the tag with the destination tag the payment was sent to or,
// failing that, the sender's own address tag, so the tag of the returned
// address may not be the sender's. Like everything in a memo, the address is
// chosen by the payer and proves nothing about who paid.
func (m Memo) SenderAddress(network Network) (Address, bool) {
	if m.kind != MemoSenderAddress {
		return Address{}, false
	}
	account, view, tag, ok := splitSenderAddress(m.body)
	if !ok {
		return Address{}, false
	}
	a, err := NewAddress(network, account, view)
	if err != nil {
		return Address{}, false
	}
	if tag != "" {
		if a, err = a.WithDestinationTag([]byte(tag)); err != nil {
			return Address{}, false
		}
	}
	return a, true
}

// Validate checks the structural rules a recipient's wallet applies when it
// decodes the memo (upstream Memo::decode_from), which JSON (serde) does not
// check. A memo that fails them is lost to its recipient or read as different
// data:
//
//   - U256: exactly 32 bytes. (A shorter body decodes zero-padded or fails.)
//   - Message: valid UTF-8, at most 253 bytes.
//   - Bytes: at most 253 bytes.
//   - DestinationTagAndBytes: at most 253 bytes, not empty, and the tag length
//     in the first byte must fit: 1 + body[0] <= len(body). (A tag length of 0
//     decodes; DestinationTag does not report it.)
//   - SenderAddress: at most 129 bytes, the tag length body[64] at most 64, and
//     exactly 65 + body[64] bytes. (A shorter body decodes as different keys;
//     trailing bytes are dropped by the recipient.)
//
// Validate does not check that SenderAddress keys are valid points.
func (m Memo) Validate() error {
	n := len(m.body)
	switch m.kind {
	case MemoU256:
		if n != memoU256Len {
			return fmt.Errorf("%w: a U256 memo must be exactly %d bytes, got %d", ErrInvalidMemo, memoU256Len, n)
		}
	case MemoMessage:
		if n > MaxMemoLen {
			return fmt.Errorf("%w: message is %d bytes, more than %d", ErrInvalidMemo, n, MaxMemoLen)
		}
		if !utf8.ValidString(m.body) {
			return fmt.Errorf("%w: message is not valid UTF-8", ErrInvalidMemo)
		}
	case MemoBytes:
		if n > MaxMemoLen {
			return fmt.Errorf("%w: bytes memo is %d bytes, more than %d", ErrInvalidMemo, n, MaxMemoLen)
		}
	case MemoDestinationTagAndBytes:
		if n > MaxMemoLen {
			return fmt.Errorf("%w: destination tag memo is %d bytes, more than %d", ErrInvalidMemo, n, MaxMemoLen)
		}
		if _, _, ok := splitLenPrefixed(m.body); !ok {
			return fmt.Errorf("%w: destination tag memo does not hold its tag length and tag", ErrInvalidMemo)
		}
	case MemoSenderAddress:
		if n > senderAddressMaxLen {
			return fmt.Errorf("%w: sender address memo is %d bytes, more than %d", ErrInvalidMemo, n, senderAddressMaxLen)
		}
		if n < senderAddressKeysLen+1 {
			return fmt.Errorf("%w: sender address memo is %d bytes, want at least %d", ErrInvalidMemo, n, senderAddressKeysLen+1)
		}
		tagLen := int(m.body[senderAddressKeysLen])
		if tagLen > MaxDestinationTagLen {
			return fmt.Errorf("%w: sender address tag length %d is more than %d", ErrInvalidMemo, tagLen, MaxDestinationTagLen)
		}
		if want := senderAddressKeysLen + 1 + tagLen; n != want {
			return fmt.Errorf("%w: sender address memo is %d bytes, its tag length says %d", ErrInvalidMemo, n, want)
		}
	default:
		return fmt.Errorf("%w: no memo kind", ErrInvalidMemo)
	}
	return nil
}

// MarshalJSON writes the memo in upstream's JSON form. It refuses a memo that
// fails Validate.
func (m Memo) MarshalJSON() ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	var body []byte
	if m.kind == MemoMessage {
		var err error
		if body, err = json.Marshal(m.body); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidMemo, err)
		}
	} else {
		body = []byte(`"` + hex.EncodeToString([]byte(m.body)) + `"`)
	}
	var buf bytes.Buffer
	buf.WriteString(`{"`)
	buf.WriteString(m.kind.String())
	buf.WriteString(`":`)
	buf.Write(body)
	buf.WriteString(`}`)
	return buf.Bytes(), nil
}

// UnmarshalJSON reads a memo with serde's rules for upstream Memo and nothing
// more: a JSON object with exactly one member, named by a variant (exact
// case); a hex body of at most 32 (U256), 253 (Bytes, DestinationTagAndBytes)
// or 129 (SenderAddress) bytes, of even length, either case; or for Message a
// JSON string of valid UTF-8 of at most 253 bytes. It does not apply Validate.
//
// null is refused; use *Memo for an optional memo (Option<Memo>), which JSON
// null leaves nil. On error the receiver is left unchanged.
func (m *Memo) UnmarshalJSON(data []byte) error {
	if isJSONNull(data) {
		return fmt.Errorf("%w: value %w", ErrInvalidMemo, errNull)
	}
	key, value, err := singleMember(data)
	if err != nil {
		return fmt.Errorf("%w: value %w", ErrInvalidMemo, err)
	}
	var kind MemoKind
	for k, name := range memoKindNames {
		if key == name {
			kind = k
		}
	}
	var body []byte
	switch kind {
	case MemoMessage:
		s, err := strictJSONString(value)
		if err != nil {
			return fmt.Errorf("%w: Message body %w", ErrInvalidMemo, err)
		}
		if len(s) > MaxMemoLen {
			return fmt.Errorf("%w: Message body is %d bytes, more than %d", ErrInvalidMemo, len(s), MaxMemoLen)
		}
		body = []byte(s)
	case MemoU256:
		body, err = hexBytes(value, memoU256Len)
	case MemoBytes, MemoDestinationTagAndBytes:
		body, err = hexBytes(value, MaxMemoLen)
	case MemoSenderAddress:
		body, err = hexBytes(value, senderAddressMaxLen)
	default:
		return fmt.Errorf("%w: unknown memo kind %s", ErrInvalidMemo, quoteShort(key))
	}
	if err != nil {
		return fmt.Errorf("%w: %s body %w", ErrInvalidMemo, kind, err)
	}
	*m = Memo{kind: kind, body: string(body)}
	return nil
}

// MemoDestinationTag returns the destination tag a payment's memo carries, in
// the taripay gateway's sense, or nil. raw is the memo as walletd writes it in
// a UTXO (absent and null give nil).
//
// The tag is taken from a DestinationTagAndBytes memo (as Memo.DestinationTag)
// or from a SenderAddress memo (the tag after the two keys), and must be 1 to
// 64 bytes and fit in the body. Anything else, including a memo that does not
// decode under Memo.UnmarshalJSON's rules, gives nil.
//
// Caveats for anyone attributing payments by tag:
//
//   - Upstream's own Memo::as_destination_tag reads only DestinationTagAndBytes.
//     walletd fills a SenderAddress memo's tag with the destination tag the
//     payment was sent to, or, when the destination has none, with the
//     SENDER's own address tag, which upstream's resolve_sender_address reads
//     as part of the sender's address. So a SenderAddress tag may be the
//     payer's own tag rather than the tag they paid to.
//   - Every tag is an unauthenticated hint chosen by the payer, never proof of
//     who paid or for what.
func MemoDestinationTag(raw json.RawMessage) []byte {
	if len(bytes.TrimSpace(raw)) == 0 || isJSONNull(raw) {
		return nil
	}
	var m Memo
	if err := m.UnmarshalJSON(raw); err != nil {
		return nil
	}
	switch m.kind {
	case MemoDestinationTagAndBytes:
		tag, _ := m.DestinationTag()
		return tag
	case MemoSenderAddress:
		_, _, tag, ok := splitSenderAddress(m.body)
		if !ok || len(tag) < 1 || len(tag) > MaxDestinationTagLen {
			return nil
		}
		return []byte(tag)
	}
	return nil
}

// splitLenPrefixed is upstream split_len_prefixed: body[0] is the length of
// the tag that follows it; the rest is the message. The body must be non-empty
// and the tag must fit.
func splitLenPrefixed(body string) (tag, rest string, ok bool) {
	if len(body) == 0 {
		return "", "", false
	}
	n := int(body[0])
	if n > len(body)-1 {
		return "", "", false
	}
	return body[1 : 1+n], body[1+n:], true
}

// splitSenderAddress is upstream split_sender_address: account (32) || view
// (32) || tag length (1) || tag. The tag must fit; bytes after it are ignored.
func splitSenderAddress(body string) (account, view [32]byte, tag string, ok bool) {
	if len(body) < senderAddressKeysLen+1 {
		return account, view, "", false
	}
	n := int(body[senderAddressKeysLen])
	if senderAddressKeysLen+1+n > len(body) {
		return account, view, "", false
	}
	copy(account[:], body[:keyLen])
	copy(view[:], body[keyLen:senderAddressKeysLen])
	return account, view, body[senderAddressKeysLen+1 : senderAddressKeysLen+1+n], true
}
