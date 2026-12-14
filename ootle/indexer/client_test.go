package indexer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

func TestMain(m *testing.M) {
	// Golden fixtures must match the Go types exactly: an unknown member in
	// a fixture means the Go type lacks a field.
	rejectUnknownFields.Store(true)
	os.Exit(m.Run())
}

const (
	hexTx        = "28554ffdaccebd7ecb9f313a72e272e27fe3f2c7b1d15b1c6a7df5a361769dd8"
	hexKey       = "df9ecf4c79e5ad77701cfc88c196632b353149d85810a381f469f8fc05dc1b92"
	hexBlock     = "35b0fad16758b58124f39f00d26061704514be4e39c1e03b7b23534afd6081e3"
	hexComponent = "13e5c80a2cb759451513d80f7944f1fd979af53f95efeeaf8decfc9c66481dab"
	hexResource  = "beb441370ff9b72d8e542ced70a0bf8caa1c7400862e940dbb7dc591d9380406"
	hexTemplate  = "3fd87df82c3d4d8a3521729b27607a8e73df04e2b3014eac276d06397ed772f2"
	hexUTXO      = "c8dac31a87f82dbabfaa39a3cbebd557bf231b4d7483cd8dfa4bcfac958ad122"
	hexReceipt   = "2b5039bb5b5869a6cb0e247c536387c918943c8637c43c1f4ddd83645a4767d7"
	hexKey2      = "daa7e410dcf14156d3ab3a94f42aad2b43806b9e2d50c2a63241c1d6aee238e5"
)

func fixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustHash(t testing.TB, s string) Hash32 {
	t.Helper()
	h, err := ParseHash32(s)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func ptr[T any](v T) *T { return &v }

// sameJSON reports whether a and b are the same JSON value.
func sameJSON(t testing.TB, a, b []byte) bool {
	t.Helper()
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		t.Fatalf("unmarshal %s: %v", a, err)
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		t.Fatalf("unmarshal %s: %v", b, err)
	}
	return reflect.DeepEqual(va, vb)
}

type seenRequest struct {
	method, path, rawPath, query, contentType, accept string
	body                                              []byte
}

// fakeIndexer serves one canned answer and records the request.
func fakeIndexer(t *testing.T, status int, contentType string, body []byte) (*Client, *seenRequest) {
	t.Helper()
	seen := &seenRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*seen = seenRequest{
			method: r.Method, path: r.URL.Path, rawPath: r.URL.EscapedPath(), query: r.URL.RawQuery,
			contentType: r.Header.Get("Content-Type"), accept: r.Header.Get("Accept"), body: b,
		}
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c, seen
}

type routeCase struct {
	name    string
	method  string
	path    string // escaped path the server must see
	query   string // raw query the server must see
	body    string // JSON body the server must see ("" for none)
	fixture string
	call    func(context.Context, *Client) (any, error)
	check   func(*testing.T, any)
}

