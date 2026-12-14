package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/drift"
)

const (
	upstreamServer      = "applications/tari_indexer/src/rest_api/server.rs"
	upstreamMisc        = "applications/tari_indexer/src/rest_api/handlers/misc.rs"
	upstreamTypes       = "clients/tari_indexer_client/src/types.rs"
	upstreamRestClient  = "clients/tari_indexer_client/src/rest_api_client.rs"
	upstreamSSE         = "clients/tari_indexer_client/src/sse.rs"
	upstreamEvent       = "clients/tari_indexer_client/src/event.rs"
	upstreamPrefixes    = "crates/template_lib_types/src/address_prefixes.rs"
	upstreamOotleSerde  = "crates/ootle_serde/src/base64.rs"
	upstreamUtxoEncoder = "applications/tari_indexer/src/rest_api/streaming/encoding.rs"

	upstreamNonFungible  = "crates/template_lib_types/src/substates/non_fungible.rs"
	upstreamMetadataHash = "crates/template_lib_types/src/template_metadata_hash.rs"
)

// upstreamDeps is the upstream code outside the marked definitions that
// decides the JSON form of this package's types (see drift.Dep).
var upstreamDeps = []drift.Dep{
	// The SSE stream: the event name, then the variant's own JSON.
	{Ref: drift.Ref{Path: "applications/tari_indexer/src/rest_api/handlers/indexer_events.rs", Name: "fn:encode_event"}, Covers: []string{"IndexerEvent"}},
	// SubstateId: its Display string, read with FromStr.
	{Ref: drift.Ref{Path: "crates/engine_types/src/substate_serde.rs", Name: "impl:Serialize:SubstateId"}, Covers: []string{"SubstateId"}},
	{Ref: drift.Ref{Path: "crates/engine_types/src/substate_serde.rs", Name: "impl:Deserialize:SubstateId"}, Covers: []string{"SubstateId"}},
	{Ref: drift.Ref{Path: "crates/engine_types/src/substate.rs", Name: "impl:Display:SubstateId"}},
	{Ref: drift.Ref{Path: "crates/engine_types/src/substate.rs", Name: "impl:FromStr:SubstateId"}},
	// Fixed-length hex (Hash32, keys, UtxoId), hex (TransactionId) and
	// base64 (proofs, checkpoints).
	{Ref: drift.Ref{Path: "crates/template_lib_types/src/serde_helpers.rs", Name: "mod:fixed_hex"}, Covers: []string{"crate::serde_helpers::fixed_hex"}},
	{Ref: drift.Ref{Path: "crates/template_lib_types/src/hex.rs", Name: "file:*"}},
	{Ref: drift.Ref{Path: "crates/ootle_serde/src/hex.rs", Name: "file:*"}, Covers: []string{"ootle_serde::hex"}},
	{Ref: drift.Ref{Path: upstreamOotleSerde, Name: "file:*"}, Covers: []string{"ootle_serde::base64", "ootle_serde::base64::option"}},
	// Query parameters read from a number or a string.
	{Ref: drift.Ref{Path: "crates/ootle_serde/src/str_number.rs", Name: "file:*"}, Covers: []string{"ootle_serde::str_number::option::deserialize"}},
	// DateTime parses time::PrimitiveDateTime's human-readable form, which
	// belongs to the time crate.
	{Ref: drift.Ref{Path: "Cargo.lock", Name: "crate:time"}},
	// The crates ambiguousSubmit rests on: axum's extractors answer 415 and
	// 422, and tower-http's RequestBodyLimitLayer 413, before the submission
	// handler runs.
	{Ref: drift.Ref{Path: "Cargo.lock", Name: "crate:axum"}, Review: transportReview},
	{Ref: drift.Ref{Path: "Cargo.lock", Name: "crate:tower-http"}, Review: transportReview},
	// Encoded<T>: the CBOR bytes of substates, receipts, resources, events
	// and execution results, written as base64 by hand-written serde.
	{Ref: drift.Ref{Path: "crates/engine_types/src/encoded.rs", Name: "impl:Serialize:Encoded"}, Review: encodedReview},
	{Ref: drift.Ref{Path: "crates/engine_types/src/encoded.rs", Name: "impl:Deserialize:Encoded"}, Review: encodedReview},
	// The submission handler, the error responses it and the rest of the
	// API answer with, the rate limiter, and the server's layer stack:
	// together they decide which statuses come before anything is submitted.
	{Ref: drift.Ref{Path: "applications/tari_indexer/src/rest_api/handlers/transactions.rs", Name: "fn:submit_transaction"}, Review: transportReview},
	{Ref: drift.Ref{Path: "applications/tari_indexer/src/rest_api/error.rs", Name: "file:*"}, Review: transportReview},
	{Ref: drift.Ref{Path: "applications/tari_indexer/src/rest_api/rate_limit.rs", Name: "fn:rate_limit_middleware"}, Review: transportReview},
	{Ref: drift.Ref{Path: "applications/tari_indexer/src/rest_api/server.rs", Name: "fn:spawn"}, Review: transportReview},
}

