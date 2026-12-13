package indexer

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// Field conventions of the wire types (see decode.go): a pointer field is an
// upstream Option (nil when absent or null); a non-pointer field is required
// unless its json tag has omitempty or it is tagged serde:"default"; a []byte
// field is base64 (upstream ootle_serde::base64, padded STANDARD), usually a
// CBOR encoding this package does not decode further.

// MaxSubstatesPerFetch is the most substate ids FetchSubstates and
// GetSubstateVersions take in one call (upstream MAX_SUBSTATES_PER_FETCH).
const MaxSubstatesPerFetch = 20

// GetSubstateRequest is the query of GET /substates/{substate_id}.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetSubstateRequest
type GetSubstateRequest struct {
	// Version asks for a specific version; nil asks for the latest.
	Version *uint64 `json:"version"`
	// LocalSearchOnly answers from the indexer's cache only, unverified. A
	// 404 (IsNotFound) then means only that this indexer holds no cached
	// copy (of the version asked for), not that the substate does not exist
	// or is down.
	LocalSearchOnly bool `json:"local_search_only,omitempty"`
	// IncludeProof asks for the proof that the value (or its being down) was
	// committed. The indexer must verify proofs; it cannot be combined with
	// LocalSearchOnly.
	IncludeProof bool `json:"include_proof,omitempty"`
}

// GetSubstateResponse is the answer of GET /substates/{substate_id}.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetSubstateResponse
type GetSubstateResponse struct {
	Version uint64        `json:"version"`
	State   SubstateState `json:"state"`
	// Verified is true when the value was checked against the committee
	// before the indexer accepted it; false for local-only lookups, when the
	// indexer does not verify, or when no committee member could supply a
	// proof yet.
	Verified bool           `json:"verified"`
	Proof    *SubstateProof `json:"proof,omitempty"`
}

// SubstateState is a substate's state at the version answered: exactly one
// of Up and Down is non-nil. JSON: {"up":{"substate":"<base64>"}} or
// {"down":{}}.
//
// Upstream: clients/tari_indexer_client/src/types.rs#SubstateState
type SubstateState struct {
	Up   *SubstateUp
	Down *SubstateDown
}

// SubstateUp is the Up variant of SubstateState.
type SubstateUp struct {
	// Substate is the CBOR-encoded SubstateValue.
	Substate []byte `json:"substate"`
}

// SubstateDown is the Down variant of SubstateState. The indexer answers with
// it only for include_proof lookups whose proof shows the version is down.
type SubstateDown struct{}

// UnmarshalJSON reads exactly one of the "up" and "down" variants.
func (s *SubstateState) UnmarshalJSON(data []byte) error {
	var v struct {
		Up   *json.RawMessage `json:"up"`
		Down *json.RawMessage `json:"down"`
	}
	if err := decodeWith(data, &v, true); err != nil {
		return fmt.Errorf("substate state: want {\"up\":{...}} or {\"down\":{}}: %w", err)
	}
	switch {
	case v.Up != nil && v.Down == nil:
		var up SubstateUp
		if err := decodeStrict(*v.Up, &up); err != nil {
			return fmt.Errorf("substate state up: %w", err)
		}
		*s = SubstateState{Up: &up}
	case v.Down != nil && v.Up == nil:
		var down SubstateDown
		if err := decodeStrict(*v.Down, &down); err != nil {
			return fmt.Errorf("substate state down: %w", err)
		}
		*s = SubstateState{Down: &down}
	default:
		return errors.New("substate state: want exactly one of \"up\" and \"down\"")
	}
	return nil
}

// MarshalJSON writes upstream's form.
func (s SubstateState) MarshalJSON() ([]byte, error) {
	switch {
	case s.Up != nil && s.Down == nil:
		return json.Marshal(map[string]*SubstateUp{"up": s.Up})
	case s.Down != nil && s.Up == nil:
		return []byte(`{"down":{}}`), nil
	}
	return nil, errors.New("indexer: cannot marshal a substate state that is not exactly one of up and down")
}

// SubstateProof proves a substate value (or its being down) was committed.
//
// Upstream: clients/tari_indexer_client/src/types.rs#SubstateProof
type SubstateProof struct {
	Anchor SubstateProofAnchor `json:"anchor"`
	// CommitProof is the CBOR-encoded commit proof of the anchor block.
	CommitProof    []byte `json:"commit_proof"`
	ValueProof     []byte `json:"value_proof"`
	ValueHashEpoch uint64 `json:"value_hash_epoch"`
	// DownProof is present for a substate that is down.
	DownProof []byte `json:"down_proof,omitempty"`
}