func routeCases(t *testing.T) []routeCase {
	compID := SubstateID("component_" + hexComponent)
	resAddr, err := ootle.ParseResourceAddress("resource_" + hexResource)
	if err != nil {
		t.Fatal(err)
	}
	txID, _ := ParseTransactionID(hexTx)
	tmpl := mustHash(t, hexTemplate)
	receipt, _ := ParseReceiptAddress(hexReceipt)
	key, _ := ParsePublicKey(hexKey)
	return []routeCase{
		{name: "health", method: "GET", path: "/health", fixture: "health_ok.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.Health(ctx) }},
		{name: "identity", method: "GET", path: "/identity", fixture: "identity.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetIdentity(ctx) },
			check: func(t *testing.T, v any) {
				if v.(*GetIdentityResponse).PublicKey != key {
					t.Error("public key")
				}
			}},
		{name: "info", method: "GET", path: "/info", fixture: "info.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetInfo(ctx) },
			check: func(t *testing.T, v any) {
				info := v.(*GetIndexerInfoResponse)
				if info.Network != ootle.Esmeralda || info.CurrentEpoch != 1093 || info.SidechainID != nil ||
					info.TransactionReceiptRetentionEpochs != nil || *info.TransactionRetentionEpochs != 720 ||
					len(info.UtxoTombstoneHorizons) != 2 || info.UtxoTombstoneHorizons[1] != (ShardStateVersion{17, 40211}) {
					t.Errorf("info = %+v", info)
				}
				if err := info.CheckNetwork(ootle.Esmeralda); err != nil {
					t.Error(err)
				}
				if err := info.CheckNetwork(ootle.MainNet); !errors.Is(err, ErrNetworkMismatch) {
					t.Errorf("CheckNetwork(mainnet) = %v", err)
				}
			}},
		{name: "epoch manager stats", method: "GET", path: "/epoch-manager/stats", fixture: "epoch_manager_stats.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetEpochManagerStats(ctx) }},
		{name: "network", method: "GET", path: "/network", fixture: "network.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetNetwork(ctx) }},
		{name: "network economics", method: "GET", path: "/network/economics", fixture: "network_economics.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetNetworkEconomics(ctx) },
			check: func(t *testing.T, v any) {
				e := v.(*GetNetworkEconomicsResponse)
				if e.TotalSupply.String() != "20999998600000" || e.BurnRateRetiredFrom != nil {
					t.Errorf("economics = %+v", e)
				}
			}},
		{name: "network stats", method: "GET", path: "/network/stats", fixture: "network_stats.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetNetworkStats(ctx) },
			check: func(t *testing.T, v any) {
				s := v.(*GetNetworkSyncStateResponse)
				if s.NetworkDesc.NumPreshards.Shards() != 256 || s.ShardGroups[1].Phase.Kind != PhaseHalted ||
					s.ShardGroups[1].Phase.Shard != 130 || s.SyncProgress.LastStateVersions[0] != (ShardStateVersionEpoch{1, 40211, 1092}) {
					t.Errorf("stats = %+v", s)
				}
			}},
		{name: "connections", method: "GET", path: "/network/connections", fixture: "connections.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetConnections(ctx) },
			check: func(t *testing.T, v any) {
				if got := v.(*GetConnectionsResponse).Connections[0].Age.Std(); got != time.Hour+120*time.Millisecond {
					t.Errorf("age = %v", got)
				}
			}},
		{name: "validators", method: "GET", path: "/validators", query: "epoch=1093", fixture: "validators.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.ListValidators(ctx, ListValidatorsRequest{Epoch: ptr(uint64(1093))})
			}},
		{name: "committee", method: "GET", path: "/committees", query: "epoch=0&shard=0", fixture: "committee.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetCommittee(ctx, GetCommitteeRequest{}) },
			check: func(t *testing.T, v any) {
				cm := v.(*GetCommitteeResponse).Committee
				if cm.Proof == nil || len(cm.Proof) != 0 || cm.ShardGroup != (ShardGroup{0, 255}) {
					t.Errorf("committee = %+v", cm)
				}
			}},
		{name: "fetch substates", method: "POST", path: "/substates/fetch", fixture: "substates_fetch.json",
			body: `{"requests":["component_` + hexComponent + `","resource_` + hexResource + `"],"cached_only":false,"include_proofs":true}`,
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.FetchSubstates(ctx, GetSubstatesRequest{
					Requests:      []SubstateID{SubstateID("component_" + strings.ToUpper(hexComponent)), "resource_" + SubstateID(hexResource)},
					IncludeProofs: true,
				})
			},
			check: func(t *testing.T, v any) {
				r := v.(*GetSubstatesResponse)
				proven := r.Proven()
				if len(r.Substates) != 2 || r.Substates[compID].Version != 3 || len(proven) != 1 ||
					!bytes.Equal(proven[compID].CommitProof, []byte("\xa1bV1\xa1dbody\x00")) {
					t.Errorf("fetch = %+v, proven %+v", r, proven)
				}
				// The id as the caller wrote it (upper-case hex) is found
				// through the accessors, which canonicalise it.
				asSent := SubstateID("component_" + strings.ToUpper(hexComponent))
				if s, ok := r.Substate(asSent); !ok || s.Version != 3 {
					t.Errorf("Substate(%s) = %+v, %v", asSent, s, ok)
				}
				if p, ok := r.Proof(asSent); !ok || !bytes.Equal(p.CommitProof, proven[compID].CommitProof) || p.Anchor != proven[compID].Anchor {
					t.Errorf("Proof(%s) = %+v, %v", asSent, p, ok)
				}
				if _, ok := r.Proof("resource_" + SubstateID(hexResource)); ok {
					t.Error("Proof of a substate without one")
				}
				if _, ok := r.Substate("bogus"); ok {
					t.Error("Substate(bogus)")
				}
			}},
		{name: "substate versions", method: "POST", path: "/substates/versions", fixture: "substates_versions.json",
			body: `{"substate_ids":["component_` + hexComponent + `"]}`,
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.GetSubstateVersions(ctx, GetSubstateVersionsRequest{SubstateIDs: []SubstateID{compID}})
			},
			check: func(t *testing.T, v any) {
				r := v.(*GetSubstateVersionsResponse)
				if got, ok := r.Version(SubstateID("component_" + strings.ToUpper(hexComponent))); !ok || got != 3 {
					t.Errorf("Version(upper-case id) = %d, %v", got, ok)
				}
				if _, ok := r.Version(SubstateID("vault_" + hexResource)); ok {
					t.Error("Version of an id not in the answer")
				}
			}},
		{name: "watched substates", method: "GET", path: "/substates/watched", query: "limit=10&offset=20&template_address=" + hexTemplate, fixture: "substates_watched.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.ListWatchedSubstates(ctx, ListWatchedSubstatesRequest{TemplateAddress: &tmpl, Limit: ptr(uint64(10)), Offset: ptr(uint64(20))})
			}},
		{name: "substate up", method: "GET", path: "/substates/component_" + hexComponent, query: "version=3", fixture: "substate_up.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.GetSubstate(ctx, compID, GetSubstateRequest{Version: ptr(uint64(3))})
			},
			check: func(t *testing.T, v any) {
				r := v.(*GetSubstateResponse)
				if r.State.Up == nil || r.State.Down != nil || len(r.State.Up.Substate) != 12 || r.Proof.DownProof != nil {
					t.Errorf("substate = %+v", r)
				}
			}},
		{name: "substate down", method: "GET", path: "/substates/component_" + hexComponent, query: "include_proof=true", fixture: "substate_down.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.GetSubstate(ctx, compID, GetSubstateRequest{IncludeProof: true})
			},
			check: func(t *testing.T, v any) {
				r := v.(*GetSubstateResponse)
				if r.State.Down == nil || r.State.Up != nil || r.Proof == nil || len(r.Proof.DownProof) == 0 {
					t.Errorf("substate = %+v", r)
				}
			}},
		{name: "submit", method: "POST", path: "/transactions", fixture: "submit.json", body: `{"transaction":"AQID"}`,
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.SubmitTransaction(ctx, SubmitTransactionRequest{Transaction: []byte{1, 2, 3}})
			},
			check: func(t *testing.T, v any) {
				if v.(*SubmitTransactionResponse).TransactionID != txID {
					t.Error("transaction id")
				}
			}},
		{name: "dry run", method: "POST", path: "/transactions/dry-run", fixture: "dry_run.json", body: `{"transaction":"AQID"}`,
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.DryRunTransaction(ctx, SubmitTransactionRequest{Transaction: []byte{1, 2, 3}})
			}},
		{name: "recent", method: "GET", path: "/transactions/recent", query: "last_id=" + hexTx + "&limit=5&source=gossip", fixture: "transactions_recent.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.ListRecentTransactions(ctx, ListRecentTransactionsRequest{Limit: ptr(uint32(5)), LastID: &txID, Source: ptr(SourceGossip)})
			}},
		{name: "result finalized", method: "GET", path: "/transactions/" + hexTx + "/result", query: "include_proof=true", fixture: "result_finalized.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.GetTransactionResult(ctx, txID, GetTransactionResultQuery{IncludeProof: true})
			},
			check: func(t *testing.T, v any) {
				r := v.(*GetTransactionResultResponse)
				f := r.Result.Finalized
				if f == nil || !f.FinalDecision.IsCommit() || f.ExecutionResult == nil || f.ExecutionTime.Std() != 4200*time.Microsecond ||
					f.FinalizedTime.String() != "2026-01-02 03:04:09.5" || r.Receipt == nil || r.Receipt.Proof != nil {
					t.Errorf("result = %+v", r)
				}
			}},
		{name: "result aborted", method: "GET", path: "/transactions/" + hexTx + "/result", fixture: "result_aborted.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.GetTransactionResult(ctx, txID, GetTransactionResultQuery{})
			},
			check: func(t *testing.T, v any) {
				f := v.(*GetTransactionResultResponse).Result.Finalized
				if f == nil || f.FinalDecision.IsCommit() || f.FinalDecision.AbortReason() != AbortInsufficientFeesPaid || f.ExecutionResult != nil {
					t.Errorf("result = %+v", f)
				}
			}},
		{name: "result pending", method: "GET", path: "/transactions/" + hexTx + "/result", fixture: "result_pending.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.GetTransactionResult(ctx, txID, GetTransactionResultQuery{})
			},
			check: func(t *testing.T, v any) {
				if r := v.(*GetTransactionResultResponse).Result; !r.Pending || r.Finalized != nil || r.Rejected != nil {
					t.Errorf("result = %+v", r)
				}
			}},
		{name: "result rejected", method: "GET", path: "/transactions/" + hexTx + "/result", fixture: "result_rejected.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.GetTransactionResult(ctx, txID, GetTransactionResultQuery{})
			}},
		{name: "transaction", method: "GET", path: "/transactions/" + hexTx, fixture: "transaction_entry.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetTransaction(ctx, txID) },
			check: func(t *testing.T, v any) {
				e := v.(*GetTransactionResponse).Transaction
				if e.Summary.Outcome != OutcomeCommit || e.CreatedAt.Time().Nanosecond() != 123456789 || e.Source != SourceLocal {
					t.Errorf("entry = %+v", e)
				}
			}},
		{name: "transaction events", method: "GET", path: "/transactions/events", query: "limit=2&resource_address=resource_" + hexResource + "&topic=std.vault.withdraw", fixture: "transaction_events.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.QueryTransactionEvents(ctx, QueryTransactionEventsRequest{Topic: ptr("std.vault.withdraw"), ResourceAddress: &resAddr, Limit: ptr(uint32(2))})
			}},
		{name: "watched templates", method: "GET", path: "/templates/watched", fixture: "templates_watched.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.ListWatchedTemplates(ctx) }},
		{name: "template catalogue", method: "GET", path: "/templates/catalogue", query: "limit=2&name_filter=Count", fixture: "templates_catalogue.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.ListTemplateCatalogue(ctx, ListTemplateCatalogueRequest{NameFilter: ptr("Count"), Limit: ptr(uint64(2))})
			}},
		// The next page: after is a template address, sent as 64 hex
		// characters (upstream Option<TemplateAddress>, a Hash32).
		{name: "template catalogue after", method: "GET", path: "/templates/catalogue", query: "after=" + hexTemplate + "&limit=2", fixture: "templates_catalogue.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.ListTemplateCatalogue(ctx, ListTemplateCatalogueRequest{After: &tmpl, Limit: ptr(uint64(2))})
			}},
		{name: "template catalogue entry", method: "GET", path: "/templates/catalogue/" + hexTemplate, fixture: "template_catalogue_entry.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetTemplateCatalogueEntry(ctx, tmpl) }},
		{name: "template definition", method: "GET", path: "/templates/" + hexTemplate, fixture: "template_definition.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetTemplateDefinition(ctx, tmpl) }},
		{name: "fetch utxos", method: "POST", path: "/utxos/fetch", fixture: "utxos_fetch.json",
			body: `{"tag_and_nonce_pairs":[[305419896,"` + hexKey2 + `"]],"resource_address":"resource_` + hexResource + `","unspent_at":[[5,1530]]}`,
			call: func(ctx context.Context, c *Client) (any, error) {
				nonce, _ := ParsePublicKey(hexKey2)
				return c.FetchUTXOs(ctx, GetUtxosRequest{
					TagAndNoncePairs: []TagAndNonce{{305419896, nonce}}, ResourceAddress: resAddr,
					UnspentAt: []*ShardStateVersion{{5, 1530}},
				})
			}},
		{name: "receipts", method: "GET", path: "/transaction-receipts", query: "last_id=" + hexReceipt + "&ordering=Descending", fixture: "receipts.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.ListTransactionReceipts(ctx, ListTransactionReceiptsRequest{LastID: &receipt, Ordering: Descending})
			}},
		{name: "receipt", method: "GET", path: "/transaction-receipts/" + hexReceipt, fixture: "receipt.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetTransactionReceipt(ctx, receipt) }},
		{name: "tari resource", method: "GET", path: "/resources/tari", fixture: "resource.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetTariResource(ctx) }},
		{name: "resource", method: "GET", path: "/resources/resource_" + hexResource, fixture: "resource.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetResource(ctx, resAddr) }},
		{name: "epoch checkpoints", method: "GET", path: "/epoch-checkpoints", query: "from_epoch=1091&include_committees=true&shard=3", fixture: "epoch_checkpoints.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.ListEpochCheckpoints(ctx, ListEpochCheckpointsRequest{FromEpoch: ptr(uint64(1091)), Shard: ptr(uint32(3)), IncludeCommittees: true})
			}},
		{name: "latest epoch checkpoint", method: "GET", path: "/epoch-checkpoints/latest", fixture: "epoch_checkpoint_latest.json",
			call: func(ctx context.Context, c *Client) (any, error) {
				return c.GetLatestEpochCheckpoint(ctx, GetLatestEpochCheckpointRequest{})
			},
			check: func(t *testing.T, v any) {
				cp := v.(*GetLatestEpochCheckpointResponse).Checkpoint
				if cp.Epoch != 1092 || cp.NextEpochValidatorSetHash == nil || len(cp.Checkpoint) == 0 || cp.NextEpochCommittee != nil {
					t.Errorf("checkpoint = %+v", cp)
				}
			}},
		{name: "latest shard group checkpoints", method: "GET", path: "/epoch-checkpoints/latest/shard-groups", fixture: "epoch_checkpoints_shard_groups.json",
			call: func(ctx context.Context, c *Client) (any, error) { return c.GetLatestShardGroupCheckpoints(ctx) }},
	}
}

// TestRoutes calls every JSON route against a fake indexer serving a golden
// fixture: it checks the request the client sends, decodes the fixture
// strictly (unknown members rejected) and re-encodes it to the same JSON.
func TestRoutes(t *testing.T) {
	for _, tc := range routeCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			body := fixture(t, tc.fixture)
			c, seen := fakeIndexer(t, http.StatusOK, "application/json", body)
			got, err := tc.call(context.Background(), c)
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if seen.method != tc.method || seen.rawPath != tc.path || seen.query != tc.query {
				t.Errorf("request %s %s?%s, want %s %s?%s", seen.method, seen.rawPath, seen.query, tc.method, tc.path, tc.query)
			}
			if seen.accept != "application/json" {
				t.Errorf("Accept = %q", seen.accept)
			}
			if tc.body != "" {
				if seen.contentType != "application/json" || !sameJSON(t, seen.body, []byte(tc.body)) {
					t.Errorf("body %s (%s), want %s", seen.body, seen.contentType, tc.body)
				}
			} else if len(seen.body) != 0 {
				t.Errorf("unexpected body %s", seen.body)
			}
			if tc.check != nil {
				tc.check(t, got)
			}
			again, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("re-encode: %v", err)
			}
			if !sameJSON(t, again, body) {
				t.Errorf("re-encoded\n%s\nwant\n%s", again, body)
			}
		})
	}
}

