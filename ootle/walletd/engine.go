package walletd

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/jsonstream"
)

// This file holds the engine types the transaction methods return: execution
// and finalize results, fee receipts and reject reasons. They are typed as far
// as deciding a transaction's outcome needs; deeper engine values (substate
// diffs, events, logs, substate values, access rules) stay raw JSON.

// isJSONKind reports whether data, after leading space, starts with open ('{'
// for an object, '[' for an array).
func isJSONKind(data []byte, open byte) bool {
	data = bytes.TrimSpace(data)
	return len(data) > 0 && data[0] == open
}

// Hash32 is a 32-byte hash as the engine writes it: 64 hex characters with no
// prefix. A transaction's FinalizeResult.TransactionHash and a template address
// are Hash32 values. JSON decoding refuses null; use *Hash32 for an optional
// value.
//
// Upstream: crates/template_lib_types/src/hash.rs#Hash32
type Hash32 [32]byte

// ParseHash32 parses 64 hex characters (either case).
func ParseHash32(s string) (Hash32, error) {
	b, ok := parseHex32(s)
	if !ok {
		return Hash32{}, fmt.Errorf("%w: hash", ErrInvalidHex)
	}
	return Hash32(b), nil
}

// String returns the hash as 64 lowercase hex characters.
func (h Hash32) String() string { return hex.EncodeToString(h[:]) }

// MarshalText returns String.
func (h Hash32) MarshalText() ([]byte, error) { return []byte(h.String()), nil }

// UnmarshalText parses 64 hex characters.
func (h *Hash32) UnmarshalText(text []byte) error {
	v, err := ParseHash32(string(text))
	if err != nil {
		return err
	}
	*h = v
	return nil
}

// UnmarshalJSON decodes a JSON string with UnmarshalText, refusing null.
func (h *Hash32) UnmarshalJSON(data []byte) error {
	s, err := jsonString("hash", data)
	if err != nil {
		return err
	}
	return h.UnmarshalText([]byte(s))
}

// Sr25519Signature is a 64-byte signature as the daemon writes it: 128 hex
// characters. It is not checked to be a valid signature. JSON decoding refuses
// null.
//
// Upstream: crates/template_lib_types/src/crypto/sr25519.rs#Sr25519SignatureBytes
type Sr25519Signature [64]byte

// ParseSr25519Signature parses 128 hex characters (either case).
func ParseSr25519Signature(s string) (Sr25519Signature, error) {
	var out Sr25519Signature
	if len(s) != 128 {
		return out, fmt.Errorf("%w: signature must be 128 hex characters", ErrInvalidHex)
	}
	if _, err := hex.Decode(out[:], []byte(s)); err != nil {
		return Sr25519Signature{}, fmt.Errorf("%w: signature", ErrInvalidHex)
	}
	return out, nil
}

// String returns the signature as 128 lowercase hex characters.
func (s Sr25519Signature) String() string { return hex.EncodeToString(s[:]) }

// MarshalText returns String.
func (s Sr25519Signature) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// UnmarshalText parses 128 hex characters.
func (s *Sr25519Signature) UnmarshalText(text []byte) error {
	v, err := ParseSr25519Signature(string(text))
	if err != nil {
		return err
	}
	*s = v
	return nil
}

// UnmarshalJSON decodes a JSON string with UnmarshalText, refusing null.
func (s *Sr25519Signature) UnmarshalJSON(data []byte) error {
	str, err := jsonString("signature", data)
	if err != nil {
		return err
	}
	return s.UnmarshalText([]byte(str))
}

// Duration is a Rust std::time::Duration as serde writes it:
// {"secs": ..., "nanos": ...}.
type Duration struct {
	Secs  uint64 `json:"secs"`
	Nanos uint32 `json:"nanos"`
}

// UnmarshalJSON decodes the duration, requiring both members.
func (d *Duration) UnmarshalJSON(data []byte) error {
	type plain Duration
	return decodeRequired("Duration", data, (*plain)(d), "secs", "nanos")
}