// SubstateProofAnchor is the block a substate proof is anchored at.
//
// Upstream: clients/tari_indexer_client/src/types.rs#SubstateProofAnchor
type SubstateProofAnchor struct {
	Epoch           uint64     `json:"epoch"`
	ShardGroup      ShardGroup `json:"shard_group"`
	Height          uint64     `json:"height"`
	BlockID         Hash32     `json:"block_id"`
	StateMerkleRoot Hash32     `json:"state_merkle_root"`
}

// GetSubstatesRequest is the body of POST /substates/fetch.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetSubstatesRequest
type GetSubstatesRequest struct {
	// Requests holds 1 to MaxSubstatesPerFetch ids.
	Requests []SubstateID `json:"requests"`
	// CachedOnly answers from the indexer's cache only.
	CachedOnly bool `json:"cached_only"`
	// IncludeProofs asks for proofs; not with CachedOnly.
	IncludeProofs bool `json:"include_proofs"`
}

// GetSubstatesResponse is the answer of POST /substates/fetch. An id missing
// from Substates was not returned (with CachedOnly: not cached); that is not
// proof that it does not exist.
//
// The maps are keyed by canonical ids (ParseSubstateID's form: lower-case
// hex), whatever form the request used. Look an id up with Substate and
// Proof, which canonicalise it, or index the maps with ParseSubstateID's
// result: indexing them with an id written in upper-case hex misses.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetSubstatesResponse
type GetSubstatesResponse struct {
	Substates map[SubstateID]EncodedSubstate `json:"substates"`
	// Proofs are the substates' proofs without their commit proofs, which are
	// shared per anchor block in CommitProofs. See Proven.
	Proofs map[SubstateID]BatchedSubstateProof `json:"proofs" serde:"default"`
	// CommitProofs holds each anchor block's CBOR-encoded commit proof, by
	// block id.
	CommitProofs map[Hash32][]byte `json:"commit_proofs" serde:"default"`
}

// Proven reassembles each batched proof with its block's commit proof, as
// upstream's into_proven does. A proof whose commit proof was not served is
// left out.
func (r *GetSubstatesResponse) Proven() map[SubstateID]SubstateProof {
	out := make(map[SubstateID]SubstateProof, len(r.Proofs))
	for id, p := range r.Proofs {
		cp, ok := r.CommitProofs[p.Anchor.BlockID]
		if !ok {
			continue
		}
		out[id] = SubstateProof{
			Anchor:         p.Anchor,
			CommitProof:    cp,
			ValueProof:     p.ValueProof,
			ValueHashEpoch: p.ValueHashEpoch,
			DownProof:      p.DownProof,
		}
	}
	return out
}

// Substate returns the substate the response holds for id, in any form
// ParseSubstateID accepts. ok is false when the response does not hold it
// (which does not prove it does not exist) or id is not a valid id.
func (r *GetSubstatesResponse) Substate(id SubstateID) (s EncodedSubstate, ok bool) {
	canon, err := ParseSubstateID(string(id))
	if err != nil {
		return EncodedSubstate{}, false
	}
	s, ok = r.Substates[canon]
	return s, ok
}

// Proof returns id's proof reassembled with its block's commit proof, as
// Proven does, for id in any form ParseSubstateID accepts. ok is false when
// the response holds no proof for id, or not its commit proof.
func (r *GetSubstatesResponse) Proof(id SubstateID) (SubstateProof, bool) {
	canon, err := ParseSubstateID(string(id))
	if err != nil {
		return SubstateProof{}, false
	}
	p, ok := r.Proofs[canon]
	if !ok {
		return SubstateProof{}, false
	}
	cp, ok := r.CommitProofs[p.Anchor.BlockID]
	if !ok {
		return SubstateProof{}, false
	}
	return SubstateProof{
		Anchor:         p.Anchor,
		CommitProof:    cp,
		ValueProof:     p.ValueProof,
		ValueHashEpoch: p.ValueHashEpoch,
		DownProof:      p.DownProof,
	}, true
}