func TestReadyAndWaitUntilReady(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(context.Context, *Client) error
		path string
	}{
		{"ready", func(ctx context.Context, c *Client) error { return c.Ready(ctx) }, "/ready"},
		{"wait", func(ctx context.Context, c *Client) error { return c.WaitUntilReady(ctx) }, "/wait-until-ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, seen := fakeIndexer(t, 200, "application/json", []byte(`{}`))
			if err := tc.call(context.Background(), c); err != nil || seen.path != tc.path {
				t.Fatalf("err %v path %s", err, seen.path)
			}
			c, _ = fakeIndexer(t, 200, "application/json", []byte(`null`))
			if err := tc.call(context.Background(), c); !errors.Is(err, ErrInvalidResponse) {
				t.Errorf("null answer: %v", err)
			}
			c, _ = fakeIndexer(t, 503, "application/json", []byte(`{"error":"Indexer is still scanning"}`))
			err := tc.call(context.Background(), c)
			if !IsUnavailable(err) || !strings.Contains(err.Error(), "still scanning") {
				t.Errorf("503: %v", err)
			}
		})
	}
}

func TestHealth(t *testing.T) {
	c, _ := fakeIndexer(t, 503, "application/json", fixture(t, "health_unhealthy.json"))
	h, err := c.Health(context.Background())
	if !IsUnavailable(err) || h == nil || h.Healthy() || h.NetworkOK {
		t.Errorf("unhealthy: %+v, %v", h, err)
	}
	c, _ = fakeIndexer(t, 503, "text/plain", []byte("upstream down"))
	h, err = c.Health(context.Background())
	if !IsUnavailable(err) || h != nil || !strings.Contains(err.Error(), "upstream down") {
		t.Errorf("proxy 503: %+v, %v", h, err)
	}
	c, _ = fakeIndexer(t, 200, "application/json", fixture(t, "health_unhealthy.json"))
	if _, err = c.Health(context.Background()); !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("200 with an unhealthy report: %v", err)
	}
	c, _ = fakeIndexer(t, 500, "application/json", []byte(`{"error":"Internal server error"}`))
	if h, err = c.Health(context.Background()); h != nil || err == nil {
		t.Errorf("500: %+v, %v", h, err)
	}
}

