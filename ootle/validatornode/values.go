package validatornode

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"time"
)

// SubstateStatus is the state of a substate version on the node, as
// get_substate reports it.
//
// Upstream: clients/validator_node_client/src/types.rs#SubstateStatus
type SubstateStatus string

// The substate states.
const (
	// SubstateUp: the version exists and is current.
	SubstateUp SubstateStatus = "Up"
	// SubstateDown: the version existed and was consumed (destroyed). The
	// node reports it from the record's destroyed marker, whether or not it
	// still holds the value.
	SubstateDown SubstateStatus = "Down"
	// SubstateDoesNotExist: the node has no record of the version. Only
	// meaningful from a node of the committee that holds the substate.
	SubstateDoesNotExist SubstateStatus = "DoesNotExist"
)

func (s SubstateStatus) validate() error {
	switch s {
	case SubstateUp, SubstateDown, SubstateDoesNotExist:
		return nil
	}
	return invalid("unknown substate status %q", truncate(string(s)))
}

// ConnectionDirection says which side opened a peer connection.
//
// Upstream: clients/validator_node_client/src/types.rs#ConnectionDirection
type ConnectionDirection string

// The connection directions.
const (
	Inbound  ConnectionDirection = "Inbound"
	Outbound ConnectionDirection = "Outbound"
)

func (d ConnectionDirection) validate() error {
	switch d {
	case Inbound, Outbound:
		return nil
	}
	return invalid("unknown connection direction %q", truncate(string(d)))
}

// ConsensusState is the state of the node's consensus state machine. The node
// reports it as free text (get_consensus_status), which at v0.57.0 is always
// one of the constants below; Known reports whether it is.
//
// Upstream: crates/consensus/src/hotstuff/state_machine/state.rs#ConsensusCurrentState
type ConsensusState string

// The consensus states.
const (
	ConsensusInitialising ConsensusState = "Initialising"
	ConsensusIdle         ConsensusState = "Idle"
	ConsensusCheckSync    ConsensusState = "CheckSync"
	ConsensusSyncing      ConsensusState = "Syncing"
	// ConsensusPresyncing: syncing the state of a committee the node joins at
	// a later epoch, outside consensus.
	ConsensusPresyncing ConsensusState = "Presyncing"
	ConsensusRunning    ConsensusState = "Running"
	ConsensusSleeping   ConsensusState = "Sleeping"
	ConsensusShutdown   ConsensusState = "Shutdown"
)

// Known reports whether s is one of the states this package knows.
func (s ConsensusState) Known() bool {
	switch s {
	case ConsensusInitialising, ConsensusIdle, ConsensusCheckSync, ConsensusSyncing,
		ConsensusPresyncing, ConsensusRunning, ConsensusSleeping, ConsensusShutdown:
		return true
	}
	return false
}

// IsRunning reports whether consensus is running: the only state in which
// the node takes part in its committee's consensus (and answers get_tx_pool).
func (s ConsensusState) IsRunning() bool { return s == ConsensusRunning }

// ConnectionStatus is the node's connectivity as get_comms_stats reports it:
// Online when it has at least one connected peer. Upstream it is free text,
// set by the handler.
type ConnectionStatus string

// The connection statuses the v0.57.0 handler sets.
const (
	ConnectionOnline  ConnectionStatus = "Online"
	ConnectionOffline ConnectionStatus = "Offline"
)

// DiagnosticLevel is the severity of a diagnostic event.
//
// Upstream: crates/common_types/src/diagnostics.rs#DiagnosticLevel
type DiagnosticLevel string

// The diagnostic levels, lowest first.
const (
	DiagnosticInfo  DiagnosticLevel = "info"
	DiagnosticWarn  DiagnosticLevel = "warn"
	DiagnosticError DiagnosticLevel = "error"
)

func (l DiagnosticLevel) validate() error {
	switch l {
	case DiagnosticInfo, DiagnosticWarn, DiagnosticError:
		return nil
	}
	return invalid("unknown diagnostic level %q", truncate(string(l)))
}

