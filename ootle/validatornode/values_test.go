package validatornode

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"
)

func TestDecision(t *testing.T) {
	tests := []struct {
		json    string
		want    Decision
		str     string
		isKnown bool
	}{
		{`"Commit"`, Decision{Kind: DecisionCommit}, "Commit", true},
		{`{"Abort":"LockInputsFailed"}`, Decision{Kind: DecisionAbort, AbortReason: AbortLockInputsFailed}, "Abort(LockInputsFailed)", true},
		{`{"Abort":"NewReason"}`, Decision{Kind: DecisionAbort, AbortReason: "NewReason"}, "Abort(NewReason)", false},
	}
	for _, tt := range tests {
		var d Decision
		if err := json.Unmarshal([]byte(tt.json), &d); err != nil || d != tt.want {
			t.Errorf("unmarshal %s = %+v, %v", tt.json, d, err)
			continue
		}
		if d.String() != tt.str {
			t.Errorf("String = %q, want %q", d, tt.str)
		}
		if d.IsAbort() && d.AbortReason.Known() != tt.isKnown {
			t.Errorf("%s: Known = %v", tt.json, !tt.isKnown)
		}
		if got := string(mustJSON(t, d)); got != tt.json {
			t.Errorf("marshal = %s, want %s", got, tt.json)
		}
	}
	var zero Decision
	if zero.IsCommit() || zero.IsAbort() || zero.String() != "Unknown" || zero.validate() == nil {
		t.Error("the zero Decision is a decision")
	}
	if _, err := json.Marshal(zero); err == nil {
		t.Error("marshalled a decision of unknown kind")
	}
	if _, err := json.Marshal(Decision{Kind: DecisionAbort}); err == nil {
		t.Error("marshalled an abort without a reason")
	}
}

func TestDuration(t *testing.T) {
	tests := []struct {
		d    Duration
		want time.Duration
	}{
		{Duration{}, 0},
		{Duration{Secs: 63, Nanos: 120000000}, 63120 * time.Millisecond},
		{Duration{Secs: 0, Nanos: 999999999}, 999999999},
		{Duration{Secs: math.MaxUint64, Nanos: 1}, math.MaxInt64},
		{Duration{Secs: math.MaxInt64 / uint64(time.Second), Nanos: 999999999}, math.MaxInt64},
	}
	for _, tt := range tests {
		if got := tt.d.Std(); got != tt.want {
			t.Errorf("%+v.Std() = %v, want %v", tt.d, got, tt.want)
		}
	}
	if got := string(mustJSON(t, Duration{Secs: 5, Nanos: 7})); got != `{"secs":5,"nanos":7}` {
		t.Errorf("marshal = %s", got)
	}
}

func TestDateTime(t *testing.T) {
	tests := []struct {
		in, out string
		want    time.Time
	}{
		{"2026-11-27 14:03:11.52", "2026-11-27 14:03:11.52", time.Date(2026, 11, 27, 14, 3, 11, 520000000, time.UTC)},
		{"2026-06-12 00:00:00.0", "2026-06-12 00:00:00.0", time.Date(2026, 6, 12, 0, 0, 0, 0, time.UTC)},
		{"2026-06-12 00:00:00.000000001", "2026-06-12 00:00:00.000000001", time.Date(2026, 6, 12, 0, 0, 0, 1, time.UTC)},
		{"2026-06-12 00:00:00.500", "2026-06-12 00:00:00.5", time.Date(2026, 6, 12, 0, 0, 0, 500000000, time.UTC)},
	}
	for _, tt := range tests {
		var d DateTime
		if err := json.Unmarshal([]byte(`"`+tt.in+`"`), &d); err != nil {
			t.Errorf("unmarshal %q: %v", tt.in, err)
			continue
		}
		if !d.Time().Equal(tt.want) || d.Time().Location() != time.UTC || d.IsZero() {
			t.Errorf("%q = %v", tt.in, d.Time())
		}
		if got := string(mustJSON(t, d)); got != `"`+tt.out+`"` {
			t.Errorf("marshal = %s, want %q", got, tt.out)
		}
	}
	east := time.FixedZone("east", 3*3600)
	if got := NewDateTime(time.Date(2026, 1, 1, 3, 0, 0, 0, east)).String(); got != "2026-01-01 00:00:00.0" {
		t.Errorf("NewDateTime in another zone = %s", got)
	}
	var d DateTime
	for _, bad := range []string{`null`, `""`, `"2026-11-27T14:03:11.52Z"`, `"2026-11-27 14:03:11.52 UTC"`, `"2026-02-30 00:00:00.0"`, `"26-11-27 14:03:11.5"`} {
		if err := json.Unmarshal([]byte(bad), &d); !errors.Is(err, ErrInvalidValue) {
			t.Errorf("unmarshal %s: %v", bad, err)
		}
	}
}

func TestEnumerations(t *testing.T) {
	for n, want := range map[NumPreshards]uint32{P1: 1, P2: 2, P4: 4, P8: 8, P16: 16, P32: 32, P64: 64, P128: 128, P256: 256, "P3": 0, "P512": 0, "256": 0, "": 0} {
		if got := n.Shards(); got != want {
			t.Errorf("%q.Shards() = %d, want %d", n, got, want)
		}
		if (n.validate() == nil) != (want != 0) {
			t.Errorf("%q.validate() = %v", n, n.validate())
		}
	}
	if P256.Shards() != MaxShard {
		t.Errorf("MaxShard %d is not the shard count of P256", MaxShard)
	}
	for _, s := range []ConsensusState{ConsensusInitialising, ConsensusIdle, ConsensusCheckSync, ConsensusSyncing, ConsensusPresyncing, ConsensusRunning, ConsensusSleeping, ConsensusShutdown} {
		if !s.Known() || s.IsRunning() != (s == ConsensusRunning) {
			t.Errorf("%s: Known %v, IsRunning %v", s, s.Known(), s.IsRunning())
		}
	}
	if ConsensusState("running").Known() || ConsensusState("running").IsRunning() {
		t.Error("state names are case-sensitive")
	}
	if AbortReason("").Known() || !AbortInputLoadTooLarge.Known() {
		t.Error("AbortReason.Known")
	}
	if !(ShardGroup{Start: 1, EndInclusive: 64}).Contains(64) || (ShardGroup{Start: 1, EndInclusive: 64}).Contains(0) {
		t.Error("ShardGroup.Contains")
	}
	for _, v := range []interface{ validate() error }{SubstateStatus("up"), ConnectionDirection(""), DiagnosticLevel("Info")} {
		if !errors.Is(v.validate(), ErrInvalidValue) {
			t.Errorf("%#v is valid", v)
		}
	}
}

func TestSubstateValueKind(t *testing.T) {
	tests := []struct {
		value string
		want  SubstateValueKind
	}{
		{`{"Component":{"a":1}}`, ValueComponent},
		{` {"ConfidentialOutput":{}} `, ValueConfidentialOutput},
		{`{"Something":null}`, "Something"},
		{`{}`, ""},
		{`{"A":1,"B":2}`, ""},
		{`[]`, ""},
		{`"Component"`, ""},
		{``, ""},
	}
	for _, tt := range tests {
		r := GetSubstateResponse{Value: json.RawMessage(tt.value), Status: SubstateUp}
		if got := r.ValueKind(); got != tt.want {
			t.Errorf("ValueKind(%s) = %q, want %q", tt.value, got, tt.want)
		}
	}
}
