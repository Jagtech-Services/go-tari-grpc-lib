package validatornode

import (
	"bytes"
	"encoding/json"
)

// Wire types of the validator node's JSON-RPC methods, field for field as in
// upstream clients/validator_node_client/src/types.rs and the types it uses.
// Epochs, heights, versions and counts are uint64 (upstream u64 and usize).
// A pointer field mirrors an upstream Option: the node writes null, and it
// may be absent. Deep engine and storage values (transactions, blocks,
// substate values, executions) are passed through as json.RawMessage.

// GetIdentityResponse is the result of get_identity.
//
// Upstream: clients/validator_node_client/src/types.rs#GetIdentityResponse
type GetIdentityResponse struct {
	// PeerID is the node's libp2p peer id (base58).
	PeerID    string    `json:"peer_id"`
	PublicKey PublicKey `json:"public_key"`
	// PublicAddresses are the multiaddrs the node's swarm listens on.
	// Despite the name, they are not necessarily reachable from elsewhere.
	PublicAddresses []string `json:"public_addresses"`
	// SupportedProtocols are the stream protocols the node serves, such as
	// its RPC service, "/tari/validator/1.0.0".
	SupportedProtocols []string `json:"supported_protocols"`
	// ProtocolVersion is the protocol version of the node's swarm,
	// "/tari/<network>/<version>": see Network.
	ProtocolVersion string `json:"protocol_version"`
	// UserAgent is the node's agent version, such as "/tari/validator/0.57.0".
	UserAgent         string    `json:"user_agent"`
	FeeClaimPublicKey PublicKey `json:"fee_claim_public_key"`
}

// GetMempoolStatsResponse is the result of get_mempool_stats.
//
// Upstream: clients/validator_node_client/src/types.rs#GetMempoolStatsResponse
type GetMempoolStatsResponse struct {
	Size uint64 `json:"size"`
}

// GetEpochManagerStatsResponse is the result of get_epoch_manager_stats.
//
// Upstream: clients/validator_node_client/src/types.rs#GetEpochManagerStatsResponse
type GetEpochManagerStatsResponse struct {
	CurrentEpoch uint64 `json:"current_epoch"`
	// CurrentBlockHeight is the last base layer block height the node
	// scanned (0 before the first scan).
	CurrentBlockHeight uint64 `json:"current_block_height"`
	// CurrentBlockHash is, despite its name, the hash of the current epoch.
	CurrentBlockHash          FixedHash `json:"current_block_hash"`
	IsValid                   bool      `json:"is_valid"`
	IsInitialScanningComplete bool      `json:"is_initial_scanning_complete"`
	// StartEpoch is the epoch the node's registration became active; nil
	// when the node is not registered for the current epoch.
	StartEpoch *uint64 `json:"start_epoch"`
	// CommitteeInfo is the node's committee; nil when the node is not
	// registered (IsValid is false).
	CommitteeInfo *CommitteeInfo `json:"committee_info"`
}

func (r GetEpochManagerStatsResponse) validate() error {
	if r.IsValid != (r.CommitteeInfo != nil) {
		return invalid("is_valid disagrees with committee_info")
	}
	return nil
}

// CommitteeInfo describes a node's committee: its slice of the shard space.
//
// Upstream: crates/common_types/src/committee.rs#CommitteeInfo
type CommitteeInfo struct {
	NumShards            NumPreshards `json:"num_shards"`
	NumShardGroupMembers uint32       `json:"num_shard_group_members"`
	NumCommittees        uint32       `json:"num_committees"`
	ShardGroup           ShardGroup   `json:"shard_group"`
	Epoch                uint64       `json:"epoch"`
	TotalPower           uint64       `json:"total_power"`
}

// ShardGroup is a contiguous range of shards. Decoding checks, as upstream
// does, that Start <= EndInclusive <= MaxShard.
//
// Upstream: crates/common_types/src/shard_group.rs#ShardGroup
type ShardGroup struct {
	Start        uint32 `json:"start"`
	EndInclusive uint32 `json:"end_inclusive"`
}

