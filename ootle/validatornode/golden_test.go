package validatornode

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// The golden fixtures in testdata/<name>.json are whole JSON-RPC answers as
// the v0.57.0 node writes them, built field for field from the upstream Rust
// types (clients/validator_node_client/src/types.rs and the types it uses):
// serde's member names, Option written as null, 64-hex keys and ids, 80-hex
// substate addresses, FixedHash and Vec<u8> as number arrays, Duration as
// {secs,nanos}, PrimitiveDateTime as "YYYY-MM-DD HH:MM:SS.f", NumPreshards as
// its variant name. The values this package passes through undecoded
// (transactions, executions, pool records, substate values, ABI types) only
// need to be JSON of the right kind; they are representative, not checked.
// The blocks are real: the storage Blocks of a three-block chain, written by
// the v0.57.0 Block type's own serde (testdata/gen_block_fixtures.rs says how
// to make them again, which a release that changes the Block type needs).
//
// Each case calls a method against a fake node serving the fixture and checks
// the method name and the exact params sent, decodes the answer with unknown
// members refused (a member the Go types lack fails the test), and re-encodes
// the decoded value, which must equal the fixture's result.

type goldenCase struct {
	fixture string
	method  string
	// params is the exact params the call must send.
	params string
	call   func(ctx context.Context, c *Client) (any, error)
	// check, if set, spot-checks the decoded value.
	check func(t *testing.T, got any)
}

// as adapts a check of a *T.
func as[T any](check func(t *testing.T, got *T)) func(t *testing.T, got any) {
	return func(t *testing.T, got any) {
		t.Helper()
		v, ok := got.(*T)
		if !ok {
			t.Fatalf("result is %T", got)
		}
		check(t, v)
	}
}

// callInto adapts a Call into a new value of T.
func callInto[T any](method string, params any) func(ctx context.Context, c *Client) (any, error) {
	return func(ctx context.Context, c *Client) (any, error) {
		out := new(T)
		err := c.Call(ctx, method, params, out)
		return out, err
	}
}