// EncodedSubstate is a substate version with its CBOR-encoded value.
//
// Upstream: crates/engine_types/src/substate.rs#EncodedSubstate
type EncodedSubstate struct {
	Version uint64 `json:"version"`
	// Value is the CBOR-encoded SubstateValue.
	Value []byte `json:"value"`
}

// BatchedSubstateProof is a SubstateProof without its commit proof.
//
// Upstream: clients/tari_indexer_client/src/types.rs#BatchedSubstateProof
type BatchedSubstateProof struct {
	Anchor         SubstateProofAnchor `json:"anchor"`
	ValueProof     []byte              `json:"value_proof"`
	ValueHashEpoch uint64              `json:"value_hash_epoch"`
	DownProof      []byte              `json:"down_proof,omitempty"`
}

// GetSubstateVersionsRequest is the body of POST /substates/versions.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetSubstateVersionsRequest
type GetSubstateVersionsRequest struct {
	// SubstateIDs holds 1 to MaxSubstatesPerFetch ids.
	SubstateIDs []SubstateID `json:"substate_ids"`
}

// GetSubstateVersionsResponse is the answer of POST /substates/versions: the
// current version of each substate the indexer found. Versions is keyed by
// canonical ids (see GetSubstatesResponse); look an id up with Version.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetSubstateVersionsResponse
type GetSubstateVersionsResponse struct {
	Versions map[SubstateID]uint64 `json:"versions"`
}

// Version returns the version the response holds for id, in any form
// ParseSubstateID accepts. ok is false when the response does not hold it or
// id is not a valid id.
func (r *GetSubstateVersionsResponse) Version(id SubstateID) (v uint64, ok bool) {
	canon, err := ParseSubstateID(string(id))
	if err != nil {
		return 0, false
	}
	v, ok = r.Versions[canon]
	return v, ok
}

// ListWatchedSubstatesRequest is the query of GET /substates/watched.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListWatchedSubstatesRequest
type ListWatchedSubstatesRequest struct {
	TemplateAddress *Hash32 `json:"template_address"`
	// Limit defaults to 50 and is clamped to 200 by the indexer.
	Limit *uint64 `json:"limit"`
	// Offset may be at most 10000.
	Offset *uint64 `json:"offset"`
}

// ListWatchedSubstatesResponse is the answer of GET /substates/watched.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListWatchedSubstatesResponse
type ListWatchedSubstatesResponse struct {
	Substates []WatchedSubstateItem `json:"substates"`
}

// WatchedSubstateItem is a component the indexer watches.
//
// Upstream: clients/tari_indexer_client/src/types.rs#WatchedSubstateItem
type WatchedSubstateItem struct {
	ComponentAddress SubstateID `json:"component_address"`
	TemplateAddress  Hash32     `json:"template_address"`
}

// ListWatchedTemplatesResponse is the answer of GET /templates/watched.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListWatchedTemplatesResponse
type ListWatchedTemplatesResponse struct {
	Templates []WatchedTemplateItem `json:"templates"`
}

// WatchedTemplateItem is a template the indexer watches.
//
// Upstream: clients/tari_indexer_client/src/types.rs#WatchedTemplateItem
type WatchedTemplateItem struct {
	TemplateAddress Hash32  `json:"template_address"`
	TemplateName    *string `json:"template_name"`
}

// ListTemplateCatalogueRequest is the query of GET /templates/catalogue.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListTemplateCatalogueRequest
type ListTemplateCatalogueRequest struct {
	NameFilter *string `json:"name_filter"`
	// Limit must be 1 to 100 when set.
	Limit *uint64 `json:"limit"`
	// After continues after this template address.
	After *Hash32 `json:"after"`
}

// ListTemplateCatalogueResponse is the answer of GET /templates/catalogue.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListTemplateCatalogueResponse
type ListTemplateCatalogueResponse struct {
	Entries []TemplateCatalogueItem `json:"entries"`
}

// TemplateCatalogueItem is a published template, also the answer of GET
// /templates/catalogue/{template_address}.
//
// Upstream: clients/tari_indexer_client/src/types.rs#TemplateCatalogueItem
type TemplateCatalogueItem struct {
	TemplateAddress Hash32       `json:"template_address"`
	TemplateName    string       `json:"template_name"`
	AuthorPublicKey PublicKey    `json:"author_public_key"`
	BinaryHash      Hash32       `json:"binary_hash"`
	AtEpoch         uint64       `json:"at_epoch"`
	MetadataHash    MetadataHash `json:"metadata_hash,omitempty"`
}