func TestVerifyNetwork(t *testing.T) {
	c, _ := fakeIndexer(t, 200, "application/json", fixture(t, "info.json"))
	if info, err := c.VerifyNetwork(context.Background(), ootle.Esmeralda); err != nil {
		t.Error(err)
	} else if err := info.CheckCompatible(); err != nil {
		t.Errorf("CheckCompatible on the v0.57.0 /info (version %q): %v", info.Version, err)
	}
	if _, err := c.VerifyNetwork(context.Background(), ootle.MainNet); !errors.Is(err, ErrNetworkMismatch) {
		t.Errorf("mainnet: %v", err)
	}
	// A network byte that contradicts the network name is refused when decoding.
	bad := bytes.Replace(fixture(t, "info.json"), []byte(`"network_byte":38`), []byte(`"network_byte":0`), 1)
	c, _ = fakeIndexer(t, 200, "application/json", bad)
	if _, err := c.GetInfo(context.Background()); !errors.Is(err, ErrNetworkMismatch) || !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("inconsistent network byte: %v", err)
	}
	if _, err := c.VerifyNetwork(context.Background(), ootle.Esmeralda); !errors.Is(err, ErrNetworkMismatch) || !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("VerifyNetwork, inconsistent network byte: %v", err)
	}

	// An older indexer (the explorer's captured 0.40.2 /info) lacks members
	// v0.57.0 requires. GetInfo fails on its shape; VerifyNetwork still tells
	// a wrong network, and names the version when the network is right.
	old := fixture(t, "old_info.json")
	c, _ = fakeIndexer(t, 200, "application/json", old)
	if _, err := c.GetInfo(context.Background()); !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("GetInfo on 0.40.2: %v", err)
	}
	_, err := c.VerifyNetwork(context.Background(), ootle.MainNet)
	if !errors.Is(err, ErrNetworkMismatch) || errors.Is(err, ErrInvalidResponse) || errors.Is(err, ErrIncompatibleVersion) {
		t.Errorf("VerifyNetwork(mainnet) on a 0.40.2 esmeralda indexer: %v", err)
	}
	info, err := c.VerifyNetwork(context.Background(), ootle.Esmeralda)
	if info != nil || !errors.Is(err, ErrIncompatibleVersion) || !errors.Is(err, ErrInvalidResponse) || errors.Is(err, ErrNetworkMismatch) ||
		!strings.Contains(err.Error(), `version "0.40.2"`) || !strings.Contains(err.Error(), "utxo_tombstone_horizons") {
		t.Errorf("VerifyNetwork(esmeralda) on 0.40.2: %+v, %v", info, err)
	}
	// Without the network members the answer is invalid whatever else it
	// holds.
	c, _ = fakeIndexer(t, 200, "application/json", []byte(`{"version":"9.9.9"}`))
	if _, err := c.VerifyNetwork(context.Background(), ootle.Esmeralda); !errors.Is(err, ErrInvalidResponse) || errors.Is(err, ErrNetworkMismatch) {
		t.Errorf("no network: %v", err)
	}
	bad = bytes.Replace(fixture(t, "network.json"), []byte(`"network_byte":38`), []byte(`"network_byte":36`), 1)
	c, _ = fakeIndexer(t, 200, "application/json", bad)
	if _, err := c.GetNetwork(context.Background()); !errors.Is(err, ErrNetworkMismatch) {
		t.Errorf("inconsistent network byte: %v", err)
	}
}

// TestCheckCompatible: the version the indexer reports ("0.57.0", without the
// v of ootle.UpstreamVersion) passes for any patch release of the minor
// release this package mirrors, and nothing else does.
func TestCheckCompatible(t *testing.T) {
	for _, v := range []string{"0.57.0", "v0.57.3", "0.57.1-rc.1"} {
		if err := (&GetIndexerInfoResponse{Version: v}).CheckCompatible(); err != nil {
			t.Errorf("CheckCompatible(%q) = %v", v, err)
		}
	}
	for _, v := range []string{"0.58.0", "1.57.0", "0.56.9", "garbage", ""} {
		err := (&GetIndexerInfoResponse{Version: v}).CheckCompatible()
		if !errors.Is(err, ErrIncompatibleVersion) || !strings.Contains(err.Error(), "indexer reports version "+strconv.Quote(v)+", want 0.57.x") {
			t.Errorf("CheckCompatible(%q) = %v", v, err)
		}
	}
}

