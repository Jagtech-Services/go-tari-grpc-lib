package validatornode

import "context"

// The typed methods. Each one calls a read-only method; the node's answer is
// decoded strictly (see ErrInvalidResponse). Errors are as described for
// Call.

// GetIdentity calls get_identity: the node's peer id, keys, listen addresses
// and protocols.
func (c *Client) GetIdentity(ctx context.Context) (*GetIdentityResponse, error) {
	return callTyped[GetIdentityResponse](ctx, c, MethodGetIdentity, struct{}{})
}

// GetMempoolStats calls get_mempool_stats.
func (c *Client) GetMempoolStats(ctx context.Context) (*GetMempoolStatsResponse, error) {
	return callTyped[GetMempoolStatsResponse](ctx, c, MethodGetMempoolStats, struct{}{})
}

// GetEpochManagerStats calls get_epoch_manager_stats. The node answers only
// once its initial base layer scan is complete, so on a node that is still
// scanning the call waits until the context's deadline (or the client's
// default timeout, 60 s unless set with WithDefaultTimeout). A health poller
// should bound it with a shorter deadline.
func (c *Client) GetEpochManagerStats(ctx context.Context) (*GetEpochManagerStatsResponse, error) {
	return callTyped[GetEpochManagerStatsResponse](ctx, c, MethodGetEpochManagerStats, struct{}{})
}

// GetConsensusStatus calls get_consensus_status.
func (c *Client) GetConsensusStatus(ctx context.Context) (*GetConsensusStatusResponse, error) {
	return callTyped[GetConsensusStatusResponse](ctx, c, MethodGetConsensusStatus, struct{}{})
}

// GetCommsStats calls get_comms_stats.
func (c *Client) GetCommsStats(ctx context.Context) (*GetCommsStatsResponse, error) {
	return callTyped[GetCommsStatsResponse](ctx, c, MethodGetCommsStats, struct{}{})
}

// GetConnections calls get_connections: the node's active peer connections.
func (c *Client) GetConnections(ctx context.Context) (*GetConnectionsResponse, error) {
	return callTyped[GetConnectionsResponse](ctx, c, MethodGetConnections, struct{}{})
}

// GetShardKey calls get_shard_key: the node's own shard key for epoch (nil
// when it is not registered for the epoch). The v0.57.0 node requires
// publicKey but ignores it: it always answers for itself.
func (c *Client) GetShardKey(ctx context.Context, epoch uint64, publicKey PublicKey) (*GetShardKeyResponse, error) {
	return callTyped[GetShardKeyResponse](ctx, c, MethodGetShardKey, GetShardKeyRequest{Epoch: epoch, PublicKey: publicKey})
}

// GetCommittee calls get_committee: the committee that holds substateAddress
// in epoch. An epoch the node knows nothing about is a CodeInternalError.
func (c *Client) GetCommittee(ctx context.Context, epoch uint64, substateAddress SubstateAddress) (*GetCommitteeResponse, error) {
	return callTyped[GetCommitteeResponse](ctx, c, MethodGetCommittee, GetCommitteeRequest{Epoch: epoch, SubstateAddress: substateAddress})
}

// GetAllVNs calls get_all_vns: every validator registered for epoch.
func (c *Client) GetAllVNs(ctx context.Context, epoch uint64) (*GetAllVNsResponse, error) {
	return callTyped[GetAllVNsResponse](ctx, c, MethodGetAllVNs, GetAllVNsRequest{Epoch: epoch})
}

// GetTemplate calls get_template. A template the node does not have is
// CodeNotFound (IsNotFound).
func (c *Client) GetTemplate(ctx context.Context, address TemplateAddress) (*GetTemplateResponse, error) {
	return callTyped[GetTemplateResponse](ctx, c, MethodGetTemplate, GetTemplateRequest{TemplateAddress: address})
}

// GetSubstate calls get_substate for version of the substate id (in its
// string form, e.g. "component_<64 hex>"). It never answers CodeNotFound: a
// version the node has no record of has Status SubstateDoesNotExist. A node
// holds only its own shard group's substates, so that status means nothing
// from a node outside the committee that holds the substate (see
// GetCommittee).
func (c *Client) GetSubstate(ctx context.Context, id string, version uint64) (*GetSubstateResponse, error) {
	return callTyped[GetSubstateResponse](ctx, c, MethodGetSubstate, GetSubstateRequest{Address: id, Version: version})
}