func goldenCases(t *testing.T) []goldenCase {
	key1 := mustParse(t, ParsePublicKey, pk1)
	sa := mustParse(t, ParseSubstateAddress, saV3)
	tx := mustParse(t, ParseTransactionID, txID)
	block := mustParse(t, ParseBlockID, blockID)
	tmpl := mustParse(t, ParseTemplateAddress, template)
	warn := DiagnosticWarn
	desc := Descending
	noParams := `{}`

	identity := func(ctx context.Context, c *Client) (any, error) { return c.GetIdentity(ctx) }
	epochStats := func(ctx context.Context, c *Client) (any, error) { return c.GetEpochManagerStats(ctx) }
	consensus := func(ctx context.Context, c *Client) (any, error) { return c.GetConsensusStatus(ctx) }
	shardKey := func(ctx context.Context, c *Client) (any, error) { return c.GetShardKey(ctx, 10990, key1) }
	substate := func(ctx context.Context, c *Client) (any, error) { return c.GetSubstate(ctx, component, 3) }
	txResult := func(ctx context.Context, c *Client) (any, error) { return c.GetTransactionResult(ctx, tx) }
	diagnostics := func(ctx context.Context, c *Client) (any, error) {
		return c.GetDiagnosticEvents(ctx, GetDiagnosticEventsRequest{MinLevel: &warn, TopicPrefix: ptr("consensus."), Limit: ptr(uint64(2))})
	}
	const (
		shardKeyParams    = `{"epoch":10990,"public_key":"` + pk1 + `"}`
		substateParams    = `{"address":"` + component + `","version":3}`
		txParams          = `{"transaction_id":"` + txID + `"}`
		diagnosticsParams = `{"min_level":"warn","topic_prefix":"consensus.","since":null,"until":null,"before_id":null,"limit":2}`
	)

	return []goldenCase{
		{
			fixture: "get_identity", method: MethodGetIdentity, params: noParams, call: identity,
			check: as(func(t *testing.T, r *GetIdentityResponse) {
				if r.PublicKey != key1 || r.FeeClaimPublicKey.String() != feeKey || r.PeerID != peer1 {
					t.Errorf("identity = %+v", r)
				}
				if len(r.PublicAddresses) != 2 || len(r.SupportedProtocols) != 1 {
					t.Errorf("addresses %v, protocols %v", r.PublicAddresses, r.SupportedProtocols)
				}
				if n, err := r.Network(); err != nil || n != ootle.Esmeralda {
					t.Errorf("network = %v, %v", n, err)
				}
			}),
		},
		{
			fixture: "get_mempool_stats", method: MethodGetMempoolStats, params: noParams,
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetMempoolStats(ctx) },
			check: as(func(t *testing.T, r *GetMempoolStatsResponse) {
				if r.Size != 3 {
					t.Errorf("size = %d", r.Size)
				}
			}),
		},
		{
			fixture: "get_epoch_manager_stats", method: MethodGetEpochManagerStats, params: noParams, call: epochStats,
			check: as(func(t *testing.T, r *GetEpochManagerStatsResponse) {
				if !r.IsValid || r.CommitteeInfo == nil || r.StartEpoch == nil || *r.StartEpoch != 10517 {
					t.Fatalf("stats = %+v", r)
				}
				ci := r.CommitteeInfo
				if ci.NumShards != P256 || ci.NumShards.Shards() != 256 || ci.ShardGroup != (ShardGroup{Start: 1, EndInclusive: 64}) || ci.Epoch != 10990 {
					t.Errorf("committee info = %+v", ci)
				}
				if r.CurrentBlockHash[0] != 3 || r.CurrentBlockHash[31] != 220 {
					t.Errorf("current_block_hash = %s", r.CurrentBlockHash)
				}
			}),
		},
		{
			fixture: "get_epoch_manager_stats_unregistered", method: MethodGetEpochManagerStats, params: noParams, call: epochStats,
			check: as(func(t *testing.T, r *GetEpochManagerStatsResponse) {
				if r.IsValid || r.CommitteeInfo != nil || r.StartEpoch != nil {
					t.Errorf("stats = %+v", r)
				}
			}),
		},
		{
			fixture: "get_consensus_status", method: MethodGetConsensusStatus, params: noParams, call: consensus,
			check: as(func(t *testing.T, r *GetConsensusStatusResponse) {
				if !r.State.IsRunning() || !r.State.Known() || r.Height != 1794 {
					t.Errorf("status = %+v", r)
				}
				if len(r.StateVersions) != 3 || r.StateVersions[0] != 37 || r.StateVersions[2] != 18446744073709551615 {
					t.Errorf("state_versions = %v", r.StateVersions)
				}
				// Upstream's layout: the global shard 0, then every
				// shard of a contiguous shard group.
				checkStateVersionsLayout(t, r.StateVersions)
			}),
		},
		{
			fixture: "get_consensus_status_no_committee", method: MethodGetConsensusStatus, params: noParams, call: consensus,
			check: as(func(t *testing.T, r *GetConsensusStatusResponse) {
				if r.State != ConsensusIdle || r.StateVersions != nil {
					t.Errorf("status = %+v", r)
				}
			}),
		},
		{
			fixture: "get_comms_stats", method: MethodGetCommsStats, params: noParams,
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetCommsStats(ctx) },
			check: as(func(t *testing.T, r *GetCommsStatsResponse) {
				if r.ConnectionStatus != ConnectionOnline {
					t.Errorf("status = %q", r.ConnectionStatus)
				}
			}),
		},
		{
			fixture: "get_connections", method: MethodGetConnections, params: noParams,
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetConnections(ctx) },
			check: as(func(t *testing.T, r *GetConnectionsResponse) {
				if len(r.Connections) != 2 {
					t.Fatalf("connections = %+v", r.Connections)
				}
				in, out := r.Connections[0], r.Connections[1]
				if in.Direction != Inbound || in.Age.Std() != 63120*time.Millisecond ||
					in.PingLatency == nil || in.PingLatency.Std() != 15*time.Millisecond || in.UserAgent == nil {
					t.Errorf("connection 0 = %+v", in)
				}
				if out.Direction != Outbound || out.PingLatency != nil || out.UserAgent != nil {
					t.Errorf("connection 1 = %+v", out)
				}
			}),
		},
		{
			fixture: "get_shard_key", method: MethodGetShardKey, params: shardKeyParams, call: shardKey,
			check: as(func(t *testing.T, r *GetShardKeyResponse) {
				if r.ShardKey == nil || r.ShardKey.String() != shardKey1 || r.ShardKey.Version() != 0 {
					t.Errorf("shard key = %v", r.ShardKey)
				}
			}),
		},
		{
			fixture: "get_shard_key_unregistered", method: MethodGetShardKey, params: shardKeyParams, call: shardKey,
			check: as(func(t *testing.T, r *GetShardKeyResponse) {
				if r.ShardKey != nil {
					t.Errorf("shard key = %v, want nil", r.ShardKey)
				}
			}),
		},
		{
			fixture: "get_committee", method: MethodGetCommittee,
			params: `{"epoch":10990,"substate_address":"` + saV3 + `"}`,
			call:   func(ctx context.Context, c *Client) (any, error) { return c.GetCommittee(ctx, 10990, sa) },
			check: as(func(t *testing.T, r *GetCommitteeResponse) {
				m := r.Committee.Members
				if len(m) != 2 || m[0].PublicKey != key1 || m[0].Address != peer1 || m[1].VotePower != 1 {
					t.Errorf("members = %+v", m)
				}
			}),
		},
		{
			fixture: "get_all_vns", method: MethodGetAllVNs, params: `{"epoch":10990}`,
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetAllVNs(ctx, 10990) },
			check: as(func(t *testing.T, r *GetAllVNsResponse) {
				if len(r.VNs) != 2 || r.VNs[0].ShardKey.String() != shardKey1 || r.VNs[0].SidechainID != nil {
					t.Errorf("vns = %+v", r.VNs)
				}
			}),
		},
		{
			fixture: "get_template", method: MethodGetTemplate, params: `{"template_address":"` + template + `"}`,
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetTemplate(ctx, tmpl) },
			check: as(func(t *testing.T, r *GetTemplateResponse) {
				if r.Metadata.Address != tmpl || r.Metadata.CodeSize != 123456 || r.ABI.TemplateName != "Account" || r.ABI.Version != 0 {
					t.Errorf("template = %+v", r.Metadata)
				}
				if len(r.ABI.Functions) != 4 || string(r.ABI.Functions[0].Kind) != `"Function"` || len(r.ABI.Functions[2].Arguments) != 2 {
					t.Errorf("functions = %+v", r.ABI.Functions)
				}
			}),
		},
		{
			fixture: "get_substate", method: MethodGetSubstate, params: substateParams, call: substate,
			check: as(func(t *testing.T, r *GetSubstateResponse) {
				if r.Status != SubstateUp || r.ValueKind() != ValueComponent {
					t.Errorf("substate = %s %q", r.Status, r.ValueKind())
				}
			}),
		},
		{
			fixture: "get_substate_down", method: MethodGetSubstate, params: substateParams, call: substate,
			check: as(func(t *testing.T, r *GetSubstateResponse) {
				if r.Status != SubstateDown || r.Value != nil || r.ValueKind() != "" {
					t.Errorf("substate = %s %s", r.Status, r.Value)
				}
			}),
		},
		{
			fixture: "get_substate_does_not_exist", method: MethodGetSubstate, params: substateParams, call: substate,
			check: as(func(t *testing.T, r *GetSubstateResponse) {
				if r.Status != SubstateDoesNotExist || r.Value != nil {
					t.Errorf("substate = %s %s", r.Status, r.Value)
				}
			}),
		},
		{
			fixture: "get_state", method: MethodGetState, params: `{"address":"` + saV3 + `"}`,
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetState(ctx, sa) },
			check: as(func(t *testing.T, r *GetStateResponse) {
				if len(r.Data) != 17 || r.Data[0] != 0xa2 {
					t.Errorf("data = %x", []byte(r.Data))
				}
			}),
		},
		{
			fixture: "get_transaction", method: MethodGetTransaction, params: txParams,
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetTransaction(ctx, tx) },
			check: as(func(t *testing.T, r *GetTransactionResponse) {
				if variantName(r.Transaction) != "V1" {
					t.Errorf("transaction = %s", r.Transaction)
				}
			}),
		},
		{
			fixture: "get_transaction_result", method: MethodGetTransactionResult, params: txParams, call: txResult,
			check: as(func(t *testing.T, r *GetTransactionResultResponse) {
				want := time.Date(2026, 11, 27, 14, 3, 11, 520000000, time.UTC)
				if !r.FinalDecision.IsCommit() || r.FinalDecision.IsAbort() || !r.FinalizeAt.Time().Equal(want) {
					t.Errorf("result = %v at %v", r.FinalDecision, r.FinalizeAt)
				}
				if o, err := r.Outcome(); err != nil || o.Kind != OutcomeAccepted || o.Reason != nil {
					t.Errorf("outcome = %+v, %v", o, err)
				}
			}),
		},
		{
			// Only the fee intent was committed: the decision is
			// Commit, the outcome is not Accepted.
			fixture: "get_transaction_result_fee_only", method: MethodGetTransactionResult, params: txParams, call: txResult,
			check: as(func(t *testing.T, r *GetTransactionResultResponse) {
				if !r.FinalDecision.IsCommit() {
					t.Errorf("decision = %v, want Commit", r.FinalDecision)
				}
				o, err := r.Outcome()
				if err != nil || o.Kind != OutcomeOnlyFeeAccepted {
					t.Fatalf("outcome = %+v, %v; want OnlyFeeAccepted", o, err)
				}
				if variantName(o.Reason) != "ExecutionFailure" {
					t.Errorf("reason = %s", o.Reason)
				}
			}),
		},
		{
			fixture: "get_transaction_result_abort", method: MethodGetTransactionResult, params: txParams, call: txResult,
			check: as(func(t *testing.T, r *GetTransactionResultResponse) {
				d := r.FinalDecision
				if !d.IsAbort() || d.AbortReason != AbortInsufficientFeesPaid || !d.AbortReason.Known() || d.String() != "Abort(InsufficientFeesPaid)" {
					t.Errorf("decision = %v", d)
				}
				if r.FinalizeAt.String() != "2026-06-12 00:00:00.0" {
					t.Errorf("finalize_at = %v", r.FinalizeAt)
				}
				if o, err := r.Outcome(); err != nil || o.Kind != OutcomeRejected || canonical(t, o.Reason) != `{"InsufficientFeesPaid":"fee too low"}` {
					t.Errorf("outcome = %+v, %v", o, err)
				}
			}),
		},
		{
			fixture: "list_blocks", method: MethodListBlocks, params: `{"from_id":"` + blockID + `","limit":10}`,
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.ListBlocks(ctx, ListBlocksRequest{FromID: &block, Limit: 10})
			},
			check: as(func(t *testing.T, r *ListBlocksResponse) {
				// The block named, then the blocks below it in the node's
				// index of its epoch: here its parent, as the fixture's
				// chain has no forks.
				if got := blockIDs(t, r.Blocks); len(got) != 2 || got[0] != blockID || got[1] != genesisBlockID {
					t.Errorf("blocks %v", got)
				}
			}),
		},
		{
			fixture: "get_block", method: MethodGetBlock, params: `{"block_id":"` + blockID + `"}`,
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetBlock(ctx, block) },
			check: as(func(t *testing.T, r *GetBlockResponse) {
				if r.TotalWasmExecutionPoints != 1500000 || r.MaxBlockValidationWeight != 2000000 {
					t.Errorf("block = %+v", r)
				}
				if got := blockIDs(t, []json.RawMessage{r.Block}); got[0] != blockID {
					t.Errorf("block %v", got)
				}
			}),
		},
		{
			fixture: "get_blocks", method: MethodGetBlocks,
			params: `{"limit":10,"offset":20,"ordering_index":2,"ordering":"Descending","filter_index":null,"filter":null}`,
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.GetBlocks(ctx, GetBlocksRequest{Limit: 10, Offset: 20, OrderingIndex: ptr(uint64(2)), Ordering: &desc})
			},
			check: as(func(t *testing.T, r *GetBlocksResponse) {
				if got := blockIDs(t, r.Blocks); len(got) != 2 || got[0] != tipBlockID || got[1] != blockID {
					t.Errorf("blocks %v", got)
				}
			}),
		},
		{
			fixture: "get_filtered_blocks_count", method: MethodGetFilteredBlocksCount, params: `{"filter_index":1,"filter":"abc"}`,
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.GetFilteredBlocksCount(ctx, GetFilteredBlocksCountRequest{FilterIndex: ptr(uint64(1)), Filter: ptr("abc")})
			},
			check: as(func(t *testing.T, r *GetBlocksCountResponse) {
				if r.Count != 1794 {
					t.Errorf("count = %d", r.Count)
				}
			}),
		},
		{
			fixture: "get_tx_pool", method: MethodGetTxPool, params: noParams,
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetTxPool(ctx) },
			check: as(func(t *testing.T, r *GetTxPoolResponse) {
				if len(r.TxPool) != 1 {
					t.Errorf("%d records", len(r.TxPool))
				}
			}),
		},
		{
			fixture: "get_diagnostic_events", method: MethodGetDiagnosticEvents, params: diagnosticsParams, call: diagnostics,
			check: as(func(t *testing.T, r *GetDiagnosticEventsResponse) {
				if len(r.Events) != 2 || r.Events[0].ID != 42 || r.Events[0].Level != DiagnosticWarn ||
					r.Events[0].Fields["epoch"] != "10990" || r.Events[1].Topic != "diagnostics.cleared" {
					t.Errorf("events = %+v", r.Events)
				}
				if r.NextCursor == nil || *r.NextCursor != 41 || r.Bounds == nil || *r.Bounds != [2]uint64{1, 42} {
					t.Errorf("cursor %v, bounds %v", r.NextCursor, r.Bounds)
				}
			}),
		},
		{
			fixture: "get_diagnostic_events_empty", method: MethodGetDiagnosticEvents, params: diagnosticsParams, call: diagnostics,
			check: as(func(t *testing.T, r *GetDiagnosticEventsResponse) {
				if r.Events == nil || len(r.Events) != 0 || r.NextCursor != nil || r.Bounds != nil {
					t.Errorf("page = %+v", r)
				}
			}),
		},

		// The methods only Call reaches, with this package's params and
		// result types.
		{
			fixture: "submit_transaction", method: MethodSubmitTransaction, params: `{"transaction":{"V1":{"network":38}}}`,
			call: callInto[SubmitTransactionResponse](MethodSubmitTransaction, SubmitTransactionRequest{Transaction: json.RawMessage(`{"V1":{"network":38}}`)}),
			check: as(func(t *testing.T, r *SubmitTransactionResponse) {
				if r.TransactionID != tx || r.DryRunResult != nil {
					t.Errorf("submit = %+v", r)
				}
			}),
		},
		{
			fixture: "add_peer", method: MethodAddPeer,
			params: `{"public_key":"` + pk2 + `","addresses":["/ip4/10.0.0.5/tcp/18000"],"wait_for_dial":true}`,
			call: callInto[AddPeerResponse](MethodAddPeer, AddPeerRequest{
				PublicKey: mustParse(t, ParsePublicKey, pk2), Addresses: []string{"/ip4/10.0.0.5/tcp/18000"}, WaitForDial: true,
			}),
		},
		{
			fixture: "clear_diagnostic_events", method: MethodClearDiagnosticEvents,
			params: `{"min_level":null,"topic_prefix":"consensus.","since":null,"until":1764252191000}`,
			call: callInto[ClearDiagnosticEventsResponse](MethodClearDiagnosticEvents, ClearDiagnosticEventsRequest{
				TopicPrefix: ptr("consensus."), Until: ptr(uint64(1764252191000)),
			}),
			check: as(func(t *testing.T, r *ClearDiagnosticEventsResponse) {
				if r.Deleted != 17 {
					t.Errorf("deleted = %d", r.Deleted)
				}
			}),
		},
		{
			fixture: "create_backup_snapshot", method: MethodCreateBackupSnapshot, params: noParams,
			call: callInto[CreateBackupSnapshotResponse](MethodCreateBackupSnapshot, nil),
		},
		{
			fixture: "prepare_layer_one_transaction", method: MethodPrepareLayerOneTransaction, params: `{"params":"Registration"}`,
			call: callInto[PrepareLayerOneTransactionResponse](MethodPrepareLayerOneTransaction, PrepareLayerOneTransactionRequest{Params: LayerOneRegistration}),
		},
	}
}