// Std returns d as a time.Duration, saturating at the largest one.
func (d Duration) Std() time.Duration {
	const maxSecs = uint64(1<<63-1) / uint64(time.Second)
	if d.Secs > maxSecs {
		return time.Duration(1<<63 - 1)
	}
	total := time.Duration(d.Secs) * time.Second
	if total > time.Duration(1<<63-1)-time.Duration(d.Nanos) {
		return time.Duration(1<<63 - 1)
	}
	return total + time.Duration(d.Nanos)
}

// FeeSource is a kind of cost a transaction's fee pays for, the key of a
// FeeBreakdown. A source this package does not know is kept as the daemon
// wrote it.
//
// Upstream: crates/engine_types/src/fees/mod.rs#FeeSource
type FeeSource string

// The fee sources.
const (
	FeeInitial           FeeSource = "Initial"
	FeeRuntimeCall       FeeSource = "RuntimeCall"
	FeeStorage           FeeSource = "Storage"
	FeeTransactionWeight FeeSource = "TransactionWeight"
	FeeTemplateLoad      FeeSource = "TemplateLoad"
	FeeSubstateCreate    FeeSource = "SubstateCreate"
	FeeWasmExecution     FeeSource = "WasmExecution"
	FeeTemplatePublish   FeeSource = "TemplatePublish"
	FeeNativeExecution   FeeSource = "NativeExecution"
	FeeInputLoad         FeeSource = "InputLoad"
	FeeInputFanout       FeeSource = "InputFanout"
)

// feeSourceOrder is the order of the fee sources upstream (their enum
// discriminants), which is the order upstream writes a breakdown's rows in.
var feeSourceOrder = []FeeSource{
	FeeInitial, FeeRuntimeCall, FeeStorage, FeeTransactionWeight, FeeTemplateLoad, FeeSubstateCreate,
	FeeWasmExecution, FeeTemplatePublish, FeeNativeExecution, FeeInputLoad, FeeInputFanout,
}

// FeeBreakdown is what a transaction was charged for, by source. Sources with
// nothing charged are usually absent.
//
// Upstream: crates/engine_types/src/fees/mod.rs#FeeBreakdown
type FeeBreakdown struct {
	Breakdown map[FeeSource]uint64 `json:"breakdown"`
}

// MarshalJSON writes the rows in upstream's order: known sources in their
// enum order, then any others sorted by name.
func (b FeeBreakdown) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(`{"breakdown":{`)
	n := 0
	write := func(src FeeSource, amount uint64) {
		if n > 0 {
			buf.WriteByte(',')
		}
		n++
		key, _ := json.Marshal(string(src))
		buf.Write(key)
		buf.WriteByte(':')
		buf.WriteString(strconv.FormatUint(amount, 10))
	}
	known := map[FeeSource]bool{}
	for _, src := range feeSourceOrder {
		known[src] = true
		if amount, ok := b.Breakdown[src]; ok {
			write(src, amount)
		}
	}
	var others []string
	for src := range b.Breakdown {
		if !known[src] {
			others = append(others, string(src))
		}
	}
	sort.Strings(others)
	for _, src := range others {
		write(FeeSource(src), b.Breakdown[FeeSource(src)])
	}
	buf.WriteString("}}")
	return buf.Bytes(), nil
}

// UnmarshalJSON decodes the breakdown, requiring breakdown and refusing a
// source that appears twice, as upstream does.
func (b *FeeBreakdown) UnmarshalJSON(data []byte) error {
	var members map[string]json.RawMessage
	if err := decodeRequired("FeeBreakdown", data, &members, "breakdown"); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(members["breakdown"]))
	if err := jsonstream.ExpectDelim(dec, '{'); err != nil {
		return fmt.Errorf("walletd: FeeBreakdown: breakdown: %w", trimPrefix(err))
	}
	out := map[FeeSource]uint64{}
	for dec.More() {
		key, err := jsonstream.ObjectKey(dec)
		if err != nil {
			return fmt.Errorf("walletd: FeeBreakdown: %w", trimPrefix(err))
		}
		if _, dup := out[FeeSource(key)]; dup {
			return fmt.Errorf("walletd: FeeBreakdown: source %q appears twice", key)
		}
		var amount uint64
		if err := dec.Decode(&amount); err != nil {
			return fmt.Errorf("walletd: FeeBreakdown: %s: %w", key, trimPrefix(err))
		}
		out[FeeSource(key)] = amount
	}
	b.Breakdown = out
	return nil
}