// TestVersionErrorsAreRedacted: the version and network an indexer reports
// are text it chose, so the errors that quote them replace anything shaped
// like a token the wallet daemon issues, also one that a cut splits, and
// VerifyNetwork's the client's own secrets too.
func TestVersionErrorsAreRedacted(t *testing.T) {
	const secret = "s3cr3tT0kenBody"
	err := (&GetIndexerInfoResponse{Version: "0.58.0-tw_" + secret}).CheckCompatible()
	if !errors.Is(err, ErrIncompatibleVersion) || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("CheckCompatible: %v", err)
	}
	for name, tc := range map[string]struct {
		version, network string
		want             error
	}{
		"version":     {"0.40.2-tw_" + secret, "esmeralda", ErrIncompatibleVersion},
		"version cut": {"0.40.2-" + strings.Repeat("x", 46) + "-tw_" + secret + secret, "esmeralda", ErrIncompatibleVersion},
		"network":     {"0.57.0", "tw_" + secret, ErrInvalidResponse},
		"network cut": {"0.57.0", strings.Repeat("x", 20) + "-tc_" + secret + secret, ErrInvalidResponse},
	} {
		body, err := json.Marshal(map[string]any{"version": tc.version, "network": tc.network, "network_byte": 38})
		if err != nil {
			t.Fatal(err)
		}
		c, _ := fakeIndexer(t, 200, "application/json", body)
		_, err = c.VerifyNetwork(context.Background(), ootle.Esmeralda)
		if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "[redacted]") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A version that echoes the request's path, which holds a token, also
	// where the cut at 64 bytes splits it.
	const pathToken = "tok3nSECRETpath"
	for _, lead := range []string{"0.40.2 ", "0.40.2 " + strings.Repeat("x", 50)} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"version":"`+lead+r.URL.Path+`","network":"esmeralda","network_byte":38}`)
		}))
		c, err := New(srv.URL + "/" + pathToken)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.VerifyNetwork(context.Background(), ootle.Esmeralda)
		srv.Close()
		if !errors.Is(err, ErrIncompatibleVersion) || strings.Contains(err.Error(), "tok3n") || !strings.Contains(err.Error(), "[redac") {
			t.Errorf("path echoed after %d bytes: %v", len(lead), err)
		}
	}
}

// TestVerifyNetworkPassesANewerIndexer pins what VerifyNetwork does not do,
// with production decoding (unknown members skipped): a newer indexer whose
// /info has v0.57.0's members and more passes, and only CheckCompatible
// tells it apart.
func TestVerifyNetworkPassesANewerIndexer(t *testing.T) {
	rejectUnknownFields.Store(false)
	defer rejectUnknownFields.Store(true)
	newer := bytes.Replace(fixture(t, "info.json"), []byte(`"version":"0.57.0"`), []byte(`"version":"0.58.0"`), 1)
	newer = bytes.Replace(newer, []byte(`{`), []byte(`{"finality_flags":{"settled":true},`), 1)
	if !bytes.Contains(newer, []byte(`"version":"0.58.0"`)) {
		t.Fatal("the fixture's version was not replaced")
	}
	c, _ := fakeIndexer(t, 200, "application/json", newer)
	info, err := c.VerifyNetwork(context.Background(), ootle.Esmeralda)
	if err != nil {
		t.Fatalf("VerifyNetwork on a newer indexer: %v", err)
	}
	if err := info.CheckCompatible(); !errors.Is(err, ErrIncompatibleVersion) || !strings.Contains(err.Error(), `"0.58.0"`) {
		t.Errorf("CheckCompatible on 0.58.0: %v", err)
	}
}

// TestExplorerShapeRegressions feeds the shapes the explorer decodes today
// (indexer 0.40) to the v0.57.0 methods: they must fail, not decode as zero
// values.
func TestExplorerShapeRegressions(t *testing.T) {
	c, _ := fakeIndexer(t, 200, "application/json", fixture(t, "old_epoch_checkpoint_latest.json"))
	if r, err := c.GetLatestEpochCheckpoint(context.Background(), GetLatestEpochCheckpointRequest{}); !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("old /epoch-checkpoints/latest shape decoded: %+v, %v", r, err)
	}
	c, _ = fakeIndexer(t, 200, "application/json", fixture(t, "old_substate.json"))
	if r, err := c.GetSubstate(context.Background(), SubstateID("resource_"+hexResource), GetSubstateRequest{}); !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("old /substates/{id} shape decoded: %+v, %v", r, err)
	}
	// The same failure in production mode, where unknown members are skipped:
	// the old shapes lack required members.
	rejectUnknownFields.Store(false)
	defer rejectUnknownFields.Store(true)
	for _, tc := range []struct {
		name string
		v    any
	}{
		{"old_epoch_checkpoint_latest.json", &GetLatestEpochCheckpointResponse{}},
		{"old_substate.json", &GetSubstateResponse{}},
	} {
		if err := decodeResponse(fixture(t, tc.name), tc.v); !errors.Is(err, ErrInvalidResponse) {
			t.Errorf("%s decoded leniently: %v", tc.name, err)
		}
	}
}

func TestStatusErrors(t *testing.T) {
	date := time.Now().Add(90 * time.Second).UTC().Format(http.TimeFormat)
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		body        string
		retryAfter  string
		wantMsg     string
		notFound    bool
		route       bool // 404 without the indexer's error body
		limited     bool
		minRetry    time.Duration
		unavailable bool
		gone        bool
	}{
		{name: "not found json", status: 404, contentType: "application/json", body: `{"error":"Substate component_00 not found"}`, wantMsg: "Substate component_00 not found", notFound: true},
		// A 404 without upstream's {"error": string} body is a routing
		// answer, never "not found".
		{name: "unknown route", status: 404, wantMsg: "", route: true},
		{name: "go mux 404", status: 404, contentType: "text/plain; charset=utf-8", body: "404 page not found\n", wantMsg: "404 page not found", route: true},
		{name: "proxy 404 page", status: 404, contentType: "text/html", body: "<html><body>Not Found</body></html>", wantMsg: "<html><body>Not Found</body></html>", route: true},
		{name: "404 other json", status: 404, contentType: "application/json", body: `{"message":"no Route matched with those values"}`, wantMsg: `{"message":"no Route matched with those values"}`, route: true},
		{name: "404 case variant error member", status: 404, contentType: "application/json", body: `{"ERROR":"x"}`, wantMsg: `{"ERROR":"x"}`, route: true},
		{name: "404 error member null", status: 404, contentType: "application/json", body: `{"error":null}`, wantMsg: `{"error":null}`, route: true},
		{name: "query rejection", status: 400, contentType: "text/plain; charset=utf-8", body: "Failed to deserialize query string: limit: invalid digit found in string", wantMsg: "Failed to deserialize query string: limit: invalid digit found in string"},
		{name: "json syntax rejection", status: 400, contentType: "text/plain; charset=utf-8", body: "Failed to parse the request body as JSON: EOF", wantMsg: "Failed to parse the request body as JSON: EOF"},
		{name: "json data rejection", status: 422, contentType: "text/plain; charset=utf-8", body: "Failed to deserialize the JSON body into the target type: missing field `cached_only`", wantMsg: "Failed to deserialize the JSON body into the target type: missing field `cached_only`"},
		{name: "content type rejection", status: 415, contentType: "text/plain; charset=utf-8", body: "Expected request with `Content-Type: application/json`", wantMsg: "Expected request with `Content-Type: application/json`"},
		{name: "body too large", status: 413, contentType: "text/plain; charset=utf-8", body: "length limit exceeded", wantMsg: "length limit exceeded"},
		{name: "rate limited seconds", status: 429, contentType: "application/json", body: `{"error":"Rate limit exceeded. Please try again in 7 seconds."}`, retryAfter: "7", wantMsg: "Rate limit exceeded. Please try again in 7 seconds.", limited: true, minRetry: 7 * time.Second},
		{name: "rate limited date", status: 429, contentType: "application/json", body: `{"error":"Too many concurrent SSE connections. Please try again later."}`, retryAfter: date, wantMsg: "Too many concurrent SSE connections. Please try again later.", limited: true, minRetry: 80 * time.Second},
		{name: "rate limited no header", status: 429, contentType: "application/json", body: `{"error":"busy"}`, wantMsg: "busy", limited: true},
		{name: "unavailable", status: 503, contentType: "application/json", body: `{"error":"Indexer is still syncing. Please try again later."}`, wantMsg: "Indexer is still syncing. Please try again later.", unavailable: true},
		{name: "gone", status: 410, contentType: "application/json", body: `{"error":"Events after id 5 have aged past this indexer's event retention window"}`, wantMsg: "Events after id 5 have aged past this indexer's event retention window", gone: true},
		{name: "internal masked", status: 500, contentType: "application/json", body: `{"error":"Internal server error"}`, wantMsg: "Internal server error"},
		{name: "control characters stripped", status: 502, contentType: "text/html", body: "<html>\x1b[31mbad\r\ngateway\x00</html>", wantMsg: "<html>[31mbadgateway</html>"},
		{name: "error member not a string", status: 400, contentType: "application/json", body: `{"error":{"nested":1}}`, wantMsg: `{"error":{"nested":1}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				}
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			c, _ := New(srv.URL)
			_, err := c.GetIdentity(context.Background())
			var se *StatusError
			if !errors.As(err, &se) {
				t.Fatalf("err = %v, want a *StatusError", err)
			}
			if se.StatusCode != tc.status || se.Message != tc.wantMsg {
				t.Errorf("StatusError = %d %q, want %d %q", se.StatusCode, se.Message, tc.status, tc.wantMsg)
			}
			if !strings.HasPrefix(err.Error(), "indexer: GET /identity: HTTP ") {
				t.Errorf("error text %q", err)
			}
			if IsNotFound(err) != tc.notFound || IsRouteNotFound(err) != tc.route || IsUnavailable(err) != tc.unavailable || IsGone(err) != tc.gone {
				t.Errorf("classification wrong for %v", err)
			}
			if want := tc.contentType == "application/json" && strings.HasPrefix(tc.body, `{"error":"`); se.FromIndexer != want {
				t.Errorf("FromIndexer = %v", se.FromIndexer)
			}
			retry, limited := IsRateLimited(err)
			if limited != tc.limited || retry < tc.minRetry || retry > tc.minRetry+15*time.Second {
				t.Errorf("IsRateLimited = %v, %v", retry, limited)
			}
			if errors.Is(err, ErrInvalidResponse) || errors.Is(err, ErrNotSent) {
				t.Errorf("a status error must not look like a decode or send failure: %v", err)
			}
		})
	}
}

func TestErrorBodyBounded(t *testing.T) {
	big := strings.Repeat("x", 1<<20)
	c, _ := fakeIndexer(t, 500, "text/plain", []byte(big))
	_, err := c.GetIdentity(context.Background())
	var se *StatusError
	if !errors.As(err, &se) || len(se.Message) > maxErrorMessageBytes+3 {
		t.Fatalf("err = %v", err)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		in   string
		want time.Duration
	}{
		{"", 0},
		{"0", 0},
		{"60", time.Minute},
		{" 5 ", 5 * time.Second},
		{"99999999999999999999999", MaxRetryAfter},
		{"86401", MaxRetryAfter},
		{"-5", 0},
		{"1.5", 0},
		{"soon", 0},
		{now.Add(30 * time.Second).Format(http.TimeFormat), 30 * time.Second},
		{now.Add(-30 * time.Second).Format(http.TimeFormat), 0},
		{now.Add(72 * time.Hour).Format(http.TimeFormat), MaxRetryAfter},
	} {
		if got := parseRetryAfter(tc.in, now); got != tc.want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestNew(t *testing.T) {
	for _, bad := range []string{
		"", "127.0.0.1:18300", "ftp://host", "http://", "http:opaque", "http://us er:pa ss@host:1/%zz",
		"https://user:hunter2@[::1:bad",
	} {
		_, err := New(bad)
		if err == nil {
			t.Errorf("New(%q) succeeded", bad)
			continue
		}
		if strings.Contains(err.Error(), "hunter2") || !strings.HasPrefix(err.Error(), "indexer: ") {
			t.Errorf("New(%q) error %q", bad, err)
		}
	}
}

func TestBasePathAndQuery(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.EscapedPath() + "?" + r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(fixture(t, "validators.json"))
	}))
	defer srv.Close()
	c, err := New(srv.URL + "/indexer/api/?key=abc%2Fdef#frag")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListValidators(context.Background(), ListValidatorsRequest{Epoch: ptr(uint64(7))}); err != nil {
		t.Fatal(err)
	}
	if want := "/indexer/api/validators?key=abc%2Fdef&epoch=7"; got != want {
		t.Errorf("request %q, want %q", got, want)
	}
}