// encodedReview is what a change to Encoded<T>'s serde asks the reviewer to
// check.
const encodedReview = "every field this package decodes from Encoded<T> (base64 of CBOR bytes: EncodedSubstate.Value, receipts, resources, events, execution results)"

// transportReview is what a change to the submission path (the handler, the
// error responses, the rate limiter, the layer stack, or a new axum or
// tower-http version) asks the reviewer to check.
const transportReview = "ambiguousSubmit in api.go (which statuses are answered before the submission handler runs, so prove nothing was submitted)"

// TestUpstreamDrift compares this package with the tari-ootle source named by
// OOTLE_UPSTREAM_SRC (skipped when it is not set): every marked type, the
// route table, and the constants and names the client hard-codes.
func TestUpstreamDrift(t *testing.T) {
	src := drift.Source(t)
	drift.CheckPackage(t, src, ".", upstreamDeps...)
	up := drift.NewUpstream(src)

	report := func(diffs []string) {
		t.Helper()
		for _, d := range diffs {
			t.Error(d)
		}
	}
	strs := func(path, pattern string) []string {
		t.Helper()
		out, err := up.Strings(path, pattern)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	// The route table against the router.
	upstreamRoutes, err := parseRoutes(strs(upstreamServer, routeTokenPattern))
	switch {
	case err != nil:
		t.Errorf("%s: %v; review the change, then update Routes and parseRoutes", upstreamServer, err)
	case len(upstreamRoutes) < 30:
		t.Errorf("found only %d routes in %s; the route parser needs updating", len(upstreamRoutes), upstreamServer)
	default:
		var ours []string
		for _, r := range Routes() {
			ours = append(ours, r.Method+" "+r.Path)
		}
		report(drift.CompareSets("route", ours, upstreamRoutes))
	}

	// GET /health is a json! literal.
	health := strs(upstreamMisc, `^\s*"([a-z_]+)":`)
	report(drift.CompareSets("/health key", jsonNames(reflect.TypeFor[Health]()), health))

	// Limits the client mirrors.
	report(checkLimits(up))
	// base64: the STANDARD engine (padded, canonical).
	if engines := strs(upstreamOotleSerde, `general_purpose::([A-Z_]+)`); len(engines) == 0 {
		t.Errorf("%s: no base64 engine found", upstreamOotleSerde)
	} else {
		for _, e := range engines {
			if e != "STANDARD" {
				t.Errorf("%s uses base64 engine %s; this package decodes STANDARD", upstreamOotleSerde, e)
			}
		}
	}

	// SSE event names.
	report(drift.CompareSets("event name", []string{newEpochEventName, txFinalizedName},
		strs(upstreamEvent, `_EVENT_NAME: &'static str = "([^"]+)"`)))

	// The NDJSON framing of /utxos/stream.
	if got := strs(upstreamUtxoEncoder, `"(x-ndjson)"`); len(got) == 0 {
		t.Errorf("%s no longer offers application/x-ndjson", upstreamUtxoEncoder)
	}

	// Substate id prefixes.
	report(drift.CompareSets("substate id prefix",
		append(append([]string(nil), hexSubstatePrefixes...), otherSubstatePrefixes...),
		strs(upstreamPrefixes, `pub const [A-Z_]+: &str = "([a-z]+)";`)))

	// Variants with data, which the marker checks cover by fingerprint only.
	variants := []struct {
		ref    drift.Ref
		goType reflect.Type
		name   string
	}{
		{drift.Ref{Path: upstreamTypes, Name: "IndexerTransactionFinalizedResult"}, reflect.TypeFor[TransactionFinalized](), "Finalized"},
		{drift.Ref{Path: upstreamTypes, Name: "IndexerTransactionFinalizedResult"}, reflect.TypeFor[TransactionRejected](), "Rejected"},
		{drift.Ref{Path: upstreamTypes, Name: "SubstateState"}, reflect.TypeFor[SubstateUp](), "up"},
		{drift.Ref{Path: upstreamTypes, Name: "SubstateState"}, reflect.TypeFor[SubstateDown](), "down"},
	}
	for _, v := range variants {
		fields, err := variantFields(up, v.ref, v.name)
		if err != nil {
			t.Error(err)
			continue
		}
		report(drift.CompareSets(v.ref.Name+"::"+v.name+" field", jsonNames(v.goType), fields))
	}
	variantNames := func(ref drift.Ref) []string {
		it, err := up.Item(ref)
		if err != nil {
			t.Fatal(err)
		}
		return it.JSONNames()
	}
	report(drift.CompareSets("IndexerTransactionFinalizedResult variant", []string{"Pending", "Finalized", "Rejected"},
		variantNames(drift.Ref{Path: upstreamTypes, Name: "IndexerTransactionFinalizedResult"})))
	report(drift.CompareSets("SubstateState variant", []string{"up", "down"},
		variantNames(drift.Ref{Path: upstreamTypes, Name: "SubstateState"})))
	report(drift.CompareSets("Decision variant", []string{"Commit", "Abort"},
		variantNames(drift.Ref{Path: "crates/consensus_types/src/decision.rs", Name: "Decision"})))
	report(drift.CompareSets("WalletUtxoUpdate variant", []string{"Unspent", "Spent", "Burnt"},
		variantNames(drift.Ref{Path: "clients/tari_indexer_client/src/protobuf.rs", Name: "WalletUtxoUpdate"})))
	report(drift.CompareSets("ShardGroupSyncPhase kind", []string{
		string(PhaseStarting), string(PhaseSyncingCheckpoints), string(PhaseSnapshotting),
		string(PhaseStreaming), string(PhasePaused), string(PhaseHalted),
	}, variantNames(drift.Ref{Path: upstreamTypes, Name: "ShardGroupSyncPhase"})))
	phaseFields := map[string][]string{
		"Starting": nil, "SyncingCheckpoints": nil, "Streaming": nil,
		"Snapshotting": {"shard"}, "Paused": {"reason", "until_unix_s"}, "Halted": {"shard", "from_version"},
	}
	for name, want := range phaseFields {
		got, err := variantFields(up, drift.Ref{Path: upstreamTypes, Name: "ShardGroupSyncPhase"}, name)
		if err != nil {
			t.Error(err)
			continue
		}
		report(drift.CompareSets("ShardGroupSyncPhase::"+name+" field", want, got))
	}
}

// TestUpstreamFingerprintsRecorded checks, without the upstream source, that
// every marked type has a recorded fingerprint.
func TestUpstreamFingerprintsRecorded(t *testing.T) {
	drift.CheckFingerprintFile(t, ".", upstreamDeps...)
}

// fakeUpstream writes files (path -> content) into a temporary checkout.
func fakeUpstream(t *testing.T, files map[string]string) *drift.Upstream {
	t.Helper()
	root := t.TempDir()
	for path, content := range files {
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return drift.NewUpstream(root)
}

// TestParseRoutes runs the route parser over server.rs variants: a route
// added where it can be read is found, and one added where it cannot is an
// error rather than a silent omission.
func TestParseRoutes(t *testing.T) {
	const spawn = `
impl Server {
    pub fn new() -> Self { Self }

    pub async fn spawn(self, #[cfg(feature = "metrics")] registry: &mut Registry) -> anyhow::Result<SocketAddr> {
        let router = api_routes(rate_limits, &sse_metrics)
            .layer(CorsLayer::permissive())
            .merge(SwaggerUi::new("/swagger-ui").url("/openapi.json", ApiDoc::openapi()))
            .layer(Extension(context))%s;
        tokio::spawn(async move {
            if let Err(error) = axum::serve(listener, router.into_make_service()).await {
                error!(target: LOG_TARGET, "server error: {error}");
            }
        });
        Ok(listen_addr)
    }
}
`
	const api = `
/// The API routes.
#[expect(clippy::too_many_lines)]
fn api_routes(rate_limits: &IndexerRateLimitsConfig) -> Router {
    let limiter = RateLimitConfig { enabled: rate_limits.enabled };
    Router::new()
            // .route("/commented-out", get(handlers::misc::gone))
            .route("/health", get(handlers::misc::health))
            .route("/validators", get(handlers::validators::list_validators)
                .route_layer(middleware::from_fn_with_state(limiter.clone(), rate_limit_middleware)))
            .nest("/substates", Router::new()
                .route("/fetch", post(handlers::substates::fetch_substates))
                .route("/{substate_id}", get(handlers::substates::get_substate).put(handlers::substates::put))
            )
            .nest(
                "/transaction-receipts",
                Router::new()
                    .route("/", get(handlers::transaction_receipts::list_transaction_receipts)))%s
            .layer(middleware::from_fn(default_no_store))
}
%s
#[cfg(test)]
mod tests {
    fn routes() -> Router { Router::new().route("/test-only", get(handler)).merge(other()) }
}
`
	const nftRoutes = `
fn nft_routes() -> Router {
    Router::new().route("/non-fungibles/{resource_address}", get(handlers::nft::get))
}
`
	base := []string{
		"GET /health", "GET /validators", "POST /substates/fetch",
		"GET /substates/{substate_id}", "PUT /substates/{substate_id}", "GET /transaction-receipts",
	}
	for _, tc := range []struct {
		name                    string
		inSpawn, inAPI, helpers string
		want                    []string // nil: an error
		wantErr                 string
	}{
		{name: "as is", want: base},
		{name: "route in api_routes", inAPI: `
            .route("/network/peers", get(handlers::network::peers))`, want: append(base[:len(base):len(base)], "GET /network/peers")},
		{name: "route added in spawn", inSpawn: `
            .route("/admin/rescan", post(handlers::misc::rescan))`, want: append(base[:len(base):len(base)], "POST /admin/rescan")},
		{name: "merge of a helper", inAPI: `
            .merge(nft_routes())`, helpers: nftRoutes, wantErr: ".merge("},
		{name: "merge of a helper in spawn", inSpawn: `
            .merge(nft_routes())`, helpers: nftRoutes, wantErr: ".merge("},
		{name: "nest of a helper", inAPI: `
            .nest("/nft", nft_routes())`, helpers: nftRoutes, wantErr: `.nest("/nft"`},
		{name: "route_service", inAPI: `
            .route_service("/static", ServeDir::new("assets"))`, wantErr: ".route_service"},
		{name: "nest_service", inAPI: `
            .nest_service("/static", ServeDir::new("assets"))`, wantErr: ".nest_service"},
		{name: "fallback", inSpawn: `
            .fallback(handlers::misc::not_found)`, wantErr: ".fallback"},
		{name: "path not a literal", inAPI: `
            .route(ADMIN_PATH, get(handlers::misc::admin))`, wantErr: "not a string literal"},
		{name: "method router built elsewhere", inAPI: `
            .route("/admin", handlers::misc::admin_router())`, wantErr: `route "/admin" has no method`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := fakeUpstream(t, map[string]string{
				upstreamServer: fmt.Sprintf(spawn, tc.inSpawn) + fmt.Sprintf(api, tc.inAPI, tc.helpers),
			})
			tokens, err := up.Strings(upstreamServer, routeTokenPattern)
			if err != nil {
				t.Fatal(err)
			}
			got, err := parseRoutes(tokens)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, routes %q; want an error naming %s", err, got, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if diffs := drift.CompareSets("route", tc.want, got); len(diffs) != 0 || len(got) != len(tc.want) {
				t.Errorf("routes %q, want %q", got, tc.want)
			}
		})
	}
}

