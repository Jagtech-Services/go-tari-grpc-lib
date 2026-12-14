package indexer

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// parseHex32 parses exactly 64 hex digits of either case, as upstream's
// fixed-size hex serde does (no "0x", no whitespace).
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

func unmarshalJSONText(data []byte, what string, set func(string) error) error {
	s, err := jsonString(data)
	if err != nil {
		return fmt.Errorf("indexer: %s %w", what, err)
	}
	return set(s)
}

// Hash32 is a 32-byte hash. Its JSON form is 64 hex digits (upstream reads
// either case and writes lower case). Template addresses are Hash32 values.
//
// Upstream: crates/template_lib_types/src/hash.rs#Hash32
type Hash32 [32]byte

// TemplateAddress is the address of a published template (upstream
// `type TemplateAddress = Hash32`).
type TemplateAddress = Hash32

// ParseHash32 parses 64 hex digits of either case.
func ParseHash32(s string) (Hash32, error) {
	b, ok := parseHex32(s)
	if !ok {
		return Hash32{}, errors.New("indexer: invalid hash: want 64 hex digits")
	}
	return Hash32(b), nil
}

// String returns 64 lower-case hex digits.
func (h Hash32) String() string { return hex.EncodeToString(h[:]) }

// MarshalText returns String's form.
func (h Hash32) MarshalText() ([]byte, error) { return []byte(h.String()), nil }

// UnmarshalText parses text with ParseHash32.
func (h *Hash32) UnmarshalText(text []byte) error {
	v, err := ParseHash32(string(text))
	if err != nil {
		return err
	}
	*h = v
	return nil
}

// UnmarshalJSON decodes a JSON string with ParseHash32, refusing null.
func (h *Hash32) UnmarshalJSON(data []byte) error {
	return unmarshalJSONText(data, "hash", func(s string) error { return h.UnmarshalText([]byte(s)) })
}

// TransactionID identifies a transaction: 64 hex digits in JSON and in paths.
//
// Upstream: crates/transaction/src/transaction_id.rs#TransactionId
type TransactionID [32]byte

// ParseTransactionID parses 64 hex digits of either case.
func ParseTransactionID(s string) (TransactionID, error) {
	b, ok := parseHex32(s)
	if !ok {
		return TransactionID{}, errors.New("indexer: invalid transaction id: want 64 hex digits")
	}
	return TransactionID(b), nil
}

// String returns 64 lower-case hex digits.
func (id TransactionID) String() string { return hex.EncodeToString(id[:]) }