func TestPathEscaping(t *testing.T) {
	c, seen := fakeIndexer(t, 200, "application/json", fixture(t, "substate_up.json"))
	id := SubstateID("nft_" + hexResource + "_str_a/b?c#d%e")
	if _, err := c.GetSubstate(context.Background(), id, GetSubstateRequest{}); err != nil {
		t.Fatal(err)
	}
	if want := "/substates/nft_" + hexResource + "_str_a%2Fb%3Fc%23d%25e"; seen.rawPath != want {
		t.Errorf("path %q, want %q", seen.rawPath, want)
	}
	if want := "/substates/" + string(id); seen.path != want {
		t.Errorf("decoded path %q, want %q", seen.path, want)
	}
	// An id that is not a substate id is refused locally.
	if _, err := c.GetSubstate(context.Background(), "../info", GetSubstateRequest{}); !errors.Is(err, ErrInvalidRequest) || !errors.Is(err, ErrNotSent) {
		t.Errorf("bad id: %v", err)
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	var hits int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write(fixture(t, "identity.json"))
	}))
	defer target.Close()
	for _, status := range []int{301, 302, 307, 308} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/identity", status)
		}))
		hc := &http.Client{Timeout: 5 * time.Second} // CheckRedirect nil: would follow
		c, _ := New(srv.URL, WithHTTPClient(hc))
		_, err := c.SubmitTransaction(context.Background(), SubmitTransactionRequest{Transaction: []byte{1}})
		var se *StatusError
		if !errors.As(err, &se) || se.StatusCode != status || strings.Contains(err.Error(), target.URL) {
			t.Errorf("%d: %v", status, err)
		}
		srv.Close()
		if hc.CheckRedirect != nil {
			t.Error("WithHTTPClient modified the caller's client")
		}
	}
	if hits != 0 {
		t.Errorf("redirect target was hit %d times", hits)
	}
}

func TestSecretsNeverInErrors(t *testing.T) {
	const user, pass, token = "alice", "hunter2secret", "tok3nvalue"
	// A server that echoes the request URL into its error message.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		u, p, _ := r.BasicAuth()
		_, _ = io.WriteString(w, "bad request for "+r.URL.String()+" from "+u+":"+p)
	}))
	base := strings.Replace(srv.URL, "http://", "http://"+user+":"+pass+"@", 1) + "/api?token=" + token
	c, err := New(base)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.GetIdentity(context.Background())
	if err == nil {
		t.Fatal("no error")
	}
	srv.Close()
	// And a transport error once the server is gone.
	_, err2 := c.GetIdentity(context.Background())
	_, err3 := c.SubmitTransaction(context.Background(), SubmitTransactionRequest{Transaction: []byte{1}})
	for _, e := range []error{err, err2, err3} {
		if e == nil {
			t.Fatal("no error")
		}
		for _, secret := range []string{pass, token, base, srv.URL} {
			if strings.Contains(e.Error(), secret) {
				t.Errorf("error %q contains %q", e, secret)
			}
		}
	}
	if !errors.Is(err2, ErrNotSent) || !errors.Is(err3, ErrNotSent) || errors.Is(err3, ErrAmbiguousSubmit) {
		t.Errorf("connection refused: %v / %v", err2, err3)
	}
	// The same sentinel as the JSON-RPC clients' (walletd, validatornode).
	if !errors.Is(err2, jsonrpc.ErrNotSent) {
		t.Errorf("not jsonrpc.ErrNotSent: %v", err2)
	}
}

func TestOversizeResponse(t *testing.T) {
	body := fixture(t, "info.json")
	for _, chunked := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if chunked {
				_, _ = w.Write(body[:10])
				w.(http.Flusher).Flush()
				_, _ = w.Write(body[10:])
				return
			}
			_, _ = w.Write(body)
		}))
		c, _ := New(srv.URL, WithMaxResponseBytes(int64(len(body)-1)))
		if _, err := c.GetInfo(context.Background()); !errors.Is(err, ErrResponseTooLarge) {
			t.Errorf("chunked=%v: %v", chunked, err)
		}
		c, _ = New(srv.URL, WithMaxResponseBytes(int64(len(body))))
		if _, err := c.GetInfo(context.Background()); err != nil {
			t.Errorf("chunked=%v at the limit: %v", chunked, err)
		}
		srv.Close()
	}
}

// TestMaxResponseBytesWithoutLimit: the largest limit must not overflow the
// one byte past it that readBody reads to detect an oversize body.
func TestMaxResponseBytesWithoutLimit(t *testing.T) {
	body := fixture(t, "info.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, WithMaxResponseBytes(math.MaxInt64))
	if _, err := c.GetInfo(context.Background()); err != nil {
		t.Fatalf("GetInfo with no practical limit: %v", err)
	}
}

func TestDefaultTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	c, _ := New(srv.URL, WithDefaultTimeout(50*time.Millisecond))
	start := time.Now()
	_, err := c.GetIdentity(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(start))
	}
	_, err = c.SubmitTransaction(context.Background(), SubmitTransactionRequest{Transaction: []byte{1}})
	if !errors.Is(err, ErrAmbiguousSubmit) || errors.Is(err, ErrNotSent) {
		t.Errorf("submit timeout: %v", err)
	}
}

func TestSubmitAmbiguity(t *testing.T) {
	for _, tc := range []struct {
		status    int
		body      string
		ambiguous bool
	}{
		{200, `{"transaction_id":"` + hexTx + `"}`, false},
		{200, `{"transaction_id":null}`, true},
		{200, `not json`, true},
		{400, `{"error":"Bad request: input not found"}`, true},
		{404, `{"error":"Not found: shard"}`, true},
		{413, "length limit exceeded", false},
		{415, "Expected request with `Content-Type: application/json`", false},
		{422, "Failed to deserialize the JSON body into the target type", false},
		{429, `{"error":"Rate limit exceeded"}`, false},
		{500, `{"error":"Internal server error"}`, true},
		{502, `bad gateway`, true},
		{503, `{"error":"All validators failed"}`, true},
	} {
		c, _ := fakeIndexer(t, tc.status, "application/json", []byte(tc.body))
		resp, err := c.SubmitTransaction(context.Background(), SubmitTransactionRequest{Transaction: []byte{1, 2}})
		if tc.status == 200 && !tc.ambiguous {
			if err != nil || resp.TransactionID.String() != hexTx {
				t.Errorf("200: %v", err)
			}
			continue
		}
		if err == nil || errors.Is(err, ErrAmbiguousSubmit) != tc.ambiguous {
			t.Errorf("%d %s: err = %v, ambiguous want %v", tc.status, tc.body, err, tc.ambiguous)
		}
	}
	// A connection the server drops after reading the request is ambiguous.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer srv.Close()
	c, _ := New(srv.URL)
	if _, err := c.SubmitTransaction(context.Background(), SubmitTransactionRequest{Transaction: []byte{1}}); !errors.Is(err, ErrAmbiguousSubmit) || errors.Is(err, ErrNotSent) {
		t.Errorf("dropped connection: %v", err)
	}
	// Refused locally.
	if _, err := c.SubmitTransaction(context.Background(), SubmitTransactionRequest{}); !errors.Is(err, ErrNotSent) || errors.Is(err, ErrAmbiguousSubmit) {
		t.Errorf("empty transaction: %v", err)
	}
}