// GetTemplateDefinitionResponse is the answer of GET
// /templates/{template_address}.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetTemplateDefinitionResponse
type GetTemplateDefinitionResponse struct {
	Name string `json:"name"`
	// Definition is the template's ABI (upstream TemplateDef), as received.
	Definition json.RawMessage `json:"definition"`
	CodeSize   uint64          `json:"code_size"`
}

// GetResourceResponse is the answer of GET /resources/{resource_address} and
// GET /resources/tari.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetResourceResponse
type GetResourceResponse struct {
	// Resource is the CBOR-encoded Resource.
	Resource []byte `json:"resource"`
	Version  uint64 `json:"version"`
	// TotalSupply is nil when the resource does not track it.
	TotalSupply *ootle.Amount `json:"total_supply"`
}

// ListTransactionReceiptsRequest is the query of GET /transaction-receipts.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListTransactionReceiptsRequest
type ListTransactionReceiptsRequest struct {
	// Limit may be at most 100.
	Limit *uint32 `json:"limit,omitempty"`
	// LastID continues after this receipt. A receipt this indexer does not
	// store (pruned, or never held) is answered with 404.
	LastID *ReceiptAddress `json:"last_id,omitempty"`
	// Ordering defaults to Ascending when empty.
	Ordering Ordering `json:"ordering,omitempty"`
}

// Ordering is the order of a receipt listing.
//
// Upstream: clients/tari_indexer_client/src/types.rs#Ordering
type Ordering string

// The Ordering variants.
const (
	Ascending  Ordering = "Ascending"
	Descending Ordering = "Descending"
)

// ListTransactionReceiptsResponse is the answer of GET /transaction-receipts.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListTransactionReceiptsResponse
type ListTransactionReceiptsResponse struct {
	Receipts []ReceiptEntry `json:"receipts"`
}

// ReceiptEntry is one receipt of a listing: upstream's
// (TransactionReceiptAddress, Encoded<TransactionReceipt>) tuple, a
// two-element JSON array.
type ReceiptEntry struct {
	Address ReceiptAddress
	// Receipt is the CBOR-encoded TransactionReceipt.
	Receipt []byte
}

// UnmarshalJSON reads [address, receipt].
func (e *ReceiptEntry) UnmarshalJSON(data []byte) error {
	var v ReceiptEntry
	if err := decodeTuple(data, &v.Address, &v.Receipt); err != nil {
		return fmt.Errorf("receipt entry: %w", err)
	}
	*e = v
	return nil
}

// MarshalJSON writes [address, receipt].
func (e ReceiptEntry) MarshalJSON() ([]byte, error) { return json.Marshal([]any{e.Address, e.Receipt}) }

// GetTransactionReceiptResponse is the answer of GET
// /transaction-receipts/{address}.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetTransactionReceiptResponse
type GetTransactionReceiptResponse struct {
	// Receipt is the CBOR-encoded TransactionReceipt.
	Receipt []byte `json:"receipt"`
}

// ListEpochCheckpointsRequest is the query of GET /epoch-checkpoints.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListEpochCheckpointsRequest
type ListEpochCheckpointsRequest struct {
	FromEpoch *uint64 `json:"from_epoch"`
	// Limit defaults to 20 and is clamped to 100 by the indexer.
	Limit *uint32 `json:"limit"`
	Shard *uint32 `json:"shard"`
	// IncludeCommittees requires Shard.
	IncludeCommittees bool `json:"include_committees,omitempty"`
}

// ListEpochCheckpointsResponse is the answer of GET /epoch-checkpoints.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ListEpochCheckpointsResponse
type ListEpochCheckpointsResponse struct {
	Checkpoints []EpochCheckpointEntry `json:"checkpoints"`
}

// GetLatestEpochCheckpointRequest is the query of GET
// /epoch-checkpoints/latest.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetLatestEpochCheckpointRequest
type GetLatestEpochCheckpointRequest struct {
	Shard *uint32 `json:"shard"`
	// IncludeCommittees requires Shard.
	IncludeCommittees bool `json:"include_committees,omitempty"`
}

// GetLatestEpochCheckpointResponse is the answer of GET
// /epoch-checkpoints/latest.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetLatestEpochCheckpointResponse
type GetLatestEpochCheckpointResponse struct {
	Checkpoint EpochCheckpointEntry `json:"checkpoint"`
}