func (g ShardGroup) validate() error {
	if g.Start > g.EndInclusive || g.EndInclusive > MaxShard {
		return invalid("shard group %d-%d: want start <= end_inclusive <= %d", g.Start, g.EndInclusive, MaxShard)
	}
	return nil
}

// Contains reports whether shard is in the group.
func (g ShardGroup) Contains(shard uint32) bool {
	return g.Start <= shard && shard <= g.EndInclusive
}

// GetConsensusStatusResponse is the result of get_consensus_status.
//
// Upstream: clients/validator_node_client/src/types.rs#GetConsensusStatusResponse
type GetConsensusStatusResponse struct {
	Epoch  uint64         `json:"epoch"`
	Height uint64         `json:"height"`
	State  ConsensusState `json:"state"`
	// StateVersions maps shards to their latest state tree version: the
	// global shard 0 first, then every shard of the node's shard group
	// (CommitteeInfo.ShardGroup), so for the group 1-64 it has the 65 keys
	// 0 to 64. Key 0 is not in the shard group. It is nil when the node is
	// not in a committee for the epoch (JSON null).
	StateVersions map[uint32]uint64 `json:"state_versions" vn:"optional"`
}

// GetCommsStatsResponse is the result of get_comms_stats.
//
// Upstream: clients/validator_node_client/src/types.rs#GetCommsStatsResponse
type GetCommsStatsResponse struct {
	ConnectionStatus ConnectionStatus `json:"connection_status"`
}

// GetConnectionsResponse is the result of get_connections.
//
// Upstream: clients/validator_node_client/src/types.rs#GetConnectionsResponse
type GetConnectionsResponse struct {
	Connections []Connection `json:"connections"`
}

// Connection is an active peer connection.
//
// Upstream: clients/validator_node_client/src/types.rs#Connection
type Connection struct {
	ConnectionID string `json:"connection_id"`
	PeerID       string `json:"peer_id"`
	// Address is the remote peer's multiaddr.
	Address     string              `json:"address"`
	Direction   ConnectionDirection `json:"direction"`
	Age         Duration            `json:"age"`
	PingLatency *Duration           `json:"ping_latency"`
	UserAgent   *string             `json:"user_agent"`
}

// GetShardKeyRequest is the params of get_shard_key.
//
// Upstream: clients/validator_node_client/src/types.rs#GetShardKeyRequest
type GetShardKeyRequest struct {
	Epoch uint64 `json:"epoch"`
	// PublicKey is required but ignored by the v0.57.0 handler, which
	// always answers for the node itself.
	PublicKey PublicKey `json:"public_key"`
}

// GetShardKeyResponse is the result of get_shard_key.
//
// Upstream: clients/validator_node_client/src/types.rs#GetShardKeyResponse
type GetShardKeyResponse struct {
	// ShardKey is nil when the node is not registered for the epoch.
	ShardKey *SubstateAddress `json:"shard_key"`
}

// GetCommitteeRequest is the params of get_committee.
//
// Upstream: clients/validator_node_client/src/types.rs#GetCommitteeRequest
type GetCommitteeRequest struct {
	Epoch           uint64          `json:"epoch"`
	SubstateAddress SubstateAddress `json:"substate_address"`
}

// GetCommitteeResponse is the result of get_committee. (Upstream derives only
// Serialize for it, so the upstream Rust client cannot decode it.)
//
// Upstream: clients/validator_node_client/src/types.rs#GetCommitteeResponse
type GetCommitteeResponse struct {
	Committee Committee `json:"committee"`
}

// Committee is the members of a committee, ordered by public key.
//
// Upstream: crates/common_types/src/committee.rs#Committee
type Committee struct {
	Members []CommitteeMember `json:"members"`
}