func TestLocalRequestValidation(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	c, _ := New(srv.URL)
	ctx := context.Background()
	ids := make([]SubstateID, MaxSubstatesPerFetch+1)
	for i := range ids {
		ids[i] = SubstateID("component_" + hexComponent)
	}
	nonce, _ := ParsePublicKey(hexKey)
	res, _ := ootle.ParseResourceAddress("resource_" + hexResource)
	for name, call := range map[string]func() error{
		"fetch none":     func() error { _, err := c.FetchSubstates(ctx, GetSubstatesRequest{}); return err },
		"fetch too many": func() error { _, err := c.FetchSubstates(ctx, GetSubstatesRequest{Requests: ids}); return err },
		"fetch bad id": func() error {
			_, err := c.FetchSubstates(ctx, GetSubstatesRequest{Requests: []SubstateID{"component_xyz"}})
			return err
		},
		"versions too many": func() error {
			_, err := c.GetSubstateVersions(ctx, GetSubstateVersionsRequest{SubstateIDs: ids})
			return err
		},
		"utxos unspent_at length": func() error {
			_, err := c.FetchUTXOs(ctx, GetUtxosRequest{TagAndNoncePairs: []TagAndNonce{{1, nonce}, {2, nonce}}, ResourceAddress: res, UnspentAt: []*ShardStateVersion{nil}})
			return err
		},
		"utxos too many": func() error {
			_, err := c.FetchUTXOs(ctx, GetUtxosRequest{TagAndNoncePairs: make([]TagAndNonce, 1001), ResourceAddress: res})
			return err
		},
		// A forgotten resource address would be answered with "no UTXOs".
		"utxos zero resource": func() error {
			_, err := c.FetchUTXOs(ctx, GetUtxosRequest{TagAndNoncePairs: []TagAndNonce{{1, nonce}}})
			return err
		},
		"dry run empty": func() error { _, err := c.DryRunTransaction(ctx, SubmitTransactionRequest{}); return err },
		"bad query substate id": func() error {
			_, err := c.QueryTransactionEvents(ctx, QueryTransactionEventsRequest{SubstateID: ptr(SubstateID("bogus"))})
			return err
		},
	} {
		if err := call(); !errors.Is(err, ErrInvalidRequest) || !errors.Is(err, ErrNotSent) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if hits != 0 {
		t.Errorf("%d requests were sent", hits)
	}
}

func TestRouteTable(t *testing.T) {
	ct := reflect.TypeFor[*Client]()
	seen := map[string]bool{}
	for _, r := range Routes() {
		key := r.Method + " " + r.Path
		if seen[key] {
			t.Errorf("duplicate route %s", key)
		}
		seen[key] = true
		if !r.Implemented {
			t.Errorf("%s is not implemented", key)
		}
		if _, ok := ct.MethodByName(r.ClientMethod); !ok {
			t.Errorf("%s: Client has no method %q", key, r.ClientMethod)
		}
		if r.Submits != (key == "POST /transactions") {
			t.Errorf("%s: Submits = %v", key, r.Submits)
		}
	}
	// Every route served by a test above or in stream_test.go.
	tested := map[string]bool{
		"GET /health": true, "GET /ready": true, "GET /wait-until-ready": true, "GET /resources/xtr": true,
		"GET /events": true, "GET /transactions/events/stream": true, "POST /utxos/stream": true,
	}
	for _, tc := range routeCases(t) {
		p := tc.path
		for _, r := range Routes() {
			if r.Method == tc.method && routeMatches(r.Path, p) {
				tested[r.Method+" "+r.Path] = true
			}
		}
	}
	for key := range seen {
		if !tested[key] {
			t.Errorf("route %s has no test", key)
		}
	}
}

// routeMatches matches a concrete path against an axum pattern.
func routeMatches(pattern, path string) bool {
	ps, xs := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(ps) != len(xs) {
		return false
	}
	for i := range ps {
		if strings.HasPrefix(ps[i], "{") {
			continue
		}
		if ps[i] != xs[i] {
			return false
		}
	}
	return true
}

// TestNFTSubstateIDsOnTheWire sends and receives string NFT ids holding the
// characters upstream allows (any UTF-8 of 1 to 64 bytes): a space, a tab,
// NBSP, U+2028, "/", "?", "#" and "%".
func TestNFTSubstateIDsOnTheWire(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"my nft", "tab\there", "nbsp x", "ls x", "a/b?c#d%2Fe", strings.Repeat("é", 32)} {
		id := SubstateID("nft_" + hexResource + "_str_" + name)

		// GET /substates/{substate_id}: the indexer's Path extractor
		// percent-decodes the segment back to the id.
		c, seen := fakeIndexer(t, 200, "application/json", fixture(t, "substate_up.json"))
		if _, err := c.GetSubstate(ctx, id, GetSubstateRequest{}); err != nil {
			t.Errorf("GetSubstate(%q): %v", id, err)
		} else if seen.path != "/substates/"+string(id) || strings.Count(seen.rawPath, "/") != 2 {
			t.Errorf("GetSubstate(%q) sent path %q (raw %q)", id, seen.path, seen.rawPath)
		}

		// A response keyed by the id decodes, and the id is found.
		key, _ := json.Marshal(string(id))
		body := []byte(`{"versions":{` + string(key) + `:4}}`)
		c, seen = fakeIndexer(t, 200, "application/json", body)
		out, err := c.GetSubstateVersions(ctx, GetSubstateVersionsRequest{SubstateIDs: []SubstateID{id}})
		if err != nil {
			t.Errorf("GetSubstateVersions(%q): %v", id, err)
			continue
		}
		if v, ok := out.Versions[id]; !ok || v != 4 {
			t.Errorf("GetSubstateVersions(%q) = %v", id, out.Versions)
		}
		var sent GetSubstateVersionsRequest
		if err := json.Unmarshal(seen.body, &sent); err != nil || len(sent.SubstateIDs) != 1 || sent.SubstateIDs[0] != id {
			t.Errorf("GetSubstateVersions(%q) sent %s", id, seen.body)
		}

		// The id as a query parameter.
		c, seen = fakeIndexer(t, 200, "application/json", []byte(`{"events":[]}`))
		if _, err := c.QueryTransactionEvents(ctx, QueryTransactionEventsRequest{SubstateID: &id}); err != nil {
			t.Errorf("QueryTransactionEvents(%q): %v", id, err)
		} else if q, err := url.ParseQuery(seen.query); err != nil || q.Get("substate_id") != string(id) {
			t.Errorf("QueryTransactionEvents(%q) sent query %q", id, seen.query)
		}
	}
}

// TestEmptyListsAreSentAsArrays: upstream's tag_and_nonce_pairs and
// shard_state_versions are plain Vecs, which refuse null with a 422, while an
// empty list is a valid (empty) query.
func TestEmptyListsAreSentAsArrays(t *testing.T) {
	for _, v := range []any{GetUtxosRequest{}, &GetUtxosRequest{}, GetUtxoUpdatesRequest{}, &GetUtxoUpdatesRequest{}} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("null")) || !bytes.Contains(b, []byte(":[]")) {
			t.Errorf("%T encodes as %s", v, b)
		}
	}
	res, _ := ootle.ParseResourceAddress("resource_" + hexResource)
	c, seen := fakeIndexer(t, 200, "application/json", []byte(`{"utxos":[],"spent":[]}`))
	if _, err := c.FetchUTXOs(context.Background(), GetUtxosRequest{ResourceAddress: res}); err != nil {
		t.Fatal(err)
	}
	if want := `{"tag_and_nonce_pairs":[],"resource_address":"resource_` + hexResource + `"}`; string(seen.body) != want {
		t.Errorf("FetchUTXOs sent %s, want %s", seen.body, want)
	}
	c, seen = fakeIndexer(t, 200, "application/x-ndjson", nil)
	if err := c.StreamUTXOUpdates(context.Background(), GetUtxoUpdatesRequest{ResourceAddress: res, PerShardLimit: 10}, func(UtxoUpdatePayload) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if want := `{"from_epoch":0,"shard_state_versions":[],"resource_address":"resource_` + hexResource + `","per_shard_limit":10}`; string(seen.body) != want {
		t.Errorf("StreamUTXOUpdates sent %s, want %s", seen.body, want)
	}
	// A request that sets the lists is unchanged.
	nonce, _ := ParsePublicKey(hexKey)
	b, _ := json.Marshal(GetUtxosRequest{TagAndNoncePairs: []TagAndNonce{{7, nonce}}, ResourceAddress: res})
	if want := `{"tag_and_nonce_pairs":[[7,"` + hexKey + `"]],"resource_address":"resource_` + hexResource + `"}`; string(b) != want {
		t.Errorf("encoded %s, want %s", b, want)
	}
}