// TestCheckLimits checks that a change of any mirrored upstream limit is
// reported.
func TestCheckLimits(t *testing.T) {
	limits := []struct {
		path, name string
		value      int64
	}{
		{upstreamRestClient, "DEFAULT_MAX_RESPONSE_BYTES", DefaultMaxResponseBytes},
		{upstreamRestClient, "MAX_ERROR_BODY_BYTES", maxErrorBodyBytes},
		{upstreamSSE, "MAX_LINE_LEN", MaxStreamLineBytes},
		{upstreamTypes, "MAX_SUBSTATES_PER_FETCH", MaxSubstatesPerFetch},
		{upstreamNonFungible, "NON_FUNGIBLE_ID_STR_MAX_LEN", MaxNonFungibleIDStrBytes},
		{upstreamMetadataHash, "MAX_LEN", MaxMetadataHashBytes},
	}
	files := func(changed string) map[string]string {
		out := map[string]string{
			// A use of the name is not a definition.
			upstreamMetadataHash: "impl TemplateMetadataHash {\n    pub const MAX_LEN: usize = MAX_LEN;\n}\n",
		}
		for _, l := range limits {
			v := l.value
			if l.name == changed {
				v++
			}
			out[l.path] += fmt.Sprintf("const %s: usize = %d;\n", l.name, v)
		}
		return out
	}
	if diffs := checkLimits(fakeUpstream(t, files(""))); len(diffs) != 0 {
		t.Fatalf("unchanged limits reported: %q", diffs)
	}
	for _, l := range limits {
		diffs := checkLimits(fakeUpstream(t, files(l.name)))
		if len(diffs) != 1 || !strings.Contains(diffs[0], l.name+" is ") {
			t.Errorf("%s changed upstream: reported %q", l.name, diffs)
		}
	}
}

