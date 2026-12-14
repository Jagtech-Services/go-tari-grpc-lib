package indexer

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// Health is the answer of GET /health. Upstream builds it with json!, not a
// Rust type; the drift test checks its keys against handlers/misc.rs.
type Health struct {
	// Status is "ok" or "error".
	Status         string `json:"status"`
	CurrentEpoch   uint64 `json:"current_epoch"`
	EpochManagerOK bool   `json:"epoch_manager_ok"`
	NetworkOK      bool   `json:"network_ok"`
	DBOK           bool   `json:"db_ok"`
	Version        string `json:"version"`
}

// Healthy reports whether every component is up, as upstream decides it.
func (h *Health) Healthy() bool {
	return h.Status == "ok" && h.EpochManagerOK && h.NetworkOK && h.DBOK
}

// GetIdentityResponse is the answer of GET /identity.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetIdentityResponse
type GetIdentityResponse struct {
	PeerID          string    `json:"peer_id"`
	PublicKey       PublicKey `json:"public_key"`
	PublicAddresses []string  `json:"public_addresses"`
}

// GetIndexerInfoResponse is the answer of GET /info: this indexer's own
// configuration, as far as it affects what its API returns. Two indexers on
// the same network can disagree on every field.
//
// Decoding checks that NetworkByte is Network's byte.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetIndexerInfoResponse
type GetIndexerInfoResponse struct {
	Version     string        `json:"version"`
	Network     ootle.Network `json:"network"`
	NetworkByte uint8         `json:"network_byte"`
	SidechainID *PublicKey    `json:"sidechain_id"`
	// CurrentEpoch is the indexer's current epoch.
	CurrentEpoch                      uint64  `json:"current_epoch"`
	TransactionRetentionEpochs        *uint64 `json:"transaction_retention_epochs"`
	TransactionReceiptRetentionEpochs *uint64 `json:"transaction_receipt_retention_epochs"`
	EventRetentionEpochs              *uint64 `json:"event_retention_epochs"`
	IndexGossipedTransactions         bool    `json:"index_gossiped_transactions"`
	// VerifySubstateProofs reports whether the indexer checks substates
	// against committee proofs. Without it, Verified is never true and
	// include_proof requests are refused.
	VerifySubstateProofs         bool                `json:"verify_substate_proofs"`
	SubstateCacheMaxServeLagSecs uint64              `json:"substate_cache_max_serve_lag_secs"`
	IndexesAllEvents             bool                `json:"indexes_all_events"`
	UtxoTombstoneRetentionEpochs *uint64             `json:"utxo_tombstone_retention_epochs"`
	UtxoTombstoneHorizons        []ShardStateVersion `json:"utxo_tombstone_horizons"`
}

func (r *GetIndexerInfoResponse) validate() error {
	return checkNetworkByte(r.Network, r.NetworkByte)
}

// CheckNetwork returns an error wrapping ErrNetworkMismatch unless the
// indexer serves want.
func (r *GetIndexerInfoResponse) CheckNetwork(want ootle.Network) error {
	if err := checkNetworkByte(r.Network, r.NetworkByte); err != nil {
		return err
	}
	if r.Network != want {
		return fmt.Errorf("%w: indexer serves %s, want %s", ErrNetworkMismatch, r.Network, want)
	}
	return nil
}

// CheckCompatible returns an error wrapping ErrIncompatibleVersion unless the
// indexer's Version has the major and minor version of
// ootle.UpstreamVersion, the release whose wire formats this package mirrors:
// the indexer's 0.x minor releases change them, and any patch release of the
// same minor release passes (see ootle.CheckVersion). The indexer reports
// its version without a leading v ("0.57.0"), so compare with this rather
// than with ootle.UpstreamVersion ("v0.57.0") directly. VerifyNetwork does
// not call it.
func (r *GetIndexerInfoResponse) CheckCompatible() error {
	if err := ootle.CheckVersion(r.Version); err != nil {
		return fmt.Errorf("%w: indexer reports %w", ErrIncompatibleVersion, err)
	}
	return nil
}