// GetState calls get_state: the CBOR encoding of the substate at address. A
// version the node has no record of is CodeNotFound; one whose record holds
// no value is CodeSubstateDown (IsSubstateDown): a consumed version whose
// value the node has pruned, or one it holds only the value's hash of. A
// successful answer does not mean the version is current: a consumed
// version is answered with its data until its value is pruned. To tell
// whether a version is current, use GetSubstate's Status.
func (c *Client) GetState(ctx context.Context, address SubstateAddress) (*GetStateResponse, error) {
	return callTyped[GetStateResponse](ctx, c, MethodGetState, GetStateRequest{Address: address})
}

// GetTransaction calls get_transaction. A transaction the node does not hold
// is CodeNotFound, which does not mean the network does not have it.
func (c *Client) GetTransaction(ctx context.Context, id TransactionID) (*GetTransactionResponse, error) {
	return callTyped[GetTransactionResponse](ctx, c, MethodGetTransaction, GetTransactionRequest{TransactionID: id})
}

// GetTransactionResult calls get_transaction_result: the transaction's
// finalized execution on this node. CodeNotFound (IsNotFound) means the node
// has no finalized result for it: the transaction may still be pending, or
// may not involve this node's shard group. It is not a rejection.
//
// A Commit FinalDecision includes a transaction of which only the fee intent
// was committed while its main intent was rejected; read the answer's Outcome
// to know which took effect, and remember that the fee intent may hold more
// than the fee (see OutcomeOnlyFeeAccepted).
func (c *Client) GetTransactionResult(ctx context.Context, id TransactionID) (*GetTransactionResultResponse, error) {
	return callTyped[GetTransactionResultResponse](ctx, c, MethodGetTransactionResult, GetTransactionResultRequest{TransactionID: id})
}

// ListBlocks calls list_blocks: up to req.Limit blocks (at most
// MaxBlocksPageLimit), starting with req.FromID or, with FromID nil, the
// leaf block of the node's current epoch. The node does not walk parents:
// after the first block it lists the blocks that follow it in its index of
// the epoch of its current locked block, ordered by height and then block id,
// both descending (upstream blocks_get_parent_chain in
// crates/state_store_rocksdb/src/reader.rs). That is not a parent chain:
// forks and other blocks of the same height are listed too, and the list
// stops at the start of that epoch. An empty list means only that the first
// block is not in that epoch (a FromID of another epoch, or, just after an
// epoch change, the new epoch's leaf), not that the chain ends there. To
// follow a block's ancestry, read its header's parent and call GetBlock.
//
// An unknown FromID is CodeNotFound. With FromID nil, CodeNotFound means the
// node has no leaf block for its current epoch (it is not in a committee for
// the epoch, or consensus has not started there yet), not that the chain is
// empty. A node that has no locked block yet answers CodeInternalError.
func (c *Client) ListBlocks(ctx context.Context, req ListBlocksRequest) (*ListBlocksResponse, error) {
	return callTyped[ListBlocksResponse](ctx, c, MethodListBlocks, req)
}

// GetBlock calls get_block. An unknown block is CodeNotFound.
func (c *Client) GetBlock(ctx context.Context, id BlockID) (*GetBlockResponse, error) {
	return callTyped[GetBlockResponse](ctx, c, MethodGetBlock, GetBlockRequest{BlockID: id})
}

// GetBlocks calls get_blocks: a page of the node's blocks (at most
// MaxBlocksPageLimit).
func (c *Client) GetBlocks(ctx context.Context, req GetBlocksRequest) (*GetBlocksResponse, error) {
	return callTyped[GetBlocksResponse](ctx, c, MethodGetBlocks, req)
}

// GetFilteredBlocksCount calls get_filtered_blocks_count.
func (c *Client) GetFilteredBlocksCount(ctx context.Context, req GetFilteredBlocksCountRequest) (*GetBlocksCountResponse, error) {
	return callTyped[GetBlocksCountResponse](ctx, c, MethodGetFilteredBlocksCount, req)
}

// GetTxPool calls get_tx_pool: up to MaxTxPoolRecords records of the node's
// transaction pool. It fails with CodeGeneralError while consensus is not
// running.
func (c *Client) GetTxPool(ctx context.Context) (*GetTxPoolResponse, error) {
	return callTyped[GetTxPoolResponse](ctx, c, MethodGetTxPool, struct{}{})
}

// GetDiagnosticEvents calls get_diagnostic_events: one page of the node's
// diagnostic log, newest first. Pass the answer's NextCursor as the next
// request's BeforeID.
func (c *Client) GetDiagnosticEvents(ctx context.Context, req GetDiagnosticEventsRequest) (*GetDiagnosticEventsResponse, error) {
	return callTyped[GetDiagnosticEventsResponse](ctx, c, MethodGetDiagnosticEvents, req)
}