// GetLatestShardGroupCheckpointsResponse is the answer of GET
// /epoch-checkpoints/latest/shard-groups.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetLatestShardGroupCheckpointsResponse
type GetLatestShardGroupCheckpointsResponse struct {
	Checkpoints []EpochCheckpointEntry `json:"checkpoints"`
}

// EpochCheckpointEntry is a shard group's checkpoint at the end of an epoch.
// Upstream reads every field but Checkpoint out of Checkpoint for
// convenience; none is trusted until the checkpoint verifies against the
// epoch's committee.
//
// The end-of-epoch block's header (height, block id, parent and justify ids,
// proposer, command and state merkle roots, epoch hash, network) is only in
// the CBOR-encoded Checkpoint (upstream EpochCheckpoint, whose commit proof is
// CBOR through a serde bridge), which this package does not decode: no JSON
// route of the v0.57.0 indexer serves it. A caller that needs a stable id per
// stored checkpoint can hash Checkpoint (for example with SHA-256); the
// nearest height the JSON routes serve is a shard group's observed tip,
// GetNetworkStats' ShardGroups[i].Tip.Height.
//
// Upstream: clients/tari_indexer_client/src/types.rs#EpochCheckpointEntry
type EpochCheckpointEntry struct {
	Epoch                     uint64            `json:"epoch"`
	ShardGroup                ShardGroup        `json:"shard_group"`
	NextEpochValidatorSetHash *ValidatorSetHash `json:"next_epoch_validator_set_hash,omitempty"`
	// Checkpoint is the CBOR-encoded EpochCheckpoint.
	Checkpoint         []byte                 `json:"checkpoint"`
	NextEpochCommittee *ValidatorSetCommittee `json:"next_epoch_committee,omitempty"`
}

// GetCommitteeRequest is the query of GET /committees.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetCommitteeRequest
type GetCommitteeRequest struct {
	Epoch uint64 `json:"epoch"`
	Shard uint32 `json:"shard"`
}

// GetCommitteeResponse is the answer of GET /committees.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetCommitteeResponse
type GetCommitteeResponse struct {
	Committee ValidatorSetCommittee `json:"committee"`
}

// ValidatorSetCommittee is a shard group's committee for an epoch, with the
// proof that it belongs to the epoch's validator set.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ValidatorSetCommittee
type ValidatorSetCommittee struct {
	Epoch            uint64                        `json:"epoch"`
	ShardGroup       ShardGroup                    `json:"shard_group"`
	ValidatorSetHash ValidatorSetHash              `json:"validator_set_hash"`
	Members          []ValidatorSetCommitteeMember `json:"members"`
	// Proof is the CBOR-encoded ValidatorSetCommitteeProof.
	Proof []byte `json:"proof"`
}

// ValidatorSetCommitteeMember is one committee member.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ValidatorSetCommitteeMember
type ValidatorSetCommitteeMember struct {
	PublicKey PublicKey `json:"public_key"`
	VotePower uint64    `json:"vote_power"`
}

// GetUtxosRequest is the body of POST /utxos/fetch. A nil TagAndNoncePairs
// is encoded as [] (upstream's Vec refuses null).
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetUtxosRequest
type GetUtxosRequest struct {
	// TagAndNoncePairs holds at most 1000 pairs.
	TagAndNoncePairs []TagAndNonce         `json:"tag_and_nonce_pairs"`
	ResourceAddress  ootle.ResourceAddress `json:"resource_address"`
	// UnspentAt is empty or holds one entry (or nil) per pair.
	UnspentAt []*ShardStateVersion `json:"unspent_at,omitempty"`
	Cursor    *UTXOID              `json:"cursor,omitempty"`
}

// MarshalJSON writes a nil TagAndNoncePairs as [] (upstream's Vec refuses
// null).
func (r GetUtxosRequest) MarshalJSON() ([]byte, error) {
	type plain GetUtxosRequest
	if r.TagAndNoncePairs == nil {
		r.TagAndNoncePairs = []TagAndNonce{}
	}
	return json.Marshal(plain(r))
}