// routeTokenPattern splits server.rs into the tokens parseRoutes reads.
const routeTokenPattern = `(//.*|\bfn\s+[A-Za-z_]\w*|\bmod\s+tests\b|\.(?:nest|route|merge|route_service|nest_service|fallback|fallback_service)\(|\bRouter::new\(\)|\bSwaggerUi::new\(|"[^"]*"|\b(?:get|post|put|patch|delete|head|options|any)\(|[()])`

// parseRoutes walks the tokens of server.rs (routeTokenPattern) up to its
// test module and returns "METHOD /path" for every route of every function,
// fn api_routes and the router fn spawn builds from it alike, nests resolved.
//
// It fails on whatever adds routes it cannot see: a .merge( of anything but
// the Swagger UI, a .nest( of a router not built in place with Router::new(),
// .route_service(, .nest_service(, .fallback( or .fallback_service(, a path
// that is not a string literal, or a route with no method call in it (a
// method router built elsewhere). A route defined in a helper function and
// merged or nested from there is therefore reported, not silently missed.
func parseRoutes(tokens []string) ([]string, error) {
	type frame struct {
		kind    string // "nest" or "route"
		depth   int
		path    string
		methods int
	}
	var (
		fn         string // the function being read
		depth      int
		stack      []frame
		pending    string // "nest" or "route" until its path is read
		pendAt     int
		wantRouter string // the path of a .nest whose router comes next
		merging    bool   // a .merge( whose argument comes next
		out        []string
	)
	prefix := func() string {
		var b strings.Builder
		for _, f := range stack {
			if f.kind == "nest" {
				b.WriteString(f.path)
			}
		}
		return b.String()
	}
	for _, tok := range tokens {
		if strings.HasPrefix(tok, "//") {
			continue
		}
		if strings.HasPrefix(tok, "mod") {
			break // the test module
		}
		switch {
		case pending != "" && !strings.HasPrefix(tok, `"`):
			return nil, fmt.Errorf("fn %s: a .%s( whose path is not a string literal", fn, pending)
		case wantRouter != "" && tok != "Router::new()":
			return nil, fmt.Errorf("fn %s: .nest(%q, ...) of a router not built in place with Router::new(); its routes cannot be read", fn, wantRouter)
		case merging && tok != "SwaggerUi::new(":
			return nil, fmt.Errorf("fn %s: a .merge( of a router other than the Swagger UI; its routes cannot be read", fn)
		}
		wantRouter, merging = "", false
		switch {
		case strings.HasPrefix(tok, "fn ") || strings.HasPrefix(tok, "fn\t"):
			if depth != 0 {
				return nil, fmt.Errorf("fn %s: unbalanced parentheses before %s", fn, tok)
			}
			fn = strings.Fields(tok)[1]
		case tok == ".nest(" || tok == ".route(":
			depth++
			pending, pendAt = strings.Trim(tok, ".("), depth
		case tok == ".merge(":
			depth++
			merging = true
		case strings.HasPrefix(tok, "."): // .route_service( .nest_service( .fallback( .fallback_service(
			return nil, fmt.Errorf("fn %s: %s adds routes this parser cannot read", fn, strings.TrimSuffix(tok, "("))
		case tok == "Router::new()":
		case strings.HasPrefix(tok, `"`):
			if pending != "" {
				p, err := strconv.Unquote(tok)
				if err != nil {
					return nil, err
				}
				stack = append(stack, frame{kind: pending, depth: pendAt, path: p})
				if pending == "nest" {
					wantRouter = p
				}
				pending = ""
			}
		case tok == "(" || tok == "SwaggerUi::new(":
			depth++
		case tok == ")":
			if n := len(stack); n > 0 && stack[n-1].depth == depth {
				if f := stack[n-1]; f.kind == "route" && f.methods == 0 {
					return nil, fmt.Errorf("fn %s: route %q has no method call this parser can read", fn, prefix()+f.path)
				}
				stack = stack[:n-1]
			}
			depth--
		default: // a method: get( post( ...
			if n := len(stack); n > 0 && stack[n-1].kind == "route" && stack[n-1].depth == depth {
				method := strings.ToUpper(strings.TrimSuffix(tok, "("))
				full := prefix() + stack[n-1].path
				if strings.HasSuffix(full, "/") && len(full) > 1 {
					full = strings.TrimSuffix(full, "/")
				}
				full = strings.ReplaceAll(full, "//", "/")
				out = append(out, method+" "+full)
				stack[n-1].methods++
			}
			depth++
		}
	}
	if depth != 0 || len(stack) != 0 || pending != "" || wantRouter != "" || merging {
		return nil, fmt.Errorf("fn %s: the router does not end where the parser expects", fn)
	}
	return out, nil
}