// CommitteeMember is a member of a committee.
//
// Upstream: crates/common_types/src/committee.rs#CommitteeMember
type CommitteeMember struct {
	// Address is the member's peer address, a base58 libp2p peer id.
	Address   string    `json:"address"`
	PublicKey PublicKey `json:"public_key"`
	VotePower uint64    `json:"vote_power"`
}

// GetAllVNsRequest is the params of get_all_vns.
//
// Upstream: clients/validator_node_client/src/types.rs#GetAllVnsRequest
type GetAllVNsRequest struct {
	Epoch uint64 `json:"epoch"`
}

// GetAllVNsResponse is the result of get_all_vns.
//
// Upstream: clients/validator_node_client/src/types.rs#GetAllVnsResponse
type GetAllVNsResponse struct {
	VNs []BaseLayerValidatorNode `json:"vns"`
}

// BaseLayerValidatorNode is a validator registered on the base layer.
//
// Upstream: clients/base_node_client/src/types.rs#BaseLayerValidatorNode
type BaseLayerValidatorNode struct {
	PublicKey PublicKey       `json:"public_key"`
	ShardKey  SubstateAddress `json:"shard_key"`
	// SidechainID is always nil in get_all_vns answers at v0.57.0.
	SidechainID *PublicKey `json:"sidechain_id"`
}

// GetTemplateRequest is the params of get_template.
//
// Upstream: clients/validator_node_client/src/types.rs#GetTemplateRequest
type GetTemplateRequest struct {
	TemplateAddress TemplateAddress `json:"template_address"`
}

// GetTemplateResponse is the result of get_template.
//
// Upstream: clients/validator_node_client/src/types.rs#GetTemplateResponse
type GetTemplateResponse struct {
	Metadata TemplateMetadata `json:"metadata"`
	ABI      TemplateABI      `json:"abi"`
}

// TemplateMetadata describes a published template.
//
// Upstream: clients/validator_node_client/src/types.rs#TemplateMetadata
type TemplateMetadata struct {
	Name     string          `json:"name"`
	Address  TemplateAddress `json:"address"`
	CodeSize uint64          `json:"code_size"`
}

// TemplateABI is a template's interface.
//
// Upstream: clients/validator_node_client/src/types.rs#TemplateAbi
type TemplateABI struct {
	TemplateName string        `json:"template_name"`
	Functions    []FunctionDef `json:"functions"`
	// Version is the WASM ABI version (upstream WasmAbiVersion, a u16
	// number).
	Version uint16 `json:"version"`
}

// FunctionDef is a function of a template.
//
// Upstream: clients/validator_node_client/src/types.rs#FunctionDef
type FunctionDef struct {
	Name string `json:"name"`
	// Kind is the upstream FunctionKind, passed through: "Function",
	// {"Method":"Ref"|"RefMut"} or {"Migration":{"from":<Type>}}.
	Kind json.RawMessage `json:"kind"`
	// Arguments are the parameters the caller supplies, after a method's
	// receiver or a migration's previous state.
	Arguments []ArgDef `json:"arguments"`
	Output    string   `json:"output"`
}

// ArgDef is a function parameter.
//
// Upstream: crates/template_abi/src/template_def.rs#ArgDef
type ArgDef struct {
	Name string `json:"name"`
	// ArgType is the upstream template_abi Type, passed through.
	ArgType json.RawMessage `json:"arg_type"`
}

// GetSubstateRequest is the params of get_substate.
//
// Upstream: clients/validator_node_client/src/types.rs#GetSubstateRequest
type GetSubstateRequest struct {
	// Address is a substate id in its string form, e.g.
	// "component_<64 hex>" (not a SubstateAddress).
	Address string `json:"address"`
	Version uint64 `json:"version"`
}

// GetSubstateResponse is the result of get_substate.
//
// Upstream: clients/validator_node_client/src/types.rs#GetSubstateResponse
type GetSubstateResponse struct {
	// Value is the substate value in its JSON form (externally tagged, see
	// ValueKind), or nil. It is nil when Status is not SubstateUp, and may
	// be nil for an Up substate when the node holds only the value's hash
	// (for example a version it received by state sync). The node prunes
	// values only of consumed versions, which it reports as SubstateDown.
	Value  json.RawMessage `json:"value" vn:"optional"`
	Status SubstateStatus  `json:"status"`
}