func TestGolden(t *testing.T) {
	for _, tc := range goldenCases(t) {
		t.Run(tc.fixture, func(t *testing.T) {
			node := serveBody(t, 200, readFixture(t, tc.fixture))
			got, err := tc.call(context.Background(), node.client())
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			req := node.last()
			if req.HTTPMethod != "POST" || req.Path != "/json_rpc" || req.ContentType != "application/json" {
				t.Errorf("sent %s %s (%s)", req.HTTPMethod, req.Path, req.ContentType)
			}
			if req.Request.JSONRPC != "2.0" || req.Request.Method != tc.method {
				t.Errorf("sent jsonrpc %q method %q, want 2.0 %q", req.Request.JSONRPC, req.Request.Method, tc.method)
			}
			if got, want := canonical(t, req.Request.Params), canonical(t, []byte(tc.params)); got != want {
				t.Errorf("params:\n got %s\nwant %s", got, want)
			}
			if got, want := canonical(t, mustJSON(t, got)), canonical(t, fixtureResult(t, tc.fixture)); got != want {
				t.Errorf("re-encoded result differs from the fixture:\n got %s\nwant %s", got, want)
			}
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

// TestGoldenCoverage checks every dispatched method has a golden case, and
// that the typed method a case calls is the one the method table names.
func TestGoldenCoverage(t *testing.T) {
	covered := map[string]bool{}
	for _, tc := range goldenCases(t) {
		if _, ok := LookupMethod(tc.method); !ok {
			t.Errorf("golden case %s: unknown method %q", tc.fixture, tc.method)
		}
		covered[tc.method] = true
	}
	for _, mi := range Methods() {
		if !covered[mi.Name] {
			t.Errorf("method %s has no golden fixture", mi.Name)
		}
	}
}

// blockIDs returns the header ids of blocks passed through as raw JSON.
func blockIDs(t *testing.T, blocks []json.RawMessage) []string {
	t.Helper()
	ids := make([]string, len(blocks))
	for i, b := range blocks {
		var v struct {
			Header *struct {
				ID *string `json:"id"`
			} `json:"header"`
		}
		if err := json.Unmarshal(b, &v); err != nil || v.Header == nil || v.Header.ID == nil {
			t.Fatalf("block %d has no header id: %v", i, err)
		}
		ids[i] = *v.Header.ID
	}
	return ids
}

// checkStateVersionsLayout checks a state_versions map has the layout
// upstream's ShardStateVersions::convert_to_map writes: the global shard 0,
// then a contiguous, non-empty range of shards within 1..MaxShard.
func checkStateVersionsLayout(t *testing.T, versions map[uint32]uint64) {
	t.Helper()
	if _, ok := versions[0]; !ok {
		t.Errorf("state_versions %v has no global shard 0", versions)
	}
	var lo, hi uint32
	for k := range versions {
		if k == 0 {
			continue
		}
		if lo == 0 || k < lo {
			lo = k
		}
		if k > hi {
			hi = k
		}
	}
	if lo == 0 || hi > MaxShard || int(hi-lo)+2 != len(versions) {
		t.Errorf("state_versions keys %v are not 0 and a contiguous shard group", versions)
	}
}