func checkNetworkByte(n ootle.Network, b uint8) error {
	if n.Byte() != b {
		return fmt.Errorf("%w: network %s but network_byte 0x%02x", ErrNetworkMismatch, n, b)
	}
	return nil
}

// GetNetworkInfoResponse is the answer of GET /network. Decoding checks that
// NetworkByte is Network's byte.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetNetworkInfoResponse
type GetNetworkInfoResponse struct {
	Network     ootle.Network `json:"network"`
	NetworkByte uint8         `json:"network_byte"`
	Epoch       uint64        `json:"epoch"`
}

func (r *GetNetworkInfoResponse) validate() error {
	return checkNetworkByte(r.Network, r.NetworkByte)
}

// GetEpochManagerStatsResponse is the answer of GET /epoch-manager/stats.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetEpochManagerStatsResponse
type GetEpochManagerStatsResponse struct {
	CurrentEpoch   uint64  `json:"current_epoch"`
	ConsensusEpoch *uint64 `json:"consensus_epoch"`
	// CurrentBlockHeight is the last scanned layer-1 block height; upstream
	// sends 0 when it has none.
	CurrentBlockHeight uint64 `json:"current_block_height"`
	CurrentBlockHash   Hash32 `json:"current_block_hash"`
}

// GetNetworkEconomicsResponse is the answer of GET /network/economics.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetNetworkEconomicsResponse
type GetNetworkEconomicsResponse struct {
	CurrentEpoch            uint64              `json:"current_epoch"`
	TotalClaimed            ootle.Amount        `json:"total_claimed"`
	TotalExhaustBurned      ootle.Amount        `json:"total_exhaust_burned"`
	FeeVolume               ootle.Amount        `json:"fee_volume"`
	ReceiptExhaustBurned    ootle.Amount        `json:"receipt_exhaust_burned"`
	TotalSupply             ootle.Amount        `json:"total_supply"`
	ValidatorClaimableFees  ootle.Amount        `json:"validator_claimable_fees" serde:"default"`
	TransactionReceiptCount uint64              `json:"transaction_receipt_count"`
	TargetBurnRateBps       uint16              `json:"target_burn_rate_bps"`
	ScheduledBurnRates      []ScheduledBurnRate `json:"scheduled_burn_rates" serde:"default"`
	BurnRateRetiredFrom     *uint64             `json:"burn_rate_retired_from"`
}

// ScheduledBurnRate is a burn rate taking effect at an epoch.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ScheduledBurnRate
type ScheduledBurnRate struct {
	ActivationEpoch uint64 `json:"activation_epoch"`
	RateBps         uint16 `json:"rate_bps"`
}

// GetConnectionsResponse is the answer of GET /network/connections.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetConnectionsResponse
type GetConnectionsResponse struct {
	Connections []Connection `json:"connections"`
}

// Connection is a peer connection.
//
// Upstream: clients/tari_indexer_client/src/types.rs#Connection
type Connection struct {
	ConnectionID string              `json:"connection_id"`
	PeerID       string              `json:"peer_id"`
	Direction    ConnectionDirection `json:"direction"`
	Age          Duration            `json:"age"`
	PingLatency  *Duration           `json:"ping_latency"`
	UserAgent    *string             `json:"user_agent"`
}

// ConnectionDirection is who dialled a connection.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ConnectionDirection
type ConnectionDirection string

// The ConnectionDirection variants.
const (
	Inbound  ConnectionDirection = "Inbound"
	Outbound ConnectionDirection = "Outbound"
)

// ListValidatorsRequest is the query of GET /validators.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListValidatorsRequest
type ListValidatorsRequest struct {
	// Epoch defaults to the current epoch; a future epoch is refused.
	Epoch *uint64 `json:"epoch"`
}