func (r GetSubstateResponse) validate() error {
	if r.Status != SubstateUp && r.Value != nil {
		return invalid("substate is %s but has a value", r.Status)
	}
	if r.Value != nil && r.ValueKind() == "" {
		return invalid("substate value is not a single-variant object")
	}
	return nil
}

// SubstateValueKind is the variant of a substate value.
type SubstateValueKind string

// The substate value variants (upstream SubstateValue in
// crates/engine_types/src/substate.rs; the drift test compares them).
const (
	ValueComponent              SubstateValueKind = "Component"
	ValueResource               SubstateValueKind = "Resource"
	ValueVault                  SubstateValueKind = "Vault"
	ValueNonFungible            SubstateValueKind = "NonFungible"
	ValueClaimedOutputTombstone SubstateValueKind = "ClaimedOutputTombstone"
	ValueTransactionReceipt     SubstateValueKind = "TransactionReceipt"
	ValueTemplate               SubstateValueKind = "Template"
	ValueValidatorFeePool       SubstateValueKind = "ValidatorFeePool"
	ValueUtxo                   SubstateValueKind = "Utxo"
	ValueConfidentialOutput     SubstateValueKind = "ConfidentialOutput"
)

// ValueKind returns the variant name of Value ({"Component":{...}} gives
// ValueComponent), or "" when Value is nil or not an object with exactly one
// member.
func (r GetSubstateResponse) ValueKind() SubstateValueKind {
	return SubstateValueKind(variantName(r.Value))
}

// variantName returns the single member name of an externally tagged JSON
// enum value, or "".
func variantName(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return ""
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || len(m) != 1 {
		return ""
	}
	for k := range m {
		return k
	}
	return ""
}

// GetStateRequest is the params of get_state.
//
// Upstream: clients/validator_node_client/src/types.rs#GetStateRequest
type GetStateRequest struct {
	Address SubstateAddress `json:"address"`
}

// GetStateResponse is the result of get_state.
//
// Upstream: clients/validator_node_client/src/types.rs#GetStateResponse
type GetStateResponse struct {
	// Data is the CBOR encoding of the engine Substate (its version and
	// value), which this package does not decode.
	Data Bytes `json:"data"`
}

// GetTransactionRequest is the params of get_transaction.
//
// Upstream: clients/validator_node_client/src/types.rs#GetTransactionRequest
type GetTransactionRequest struct {
	TransactionID TransactionID `json:"transaction_id"`
}

// GetTransactionResponse is the result of get_transaction.
//
// Upstream: clients/validator_node_client/src/types.rs#GetTransactionResponse
type GetTransactionResponse struct {
	// Transaction is the transaction in its JSON form, {"V1":{...}} or
	// {"V2":{...}}, passed through.
	Transaction json.RawMessage `json:"transaction"`
}

func (r GetTransactionResponse) validate() error {
	if variantName(r.Transaction) == "" {
		return invalid("transaction is not a single-variant object")
	}
	return nil
}

// GetTransactionResultRequest is the params of get_transaction_result.
//
// Upstream: clients/validator_node_client/src/types.rs#GetTransactionResultRequest
type GetTransactionResultRequest struct {
	TransactionID TransactionID `json:"transaction_id"`
}