// TestWrongBasePathIsNotNotFound: with a base path the server does not
// serve, every lookup answers 404 without the indexer's error body. That must
// never read as "no such vault / receipt / transaction".
func TestWrongBasePathIsNotNotFound(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/substates/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"error":"Substate not found"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx := context.Background()
	vault := SubstateID("vault_" + hexResource)
	txID, _ := ParseTransactionID(hexTx)

	good, _ := New(srv.URL)
	if _, err := good.GetSubstate(ctx, vault, GetSubstateRequest{}); !IsNotFound(err) || IsRouteNotFound(err) {
		t.Errorf("the indexer's own 404: %v", err)
	}
	wrong, _ := New(srv.URL + "/wrong-prefix")
	for name, call := range map[string]func() error{
		"GetSubstate": func() error { _, err := wrong.GetSubstate(ctx, vault, GetSubstateRequest{}); return err },
		"GetTransactionResult": func() error {
			_, err := wrong.GetTransactionResult(ctx, txID, GetTransactionResultQuery{})
			return err
		},
		"GetTransactionReceipt": func() error {
			_, err := wrong.GetTransactionReceipt(ctx, ReceiptAddress{1})
			return err
		},
	} {
		err := call()
		if IsNotFound(err) || !IsRouteNotFound(err) {
			t.Errorf("%s via a wrong base path: IsNotFound = %v, IsRouteNotFound = %v: %v", name, IsNotFound(err), IsRouteNotFound(err), err)
		}
	}
}

// TestEchoedCredentialsAreRedacted: a server or proxy that echoes the
// Authorization header net/http derives from the base URL's userinfo, or the
// request URI holding a token in the base path, must not put either into a
// StatusError.
func TestEchoedCredentialsAreRedacted(t *testing.T) {
	const user, pass, pathToken = "alice", "hunter2secret", "tok3nSECRETpath"
	basic := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
	for _, echo := range []func(*http.Request) string{
		func(r *http.Request) string {
			return "headers: Authorization: " + r.Header.Get("Authorization") + " uri " + r.RequestURI
		},
		func(r *http.Request) string {
			return `{"error":"denied ` + r.Header.Get("Authorization") + " at " + r.RequestURI + `"}`
		},
		// Control characters inside the secrets, which the message cleaning
		// removes, must not reassemble them.
		func(r *http.Request) string {
			a := r.Header.Get("Authorization")
			return "auth " + a[:10] + "\x01" + a[10:] + " path /tok3n\x00SECRETpath"
		},
		// Query- and path-escaped forms.
		func(r *http.Request) string { return "q=" + url.QueryEscape(r.Header.Get("Authorization")) },
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(400)
			_, _ = io.WriteString(w, echo(r))
		}))
		base := strings.Replace(srv.URL, "http://", "http://"+user+":"+pass+"@", 1) + "/" + pathToken
		c, err := New(base)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.GetInfo(context.Background())
		srv.Close()
		var se *StatusError
		if !errors.As(err, &se) || se.StatusCode != 400 {
			t.Fatalf("err = %v", err)
		}
		for _, secret := range []string{pass, basic, basic[:20], pathToken, url.QueryEscape(basic)} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error %q contains %q", err, secret)
			}
		}
		if !strings.Contains(se.Message, "[redacted]") {
			t.Errorf("message %q", se.Message)
		}
	}
	// A body longer than the client reads may be cut inside a secret, which
	// no scrub recognises. Text before it that cleaning and scrubbing shrink
	// (control characters, whole echoes) must not pull the start of the cut
	// secret into the first maxErrorMessageBytes the message keeps.
	token := "q-" + strings.Repeat("secret-0123456789-", 16)
	echoes := strings.Repeat(token+"\x01", (maxErrorBodyBytes-2*len(token))/(len(token)+1))
	for name, lead := range map[string]string{
		"after control characters": strings.Repeat("\x00", maxErrorBodyBytes-2*len(token)),
		"after whole echoes":       echoes,
	} {
		for _, inSecret := range []int{1, 7, 20, len(token) / 2, len(token) - 1} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(502)
				pad := maxErrorBodyBytes - len(lead) - inSecret
				_, _ = io.WriteString(w, lead+strings.Repeat("x", pad)+token+strings.Repeat("y", 100))
			}))
			c, err := New(srv.URL + "/?key=" + token)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.GetInfo(context.Background())
			srv.Close()
			var se *StatusError
			if !errors.As(err, &se) || se.StatusCode != 502 {
				t.Fatalf("%s: err = %v", name, err)
			}
			for i := 0; i+6 <= len(token); i++ {
				if strings.Contains(err.Error(), token[i:i+6]) {
					t.Fatalf("%s, cut %d bytes into the token: error leaks %q", name, inSecret, token[i:i+6])
				}
			}
		}
	}
	// A body cut short by a failed read (the connection drops, or the
	// caller's deadline passes, inside an echoed secret) is cut as surely as
	// one past the limit.
	for name, send := range map[string]func(w http.ResponseWriter, r *http.Request, body string){
		"connection dropped before Content-Length": func(w http.ResponseWriter, _ *http.Request, body string) {
			w.Header().Set("Content-Length", "100000")
			w.WriteHeader(502)
			_, _ = io.WriteString(w, body)
		},
		"chunked body closed": func(w http.ResponseWriter, _ *http.Request, body string) {
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 502 Bad Gateway\r\nTransfer-Encoding: chunked\r\n\r\n")
			_, _ = buf.WriteString(strconv.FormatInt(int64(len(body)), 16) + "\r\n" + body + "\r\n")
			_ = buf.Flush()
		},
		"deadline passed": func(w http.ResponseWriter, r *http.Request, body string) {
			w.Header().Set("Content-Length", "100000")
			w.WriteHeader(502)
			_, _ = io.WriteString(w, body)
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		},
	} {
		for _, inSecret := range []int{6, 20, len(token) / 2, len(token) - 1} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				send(w, r, "<html>bad gateway for "+r.URL.Path+"?key="+token[:inSecret])
			}))
			c, err := New(srv.URL + "/?key=" + token)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			_, err = c.GetInfo(ctx)
			cancel()
			srv.Close()
			var se *StatusError
			if !errors.As(err, &se) || se.StatusCode != 502 {
				t.Fatalf("%s: err = %v", name, err)
			}
			for i := 0; i+6 <= len(token); i++ {
				if strings.Contains(err.Error(), token[i:i+6]) {
					t.Fatalf("%s, cut %d bytes into the token: error leaks %q", name, inSecret, token[i:i+6])
				}
			}
		}
	}

	// A token the wallet daemon issues, which the client cannot know, right
	// after a string escape that ends in a letter or digit, in a JSON body
	// that is not the indexer's own error shape and so is kept raw (the
	// backslash is literal).
	{
		const apiKey = "tw_q83vEi8d0lKQ_-Xy1aYJcV5Vt2WkJ0fH3n9sNcR7uZM"
		c, _ := fakeIndexer(t, 401, "application/json", []byte(`{"message":"rejected keys:\n`+apiKey+`"}`))
		_, err := c.GetInfo(context.Background())
		if se := (*StatusError)(nil); !errors.As(err, &se) || se.FromIndexer || !strings.Contains(se.Message, `\n[redacted]`) {
			t.Errorf("token after a JSON escape: %v", err)
		}
		for i := 0; i+6 <= len(apiKey); i++ {
			if strings.Contains(err.Error(), apiKey[i:i+6]) {
				t.Fatalf("token after a JSON escape: error leaks %q: %v", apiKey[i:i+6], err)
			}
		}
	}

	// Short, common base path segments are kept in messages; the whole base
	// path is still redacted.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, "this indexer cannot serve "+r.RequestURI)
	}))
	defer srv.Close()
	c, _ := New(srv.URL + "/indexer")
	_, err := c.GetInfo(context.Background())
	var se *StatusError
	if !errors.As(err, &se) || se.Message != "this indexer cannot serve [redacted]/info" {
		t.Errorf("err = %v", err)
	}
}