// ListValidatorsResponse is the answer of GET /validators.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListValidatorsResponse
type ListValidatorsResponse struct {
	Epoch      uint64          `json:"epoch"`
	Validators []ValidatorInfo `json:"validators"`
}

// ValidatorInfo is a registered validator.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ValidatorInfo
type ValidatorInfo struct {
	PublicKey         PublicKey  `json:"public_key"`
	PeerID            string     `json:"peer_id"`
	ShardGroup        ShardGroup `json:"shard_group"`
	StartEpoch        uint64     `json:"start_epoch"`
	EndEpoch          *uint64    `json:"end_epoch"`
	FeeClaimPublicKey PublicKey  `json:"fee_claim_public_key"`
	VotePower         uint64     `json:"vote_power"`
}

// GetNetworkSyncStateResponse is the answer of GET /network/stats.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetNetworkSyncStateResponse
type GetNetworkSyncStateResponse struct {
	NetworkDesc        NetworkDescription     `json:"network_desc"`
	SyncProgress       *SyncProgress          `json:"sync_progress"`
	Validators         []ValidatorStatus      `json:"validators" serde:"default"`
	ShardGroups        []ShardGroupSyncStatus `json:"shard_groups" serde:"default"`
	Shards             []ShardSyncStatus      `json:"shards" serde:"default"`
	ActivityBucketSecs uint64                 `json:"activity_bucket_secs" serde:"default"`
}

// NetworkDescription describes the network's shard groups at an epoch.
//
// Upstream: clients/tari_indexer_client/src/types.rs#NetworkDescription
type NetworkDescription struct {
	Epoch        uint64              `json:"epoch"`
	ShardGroups  []ShardGroupMembers `json:"shard_groups"`
	NumPreshards NumPreshards        `json:"num_preshards"`
}

// ShardGroupMembers is upstream's (ShardGroup, u32) tuple: a shard group and
// its number of committee members.
type ShardGroupMembers struct {
	ShardGroup ShardGroup
	Members    uint32
}

// UnmarshalJSON reads [shard_group, members].
func (m *ShardGroupMembers) UnmarshalJSON(data []byte) error {
	var v ShardGroupMembers
	if err := decodeTuple(data, &v.ShardGroup, &v.Members); err != nil {
		return fmt.Errorf("shard group members: %w", err)
	}
	*m = v
	return nil
}

// MarshalJSON writes [shard_group, members].
func (m ShardGroupMembers) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{m.ShardGroup, m.Members})
}

// SyncProgress is how far the indexer's state sync has got.
//
// Upstream: clients/tari_indexer_client/src/types.rs#SyncProgress
type SyncProgress struct {
	LastEpoch          uint64                   `json:"last_epoch"`
	CheckpointProgress []ShardGroupEpoch        `json:"checkpoint_progress"`
	LastStateVersions  []ShardStateVersionEpoch `json:"last_state_versions"`
}

// ShardGroupEpoch is upstream's (ShardGroup, Epoch) tuple.
type ShardGroupEpoch struct {
	ShardGroup ShardGroup
	Epoch      uint64
}

// UnmarshalJSON reads [shard_group, epoch].
func (s *ShardGroupEpoch) UnmarshalJSON(data []byte) error {
	var v ShardGroupEpoch
	if err := decodeTuple(data, &v.ShardGroup, &v.Epoch); err != nil {
		return fmt.Errorf("shard group epoch: %w", err)
	}
	*s = v
	return nil
}

// MarshalJSON writes [shard_group, epoch].
func (s ShardGroupEpoch) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{s.ShardGroup, s.Epoch})
}

// ShardStateVersionEpoch is upstream's (Shard, (StateVersion, Epoch)) tuple.
type ShardStateVersionEpoch struct {
	Shard        uint32
	StateVersion uint64
	Epoch        uint64
}