// FeeReceipt is how a transaction's fee was settled.
//
// Upstream: crates/engine_types/src/fees/mod.rs#FeeReceipt
type FeeReceipt struct {
	// TotalFeePayment is what the fee instructions put up (at most the
	// transaction's max_fee).
	TotalFeePayment uint64 `json:"total_fee_payment"`
	// TotalFeesPaid is the fee taken after refunds: the fee the transaction
	// paid, which the wallet records as its final_fee.
	TotalFeesPaid uint64 `json:"total_fees_paid"`
	// TotalFeeOvercharge is overpayment that could not be refunded (a fee
	// paid purely from a stealth reveal).
	TotalFeeOvercharge uint64 `json:"total_fee_overcharge"`
	// CostBreakdown is what was charged, by source.
	CostBreakdown FeeBreakdown `json:"cost_breakdown"`
	// ExhaustBurn is the share of TotalFeesPaid that is burned.
	ExhaustBurn uint64 `json:"exhaust_burn"`
}

// UnmarshalJSON decodes the receipt, requiring every member.
func (r *FeeReceipt) UnmarshalJSON(data []byte) error {
	type plain FeeReceipt
	return decodeRequired("FeeReceipt", data, (*plain)(r), "total_fee_payment", "total_fees_paid",
		"total_fee_overcharge", "cost_breakdown", "exhaust_burn")
}

// ExecutionFailureCode is the class of an execution failure, coarse enough to
// act on (retry, raise the fee, fix the call, ...). A code this package does
// not know is kept as the daemon wrote it.
//
// Upstream: crates/engine_types/src/commit_result.rs#ExecutionFailureCode
type ExecutionFailureCode string

// The execution failure codes.
const (
	// FailureTemplateError: the template returned an error, panicked or
	// trapped; a retry fails the same way.
	FailureTemplateError ExecutionFailureCode = "TemplateError"
	// FailureAccessDenied: an access rule, owner rule or auth hook refused.
	FailureAccessDenied ExecutionFailureCode = "AccessDenied"
	// FailureAssertionFailed: a transaction assertion did not hold.
	FailureAssertionFailed ExecutionFailureCode = "AssertionFailed"
	// FailureInsufficientFunds: a vault or bucket did not hold enough.
	FailureInsufficientFunds ExecutionFailureCode = "InsufficientFunds"
	// FailureOutOfCompute: execution ran past what the fee paid for.
	FailureOutOfCompute ExecutionFailureCode = "OutOfCompute"
	// FailureLimitExceeded: a fixed engine limit was reached.
	FailureLimitExceeded ExecutionFailureCode = "LimitExceeded"
	// FailureInvalidArgument: the call was malformed.
	FailureInvalidArgument ExecutionFailureCode = "InvalidArgument"
	// FailureNotFound: something the transaction names did not exist.
	FailureNotFound ExecutionFailureCode = "NotFound"
	// FailureDanglingResources: buckets, proofs or other values were left
	// unaccounted for.
	FailureDanglingResources ExecutionFailureCode = "DanglingResources"
	// FailureResourceRestricted: the resource refused (a frozen vault, ...).
	FailureResourceRestricted ExecutionFailureCode = "ResourceRestricted"
	// FailureInvalidProof: a cryptographic proof or spend script failed.
	FailureInvalidProof ExecutionFailureCode = "InvalidProof"
	// FailureEngineInvariant: an engine bug.
	FailureEngineInvariant ExecutionFailureCode = "EngineInvariant"
	// FailureNotYetValid: depends on chain state not yet available; the same
	// transaction can succeed later.
	FailureNotYetValid ExecutionFailureCode = "NotYetValid"
	// FailureConflict: creates a substate that already exists; it can never
	// succeed.
	FailureConflict ExecutionFailureCode = "Conflict"
	// FailureUnclassified: no code assigned; read the message.
	FailureUnclassified ExecutionFailureCode = "Unclassified"
)