// MarshalText returns String's form.
func (id TransactionID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

// UnmarshalText parses text with ParseTransactionID.
func (id *TransactionID) UnmarshalText(text []byte) error {
	v, err := ParseTransactionID(string(text))
	if err != nil {
		return err
	}
	*id = v
	return nil
}

// UnmarshalJSON decodes a JSON string with ParseTransactionID, refusing null.
func (id *TransactionID) UnmarshalJSON(data []byte) error {
	return unmarshalJSONText(data, "transaction id", func(s string) error { return id.UnmarshalText([]byte(s)) })
}

// PublicKey is a Ristretto public key as upstream carries it: 32 bytes, 64
// hex digits in JSON. It is not checked to be a valid point (upstream does not
// check it either).
//
// Upstream: crates/template_lib_types/src/crypto/ristretto.rs#RistrettoPublicKeyBytes
type PublicKey [32]byte

// ParsePublicKey parses 64 hex digits of either case.
func ParsePublicKey(s string) (PublicKey, error) {
	b, ok := parseHex32(s)
	if !ok {
		return PublicKey{}, errors.New("indexer: invalid public key: want 64 hex digits")
	}
	return PublicKey(b), nil
}

// String returns 64 lower-case hex digits.
func (k PublicKey) String() string { return hex.EncodeToString(k[:]) }

// MarshalText returns String's form.
func (k PublicKey) MarshalText() ([]byte, error) { return []byte(k.String()), nil }

// UnmarshalText parses text with ParsePublicKey.
func (k *PublicKey) UnmarshalText(text []byte) error {
	v, err := ParsePublicKey(string(text))
	if err != nil {
		return err
	}
	*k = v
	return nil
}

// UnmarshalJSON decodes a JSON string with ParsePublicKey, refusing null.
func (k *PublicKey) UnmarshalJSON(data []byte) error {
	return unmarshalJSONText(data, "public key", func(s string) error { return k.UnmarshalText([]byte(s)) })
}

// UTXOID identifies a stealth UTXO: 64 hex digits in JSON.
//
// Upstream: crates/template_lib_types/src/substates/utxo.rs#UtxoId
type UTXOID [32]byte

// ParseUTXOID parses 64 hex digits of either case.
func ParseUTXOID(s string) (UTXOID, error) {
	b, ok := parseHex32(s)
	if !ok {
		return UTXOID{}, errors.New("indexer: invalid UTXO id: want 64 hex digits")
	}
	return UTXOID(b), nil
}

// String returns 64 lower-case hex digits.
func (id UTXOID) String() string { return hex.EncodeToString(id[:]) }

// MarshalText returns String's form.
func (id UTXOID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

// UnmarshalText parses text with ParseUTXOID.
func (id *UTXOID) UnmarshalText(text []byte) error {
	v, err := ParseUTXOID(string(text))
	if err != nil {
		return err
	}
	*id = v
	return nil
}

// UnmarshalJSON decodes a JSON string with ParseUTXOID, refusing null.
func (id *UTXOID) UnmarshalJSON(data []byte) error {
	return unmarshalJSONText(data, "UTXO id", func(s string) error { return id.UnmarshalText([]byte(s)) })
}

// ReceiptAddress is the address of a transaction receipt substate. Its JSON
// and path form is 64 bare hex digits (no prefix); String adds the
// "txreceipt_" prefix, as upstream's Display does.
//
// Upstream: crates/template_lib_types/src/substates/tx_reciept.rs#TransactionReceiptAddress
type ReceiptAddress [32]byte

const receiptPrefix = "txreceipt_"

// ParseReceiptAddress parses an optional "txreceipt_" prefix and 64 hex
// digits of either case, as upstream's FromStr does.
func ParseReceiptAddress(s string) (ReceiptAddress, error) {
	b, ok := parseHex32(strings.TrimPrefix(s, receiptPrefix))
	if !ok {
		return ReceiptAddress{}, errors.New("indexer: invalid transaction receipt address: want 64 hex digits")
	}
	return ReceiptAddress(b), nil
}

// String returns "txreceipt_" and 64 lower-case hex digits.
func (a ReceiptAddress) String() string { return receiptPrefix + a.Hex() }

// Hex returns 64 lower-case hex digits: the wire form.
func (a ReceiptAddress) Hex() string { return hex.EncodeToString(a[:]) }

// MarshalText returns the wire form: 64 bare hex digits.
func (a ReceiptAddress) MarshalText() ([]byte, error) { return []byte(a.Hex()), nil }

// UnmarshalText parses the wire form: exactly 64 hex digits, no prefix.
func (a *ReceiptAddress) UnmarshalText(text []byte) error {
	b, ok := parseHex32(string(text))
	if !ok {
		return errors.New("indexer: invalid transaction receipt address: want 64 hex digits")
	}
	*a = ReceiptAddress(b)
	return nil
}

// UnmarshalJSON decodes a JSON string with UnmarshalText, refusing null.
func (a *ReceiptAddress) UnmarshalJSON(data []byte) error {
	return unmarshalJSONText(data, "transaction receipt address", func(s string) error { return a.UnmarshalText([]byte(s)) })
}

// ValidatorSetHash is the hash of an epoch's validator set: 64 hex digits.
//
// Upstream: crates/common_types/src/validator_set.rs#ValidatorSetHash
type ValidatorSetHash [32]byte

// String returns 64 lower-case hex digits.
func (h ValidatorSetHash) String() string { return hex.EncodeToString(h[:]) }

// MarshalText returns String's form.
func (h ValidatorSetHash) MarshalText() ([]byte, error) { return []byte(h.String()), nil }

// UnmarshalText parses 64 hex digits of either case.
func (h *ValidatorSetHash) UnmarshalText(text []byte) error {
	b, ok := parseHex32(string(text))
	if !ok {
		return errors.New("indexer: invalid validator set hash: want 64 hex digits")
	}
	*h = ValidatorSetHash(b)
	return nil
}

// UnmarshalJSON decodes a JSON string with UnmarshalText, refusing null.
func (h *ValidatorSetHash) UnmarshalJSON(data []byte) error {
	return unmarshalJSONText(data, "validator set hash", func(s string) error { return h.UnmarshalText([]byte(s)) })
}

// MaxMetadataHashBytes is the longest template metadata hash upstream accepts.
const MaxMetadataHashBytes = 128

// MetadataHash is a template's metadata hash: 1 to 128 bytes, hex in JSON.
//
// Upstream: crates/template_lib_types/src/template_metadata_hash.rs#TemplateMetadataHash
type MetadataHash []byte

// String returns lower-case hex.
func (h MetadataHash) String() string { return hex.EncodeToString(h) }

// MarshalText returns String's form.
func (h MetadataHash) MarshalText() ([]byte, error) { return []byte(h.String()), nil }

// UnmarshalText parses 2 to 256 hex digits of either case.
func (h *MetadataHash) UnmarshalText(text []byte) error {
	if len(text) == 0 || len(text)%2 != 0 || len(text) > 2*MaxMetadataHashBytes {
		return errors.New("indexer: invalid template metadata hash: want 1 to 128 hex-encoded bytes")
	}
	b, err := hex.DecodeString(string(text))
	if err != nil {
		return errors.New("indexer: invalid template metadata hash: not hex")
	}
	*h = b
	return nil
}

// UnmarshalJSON decodes a JSON string with UnmarshalText, refusing null.
func (h *MetadataHash) UnmarshalJSON(data []byte) error {
	return unmarshalJSONText(data, "template metadata hash", func(s string) error { return h.UnmarshalText([]byte(s)) })
}

// The substate id kinds, by their upstream address prefix
// (crates/template_lib_types/src/address_prefixes.rs).
var (
	hexSubstatePrefixes   = []string{"component", "resource", "vault", "tombstone", "txreceipt", "template", "vnfp"}
	otherSubstatePrefixes = []string{"nft", "utxo", "coutput"}
)

// MaxNonFungibleIDStrBytes is the longest string non-fungible id upstream
// accepts, in bytes (NON_FUNGIBLE_ID_STR_MAX_LEN).
const MaxNonFungibleIDStrBytes = 64

// SubstateID is a substate id in its string form, for example
// "component_<64 hex>" or "nft_<resource hex>_str_<id>". Upstream's JSON form
// is that string (its Display), and it parses one with FromStr.
//
// ParseSubstateID applies upstream's FromStr rules and returns upstream's
// Display form, so that an id compares equal to the one the indexer returns:
//
//   - component, resource, vault, tombstone, txreceipt, template and vnfp:
//     the prefix, "_" and 64 hex digits of either case;
//   - nft: "nft_", 64 hex digits (the resource), "_" and the id: "uuid_"
//     and 64 hex digits, "str_" and 1 to 64 bytes of any UTF-8 (spaces,
//     underscores and control characters included), or "u32_" / "u64_" and
//     a decimal number (an optional "+" and leading zeros are accepted, as
//     Rust's integer parsing does);
//   - utxo and coutput: the prefix, "_", 64 hex digits (the resource), "_"
//     and 64 hex digits (the UTXO id or the commitment).
//
// Hex digits are lower-cased and numbers rewritten without sign or leading
// zeros; a string NFT id is kept byte for byte. Look up ids the indexer
// returns (map keys included) by the parsed form.
//
// Upstream: crates/engine_types/src/substate.rs#SubstateId
type SubstateID string

// ParseSubstateID parses and canonicalises a substate id.
func ParseSubstateID(s string) (SubstateID, error) {
	prefix, rest, ok := strings.Cut(s, "_")
	if !ok {
		return "", errors.New("indexer: invalid substate id: no prefix")
	}
	for _, p := range hexSubstatePrefixes {
		if prefix == p {
			b, ok := parseHex32(rest)
			if !ok {
				return "", fmt.Errorf("indexer: invalid substate id: want %s_ followed by 64 hex digits", p)
			}
			return SubstateID(p + "_" + hex.EncodeToString(b[:])), nil
		}
	}
	switch prefix {
	case "nft":
		v, ok := parseNFTAddress(rest)
		if !ok {
			return "", errors.New("indexer: invalid substate id: want nft_<64 hex>_ and uuid_<64 hex>, str_<1 to 64 bytes>, u32_<number> or u64_<number>")
		}
		return SubstateID("nft_" + v), nil
	case "utxo", "coutput":
		res, id, ok := strings.Cut(rest, "_")
		rb, ok1 := parseHex32(res)
		ib, ok2 := parseHex32(id)
		if !ok || !ok1 || !ok2 {
			return "", fmt.Errorf("indexer: invalid substate id: want %s_<64 hex>_<64 hex>", prefix)
		}
		return SubstateID(prefix + "_" + hex.EncodeToString(rb[:]) + "_" + hex.EncodeToString(ib[:])), nil
	}
	return "", errors.New("indexer: invalid substate id: unknown prefix")
}

// parseNFTAddress parses what follows "nft_" as upstream's
// NonFungibleAddress::from_str does, returning its Display form.
func parseNFTAddress(s string) (string, bool) {
	res, id, ok := strings.Cut(s, "_")
	if !ok {
		return "", false
	}
	rb, ok := parseHex32(res)
	if !ok {
		return "", false
	}
	typ, v, ok := strings.Cut(id, "_")
	if !ok {
		return "", false
	}
	switch typ {
	case "uuid":
		b, ok := parseHex32(v)
		if !ok {
			return "", false
		}
		v = hex.EncodeToString(b[:])
	case "str":
		// Upstream validate_nft_id_str: 1 to 64 bytes. A Rust str is always
		// UTF-8, so an id that is not cannot come from upstream.
		if len(v) == 0 || len(v) > MaxNonFungibleIDStrBytes || !utf8.ValidString(v) {
			return "", false
		}
	case "u32", "u64":
		bits := 32
		if typ == "u64" {
			bits = 64
		}
		n, ok := parseRustUint(v, bits)
		if !ok {
			return "", false
		}
		v = strconv.FormatUint(n, 10)
	default:
		return "", false
	}
	return hex.EncodeToString(rb[:]) + "_" + typ + "_" + v, true
}

// parseRustUint parses an unsigned integer as Rust's from_str does: an
// optional "+", then one or more ASCII digits, fitting in bits.
func parseRustUint(s string, bits int) (uint64, bool) {
	s = strings.TrimPrefix(s, "+")
	if !isASCIIDigits(s) {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, bits)
	return n, err == nil
}

// TombstoneSubstateID returns the substate id of the tombstone that records
// the claim of the burnt output with commitment: "tombstone_" and the
// commitment's 64 lower-case hex digits (upstream
// ClaimedOutputTombstoneAddress::from_commitment).
func TombstoneSubstateID(commitment [32]byte) SubstateID {
	return SubstateID("tombstone_" + hex.EncodeToString(commitment[:]))
}

// Kind returns the id's prefix, such as "component" or "nft".
func (id SubstateID) Kind() string {
	prefix, _, _ := strings.Cut(string(id), "_")
	return prefix
}

// String returns the id.
func (id SubstateID) String() string { return string(id) }

// MarshalText returns the id, after checking it with ParseSubstateID.
func (id SubstateID) MarshalText() ([]byte, error) {
	v, err := ParseSubstateID(string(id))
	if err != nil {
		return nil, err
	}
	return []byte(v), nil
}

// UnmarshalText parses text with ParseSubstateID.
func (id *SubstateID) UnmarshalText(text []byte) error {
	v, err := ParseSubstateID(string(text))
	if err != nil {
		return err
	}
	*id = v
	return nil
}

// UnmarshalJSON decodes a JSON string with ParseSubstateID, refusing null.
func (id *SubstateID) UnmarshalJSON(data []byte) error {
	return unmarshalJSONText(data, "substate id", func(s string) error { return id.UnmarshalText([]byte(s)) })
}

// MaxShard is the highest shard number (upstream Shard::max, NumPreshards::P256).
const MaxShard = 256

// ShardGroup is an inclusive range of shards. Upstream refuses a group unless
// start <= end_inclusive <= 256, and so does decoding here.
//
// Upstream: crates/common_types/src/shard_group.rs#ShardGroup
type ShardGroup struct {
	Start        uint32 `json:"start"`
	EndInclusive uint32 `json:"end_inclusive"`
}

// Valid reports whether start <= end_inclusive <= 256.
func (g ShardGroup) Valid() bool { return g.Start <= g.EndInclusive && g.EndInclusive <= MaxShard }

// Contains reports whether shard is in the group.
func (g ShardGroup) Contains(shard uint32) bool { return shard >= g.Start && shard <= g.EndInclusive }

// String returns "start-end_inclusive".
func (g ShardGroup) String() string {
	return strconv.FormatUint(uint64(g.Start), 10) + "-" + strconv.FormatUint(uint64(g.EndInclusive), 10)
}

// UnmarshalJSON decodes {"start":n,"end_inclusive":m} and checks the bounds.
func (g *ShardGroup) UnmarshalJSON(data []byte) error {
	type plain ShardGroup
	var v plain
	if err := decodeStrict(data, &v); err != nil {
		return fmt.Errorf("shard group: %w", err)
	}
	if !ShardGroup(v).Valid() {
		return fmt.Errorf("shard group %s: want start <= end_inclusive <= %d", ShardGroup(v), MaxShard)
	}
	*g = ShardGroup(v)
	return nil
}

// NumPreshards is the number of shards a network is split into, as the
// upstream variant name ("P1" ... "P256").
//
// Upstream: crates/common_types/src/num_preshards.rs#NumPreshards
type NumPreshards string

// The NumPreshards variants.
const (
	P1   NumPreshards = "P1"
	P2   NumPreshards = "P2"
	P4   NumPreshards = "P4"
	P8   NumPreshards = "P8"
	P16  NumPreshards = "P16"
	P32  NumPreshards = "P32"
	P64  NumPreshards = "P64"
	P128 NumPreshards = "P128"
	P256 NumPreshards = "P256"
)

// Shards returns the number of shards, or 0 for an unknown value.
func (n NumPreshards) Shards() uint32 {
	switch n {
	case P1, P2, P4, P8, P16, P32, P64, P128, P256:
		v, _ := strconv.ParseUint(string(n[1:]), 10, 32)
		return uint32(v)
	}
	return 0
}

// UnmarshalJSON accepts only the known variants.
func (n *NumPreshards) UnmarshalJSON(data []byte) error {
	return unmarshalJSONText(data, "num_preshards", func(s string) error {
		if NumPreshards(s).Shards() == 0 {
			return fmt.Errorf("indexer: unknown num_preshards %q", truncate(s))
		}
		*n = NumPreshards(s)
		return nil
	})
}

// FinalizeOutcome is how a finalized transaction was committed.
//
// Upstream: crates/engine_types/src/transaction_receipt.rs#FinalizeOutcome
type FinalizeOutcome string

// The FinalizeOutcome variants.
const (
	// OutcomeCommit: the whole transaction was committed.
	OutcomeCommit FinalizeOutcome = "Commit"
	// OutcomeFeeIntentCommit: only the fee intent was committed; the main
	// intent was rejected. The fee intent may hold more than the fee: the
	// wallet puts a whole merged stealth transfer there, payments included
	// (see TransactionFinalized), so this does not prove that a payment was
	// not made.
	OutcomeFeeIntentCommit FinalizeOutcome = "FeeIntentCommit"
)

// UnmarshalJSON accepts only the known variants: an outcome is never guessed.
func (o *FinalizeOutcome) UnmarshalJSON(data []byte) error {
	return unmarshalJSONText(data, "finalize outcome", func(s string) error {
		switch FinalizeOutcome(s) {
		case OutcomeCommit, OutcomeFeeIntentCommit:
			*o = FinalizeOutcome(s)
			return nil
		}
		return fmt.Errorf("indexer: unknown finalize outcome %q", truncate(s))
	})
}

// AbortReason is why consensus aborted a transaction. Values this library
// does not know are kept as received.
//
// Upstream: crates/engine_types/src/commit_result.rs#AbortReason
type AbortReason string

// The AbortReason variants.
const (
	AbortForeignPledgeInputConflict     AbortReason = "ForeignPledgeInputConflict"
	AbortLockInputsFailed               AbortReason = "LockInputsFailed"
	AbortLockOutputsFailed              AbortReason = "LockOutputsFailed"
	AbortLockInputsOutputsFailed        AbortReason = "LockInputsOutputsFailed"
	AbortExecutionFailure               AbortReason = "ExecutionFailure"
	AbortOneOrMoreInputsNotFound        AbortReason = "OneOrMoreInputsNotFound"
	AbortInsufficientFeesPaid           AbortReason = "InsufficientFeesPaid"
	AbortFeePaymentInMainIntent         AbortReason = "FeePaymentInMainIntent"
	AbortEpochExpired                   AbortReason = "EpochExpired"
	AbortValidityWindowTooLong          AbortReason = "ValidityWindowTooLong"
	AbortInputPledgeTooLarge            AbortReason = "InputPledgeTooLarge"
	AbortGovernanceCallAfterPinnedEpoch AbortReason = "GovernanceCallAfterPinnedEpoch"
	AbortInputLoadTooLarge              AbortReason = "InputLoadTooLarge"
)

type decisionKind uint8

const (
	decisionNone decisionKind = iota
	decisionCommit
	decisionAbort
)

// Decision is consensus' final decision on a transaction: "Commit", or
// {"Abort": <AbortReason>} in JSON. The zero Decision is neither a commit nor
// an abort.
//
// Commit is not proof that the transaction did what it asked. Upstream
// decides Commit for TransactionResult::Accept and for
// TransactionResult::AcceptFeeRejectRest alike (decision.rs, From<&
// TransactionResult>): in the second, the main intent was rejected and only
// the fee intent was committed. That is the fee, and whatever else the fee
// intent held: a merged stealth transfer's payments sit there, so a
// fee-intent commit does not prove that a payment was not made either (see
// TransactionFinalized). The outcome is in the execution
// result's finalize.result (Accept against AcceptFeeRejectRest), in the
// receipt, or in TransactionResultSummary.Outcome (OutcomeCommit against
// OutcomeFeeIntentCommit). Upstream's own SDK reads it from the execution
// result and treats a Commit without one as unknown
// (crates/ootle_sdk_core/src/result.rs).
//
// Abort is not final until the network's epoch is more than 3 epochs past
// the transaction's max_epoch: an aborted transaction that is resubmitted is
// sequenced again and may commit (see TransactionFinalized).
//
// Upstream: crates/consensus_types/src/decision.rs#Decision
type Decision struct {
	kind   decisionKind
	reason AbortReason
}

// CommitDecision returns a Commit decision.
func CommitDecision() Decision { return Decision{kind: decisionCommit} }

// AbortDecision returns an Abort decision with reason.
func AbortDecision(reason AbortReason) Decision { return Decision{kind: decisionAbort, reason: reason} }

// IsCommit reports whether the decision is Commit: the transaction was
// committed, either whole or as a fee-intent commit whose main intent was
// rejected (the fee intent may hold the payment: see TransactionFinalized).
// It does not say which; see Decision.
func (d Decision) IsCommit() bool { return d.kind == decisionCommit }

// IsAbort reports whether the decision is Abort.
func (d Decision) IsAbort() bool { return d.kind == decisionAbort }

// AbortReason returns the reason of an Abort decision, and "" otherwise.
func (d Decision) AbortReason() AbortReason { return d.reason }

// String returns "Commit", "Abort(<reason>)" or "invalid".
func (d Decision) String() string {
	switch d.kind {
	case decisionCommit:
		return "Commit"
	case decisionAbort:
		return "Abort(" + string(d.reason) + ")"
	}
	return "invalid"
}

// MarshalJSON writes upstream's form.
func (d Decision) MarshalJSON() ([]byte, error) {
	switch d.kind {
	case decisionCommit:
		return []byte(`"Commit"`), nil
	case decisionAbort:
		return json.Marshal(map[string]AbortReason{"Abort": d.reason})
	}
	return nil, errors.New("indexer: cannot marshal an invalid decision")
}

// UnmarshalJSON reads "Commit" or {"Abort":"<reason>"}; anything else is an
// error.
func (d *Decision) UnmarshalJSON(data []byte) error {
	if s, err := jsonString(data); err == nil {
		if s != "Commit" {
			return fmt.Errorf("indexer: unknown decision %q", truncate(s))
		}
		*d = CommitDecision()
		return nil
	}
	var v struct {
		Abort AbortReason `json:"Abort"`
	}
	if err := decodeWith(data, &v, true); err != nil {
		return fmt.Errorf("indexer: decision: want \"Commit\" or {\"Abort\":reason}: %w", err)
	}
	if v.Abort == "" {
		return errors.New("indexer: decision: empty abort reason")
	}
	*d = AbortDecision(v.Abort)
	return nil
}

// DateTime is upstream's time::PrimitiveDateTime: a date and time without a
// zone, "YYYY-MM-DD HH:MM:SS.f" in JSON with 1 to 9 fractional digits. The
// indexer writes UTC wall-clock times, so Time returns it in UTC.
type DateTime time.Time

// Time returns the value as a UTC time.Time.
func (t DateTime) Time() time.Time { return time.Time(t) }

// String returns upstream's form.
func (t DateTime) String() string {
	tt := time.Time(t).UTC()
	y := tt.Year()
	sign := ""
	if y < 0 {
		sign = "-"
		y = -y
	}
	frac := fmt.Sprintf("%09d", tt.Nanosecond())
	frac = strings.TrimRight(frac, "0")
	if frac == "" {
		frac = "0"
	}
	return fmt.Sprintf("%s%04d-%02d-%02d %02d:%02d:%02d.%s", sign, y, tt.Month(), tt.Day(), tt.Hour(), tt.Minute(), tt.Second(), frac)
}

// MarshalText returns String's form.
func (t DateTime) MarshalText() ([]byte, error) { return []byte(t.String()), nil }

// UnmarshalText parses "YYYY-MM-DD HH:MM:SS.f" (an optional "-" before the
// year, 1 to 9 fractional digits) and checks every field's range.
func (t *DateTime) UnmarshalText(text []byte) error {
	v, err := parseDateTime(string(text))
	if err != nil {
		return err
	}
	*t = DateTime(v)
	return nil
}

// UnmarshalJSON decodes a JSON string with UnmarshalText, refusing null.
func (t *DateTime) UnmarshalJSON(data []byte) error {
	return unmarshalJSONText(data, "date-time", func(s string) error { return t.UnmarshalText([]byte(s)) })
}

func parseDateTime(s string) (time.Time, error) {
	bad := fmt.Errorf("indexer: invalid date-time %q: want \"YYYY-MM-DD HH:MM:SS.f\"", truncate(s))
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	// YYYY-MM-DD HH:MM:SS.f
	if len(s) < 21 || s[4] != '-' || s[7] != '-' || s[10] != ' ' || s[13] != ':' || s[16] != ':' || s[19] != '.' {
		return time.Time{}, bad
	}
	frac := s[20:]
	if len(frac) < 1 || len(frac) > 9 || !isASCIIDigits(frac) {
		return time.Time{}, bad
	}
	num := func(part string) (int, bool) {
		if !isASCIIDigits(part) {
			return 0, false
		}
		n, err := strconv.Atoi(part)
		return n, err == nil
	}
	year, ok1 := num(s[0:4])
	month, ok2 := num(s[5:7])
	day, ok3 := num(s[8:10])
	hour, ok4 := num(s[11:13])
	minute, ok5 := num(s[14:16])
	sec, ok6 := num(s[17:19])
	nanos, ok7 := num(frac + strings.Repeat("0", 9-len(frac)))
	if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6 && ok7) {
		return time.Time{}, bad
	}
	if neg {
		year = -year
	}
	v := time.Date(year, time.Month(month), day, hour, minute, sec, nanos, time.UTC)
	if v.Year() != year || int(v.Month()) != month || v.Day() != day || v.Hour() != hour || v.Minute() != minute || v.Second() != sec {
		return time.Time{}, bad
	}
	return v, nil
}

// Duration is upstream's std::time::Duration: {"secs":u64,"nanos":u32}. As
// upstream does, decoding carries nanos of a second or more into secs.
type Duration struct {
	Secs  uint64 `json:"secs"`
	Nanos uint32 `json:"nanos"`
}

// Std returns the duration as a time.Duration, saturating at the largest one.
func (d Duration) Std() time.Duration {
	s := clampSeconds(d.Secs)
	if s > time.Duration(1<<63-1)-time.Duration(d.Nanos) {
		return time.Duration(1<<63 - 1)
	}
	return s + time.Duration(d.Nanos)
}

// UnmarshalJSON decodes {"secs":n,"nanos":m}.
func (d *Duration) UnmarshalJSON(data []byte) error {
	type plain Duration
	var v plain
	if err := decodeStrict(data, &v); err != nil {
		return fmt.Errorf("duration: %w", err)
	}
	if v.Nanos >= 1e9 {
		carry := uint64(v.Nanos / 1e9)
		if v.Secs > ^uint64(0)-carry {
			return errors.New("duration: overflow")
		}
		v.Secs += carry
		v.Nanos %= 1e9
	}
	*d = Duration(v)
	return nil
}

func truncate(s string) string {
	if len(s) > 64 {
		return s[:64] + "..."
	}
	return s
}