// GetTransactionResultResponse is the result of get_transaction_result: the
// transaction's finalized execution on this node.
//
// Upstream: clients/validator_node_client/src/types.rs#GetTransactionResultResponse
type GetTransactionResultResponse struct {
	// TransactionExecution is the storage TransactionExecution (the execute
	// result, resolved inputs and resulting outputs), passed through.
	TransactionExecution json.RawMessage `json:"transaction_execution"`
	// FinalDecision is derived from the execution's finalize result: Commit
	// when it was accepted in full OR only its fee intent was (the fee was
	// charged, and the main intent was rejected and had no effect); Abort
	// with the reason when it was rejected. Commit therefore does not mean
	// the main intent took effect: use Outcome, which tells the two apart.
	// Nor does a fee-intent commit mean that no payment was made: the fee
	// intent may hold one (see OutcomeOnlyFeeAccepted).
	FinalDecision Decision `json:"final_decision"`
	// FinalizeAt is when the node finalized the transaction (UTC).
	FinalizeAt DateTime `json:"finalize_at"`
}

func (r GetTransactionResultResponse) validate() error {
	if err := checkObject(r.TransactionExecution); err != nil {
		return invalid("transaction_execution %v", err)
	}
	return nil
}

// ListBlocksRequest is the params of list_blocks.
//
// Upstream: clients/validator_node_client/src/types.rs#ListBlocksRequest
type ListBlocksRequest struct {
	// FromID, when set, is the first block listed; otherwise the leaf block
	// of the node's current epoch is. The blocks after it are those that
	// follow it in the node's index of its locked block's epoch, not its
	// parents (see Client.ListBlocks).
	FromID *BlockID `json:"from_id"`
	// Limit is clamped by the node to 1..MaxBlocksPageLimit.
	Limit uint64 `json:"limit"`
}

// ListBlocksResponse is the result of list_blocks.
//
// Upstream: clients/validator_node_client/src/types.rs#ListBlocksResponse
type ListBlocksResponse struct {
	// Blocks are the storage Block values, passed through.
	Blocks []json.RawMessage `json:"blocks"`
}

func (r ListBlocksResponse) validate() error { return checkObjects("blocks", r.Blocks) }

func checkObjects(what string, items []json.RawMessage) error {
	for i, it := range items {
		if err := checkObject(it); err != nil {
			return invalid("%s[%d] %v", what, i, err)
		}
	}
	return nil
}

// GetBlockRequest is the params of get_block.
//
// Upstream: clients/validator_node_client/src/types.rs#GetBlockRequest
type GetBlockRequest struct {
	BlockID BlockID `json:"block_id"`
}

// GetBlockResponse is the result of get_block.
//
// Upstream: clients/validator_node_client/src/types.rs#GetBlockResponse
type GetBlockResponse struct {
	// Block is the storage Block, passed through.
	Block json.RawMessage `json:"block"`
	// TotalWasmExecutionPoints is the WASM metering points consumed by the
	// block's transactions.
	TotalWasmExecutionPoints uint64 `json:"total_wasm_execution_points"`
	// TotalNativeExecutionPoints is the native verification points charged
	// to the block's transactions.
	TotalNativeExecutionPoints uint64 `json:"total_native_execution_points"`
	// MaxBlockExecutionPoints is the per-block budget for the sum of the
	// two totals above.
	MaxBlockExecutionPoints uint64 `json:"max_block_execution_points"`
	// TotalBlockExecutionWeight is the execution weight of the block's
	// transaction commands.
	TotalBlockExecutionWeight uint64 `json:"total_block_execution_weight"`
	// MaxBlockValidationWeight is the weight a block may carry and still be
	// voted for.
	MaxBlockValidationWeight uint64 `json:"max_block_validation_weight"`
}

func (r GetBlockResponse) validate() error {
	if err := checkObject(r.Block); err != nil {
		return invalid("block %v", err)
	}
	return nil
}

// GetBlocksRequest is the params of get_blocks, a page of the node's blocks.
//
// Upstream: clients/validator_node_client/src/types.rs#GetBlocksRequest
type GetBlocksRequest struct {
	// Limit is clamped by the node to 1..MaxBlocksPageLimit.
	Limit         uint32    `json:"limit"`
	Offset        uint32    `json:"offset"`
	OrderingIndex *uint64   `json:"ordering_index"`
	Ordering      *Ordering `json:"ordering"`
	FilterIndex   *uint64   `json:"filter_index"`
	Filter        *string   `json:"filter"`
}