// AbortReason is why consensus aborted a transaction. A reason this package
// does not know is kept as the daemon wrote it.
//
// Upstream: crates/engine_types/src/commit_result.rs#AbortReason
type AbortReason string

// The abort reasons.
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

// RejectReasonKind names a RejectReason variant.
type RejectReasonKind string

// The reject reason variants.
const (
	RejectExecutionFailure                RejectReasonKind = "ExecutionFailure"
	RejectSubstateNotFound                RejectReasonKind = "SubstateNotFound"
	RejectFailedToLockInputs              RejectReasonKind = "FailedToLockInputs"
	RejectFailedToLockOutputs             RejectReasonKind = "FailedToLockOutputs"
	RejectForeignPledgeInputConflict      RejectReasonKind = "ForeignPledgeInputConflict"
	RejectForeignShardGroupDecidedToAbort RejectReasonKind = "ForeignShardGroupDecidedToAbort"
	RejectInsufficientFeesPaid            RejectReasonKind = "InsufficientFeesPaid"
	RejectFeePaymentInMainIntent          RejectReasonKind = "FeePaymentInMainIntent"
	RejectAbort                           RejectReasonKind = "Abort"
)

// rejectReasonTextVariants are the variants whose body is one string.
var rejectReasonTextVariants = map[RejectReasonKind]string{
	RejectSubstateNotFound:     "Substates not found: ",
	RejectFailedToLockInputs:   "Failed to lock inputs: ",
	RejectFailedToLockOutputs:  "Failed to lock outputs: ",
	RejectInsufficientFeesPaid: "Insufficient fees paid: ",
}

// RejectReason is why the network rejected a transaction, or its main
// instructions. Its JSON form is serde's externally tagged enum, for example
// {"ExecutionFailure":{"code":"InsufficientFunds","message":"..."}} or
// "FeePaymentInMainIntent". A variant this package does not know decodes with
// its name as Kind and no other field set; the reason text is then only in Raw.
//
// Upstream: crates/engine_types/src/commit_result.rs#RejectReason
type RejectReason struct {
	Kind RejectReasonKind
	// Code is an ExecutionFailure's code.
	Code ExecutionFailureCode
	// Message is an ExecutionFailure's message, or the text of
	// SubstateNotFound, FailedToLockInputs, FailedToLockOutputs and
	// InsufficientFeesPaid. It is engine (or template) text, not a stable
	// contract.
	Message string
	// StartShard and EndShard are a ForeignShardGroupDecidedToAbort's shard
	// range.
	StartShard, EndShard uint32
	// AbortReason is the reason of a ForeignShardGroupDecidedToAbort or an
	// Abort.
	AbortReason AbortReason
	// Raw is the JSON the reason was decoded from; MarshalJSON writes it
	// back unchanged when it is set.
	Raw json.RawMessage
}

// String returns upstream's description of the reason (its Display form).
func (r RejectReason) String() string {
	switch r.Kind {
	case RejectExecutionFailure:
		return fmt.Sprintf("Execution failure (%s): %s", r.Code, r.Message)
	case RejectForeignPledgeInputConflict:
		return "Transaction conflicts with an existing foreign pledge"
	case RejectForeignShardGroupDecidedToAbort:
		return fmt.Sprintf("Foreign shard group (%d-%d) decided to abort: %s", r.StartShard, r.EndShard, r.AbortReason)
	case RejectFeePaymentInMainIntent:
		return "Fee payment found in main intent instead of fee intent"
	case RejectAbort:
		return fmt.Sprintf("Abnormal abort: %s", r.AbortReason)
	}
	if prefix, ok := rejectReasonTextVariants[r.Kind]; ok {
		return prefix + r.Message
	}
	return string(r.Kind)
}