// UnmarshalJSON reads [shard, [state_version, epoch]].
func (s *ShardStateVersionEpoch) UnmarshalJSON(data []byte) error {
	var (
		v     ShardStateVersionEpoch
		inner json.RawMessage
	)
	if err := decodeTuple(data, &v.Shard, &inner); err != nil {
		return fmt.Errorf("shard state version: %w", err)
	}
	if err := decodeTuple(inner, &v.StateVersion, &v.Epoch); err != nil {
		return fmt.Errorf("shard state version: %w", err)
	}
	*s = v
	return nil
}

// MarshalJSON writes [shard, [state_version, epoch]].
func (s ShardStateVersionEpoch) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{s.Shard, []any{s.StateVersion, s.Epoch}})
}

// ValidatorStatus is the indexer's latest probe of a validator.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ValidatorStatus
type ValidatorStatus struct {
	PeerID        string                   `json:"peer_id"`
	ShardGroup    ShardGroup               `json:"shard_group"`
	ProbedAtUnixS uint64                   `json:"probed_at_unix_s"`
	ProbeError    *ValidatorProbeError     `json:"probe_error"`
	Snapshot      *ValidatorStatusSnapshot `json:"snapshot"`
}

// ValidatorProbeError is why a probe failed.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ValidatorProbeError
type ValidatorProbeError struct {
	Kind    ValidatorProbeErrorKind `json:"kind"`
	Message string                  `json:"message"`
}

// ValidatorProbeErrorKind classifies a probe failure.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ValidatorProbeErrorKind
type ValidatorProbeErrorKind string

// The ValidatorProbeErrorKind variants.
const (
	ProbeStatusUnavailable ValidatorProbeErrorKind = "StatusUnavailable"
	ProbeInvalidProof      ValidatorProbeErrorKind = "InvalidProof"
)

// ValidatorStatusSnapshot is what a validator reported about itself.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ValidatorStatusSnapshot
type ValidatorStatusSnapshot struct {
	Epoch           uint64                  `json:"epoch"`
	Height          uint64                  `json:"height"`
	State           ValidatorConsensusState `json:"state"`
	ObservedAtUnixS uint64                  `json:"observed_at_unix_s"`
}

// ValidatorConsensusState is a validator's consensus state.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ValidatorConsensusState
type ValidatorConsensusState string

// The ValidatorConsensusState variants.
const (
	ConsensusInitialising ValidatorConsensusState = "Initialising"
	ConsensusIdle         ValidatorConsensusState = "Idle"
	ConsensusCheckSync    ValidatorConsensusState = "CheckSync"
	ConsensusSyncing      ValidatorConsensusState = "Syncing"
	ConsensusPresyncing   ValidatorConsensusState = "Presyncing"
	ConsensusRunning      ValidatorConsensusState = "Running"
	ConsensusSleeping     ValidatorConsensusState = "Sleeping"
	ConsensusShutdown     ValidatorConsensusState = "Shutdown"
)

// ShardGroupSyncStatus is the sync state of one shard group.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ShardGroupSyncStatus
type ShardGroupSyncStatus struct {
	ShardGroup      ShardGroup            `json:"shard_group"`
	Phase           ShardGroupSyncPhase   `json:"phase"`
	PhaseSinceUnixS uint64                `json:"phase_since_unix_s"`
	StreamPeer      *string               `json:"stream_peer"`
	Blames          []SyncBlame           `json:"blames"`
	ExcludedPeers   []string              `json:"excluded_peers"`
	Tip             *SyncObservedTip      `json:"tip"`
	LastCheckpoint  *SyncStoredCheckpoint `json:"last_checkpoint"`
	Activity        []SyncActivityBucket  `json:"activity"`
}

// ShardGroupSyncPhaseKind names a ShardGroupSyncPhase variant (its "kind").
type ShardGroupSyncPhaseKind string