// Ordering is the sort order of a block page (GetBlocksRequest).
//
// Upstream: crates/storage/src/state_store/mod.rs#Ordering
type Ordering string

// The orderings.
const (
	Ascending  Ordering = "Ascending"
	Descending Ordering = "Descending"
)

// LayerOneTransactionParams selects the layer-one transaction
// prepare_layer_one_transaction writes.
//
// Upstream: clients/validator_node_client/src/types.rs#LayerOneTransactionParams
type LayerOneTransactionParams string

// The layer-one transactions a node can prepare.
const (
	// LayerOneRegistration: register this node as a validator.
	LayerOneRegistration LayerOneTransactionParams = "Registration"
	// LayerOneExit: deregister this node.
	LayerOneExit LayerOneTransactionParams = "Exit"
)

// NumPreshards is the number of shards the shard space is split into,
// written as its variant name ("P256"), not as a number.
//
// Upstream: crates/common_types/src/num_preshards.rs#NumPreshards
type NumPreshards string

// The preshard counts.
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

// MaxShard is the highest shard number (upstream Shard::max(), the shard
// count of NumPreshards::MAX). Shard 0 is the global shard.
const MaxShard = 256

// Shards returns the number of shards, or 0 for an unknown value.
func (n NumPreshards) Shards() uint32 {
	switch n {
	case P1, P2, P4, P8, P16, P32, P64, P128, P256:
		v, _ := strconv.ParseUint(string(n[1:]), 10, 32)
		return uint32(v)
	}
	return 0
}

func (n NumPreshards) validate() error {
	if n.Shards() == 0 {
		return invalid("unknown preshard count %q", truncate(string(n)))
	}
	return nil
}

// AbortReason is why a transaction was aborted. Decoding accepts a reason
// this package does not know (it is still an abort); Known reports whether
// it is one of the constants.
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

// Known reports whether r is one of the reasons this package knows.
func (r AbortReason) Known() bool {
	switch r {
	case AbortForeignPledgeInputConflict, AbortLockInputsFailed, AbortLockOutputsFailed,
		AbortLockInputsOutputsFailed, AbortExecutionFailure, AbortOneOrMoreInputsNotFound,
		AbortInsufficientFeesPaid, AbortFeePaymentInMainIntent, AbortEpochExpired,
		AbortValidityWindowTooLong, AbortInputPledgeTooLarge, AbortGovernanceCallAfterPinnedEpoch,
		AbortInputLoadTooLarge:
		return true
	}
	return false
}

// DecisionKind is the outcome a Decision records.
type DecisionKind int

// The decision kinds. The zero value is not a decision, so a Decision that was
// never decoded is never read as a commit.
const (
	DecisionUnknown DecisionKind = iota
	DecisionCommit
	DecisionAbort
)

// String returns "Commit", "Abort" or "Unknown".
func (k DecisionKind) String() string {
	switch k {
	case DecisionCommit:
		return "Commit"
	case DecisionAbort:
		return "Abort"
	}
	return "Unknown"
}

// Decision is a consensus decision on a transaction: "Commit" or
// {"Abort":"<reason>"} in JSON.
//
// Upstream: crates/consensus_types/src/decision.rs#Decision
type Decision struct {
	Kind DecisionKind
	// AbortReason is set for DecisionAbort.
	AbortReason AbortReason
}

// IsCommit reports whether d is a commit decision. Upstream decides Commit
// both for a transaction accepted in full and for one of which only the fee
// intent was accepted (the fee was charged, the main intent rejected), so a
// commit does not mean the main intent took effect; see
// GetTransactionResultResponse.Outcome and OutcomeOnlyFeeAccepted.
func (d Decision) IsCommit() bool { return d.Kind == DecisionCommit }

// IsAbort reports whether d is an abort decision.
func (d Decision) IsAbort() bool { return d.Kind == DecisionAbort }

// String returns "Commit" or "Abort(<reason>)".
func (d Decision) String() string {
	if d.Kind == DecisionAbort {
		return "Abort(" + string(d.AbortReason) + ")"
	}
	return d.Kind.String()
}

