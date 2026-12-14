package indexer

// RouteInfo describes one route of the tari_indexer REST API (upstream
// applications/tari_indexer/src/rest_api/server.rs, fn api_routes) and the
// Client method that calls it.
type RouteInfo struct {
	// Method is the HTTP method.
	Method string
	// Path is upstream's path pattern, nests resolved, e.g.
	// "/substates/{substate_id}".
	Path string
	// ClientMethod names the Client method that calls the route, or "".
	ClientMethod string
	// Implemented reports whether the client calls the route (or, for an
	// alias, an identical one: see Note).
	Implemented bool
	// Streaming marks a route that answers with a stream.
	Streaming bool
	// Submits reports whether the route submits a transaction to the
	// network. The error of a call of it wraps ErrAmbiguousSubmit unless it
	// is certain nothing was submitted.
	Submits bool
	// Note explains anything unusual.
	Note string
}

// Routes returns every route the v0.57.0 indexer serves under its API
// router (the Swagger UI and the metrics listener are not part of it), in the
// router's order. The drift test checks the set against upstream's router.
func Routes() []RouteInfo {
	return []RouteInfo{
		{Method: "GET", Path: "/health", ClientMethod: "Health", Implemented: true, Note: "503 carries the health report, not an error body"},
		{Method: "GET", Path: "/ready", ClientMethod: "Ready", Implemented: true},
		{Method: "GET", Path: "/identity", ClientMethod: "GetIdentity", Implemented: true},
		{Method: "GET", Path: "/info", ClientMethod: "GetInfo", Implemented: true},
		{Method: "GET", Path: "/wait-until-ready", ClientMethod: "WaitUntilReady", Implemented: true},
		{Method: "GET", Path: "/epoch-manager/stats", ClientMethod: "GetEpochManagerStats", Implemented: true},
		{Method: "GET", Path: "/network", ClientMethod: "GetNetwork", Implemented: true},
		{Method: "GET", Path: "/network/economics", ClientMethod: "GetNetworkEconomics", Implemented: true},
		{Method: "GET", Path: "/network/stats", ClientMethod: "GetNetworkStats", Implemented: true},
		{Method: "GET", Path: "/network/connections", ClientMethod: "GetConnections", Implemented: true},
		{Method: "GET", Path: "/validators", ClientMethod: "ListValidators", Implemented: true},
		{Method: "GET", Path: "/committees", ClientMethod: "GetCommittee", Implemented: true},
		{Method: "POST", Path: "/substates/fetch", ClientMethod: "FetchSubstates", Implemented: true},
		{Method: "POST", Path: "/substates/versions", ClientMethod: "GetSubstateVersions", Implemented: true},
		{Method: "GET", Path: "/substates/watched", ClientMethod: "ListWatchedSubstates", Implemented: true},
		{Method: "GET", Path: "/substates/{substate_id}", ClientMethod: "GetSubstate", Implemented: true},
		{Method: "POST", Path: "/transactions", ClientMethod: "SubmitTransaction", Implemented: true, Submits: true, Note: "errors wrap ErrAmbiguousSubmit unless provably not submitted"},
		{Method: "POST", Path: "/transactions/dry-run", ClientMethod: "DryRunTransaction", Implemented: true},
		{Method: "GET", Path: "/transactions/recent", ClientMethod: "ListRecentTransactions", Implemented: true},
		{Method: "GET", Path: "/transactions/{transaction_id}/result", ClientMethod: "GetTransactionResult", Implemented: true},
		{Method: "GET", Path: "/transactions/{transaction_id}", ClientMethod: "GetTransaction", Implemented: true},
		{Method: "GET", Path: "/transactions/events", ClientMethod: "QueryTransactionEvents", Implemented: true},
		{Method: "GET", Path: "/transactions/events/stream", ClientMethod: "StreamTransactionEvents", Implemented: true, Streaming: true, Note: "server-sent events"},
		{Method: "GET", Path: "/templates/watched", ClientMethod: "ListWatchedTemplates", Implemented: true},
		{Method: "GET", Path: "/templates/catalogue", ClientMethod: "ListTemplateCatalogue", Implemented: true},
		{Method: "GET", Path: "/templates/catalogue/{template_address}", ClientMethod: "GetTemplateCatalogueEntry", Implemented: true},
		{Method: "GET", Path: "/templates/{template_address}", ClientMethod: "GetTemplateDefinition", Implemented: true},
		{Method: "POST", Path: "/utxos/fetch", ClientMethod: "FetchUTXOs", Implemented: true},
		{Method: "POST", Path: "/utxos/stream", ClientMethod: "StreamUTXOUpdates", Implemented: true, Streaming: true, Note: "newline-delimited JSON framing only; the default protobuf framing is not implemented"},
		{Method: "GET", Path: "/transaction-receipts", ClientMethod: "ListTransactionReceipts", Implemented: true},
		{Method: "GET", Path: "/transaction-receipts/{address}", ClientMethod: "GetTransactionReceipt", Implemented: true},
		{Method: "GET", Path: "/resources/xtr", ClientMethod: "GetTariResource", Implemented: true, Note: "alias: the same handler as /resources/tari, which GetTariResource calls"},
		{Method: "GET", Path: "/resources/tari", ClientMethod: "GetTariResource", Implemented: true},
		{Method: "GET", Path: "/resources/{resource_address}", ClientMethod: "GetResource", Implemented: true},
		{Method: "GET", Path: "/epoch-checkpoints", ClientMethod: "ListEpochCheckpoints", Implemented: true},
		{Method: "GET", Path: "/epoch-checkpoints/latest", ClientMethod: "GetLatestEpochCheckpoint", Implemented: true},
		{Method: "GET", Path: "/epoch-checkpoints/latest/shard-groups", ClientMethod: "GetLatestShardGroupCheckpoints", Implemented: true},
		{Method: "GET", Path: "/events", ClientMethod: "SubscribeEvents", Implemented: true, Streaming: true, Note: "server-sent events"},
	}
}