// The ShardGroupSyncPhase variants.
const (
	PhaseStarting           ShardGroupSyncPhaseKind = "Starting"
	PhaseSyncingCheckpoints ShardGroupSyncPhaseKind = "SyncingCheckpoints"
	PhaseSnapshotting       ShardGroupSyncPhaseKind = "Snapshotting"
	PhaseStreaming          ShardGroupSyncPhaseKind = "Streaming"
	PhasePaused             ShardGroupSyncPhaseKind = "Paused"
	PhaseHalted             ShardGroupSyncPhaseKind = "Halted"
)

// ShardGroupSyncPhase is a shard group's sync phase, internally tagged by
// "kind" in JSON. Only the fields of its Kind are meaningful. A kind this
// library does not know is kept, with its JSON in Raw.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ShardGroupSyncPhase
type ShardGroupSyncPhase struct {
	Kind ShardGroupSyncPhaseKind
	// Shard is the shard of a Snapshotting or Halted phase.
	Shard uint32
	// Reason and UntilUnixS describe a Paused phase.
	Reason     string
	UntilUnixS uint64
	// FromVersion is the version a Halted shard resumes from, if any.
	FromVersion *uint64
	// Raw is the JSON of a phase of unknown kind.
	Raw json.RawMessage
}

// UnmarshalJSON reads the internally tagged form.
func (p *ShardGroupSyncPhase) UnmarshalJSON(data []byte) error {
	var probe struct {
		Kind string `json:"kind"`
	}
	if err := decodeWith(data, &probe, false); err != nil {
		return fmt.Errorf("sync phase: %w", err)
	}
	out := ShardGroupSyncPhase{Kind: ShardGroupSyncPhaseKind(probe.Kind)}
	var err error
	switch out.Kind {
	case PhaseStarting, PhaseSyncingCheckpoints, PhaseStreaming:
		var v struct {
			Kind string `json:"kind"`
		}
		err = decodeStrict(data, &v)
	case PhaseSnapshotting:
		var v struct {
			Kind  string `json:"kind"`
			Shard uint32 `json:"shard"`
		}
		err = decodeStrict(data, &v)
		out.Shard = v.Shard
	case PhasePaused:
		var v struct {
			Kind       string `json:"kind"`
			Reason     string `json:"reason"`
			UntilUnixS uint64 `json:"until_unix_s"`
		}
		err = decodeStrict(data, &v)
		out.Reason, out.UntilUnixS = v.Reason, v.UntilUnixS
	case PhaseHalted:
		var v struct {
			Kind        string  `json:"kind"`
			Shard       uint32  `json:"shard"`
			FromVersion *uint64 `json:"from_version"`
		}
		err = decodeStrict(data, &v)
		out.Shard, out.FromVersion = v.Shard, v.FromVersion
	default:
		if probe.Kind == "" {
			return errors.New("sync phase: empty kind")
		}
		out.Raw = append(json.RawMessage(nil), data...)
	}
	if err != nil {
		return fmt.Errorf("sync phase %s: %w", out.Kind, err)
	}
	*p = out
	return nil
}

// MarshalJSON writes the internally tagged form.
func (p ShardGroupSyncPhase) MarshalJSON() ([]byte, error) {
	switch p.Kind {
	case PhaseStarting, PhaseSyncingCheckpoints, PhaseStreaming:
		return json.Marshal(map[string]any{"kind": p.Kind})
	case PhaseSnapshotting:
		return json.Marshal(map[string]any{"kind": p.Kind, "shard": p.Shard})
	case PhasePaused:
		return json.Marshal(map[string]any{"kind": p.Kind, "reason": p.Reason, "until_unix_s": p.UntilUnixS})
	case PhaseHalted:
		return json.Marshal(map[string]any{"kind": p.Kind, "shard": p.Shard, "from_version": p.FromVersion})
	}
	if len(p.Raw) > 0 {
		return p.Raw, nil
	}
	return nil, fmt.Errorf("indexer: cannot marshal sync phase of kind %q", p.Kind)
}