// MarshalJSON writes the upstream form. A Decision of DecisionUnknown kind is
// an error.
func (d Decision) MarshalJSON() ([]byte, error) {
	switch d.Kind {
	case DecisionCommit:
		return []byte(`"Commit"`), nil
	case DecisionAbort:
		if d.AbortReason == "" {
			return nil, invalid("abort decision without a reason")
		}
		return json.Marshal(map[string]AbortReason{"Abort": d.AbortReason})
	}
	return nil, invalid("decision of unknown kind")
}

// UnmarshalJSON reads "Commit" or {"Abort":"<reason>"} and nothing else
// (null, other variants and other forms serde would accept but no node writes
// are refused). An abort reason this package does not know is kept.
func (d *Decision) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		s, err := jsonString(b, "decision")
		if err != nil {
			return err
		}
		if s != "Commit" {
			return invalid("unknown decision %q", truncate(s))
		}
		*d = Decision{Kind: DecisionCommit}
		return nil
	}
	var m map[string]json.RawMessage
	if len(b) == 0 || b[0] != '{' || json.Unmarshal(b, &m) != nil || len(m) != 1 {
		return invalid("decision is neither \"Commit\" nor {\"Abort\":<reason>}")
	}
	raw, ok := m["Abort"]
	if !ok {
		return invalid("decision is neither \"Commit\" nor {\"Abort\":<reason>}")
	}
	reason, err := jsonString(raw, "abort reason")
	if err != nil {
		return err
	}
	if reason == "" {
		return invalid("empty abort reason")
	}
	*d = Decision{Kind: DecisionAbort, AbortReason: AbortReason(reason)}
	return nil
}

func (d Decision) validate() error {
	if d.Kind != DecisionCommit && d.Kind != DecisionAbort {
		return invalid("decision of unknown kind")
	}
	return nil
}

// Duration is a std::time::Duration as serde writes it:
// {"secs":<u64>,"nanos":<u32>}.
type Duration struct {
	Secs  uint64 `json:"secs"`
	Nanos uint32 `json:"nanos"`
}

// Std returns d as a time.Duration, saturating at the largest one.
func (d Duration) Std() time.Duration {
	const maxSecs = math.MaxInt64 / int64(time.Second)
	if d.Secs > uint64(maxSecs) {
		return math.MaxInt64
	}
	total := time.Duration(d.Secs) * time.Second
	rest := time.Duration(d.Nanos)
	if total > math.MaxInt64-rest {
		return math.MaxInt64
	}
	return total + rest
}

// DateTime is a UTC date and time without a zone, as the node writes a
// time::PrimitiveDateTime: "2026-11-27 14:03:11.52" (a space between date and
// time, 1 to 9 fractional digits, always at least one).
type DateTime struct{ t time.Time }

// NewDateTime returns t as a DateTime, in UTC.
func NewDateTime(t time.Time) DateTime { return DateTime{t: t.UTC()} }

// Time returns the instant, in UTC.
func (d DateTime) Time() time.Time { return d.t }

// IsZero reports whether d was never set.
func (d DateTime) IsZero() bool { return d.t.IsZero() }

// String returns the upstream form.
func (d DateTime) String() string {
	s := d.t.UTC().Format("2006-01-02 15:04:05.999999999")
	if len(s) == len("2006-01-02 15:04:05") {
		s += ".0"
	}
	return s
}

// MarshalJSON writes the upstream form.
func (d DateTime) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

var dateTimeRE = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{1,9}$`)

// UnmarshalJSON reads the upstream form only, refusing null.
func (d *DateTime) UnmarshalJSON(b []byte) error {
	s, err := jsonString(b, "date-time")
	if err != nil {
		return err
	}
	if !dateTimeRE.MatchString(s) {
		return invalid("date-time %q is not YYYY-MM-DD HH:MM:SS.f", truncate(s))
	}
	t, err := time.Parse("2006-01-02 15:04:05.999999999", s)
	if err != nil {
		return invalid("date-time %q is not a valid date and time", truncate(s))
	}
	d.t = t.UTC()
	return nil
}
