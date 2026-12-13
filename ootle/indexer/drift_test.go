package indexer

import (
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
)

// TestUpstreamDrift compares this package with the tari-ootle source named by
// OOTLE_UPSTREAM_SRC (skipped when it is not set): every marked type, the
// route table, and the constants and names the client hard-codes.
func TestUpstreamDrift(t *testing.T) {
	src := drift.Source(t)
	drift.CheckPackage(t, src, ".")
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
	tokens := strs(upstreamServer, `(//.*|\bfn\s+[A-Za-z_]\w*|\bmod\s+tests\b|\.nest\(|\.route\(|"[^"]*"|\b(?:get|post|put|patch|delete|head|options|any)\(|[()])`)
	upstreamRoutes, err := parseRoutes(tokens)
	if err != nil {
		t.Fatal(err)
	}
	if len(upstreamRoutes) < 30 {
		t.Fatalf("found only %d routes in %s; the route parser needs updating", len(upstreamRoutes), upstreamServer)
	}
	var ours []string
	for _, r := range Routes() {
		ours = append(ours, r.Method+" "+r.Path)
	}
	report(drift.CompareSets("route", ours, upstreamRoutes))

	// GET /health is a json! literal.
	health := strs(upstreamMisc, `^\s*"([a-z_]+)":`)
	report(drift.CompareSets("/health key", jsonNames(reflect.TypeFor[Health]()), health))

	// Limits the client mirrors.
	limits := map[string]struct {
		path string
		want int64
	}{
		"DEFAULT_MAX_RESPONSE_BYTES": {upstreamRestClient, DefaultMaxResponseBytes},
		"MAX_ERROR_BODY_BYTES":       {upstreamRestClient, maxErrorBodyBytes},
		"MAX_LINE_LEN":               {upstreamSSE, MaxStreamLineBytes},
		"MAX_SUBSTATES_PER_FETCH":    {upstreamTypes, MaxSubstatesPerFetch},
	}
	for name, l := range limits {
		exprs := strs(l.path, `\bconst\s+`+name+`\s*:\s*\w+\s*=\s*([0-9_ *]+);`)
		if len(exprs) != 1 {
			t.Errorf("%s: found %d definitions of %s", l.path, len(exprs), name)
			continue
		}
		got, err := evalProduct(exprs[0])
		if err != nil {
			t.Errorf("%s: %s: %v", l.path, name, err)
			continue
		}
		if got != l.want {
			t.Errorf("%s: %s is %d, this package uses %d", l.path, name, got, l.want)
		}
	}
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
	drift.CheckFingerprintFile(t, ".")
}

// parseRoutes walks the tokens of server.rs's fn api_routes and returns
// "METHOD /path" for every route, nests resolved.
func parseRoutes(tokens []string) ([]string, error) {
	type frame struct {
		kind  string // "nest" or "route"
		depth int
		path  string
	}
	var (
		in      bool
		depth   int
		stack   []frame
		pending string
		pendAt  int
		out     []string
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
		switch {
		case strings.HasPrefix(tok, "//"):
			continue
		case strings.HasPrefix(tok, "fn ") || strings.HasPrefix(tok, "fn\t"):
			if strings.Fields(tok)[1] == "api_routes" {
				in = true
				continue
			}
			if in {
				return out, nil
			}
			continue
		case strings.HasPrefix(tok, "mod"):
			if in {
				return out, nil
			}
			continue
		}
		if !in {
			continue
		}
		switch {
		case tok == ".nest(" || tok == ".route(":
			depth++
			pending, pendAt = strings.Trim(tok, ".("), depth
		case strings.HasPrefix(tok, `"`):
			if pending != "" {
				p, err := strconv.Unquote(tok)
				if err != nil {
					return nil, err
				}
				stack = append(stack, frame{kind: pending, depth: pendAt, path: p})
				pending = ""
			}
		case tok == "(":
			depth++
		case tok == ")":
			if n := len(stack); n > 0 && stack[n-1].depth == depth {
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
			}
			depth++
		}
	}
	return out, nil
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