// UnmarshalJSON decodes the externally tagged form. A known variant with a
// malformed body is an error; an unknown variant is kept by name.
func (r *RejectReason) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	raw := append(json.RawMessage(nil), data...)
	if len(data) > 0 && data[0] == '"' {
		name, err := jsonString("reject reason", data)
		if err != nil {
			return err
		}
		kind := RejectReasonKind(name)
		switch kind {
		case RejectForeignPledgeInputConflict, RejectFeePaymentInMainIntent:
		case RejectExecutionFailure, RejectForeignShardGroupDecidedToAbort, RejectAbort:
			return fmt.Errorf("walletd: reject reason %s has no body", name)
		default:
			if _, ok := rejectReasonTextVariants[kind]; ok || name == "" {
				return fmt.Errorf("walletd: reject reason %q has no body", name)
			}
		}
		*r = RejectReason{Kind: kind, Raw: raw}
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || len(obj) != 1 {
		return errors.New("walletd: reject reason must be a variant name or a one-member object")
	}
	for name, body := range obj {
		v := RejectReason{Kind: RejectReasonKind(name), Raw: raw}
		switch v.Kind {
		case RejectExecutionFailure:
			var b struct {
				Code    ExecutionFailureCode `json:"code"`
				Message string               `json:"message"`
			}
			if err := decodeRequired("reject reason ExecutionFailure", body, &b, "code", "message"); err != nil {
				return err
			}
			v.Code, v.Message = b.Code, b.Message
		case RejectForeignShardGroupDecidedToAbort:
			var b struct {
				StartShard  uint32      `json:"start_shard"`
				EndShard    uint32      `json:"end_shard"`
				AbortReason AbortReason `json:"abort_reason"`
			}
			if err := decodeRequired("reject reason ForeignShardGroupDecidedToAbort", body, &b,
				"start_shard", "end_shard", "abort_reason"); err != nil {
				return err
			}
			v.StartShard, v.EndShard, v.AbortReason = b.StartShard, b.EndShard, b.AbortReason
		case RejectAbort:
			var b struct {
				Reason AbortReason `json:"reason"`
			}
			if err := decodeRequired("reject reason Abort", body, &b, "reason"); err != nil {
				return err
			}
			v.AbortReason = b.Reason
		case RejectForeignPledgeInputConflict, RejectFeePaymentInMainIntent:
			return fmt.Errorf("walletd: reject reason %s is a unit variant, not an object", name)
		default:
			if _, ok := rejectReasonTextVariants[v.Kind]; ok {
				msg, err := jsonString("reject reason "+name, body)
				if err != nil {
					return err
				}
				v.Message = msg
			} else if name == "" {
				return errors.New("walletd: reject reason has an empty variant name")
			}
		}
		*r = v
	}
	return nil
}

// MarshalJSON writes Raw when it is set, and otherwise the externally tagged
// form of the known variant Kind names.
func (r RejectReason) MarshalJSON() ([]byte, error) {
	if r.Raw != nil {
		return r.Raw, nil
	}
	switch r.Kind {
	case RejectForeignPledgeInputConflict, RejectFeePaymentInMainIntent:
		return json.Marshal(string(r.Kind))
	case RejectExecutionFailure:
		return json.Marshal(map[string]any{string(r.Kind): struct {
			Code    ExecutionFailureCode `json:"code"`
			Message string               `json:"message"`
		}{r.Code, r.Message}})
	case RejectForeignShardGroupDecidedToAbort:
		return json.Marshal(map[string]any{string(r.Kind): struct {
			StartShard  uint32      `json:"start_shard"`
			EndShard    uint32      `json:"end_shard"`
			AbortReason AbortReason `json:"abort_reason"`
		}{r.StartShard, r.EndShard, r.AbortReason}})
	case RejectAbort:
		return json.Marshal(map[string]any{string(r.Kind): struct {
			Reason AbortReason `json:"reason"`
		}{r.AbortReason}})
	}
	if _, ok := rejectReasonTextVariants[r.Kind]; ok {
		return json.Marshal(map[string]string{string(r.Kind): r.Message})
	}
	return nil, fmt.Errorf("walletd: cannot encode reject reason %q without its raw JSON", r.Kind)
}