// GetBlocksResponse is the result of get_blocks.
//
// Upstream: clients/validator_node_client/src/types.rs#GetBlocksResponse
type GetBlocksResponse struct {
	// Blocks are the storage Block values, passed through.
	Blocks []json.RawMessage `json:"blocks"`
}

func (r GetBlocksResponse) validate() error { return checkObjects("blocks", r.Blocks) }

// GetFilteredBlocksCountRequest is the params of get_filtered_blocks_count.
//
// Upstream: clients/validator_node_client/src/types.rs#GetFilteredBlocksCountRequest
type GetFilteredBlocksCountRequest struct {
	FilterIndex *uint64 `json:"filter_index"`
	Filter      *string `json:"filter"`
}

// GetBlocksCountResponse is the result of get_filtered_blocks_count.
//
// Upstream: clients/validator_node_client/src/types.rs#GetBlocksCountResponse
type GetBlocksCountResponse struct {
	Count uint64 `json:"count"`
}

// GetTxPoolResponse is the result of get_tx_pool.
//
// Upstream: clients/validator_node_client/src/types.rs#GetTxPoolResponse
type GetTxPoolResponse struct {
	// TxPool are the storage TransactionPoolRecord values, at most
	// MaxTxPoolRecords, passed through.
	TxPool []json.RawMessage `json:"tx_pool"`
}

func (r GetTxPoolResponse) validate() error { return checkObjects("tx_pool", r.TxPool) }

// GetDiagnosticEventsRequest is the params of get_diagnostic_events. Every
// field is optional; a nil field is sent as null, which the node reads as
// "no filter".
//
// Upstream: clients/validator_node_client/src/types.rs#GetDiagnosticEventsRequest
type GetDiagnosticEventsRequest struct {
	// MinLevel excludes events below this level.
	MinLevel *DiagnosticLevel `json:"min_level"`
	// TopicPrefix matches topics starting with it, e.g. "consensus.".
	TopicPrefix *string `json:"topic_prefix"`
	// Since and Until bound the event time, in Unix milliseconds,
	// inclusive.
	Since *uint64 `json:"since"`
	Until *uint64 `json:"until"`
	// BeforeID returns only events with an id below it: pass the previous
	// page's NextCursor.
	BeforeID *uint64 `json:"before_id"`
	// Limit is the page size, DefaultDiagnosticEventLimit when nil, clamped
	// by the node to 1..MaxDiagnosticEventLimit.
	Limit *uint64 `json:"limit"`
}

// GetDiagnosticEventsResponse is the result of get_diagnostic_events.
//
// Upstream: clients/validator_node_client/src/types.rs#GetDiagnosticEventsResponse
type GetDiagnosticEventsResponse struct {
	// Events are newest first.
	Events []DiagnosticEventRecord `json:"events"`
	// NextCursor is the BeforeID of the next page; nil on the last page.
	NextCursor *uint64 `json:"next_cursor"`
	// Bounds are the oldest and newest event ids the node holds; nil when
	// its log is empty.
	Bounds *[2]uint64 `json:"bounds"`
}

// DiagnosticEventRecord is a stored diagnostic event.
//
// Upstream: crates/common_types/src/diagnostics.rs#DiagnosticEventRecord
type DiagnosticEventRecord struct {
	ID uint64 `json:"id"`
	DiagnosticEvent
}

// DiagnosticEvent is an operator-facing event the node recorded.
//
// Upstream: crates/common_types/src/diagnostics.rs#DiagnosticEvent
type DiagnosticEvent struct {
	// Timestamp is when the event was emitted, in Unix milliseconds.
	Timestamp uint64          `json:"timestamp"`
	Level     DiagnosticLevel `json:"level"`
	// Topic is a dotted namespace, e.g. "consensus.leader_failure".
	Topic   string `json:"topic"`
	Message string `json:"message"`
	// Fields is structured context rendered as strings.
	Fields map[string]string `json:"fields"`
}