// mirroredLimits are the upstream constants this package hard-codes.
var mirroredLimits = []struct {
	path, name string
	want       int64
}{
	{upstreamRestClient, "DEFAULT_MAX_RESPONSE_BYTES", DefaultMaxResponseBytes},
	{upstreamRestClient, "MAX_ERROR_BODY_BYTES", maxErrorBodyBytes},
	{upstreamSSE, "MAX_LINE_LEN", MaxStreamLineBytes},
	{upstreamTypes, "MAX_SUBSTATES_PER_FETCH", MaxSubstatesPerFetch},
	{upstreamNonFungible, "NON_FUNGIBLE_ID_STR_MAX_LEN", MaxNonFungibleIDStrBytes},
	{upstreamMetadataHash, "MAX_LEN", MaxMetadataHashBytes},
}

// checkLimits compares mirroredLimits with their upstream definitions.
func checkLimits(up *drift.Upstream) []string {
	var diffs []string
	for _, l := range mirroredLimits {
		exprs, err := up.Strings(l.path, `\bconst\s+`+l.name+`\s*:\s*\w+\s*=\s*([0-9_ *]+);`)
		if err != nil {
			diffs = append(diffs, fmt.Sprintf("%s: %v", l.name, err))
			continue
		}
		if len(exprs) != 1 {
			diffs = append(diffs, fmt.Sprintf("%s: found %d definitions of %s", l.path, len(exprs), l.name))
			continue
		}
		got, err := evalProduct(exprs[0])
		if err != nil {
			diffs = append(diffs, fmt.Sprintf("%s: %s: %v", l.path, l.name, err))
			continue
		}
		if got != l.want {
			diffs = append(diffs, fmt.Sprintf("%s: %s is %d, this package uses %d", l.path, l.name, got, l.want))
		}
	}
	return diffs
}