// TransactionResultKind names a TransactionResult variant.
type TransactionResultKind string

// The transaction result variants.
const (
	// ResultAccept: the whole transaction was applied.
	ResultAccept TransactionResultKind = "Accept"
	// ResultAcceptFeeRejectRest: the fee intent was applied, so the fee was
	// charged, and the main intent was rejected. The fee intent may hold
	// more than the fee: see OutcomeOnlyFeeAccepted.
	ResultAcceptFeeRejectRest TransactionResultKind = "AcceptFeeRejectRest"
	// ResultReject: nothing was applied.
	ResultReject TransactionResultKind = "Reject"
)

// TransactionResult is the engine's verdict on a transaction. Its JSON form
// is {"Accept": diff}, {"AcceptFeeRejectRest": [diff, reason]} or
// {"Reject": reason}. A variant this package does not know is an error, never
// a guess.
//
// Upstream: crates/engine_types/src/commit_result.rs#TransactionResult
type TransactionResult struct {
	Kind TransactionResultKind
	// Diff is the substate diff the result applies (upstream SubstateDiff,
	// raw JSON): the whole transaction's for Accept, the fee intent's for
	// AcceptFeeRejectRest (which may include payments: see
	// OutcomeOnlyFeeAccepted); nil for Reject.
	Diff json.RawMessage
	// Reason is why the main intent (AcceptFeeRejectRest) or the whole
	// transaction (Reject) was rejected; nil for Accept.
	Reason *RejectReason
}

// UnmarshalJSON decodes the externally tagged form, refusing an unknown
// variant and a malformed body.
func (t *TransactionResult) UnmarshalJSON(data []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || len(obj) != 1 {
		return errors.New("walletd: transaction result must be a one-member object")
	}
	for name, body := range obj {
		switch kind := TransactionResultKind(name); kind {
		case ResultAccept:
			if !isJSONKind(body, '{') {
				return errors.New("walletd: transaction result Accept: the diff is not an object")
			}
			*t = TransactionResult{Kind: kind, Diff: append(json.RawMessage(nil), bytes.TrimSpace(body)...)}
		case ResultAcceptFeeRejectRest:
			var pair []json.RawMessage
			if err := json.Unmarshal(body, &pair); err != nil || len(pair) != 2 {
				return errors.New("walletd: transaction result AcceptFeeRejectRest must be [diff, reason]")
			}
			if !isJSONKind(pair[0], '{') {
				return errors.New("walletd: transaction result AcceptFeeRejectRest: the diff is not an object")
			}
			var reason RejectReason
			if err := json.Unmarshal(pair[1], &reason); err != nil {
				return fmt.Errorf("walletd: transaction result AcceptFeeRejectRest: %w", trimPrefix(err))
			}
			*t = TransactionResult{Kind: kind, Diff: append(json.RawMessage(nil), bytes.TrimSpace(pair[0])...), Reason: &reason}
		case ResultReject:
			var reason RejectReason
			if err := json.Unmarshal(body, &reason); err != nil {
				return fmt.Errorf("walletd: transaction result Reject: %w", trimPrefix(err))
			}
			*t = TransactionResult{Kind: kind, Reason: &reason}
		default:
			return fmt.Errorf("walletd: unknown transaction result %q", name)
		}
	}
	return nil
}