// The state-changing methods have no typed Client method; these are their
// params and results, for Call.

// SubmitTransactionRequest is the params of submit_transaction.
//
// Upstream: clients/validator_node_client/src/types.rs#SubmitTransactionRequest
type SubmitTransactionRequest struct {
	// Transaction is the transaction in its JSON form, {"V1":{...}} or
	// {"V2":{...}} (not the base64 envelope the indexer takes).
	Transaction json.RawMessage `json:"transaction"`
}

// SubmitTransactionResponse is the result of submit_transaction.
//
// Upstream: clients/validator_node_client/src/types.rs#SubmitTransactionResponse
type SubmitTransactionResponse struct {
	TransactionID TransactionID `json:"transaction_id"`
	// DryRunResult is always nil at v0.57.0: the node refuses dry runs
	// (code 400). When set it is the upstream
	// DryRunTransactionFinalizeResult, passed through.
	DryRunResult json.RawMessage `json:"dry_run_result" vn:"optional"`
}

// AddPeerRequest is the params of add_peer.
//
// Upstream: clients/validator_node_client/src/types.rs#AddPeerRequest
type AddPeerRequest struct {
	PublicKey PublicKey `json:"public_key"`
	// Addresses are multiaddrs, e.g. "/ip4/1.2.3.4/tcp/18000". With none
	// (nil or empty, both sent as []) the node dials the peer at the
	// addresses it already knows.
	Addresses   []string `json:"addresses"`
	WaitForDial bool     `json:"wait_for_dial"`
}

// MarshalJSON writes r as upstream reads it, with a nil Addresses as []:
// upstream's Vec<Multiaddr> refuses null.
func (r AddPeerRequest) MarshalJSON() ([]byte, error) {
	type plain AddPeerRequest
	if r.Addresses == nil {
		r.Addresses = []string{}
	}
	return json.Marshal(plain(r))
}

// AddPeerResponse is the result of add_peer, an empty object.
//
// Upstream: clients/validator_node_client/src/types.rs#AddPeerResponse
type AddPeerResponse struct{}

// ClearDiagnosticEventsRequest is the params of clear_diagnostic_events. It
// deletes the matching events; with every field nil it deletes the whole log.
//
// Upstream: clients/validator_node_client/src/types.rs#ClearDiagnosticEventsRequest
type ClearDiagnosticEventsRequest struct {
	MinLevel    *DiagnosticLevel `json:"min_level"`
	TopicPrefix *string          `json:"topic_prefix"`
	Since       *uint64          `json:"since"`
	Until       *uint64          `json:"until"`
}

// ClearDiagnosticEventsResponse is the result of clear_diagnostic_events.
//
// Upstream: clients/validator_node_client/src/types.rs#ClearDiagnosticEventsResponse
type ClearDiagnosticEventsResponse struct {
	Deleted uint64 `json:"deleted"`
}

// CreateBackupSnapshotResponse is the result of create_backup_snapshot.
//
// Upstream: clients/validator_node_client/src/types.rs#CreateBackupSnapshotResponse
type CreateBackupSnapshotResponse struct {
	// Path is the new snapshot directory on the node's host. Delete it once
	// copied: the node takes no other snapshot while it exists.
	Path string `json:"path"`
}

// PrepareLayerOneTransactionRequest is the params of
// prepare_layer_one_transaction.
//
// Upstream: clients/validator_node_client/src/types.rs#PrepareLayerOneTransactionRequest
type PrepareLayerOneTransactionRequest struct {
	Params LayerOneTransactionParams `json:"params"`
}

// PrepareLayerOneTransactionResponse is the result of
// prepare_layer_one_transaction.
//
// Upstream: clients/validator_node_client/src/types.rs#PrepareLayerOneTransactionResponse
type PrepareLayerOneTransactionResponse struct {
	// Path is the file, on the node's host, holding the signed layer-one
	// transaction.
	Path string `json:"path"`
}