// SyncBlame records peers blamed for a sync failure.
//
// Upstream: clients/tari_indexer_client/src/types.rs#SyncBlame
type SyncBlame struct {
	PeerIDs []string `json:"peer_ids"`
	Epoch   uint64   `json:"epoch"`
	AtUnixS uint64   `json:"at_unix_s"`
	Details string   `json:"details"`
}

// SyncObservedTip is the highest block seen for a shard group.
//
// Upstream: clients/tari_indexer_client/src/types.rs#SyncObservedTip
type SyncObservedTip struct {
	Epoch           uint64 `json:"epoch"`
	Height          uint64 `json:"height"`
	ObservedAtUnixS uint64 `json:"observed_at_unix_s"`
}

// SyncStoredCheckpoint is the last checkpoint stored for a shard group.
//
// Upstream: clients/tari_indexer_client/src/types.rs#SyncStoredCheckpoint
type SyncStoredCheckpoint struct {
	Epoch         uint64 `json:"epoch"`
	StoredAtUnixS uint64 `json:"stored_at_unix_s"`
}

// SyncActivityBucket counts sync activity over one bucket of time.
//
// Upstream: clients/tari_indexer_client/src/types.rs#SyncActivityBucket
type SyncActivityBucket struct {
	StartUnixS   uint64 `json:"start_unix_s"`
	Versions     uint64 `json:"versions"`
	Transactions uint64 `json:"transactions"`
}

// ShardSyncStatus is the sync state of one shard.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ShardSyncStatus
type ShardSyncStatus struct {
	Shard               uint32                 `json:"shard"`
	State               ShardSyncState         `json:"state"`
	Verified            *ShardVersionAt        `json:"verified"`
	Staged              *ShardVersionAt        `json:"staged"`
	TipLeaf             *ShardObservedLeaf     `json:"tip_leaf"`
	Level               *ShardLevel            `json:"level"`
	LastPromotedAtUnixS *uint64                `json:"last_promoted_at_unix_s"`
	VersionsLastMinute  uint64                 `json:"versions_last_minute"`
	LastMismatch        *ShardMismatch         `json:"last_mismatch"`
	Snapshot            *ShardSnapshotProgress `json:"snapshot"`
}

// ShardSyncState is a shard's sync state.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ShardSyncState
type ShardSyncState string

// The ShardSyncState variants.
const (
	ShardWaiting      ShardSyncState = "Waiting"
	ShardSnapshotting ShardSyncState = "Snapshotting"
	ShardCatchingUp   ShardSyncState = "CatchingUp"
	ShardFollowing    ShardSyncState = "Following"
	ShardHalted       ShardSyncState = "Halted"
)

// ShardVersionAt is a shard's state version at an epoch.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ShardVersionAt
type ShardVersionAt struct {
	StateVersion uint64 `json:"state_version"`
	Epoch        uint64 `json:"epoch"`
}

// ShardObservedLeaf is the highest state version seen for a shard.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ShardObservedLeaf
type ShardObservedLeaf struct {
	StateVersion    uint64 `json:"state_version"`
	ObservedAtUnixS uint64 `json:"observed_at_unix_s"`
}

// ShardLevel is a shard's confirmed level.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ShardLevel
type ShardLevel struct {
	StateVersion     uint64 `json:"state_version"`
	ConfirmedSecsAgo uint64 `json:"confirmed_secs_ago"`
}

// ShardMismatch records a state mismatch found for a shard.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ShardMismatch
type ShardMismatch struct {
	AtUnixS uint64 `json:"at_unix_s"`
	Details string `json:"details"`
}

// ShardSnapshotProgress is a shard snapshot's progress.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ShardSnapshotProgress
type ShardSnapshotProgress struct {
	StateVersion   uint64  `json:"state_version"`
	Substates      uint64  `json:"substates"`
	Fraction       float64 `json:"fraction"`
	StartedAtUnixS uint64  `json:"started_at_unix_s"`
}