// MarshalJSON writes the externally tagged form.
func (t TransactionResult) MarshalJSON() ([]byte, error) {
	switch t.Kind {
	case ResultAccept:
		if t.Diff == nil {
			return nil, errors.New("walletd: transaction result Accept has no diff")
		}
		return json.Marshal(map[string]json.RawMessage{string(t.Kind): t.Diff})
	case ResultAcceptFeeRejectRest:
		if t.Diff == nil || t.Reason == nil {
			return nil, errors.New("walletd: transaction result AcceptFeeRejectRest needs a diff and a reason")
		}
		return json.Marshal(map[string][]any{string(t.Kind): {t.Diff, t.Reason}})
	case ResultReject:
		if t.Reason == nil {
			return nil, errors.New("walletd: transaction result Reject has no reason")
		}
		return json.Marshal(map[string]*RejectReason{string(t.Kind): t.Reason})
	}
	return nil, fmt.Errorf("walletd: unknown transaction result %q", t.Kind)
}

// FinalizeResult is the finalized result of executing a transaction. Events
// and logs are raw JSON arrays (upstream Vec<Event> and Vec<LogEntry>).
//
// Upstream: crates/engine_types/src/commit_result.rs#FinalizeResult
type FinalizeResult struct {
	// TransactionHash is the id of the transaction the result belongs to.
	TransactionHash Hash32            `json:"transaction_hash"`
	Events          json.RawMessage   `json:"events"`
	Logs            json.RawMessage   `json:"logs"`
	Result          TransactionResult `json:"result"`
	FeeReceipt      FeeReceipt        `json:"fee_receipt"`
	// TotalFeesRequired is what committing the whole transaction was priced
	// at.
	TotalFeesRequired uint64 `json:"total_fees_required"`
}

// UnmarshalJSON decodes the result, requiring every member and events and
// logs to be arrays.
func (f *FinalizeResult) UnmarshalJSON(data []byte) error {
	type plain FinalizeResult
	if err := decodeRequired("FinalizeResult", data, (*plain)(f), "transaction_hash", "events", "logs", "result",
		"fee_receipt", "total_fees_required"); err != nil {
		return err
	}
	if !isJSONKind(f.Events, '[') || !isJSONKind(f.Logs, '[') {
		return errors.New("walletd: FinalizeResult: events and logs must be arrays")
	}
	return nil
}

// ExecuteResult is the result of executing a transaction, as a dry run
// returns it.
//
// Upstream: crates/engine_types/src/commit_result.rs#ExecuteResult
type ExecuteResult struct {
	Finalize      FinalizeResult `json:"finalize"`
	ExecutionTime Duration       `json:"execution_time"`
	// ExecuteEpoch is nil when consensus aborted before the transaction was
	// pinned to an epoch (and for the wallet's dry runs).
	ExecuteEpoch          *uint64 `json:"execute_epoch"`
	WasmExecutionPoints   uint64  `json:"wasm_execution_points"`
	NativeExecutionPoints uint64  `json:"native_execution_points"`
}

// UnmarshalJSON decodes the result, requiring every non-optional member.
func (e *ExecuteResult) UnmarshalJSON(data []byte) error {
	type plain ExecuteResult
	return decodeRequired("ExecuteResult", data, (*plain)(e), "finalize", "execution_time",
		"wasm_execution_points", "native_execution_points")
}

// SubstateType is the kind of a substate, named by its id's prefix.
//
// Upstream: crates/common_types/src/substate_type.rs#SubstateType
type SubstateType string

// The substate types, and the substate id prefix of each.
const (
	SubstateComponent              SubstateType = "Component"              // component_
	SubstateResource               SubstateType = "Resource"               // resource_
	SubstateVault                  SubstateType = "Vault"                  // vault_
	SubstateClaimedOutputTombstone SubstateType = "ClaimedOutputTombstone" // tombstone_
	SubstateNonFungible            SubstateType = "NonFungible"            // nft_
	SubstateTransactionReceipt     SubstateType = "TransactionReceipt"     // txreceipt_
	SubstateValidatorFeePool       SubstateType = "ValidatorFeePool"       // vnfp_
	SubstateTemplate               SubstateType = "Template"               // template_
	SubstateUtxo                   SubstateType = "Utxo"                   // utxo_
	SubstateConfidentialOutput     SubstateType = "ConfidentialOutput"     // coutput_
)