// evalProduct evaluates "64 * 1024 * 1_024".
func evalProduct(expr string) (int64, error) {
	product := int64(1)
	for _, part := range strings.Split(expr, "*") {
		n, err := strconv.ParseInt(strings.ReplaceAll(strings.TrimSpace(part), "_", ""), 10, 64)
		if err != nil {
			return 0, err
		}
		product *= n
	}
	return product, nil
}

// jsonNames lists a struct type's JSON field names.
func jsonNames(t reflect.Type) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

var variantFieldRE = regexp.MustCompile(`(?:^|[{,])\s*(?:#\[[^\]]*\]\s*)*(?:pub\s+)?([a-z_][a-z0-9_]*)\s*:`)

// variantFields returns the field names of a struct-like enum variant.
func variantFields(up *drift.Upstream, ref drift.Ref, variant string) ([]string, error) {
	it, err := up.Item(ref)
	if err != nil {
		return nil, err
	}
	for _, f := range it.Fields {
		if f.JSONName != variant {
			continue
		}
		body := strings.TrimSpace(f.Type)
		if body == "" {
			return nil, nil
		}
		if !strings.HasPrefix(body, "{") {
			return nil, &variantError{ref: ref, variant: variant, msg: "is not a struct-like variant"}
		}
		// Drop nested generics' angle brackets content to avoid matching inside types.
		var out []string
		for _, m := range variantFieldRE.FindAllStringSubmatch(stripAngles(body), -1) {
			out = append(out, m[1])
		}
		sort.Strings(out)
		return out, nil
	}
	return nil, &variantError{ref: ref, variant: variant, msg: "no longer exists"}
}

type variantError struct {
	ref     drift.Ref
	variant string
	msg     string
}

func (e *variantError) Error() string { return e.ref.String() + " variant " + e.variant + " " + e.msg }

// stripAngles removes everything inside <...>.
func stripAngles(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '<':
			depth++
		case r == '>' && depth > 0:
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// TestUpstreamDepsTransport (R2-DRIFT-4): the crates that ambiguousSubmit's
// reading of 413, 415 and 422 rests on are fingerprinted with a review note,
// so a new version fails the drift check until ambiguousSubmit has been
// reviewed against it.
func TestUpstreamDepsTransport(t *testing.T) {
	for _, crate := range []string{"axum", "tower-http"} {
		found := false
		for _, d := range upstreamDeps {
			if d.Ref == (drift.Ref{Path: "Cargo.lock", Name: "crate:" + crate}) && d.Review != "" {
				found = true
			}
		}
		if !found {
			t.Errorf("upstreamDeps does not fingerprint the %s crate with a review note", crate)
		}
	}
}
