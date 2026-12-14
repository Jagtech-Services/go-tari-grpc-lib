package validatornode

// The JSON-RPC methods tari_validator_node dispatches (upstream
// applications/tari_validator_node/src/json_rpc/server.rs at
// ootle.UpstreamVersion), one constant per method. Any other name is answered
// with CodeMethodNotFound; in particular get_transaction_status and
// get_network_committees are commented out upstream, and the methods listed
// only in the node's stale openrpc.json (get_recent_transactions,
// get_templates, get_substates, get_fees, register_validator_node) do not
// exist.
const (
	MethodSubmitTransaction          = "submit_transaction"
	MethodGetTransaction             = "get_transaction"
	MethodGetTransactionResult       = "get_transaction_result"
	MethodGetState                   = "get_state"
	MethodGetSubstate                = "get_substate"
	MethodListBlocks                 = "list_blocks"
	MethodGetTxPool                  = "get_tx_pool"
	MethodGetBlock                   = "get_block"
	MethodGetBlocks                  = "get_blocks"
	MethodGetFilteredBlocksCount     = "get_filtered_blocks_count"
	MethodGetTemplate                = "get_template"
	MethodGetIdentity                = "get_identity"
	MethodGetMempoolStats            = "get_mempool_stats"
	MethodGetEpochManagerStats       = "get_epoch_manager_stats"
	MethodGetShardKey                = "get_shard_key"
	MethodGetCommittee               = "get_committee"
	MethodGetAllVNs                  = "get_all_vns"
	MethodGetConsensusStatus         = "get_consensus_status"
	MethodGetDiagnosticEvents        = "get_diagnostic_events"
	MethodClearDiagnosticEvents      = "clear_diagnostic_events"
	MethodCreateBackupSnapshot       = "create_backup_snapshot"
	MethodAddPeer                    = "add_peer"
	MethodGetCommsStats              = "get_comms_stats"
	MethodGetConnections             = "get_connections"
	MethodPrepareLayerOneTransaction = "prepare_layer_one_transaction"
)

// Limits the v0.57.0 handlers apply (applications/tari_validator_node/src/
// json_rpc/handlers.rs); the drift test compares them with upstream.
const (
	// MaxBlocksPageLimit caps the limit of list_blocks and get_blocks; the
	// node also raises a limit of 0 to 1.
	MaxBlocksPageLimit = 100
	// DefaultDiagnosticEventLimit is the get_diagnostic_events page size
	// when the request has no limit.
	DefaultDiagnosticEventLimit = 100
	// MaxDiagnosticEventLimit caps the get_diagnostic_events page size.
	MaxDiagnosticEventLimit = 1000
	// MaxTxPoolRecords is the most records get_tx_pool returns.
	MaxTxPoolRecords = 1000
)

// MethodInfo describes one validator node JSON-RPC method.
type MethodInfo struct {
	// Name is the JSON-RPC method name, e.g. "get_identity".
	Name string
	// ClientMethod names the typed Client method that calls it, or "" for a
	// method only Call reaches.
	ClientMethod string
	// Typed reports whether Client has a typed method for it (ClientMethod
	// is not "").
	Typed bool
	// Mutating reports whether the method changes the node's state: it
	// submits a transaction, alters the peer set, deletes diagnostics,
	// writes a backup snapshot, or signs and writes a layer-one transaction
	// file. None of these has a typed method. The node authenticates no
	// caller, so anyone who can reach its JSON-RPC port can call them.
	Mutating bool
	// Submits reports whether the method submits a transaction to the
	// network. An error from Call for such a method wraps
	// ErrAmbiguousSubmit unless it is certain nothing was submitted.
	Submits bool
}

func readOnly(name, clientMethod string) MethodInfo {
	return MethodInfo{Name: name, ClientMethod: clientMethod, Typed: clientMethod != ""}
}

func mutating(name string) MethodInfo {
	return MethodInfo{Name: name, Mutating: true}
}

// methodTable lists every method upstream dispatches, in dispatch order.
var methodTable = []MethodInfo{
	{Name: MethodSubmitTransaction, Mutating: true, Submits: true},
	readOnly(MethodGetTransaction, "GetTransaction"),
	readOnly(MethodGetTransactionResult, "GetTransactionResult"),
	readOnly(MethodGetState, "GetState"),
	readOnly(MethodGetSubstate, "GetSubstate"),
	readOnly(MethodListBlocks, "ListBlocks"),
	readOnly(MethodGetTxPool, "GetTxPool"),
	readOnly(MethodGetBlock, "GetBlock"),
	readOnly(MethodGetBlocks, "GetBlocks"),
	readOnly(MethodGetFilteredBlocksCount, "GetFilteredBlocksCount"),
	readOnly(MethodGetTemplate, "GetTemplate"),
	readOnly(MethodGetIdentity, "GetIdentity"),
	readOnly(MethodGetMempoolStats, "GetMempoolStats"),
	readOnly(MethodGetEpochManagerStats, "GetEpochManagerStats"),
	readOnly(MethodGetShardKey, "GetShardKey"),
	readOnly(MethodGetCommittee, "GetCommittee"),
	readOnly(MethodGetAllVNs, "GetAllVNs"),
	readOnly(MethodGetConsensusStatus, "GetConsensusStatus"),
	readOnly(MethodGetDiagnosticEvents, "GetDiagnosticEvents"),
	mutating(MethodClearDiagnosticEvents),
	mutating(MethodCreateBackupSnapshot),
	mutating(MethodAddPeer),
	readOnly(MethodGetCommsStats, "GetCommsStats"),
	readOnly(MethodGetConnections, "GetConnections"),
	mutating(MethodPrepareLayerOneTransaction),
}

// Methods returns every method the v0.57.0 node dispatches, in its dispatch
// order. The drift test checks the set against upstream.
func Methods() []MethodInfo {
	return append([]MethodInfo(nil), methodTable...)
}

// LookupMethod returns the description of a method, and false for a name the
// node does not dispatch.
func LookupMethod(name string) (MethodInfo, bool) {
	for _, mi := range methodTable {
		if mi.Name == name {
			return mi, true
		}
	}
	return MethodInfo{}, false
}