// substatePrefixes maps a substate id prefix to its type, and whether the rest
// of the id is exactly 64 hex characters.
var substatePrefixes = map[string]struct {
	typ   SubstateType
	hex32 bool
}{
	"component": {SubstateComponent, true},
	"resource":  {SubstateResource, true},
	"vault":     {SubstateVault, true},
	"tombstone": {SubstateClaimedOutputTombstone, true},
	"nft":       {SubstateNonFungible, false},
	"txreceipt": {SubstateTransactionReceipt, true},
	"vnfp":      {SubstateValidatorFeePool, true},
	"template":  {SubstateTemplate, true},
	"utxo":      {SubstateUtxo, false},
	"coutput":   {SubstateConfidentialOutput, false},
}

// SubstateID identifies a substate in its string form: a type prefix and the
// address, for example "component_<64 hex>", "vault_<64 hex>",
// "nft_<resource hex>_<id type>_<id>" or "utxo_<resource hex>_<id hex>".
// JSON decoding refuses null and the empty string but not an unknown prefix
// (Type is then ""); ParseSubstateID is strict.
//
// Upstream: crates/engine_types/src/substate.rs#SubstateId
type SubstateID string

// ErrInvalidSubstateID is wrapped into the error of ParseSubstateID.
var ErrInvalidSubstateID = errors.New("walletd: invalid substate id")

// ParseSubstateID checks that s has a known type prefix and, for the types
// whose address is a 32-byte hash, exactly 64 hex characters after it (other
// types need a non-empty remainder; the daemon checks their structure).
func ParseSubstateID(s string) (SubstateID, error) {
	prefix, rest, ok := strings.Cut(s, "_")
	p, known := substatePrefixes[prefix]
	switch {
	case !ok || !known:
		return "", fmt.Errorf("%w: no known type prefix", ErrInvalidSubstateID)
	case p.hex32:
		if _, ok := parseHex32(rest); !ok {
			return "", fmt.Errorf("%w: a %s id is %s_ and 64 hex characters", ErrInvalidSubstateID, p.typ, prefix)
		}
	case rest == "":
		return "", fmt.Errorf("%w: a %s id has nothing after %s_", ErrInvalidSubstateID, p.typ, prefix)
	}
	return SubstateID(s), nil
}

// Type returns the substate's type from its prefix, or "" for an unknown
// prefix.
func (id SubstateID) Type() SubstateType {
	prefix, _, _ := strings.Cut(string(id), "_")
	return substatePrefixes[prefix].typ
}

// UnmarshalJSON decodes a non-empty JSON string, refusing null.
func (id *SubstateID) UnmarshalJSON(data []byte) error {
	s, err := jsonString("substate id", data)
	if err != nil {
		return err
	}
	if s == "" {
		return errors.New("walletd: substate id is empty")
	}
	*id = SubstateID(s)
	return nil
}

// Substate is a versioned substate value. The value (upstream SubstateValue,
// externally tagged: {"Component": {...}}, {"Vault": {...}}, ...) is raw JSON;
// ValueType names its variant.
//
// Upstream: crates/engine_types/src/substate.rs#Substate
type Substate struct {
	Substate json.RawMessage `json:"substate"`
	Version  uint64          `json:"version"`
}

// UnmarshalJSON decodes the substate, requiring both members and the value to
// be a one-member object.
func (s *Substate) UnmarshalJSON(data []byte) error {
	type plain Substate
	if err := decodeRequired("Substate", data, (*plain)(s), "substate", "version"); err != nil {
		return err
	}
	if s.ValueType() == "" {
		return errors.New("walletd: Substate: the value must be a one-member object")
	}
	return nil
}

// ValueType returns the variant name of the substate's value ("Component",
// "Resource", "Vault", ...), or "" if it is not a one-member object.
func (s Substate) ValueType() string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(s.Substate, &obj); err != nil || len(obj) != 1 {
		return ""
	}
	for name := range obj {
		return name
	}
	return ""
}