// GetUtxosResponse is the answer of POST /utxos/fetch. Each requested tag
// and nonce pair is in one of three states:
//
//   - unspent: its UTXOs are in UTXOs (any number may share a pair);
//   - spent or burnt: the pair is in Spent;
//   - unknown to this indexer: the pair is in neither. The indexer may not
//     have indexed it yet, or may have pruned its tombstone; this is neither
//     "spent" nor "unspent".
//
// A pair's UTXOs may span pages: UTXOs holds at most 1000 entries. Only once
// NextCursor is nil has the pair's absence from UTXOs been established.
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetUtxosResponse
type GetUtxosResponse struct {
	// UTXOs are the unspent UTXOs matching a requested pair, in id order.
	UTXOs []UTXOEntry `json:"utxos"`
	// Spent lists the requested pairs this indexer holds as spent or burnt.
	Spent []TagAndNonce `json:"spent" serde:"default"`
	// NextCursor, when set, continues the listing: send the same request
	// with Cursor set to it, until NextCursor is nil. UTXOs are paged in id
	// order, which every indexer shares.
	NextCursor *UTXOID `json:"next_cursor,omitempty"`
}

// UTXOEntry is upstream's (UtxoId, Encoded<Utxo>) tuple.
type UTXOEntry struct {
	ID UTXOID
	// UTXO is the CBOR-encoded Utxo.
	UTXO []byte
}

// UnmarshalJSON reads [id, utxo].
func (e *UTXOEntry) UnmarshalJSON(data []byte) error {
	var v UTXOEntry
	if err := decodeTuple(data, &v.ID, &v.UTXO); err != nil {
		return fmt.Errorf("utxo entry: %w", err)
	}
	*e = v
	return nil
}

// MarshalJSON writes [id, utxo].
func (e UTXOEntry) MarshalJSON() ([]byte, error) { return json.Marshal([]any{e.ID, e.UTXO}) }

// TagAndNonce is upstream's (UtxoTag, RistrettoPublicKeyBytes) tuple.
type TagAndNonce struct {
	Tag         uint32
	PublicNonce PublicKey
}

// UnmarshalJSON reads [tag, public_nonce].
func (p *TagAndNonce) UnmarshalJSON(data []byte) error {
	var v TagAndNonce
	if err := decodeTuple(data, &v.Tag, &v.PublicNonce); err != nil {
		return fmt.Errorf("tag and nonce: %w", err)
	}
	*p = v
	return nil
}

// MarshalJSON writes [tag, public_nonce].
func (p TagAndNonce) MarshalJSON() ([]byte, error) { return json.Marshal([]any{p.Tag, p.PublicNonce}) }

// ShardStateVersion is upstream's (Shard, StateVersion) tuple.
//
// Upstream: clients/tari_indexer_client/src/types.rs#ShardStateVersion
type ShardStateVersion struct {
	Shard        uint32
	StateVersion uint64
}

// UnmarshalJSON reads [shard, state_version].
func (s *ShardStateVersion) UnmarshalJSON(data []byte) error {
	var v ShardStateVersion
	if err := decodeTuple(data, &v.Shard, &v.StateVersion); err != nil {
		return fmt.Errorf("shard state version: %w", err)
	}
	*s = v
	return nil
}

// MarshalJSON writes [shard, state_version].
func (s ShardStateVersion) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{s.Shard, s.StateVersion})
}

// GetUtxoUpdatesRequest is the body of POST /utxos/stream. A nil
// ShardStateVersions is encoded as [] (upstream's Vec refuses null).
//
// Upstream: clients/tari_indexer_client/src/types.rs#GetUtxoUpdatesRequest
type GetUtxoUpdatesRequest struct {
	FromEpoch uint64 `json:"from_epoch"`
	// ShardStateVersions holds each shard's resume cursor: at most 256
	// distinct shards, 1 to 256.
	ShardStateVersions []ShardStateVersion   `json:"shard_state_versions"`
	ResourceAddress    ootle.ResourceAddress `json:"resource_address"`
	UnspentOnly        bool                  `json:"unspent_only,omitempty"`
	// PerShardLimit must be 1 to 1000.
	PerShardLimit uint32 `json:"per_shard_limit"`
}

// MarshalJSON writes a nil ShardStateVersions as [] (upstream's Vec refuses
// null).
func (r GetUtxoUpdatesRequest) MarshalJSON() ([]byte, error) {
	type plain GetUtxoUpdatesRequest
	if r.ShardStateVersions == nil {
		r.ShardStateVersions = []ShardStateVersion{}
	}
	return json.Marshal(plain(r))
}
