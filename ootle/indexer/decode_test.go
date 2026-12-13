package indexer

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"
)

type strictSample struct {
	Epoch  uint64                `json:"epoch"`
	Name   string                `json:"name"`
	Opt    *uint64               `json:"opt"`
	Skip   uint64                `json:"skip,omitempty"`
	Def    []string              `json:"def" serde:"default"`
	Bytes  []byte                `json:"bytes"`
	Group  ShardGroup            `json:"group"`
	IDs    []TransactionID       `json:"ids"`
	ByID   map[SubstateID]uint64 `json:"by_id"`
	Nested *strictSample         `json:"nested"`
}

func TestDecodeStrict(t *testing.T) {
	const valid = `{"epoch":5,"name":"n","opt":null,"bytes":"AQI=","group":{"start":0,"end_inclusive":255},"ids":["` + hexTx + `"],"by_id":{"component_` + hexComponent + `":1}}`
	edit := func(old, new string) string {
		if !strings.Contains(valid, old) {
			t.Fatalf("%q not in the sample", old)
		}
		return strings.Replace(valid, old, new, 1)
	}
	for _, tc := range []struct {
		name    string
		in      string
		lenient bool // fails only when unknown members are rejected
		ok      bool
	}{
		{name: "valid", in: valid, ok: true},
		{name: "optional members absent", in: edit(`"opt":null,`, ``), ok: true},
		{name: "duplicate optional member", in: edit(`"name":"n"`, `"name":"n","def":["a"],"skip":1,"opt":3`), ok: false}, // duplicate "opt"
		{name: "default and omitempty members present", in: edit(`"opt":null`, `"opt":3,"def":["a"],"skip":1`), ok: true},
		{name: "nested", in: edit(`"opt":null`, `"nested":`+valid), ok: true},
		{name: "unknown member", in: edit(`"name":"n"`, `"name":"n","future":{"a":[1,{"b":null}]}`), lenient: true},
		{name: "missing required", in: edit(`"epoch":5,`, ``)},
		{name: "missing required nested", in: edit(`"start":0,`, ``)},
		{name: "null required", in: edit(`"epoch":5`, `"epoch":null`)},
		{name: "null string", in: edit(`"name":"n"`, `"name":null`)},
		{name: "null bytes", in: edit(`"bytes":"AQI="`, `"bytes":null`)},
		{name: "null list", in: edit(`"ids":["`+hexTx+`"]`, `"ids":null`)},
		{name: "null list element", in: edit(`"ids":["`+hexTx+`"]`, `"ids":[null]`)},
		{name: "null text value", in: edit(`"ids":["`+hexTx+`"]`, `"ids":["`+hexTx+`",null]`)},
		{name: "number as string", in: edit(`"epoch":5`, `"epoch":"5"`)},
		{name: "negative number", in: edit(`"epoch":5`, `"epoch":-5`)},
		{name: "fractional number", in: edit(`"epoch":5`, `"epoch":5.5`)},
		{name: "exponent number", in: edit(`"epoch":5`, `"epoch":5e2`)},
		{name: "u64 overflow", in: edit(`"epoch":5`, `"epoch":18446744073709551616`)},
		{name: "u64 max", in: edit(`"epoch":5`, `"epoch":18446744073709551615`), ok: true},
		{name: "bool as number", in: edit(`"epoch":5`, `"epoch":true`)},
		{name: "case variant member", in: edit(`"epoch":5`, `"Epoch":5`)},
		{name: "case variant extra member", in: edit(`"epoch":5`, `"epoch":5,"EPOCH":6`)},
		{name: "duplicate member", in: edit(`"epoch":5`, `"epoch":5,"epoch":6`)},
		// encoding/json matches names with Unicode simple folding: "ſ"
		// (U+017F) folds to "s" and "K" (U+212A) to "k".
		{name: "long s variant extra member", in: edit(`"name":"n"`, `"name":"n","idſ":[]`)},
		{name: "long s variant member", in: edit(`"ids":[`, `"idſ":[`)},
		{name: "kelvin sign variant member", in: edit(`"name":"n"`, `"name":"n","s\u212Aip":1`)},
		{name: "kelvin sign variant member raw", in: edit(`"name":"n"`, `"name":"n","sKip":1`)},
		{name: "unrelated non-ASCII member", in: edit(`"name":"n"`, `"name":"n","nameſ":1`), lenient: true},
		{name: "duplicate map key after canonicalisation", in: edit(`":1}`, `":1,"component_`+strings.ToUpper(hexComponent)+`":2}`)},
		{name: "invalid map key", in: edit(`"by_id":{`, `"by_id":{"bogus":1,`)},
		{name: "invalid hex", in: edit(hexTx, hexTx[:63]+"g")},
		{name: "short hex", in: edit(hexTx, hexTx[:62])},
		{name: "base64 unpadded", in: edit(`"AQI="`, `"AQI"`)},
		{name: "base64 non-canonical", in: edit(`"AQI="`, `"AQJ="`)},
		{name: "base64 line break", in: edit(`"AQI="`, `"AQ\nI="`)},
		{name: "base64 url alphabet", in: edit(`"AQI="`, `"-_8="`)},
		{name: "base64 as array", in: edit(`"AQI="`, `[1,2]`)},
		{name: "base64 empty", in: edit(`"AQI="`, `""`), ok: true},
		{name: "invalid shard group", in: edit(`"start":0`, `"start":256`)},
		{name: "shard group past 256", in: edit(`"end_inclusive":255`, `"end_inclusive":257`)},
		{name: "array for object", in: `[` + valid + `]`},
		{name: "top-level null", in: `null`},
		{name: "trailing data", in: valid + `{}`},
		{name: "two values", in: valid + ` 1`},
		{name: "truncated", in: valid[:len(valid)-1]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var strict, lenient strictSample
			errStrict := decodeWith([]byte(tc.in), &strict, true)
			errLenient := decodeWith([]byte(tc.in), &lenient, false)
			if (errStrict == nil) != tc.ok {
				t.Errorf("strict: err = %v, want ok=%v", errStrict, tc.ok)
			}
			if (errLenient == nil) != (tc.ok || tc.lenient) {
				t.Errorf("lenient: err = %v", errLenient)
			}
		})
	}
}

func TestDecodeResponseWraps(t *testing.T) {
	var v GetIdentityResponse
	err := decodeResponse([]byte(`{}`), &v)
	if !errors.Is(err, ErrInvalidResponse) || !strings.HasPrefix(err.Error(), "indexer: ") {
		t.Errorf("err = %v", err)
	}
}

func TestDecodeTuple(t *testing.T) {
	for _, tc := range []struct {
		in string
		ok bool
	}{
		{`[5,1530]`, true},
		{` [ 5 , 1530 ] `, true},
		{`[5]`, false},
		{`[]`, false},
		{`[5,1530,1]`, false},
		{`[5,null]`, false},
		{`[null,1]`, false},
		{`[5,"1530"]`, false},
		{`[-1,1]`, false},
		{`[4294967296,1]`, false},
		{`{"shard":5,"state_version":1530}`, false},
		{`null`, false},
		{`[5,1530]x`, false},
	} {
		var v ShardStateVersion
		err := json.Unmarshal([]byte(tc.in), &v)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v", tc.in, err)
		}
		if tc.ok && v != (ShardStateVersion{5, 1530}) {
			t.Errorf("%s: %+v", tc.in, v)
		}
	}
	var v ShardStateVersion
	if err := decodeStrict([]byte(`null`), &v); err == nil {
		t.Error("null tuple decoded")
	}
}

func TestVariantTypes(t *testing.T) {
	finalized := `{"final_decision":"Commit","execution_result":null,"execution_time":{"secs":0,"nanos":1},"finalized_time":"2026-01-02 03:04:05.0","abort_details":null}`
	for _, tc := range []struct {
		name string
		v    any
		in   string
		ok   bool
	}{
		{"pending", &IndexerTransactionFinalizedResult{}, `"Pending"`, true},
		{"finalized", &IndexerTransactionFinalizedResult{}, `{"Finalized":` + finalized + `}`, true},
		{"rejected", &IndexerTransactionFinalizedResult{}, `{"Rejected":{"details":"x","rejected_time":"2026-01-02 03:04:05.0"}}`, true},
		{"unknown unit variant", &IndexerTransactionFinalizedResult{}, `"Finalized"`, false},
		{"lower-case variant", &IndexerTransactionFinalizedResult{}, `"pending"`, false},
		{"two variants", &IndexerTransactionFinalizedResult{}, `{"Finalized":` + finalized + `,"Rejected":{"details":"x","rejected_time":"2026-01-02 03:04:05.0"}}`, false},
		{"no variant", &IndexerTransactionFinalizedResult{}, `{}`, false},
		{"unknown variant", &IndexerTransactionFinalizedResult{}, `{"Expired":{}}`, false},
		{"null variant", &IndexerTransactionFinalizedResult{}, `{"Finalized":null}`, false},
		{"null", &IndexerTransactionFinalizedResult{}, `null`, false},
		{"finalized missing decision", &IndexerTransactionFinalizedResult{}, `{"Finalized":` + strings.Replace(finalized, `"final_decision":"Commit",`, ``, 1) + `}`, false},
		{"finalized missing optional", &IndexerTransactionFinalizedResult{}, `{"Finalized":` + strings.Replace(finalized, `,"abort_details":null`, ``, 1) + `}`, true},
		{"up", &SubstateState{}, `{"up":{"substate":"oWZWYXVsdKA="}}`, true},
		{"down", &SubstateState{}, `{"down":{}}`, true},
		{"capitalised up", &SubstateState{}, `{"Up":{"substate":"oWZWYXVsdKA="}}`, false},
		{"up and down", &SubstateState{}, `{"up":{"substate":"oWZWYXVsdKA="},"down":{}}`, false},
		{"up null", &SubstateState{}, `{"up":null}`, false},
		{"up missing substate", &SubstateState{}, `{"up":{}}`, false},
		{"down unit", &SubstateState{}, `"down"`, false},
		{"empty", &SubstateState{}, `{}`, false},
		{"commit", &Decision{}, `"Commit"`, true},
		{"abort", &Decision{}, `{"Abort":"EpochExpired"}`, true},
		{"abort future reason", &Decision{}, `{"Abort":"SomethingNew"}`, true},
		{"abort unit", &Decision{}, `"Abort"`, false},
		{"abort null", &Decision{}, `{"Abort":null}`, false},
		{"abort empty", &Decision{}, `{"Abort":""}`, false},
		{"abort extra", &Decision{}, `{"Abort":"EpochExpired","x":1}`, false},
		{"commit object", &Decision{}, `{"Commit":null}`, false},
		{"decision null", &Decision{}, `null`, false},
		{"phase starting", &ShardGroupSyncPhase{}, `{"kind":"Starting"}`, true},
		{"phase snapshotting", &ShardGroupSyncPhase{}, `{"kind":"Snapshotting","shard":4}`, true},
		{"phase snapshotting missing shard", &ShardGroupSyncPhase{}, `{"kind":"Snapshotting"}`, false},
		{"phase paused", &ShardGroupSyncPhase{}, `{"kind":"Paused","reason":"r","until_unix_s":17}`, true},
		{"phase halted", &ShardGroupSyncPhase{}, `{"kind":"Halted","shard":4,"from_version":null}`, true},
		{"phase halted without from_version", &ShardGroupSyncPhase{}, `{"kind":"Halted","shard":4}`, true},
		{"phase future kind", &ShardGroupSyncPhase{}, `{"kind":"Rewinding","depth":3}`, true},
		{"phase no kind", &ShardGroupSyncPhase{}, `{"shard":4}`, false},
		{"phase empty kind", &ShardGroupSyncPhase{}, `{"kind":""}`, false},
		{"phase externally tagged", &ShardGroupSyncPhase{}, `{"Snapshotting":{"shard":4}}`, false},
		{"update unspent", &WalletUtxoUpdate{}, `{"Unspent":{"tag":1,"public_nonce":[` + strings.TrimSuffix(strings.Repeat("0,", 32), ",") + `]}}`, true},
		{"update none", &WalletUtxoUpdate{}, `{}`, false},
		{"update null variant", &WalletUtxoUpdate{}, `{"Spent":null}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := json.Unmarshal([]byte(tc.in), tc.v)
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
			if !tc.ok {
				return
			}
			out, err := json.Marshal(tc.v)
			if err != nil {
				t.Fatal(err)
			}
			if !sameJSON(t, out, []byte(tc.in)) && tc.name != "phase halted without from_version" && tc.name != "finalized missing optional" {
				t.Errorf("re-encoded %s", out)
			}
		})
	}
	var p ShardGroupSyncPhase
	_ = json.Unmarshal([]byte(`{"kind":"Rewinding","depth":3}`), &p)
	if p.Kind != "Rewinding" || string(p.Raw) != `{"kind":"Rewinding","depth":3}` {
		t.Errorf("future phase = %+v", p)
	}
	var d Decision
	_ = json.Unmarshal([]byte(`{"Abort":"EpochExpired"}`), &d)
	if !d.IsAbort() || d.IsCommit() || d.AbortReason() != AbortEpochExpired || d.String() != "Abort(EpochExpired)" {
		t.Errorf("decision = %v", d)
	}
	if _, err := json.Marshal(Decision{}); err == nil {
		t.Error("the zero Decision marshalled")
	}
	if _, err := json.Marshal(SubstateState{}); err == nil {
		t.Error("an empty SubstateState marshalled")
	}
	if _, err := json.Marshal(IndexerTransactionFinalizedResult{}); err == nil {
		t.Error("an empty result marshalled")
	}
}

func TestQueryOf(t *testing.T) {
	tmpl := mustHash(t, hexTemplate)
	q, err := queryOf(ListWatchedSubstatesRequest{TemplateAddress: &tmpl})
	if err != nil || q.Encode() != "template_address="+hexTemplate {
		t.Errorf("query %v, %v", q, err)
	}
	q, err = queryOf(GetSubstateRequest{})
	if err != nil || len(q) != 0 {
		t.Errorf("empty request gave %v, %v", q, err)
	}
	q, err = queryOf(QueryTransactionEventsRequest{Topic: ptr("a&b=c d")})
	if err != nil || q.Encode() != "topic=a%26b%3Dc+d" {
		t.Errorf("escaping: %v, %v", q.Encode(), err)
	}
	if _, err = queryOf(QueryTransactionEventsRequest{SubstateID: ptr(SubstateID("nope"))}); err == nil {
		t.Error("an invalid substate id was encoded")
	}
}

// TestNestingDepth: the shape check refuses a document nested deeper than
// encoding/json's 10000 levels before json.Decoder.Token has grown a stack
// entry for each of a hostile document's '['s, and accepts exactly what
// json.Unmarshal accepts.
func TestNestingDepth(t *testing.T) {
	nested := func(levels int) string { return strings.Repeat("[", levels) + strings.Repeat("]", levels) }
	for _, lenient := range []bool{false, true} {
		for _, tc := range []struct {
			name string
			doc  string
			ok   bool
		}{
			// The outer object is one level, so the field may nest 9999.
			{"raw field at the limit", `{"name":"x","code_size":1,"definition":` + nested(9999) + `}`, true},
			{"raw field past the limit", `{"name":"x","code_size":1,"definition":` + nested(10000) + `}`, false},
			{"deep object field", `{"name":"x","code_size":1,"definition":` + strings.Repeat(`{"a":`, 10000) + `1` + strings.Repeat("}", 10000) + `}`, false},
		} {
			var v GetTemplateDefinitionResponse
			err := decodeWith([]byte(tc.doc), &v, !lenient)
			var ref any
			refErr := json.Unmarshal([]byte(tc.doc), &ref)
			if (err == nil) != tc.ok || (refErr == nil) != tc.ok {
				t.Errorf("%s (lenient %v): err = %v, json.Unmarshal: %v", tc.name, lenient, err, refErr)
			}
		}
	}
	// An unknown member, skipped in production mode.
	doc := `{"name":"x","code_size":1,"definition":[],"extra":` + nested(9999) + `}`
	if err := decodeWith([]byte(doc), &GetTemplateDefinitionResponse{}, false); err != nil {
		t.Errorf("unknown member at the limit: %v", err)
	}
	doc = `{"name":"x","code_size":1,"definition":[],"extra":` + nested(10000) + `}`
	if err := decodeWith([]byte(doc), &GetTemplateDefinitionResponse{}, false); err == nil {
		t.Error("unknown member past the limit accepted")
	}
	// Depth counts the typed levels around a skipped value too: here the
	// outer object and "nested" are two levels.
	sample := func(levels int) []byte {
		return []byte(`{"epoch":1,"name":"n","bytes":"","group":{"start":0,"end_inclusive":0},"ids":[],"by_id":{},"nested":{"epoch":1,"name":"n","bytes":"","group":{"start":0,"end_inclusive":0},"ids":[],"by_id":{},"unknown":` + nested(levels) + `}}`)
	}
	var ref any
	if err := decodeWith(sample(9998), &strictSample{}, false); err != nil || json.Unmarshal(sample(9998), &ref) != nil {
		t.Errorf("10000 levels refused: %v", err)
	}
	if err := decodeWith(sample(9999), &strictSample{}, false); err == nil || json.Unmarshal(sample(9999), &ref) == nil {
		t.Error("10001 levels accepted")
	}
}

// TestNestingDepthMemory: an indexer answering with millions of '['s (under
// the 64 MiB response limit) must fail without allocating memory in
// proportion to them.
func TestNestingDepthMemory(t *testing.T) {
	const n = 8 << 20
	doc := []byte(`{"name":"x","code_size":1,"definition":` + strings.Repeat("[", n) + strings.Repeat("]", n) + `}`)
	for _, lenient := range []bool{false, true} {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		err := decodeWith(doc, &GetTemplateDefinitionResponse{}, !lenient)
		runtime.ReadMemStats(&after)
		if err == nil {
			t.Fatal("accepted")
		}
		if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 16<<20 {
			t.Errorf("lenient %v: rejecting %d nested arrays allocated %d MiB", lenient, n, alloc>>20)
		}
	}
	// Through the client: the error wraps ErrInvalidResponse.
	c, _ := fakeIndexer(t, 200, "application/json", doc)
	if _, err := c.GetTemplateDefinition(context.Background(), mustHash(t, hexTemplate)); !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("err = %v", err)
	}
}

// TestFoldedNearMisses: a member that encoding/json would match to a field
// by Unicode folding, but that is not its exact name, is refused even when
// unknown members are skipped, instead of overriding the checked value.
func TestFoldedNearMisses(t *testing.T) {
	for _, key := range []string{"tranſaction_id", "TRANSACTION_ID", "Transaction_Id", "tranſaction_\u0130d"} {
		doc := `{"transaction_id":"` + hexTx + `","` + key + `":"` + hexKey + `"}`
		var v SubmitTransactionResponse
		matched := json.Unmarshal([]byte(`{"`+key+`":"`+hexKey+`"}`), &v) == nil && v.TransactionID.String() == hexKey
		v = SubmitTransactionResponse{}
		err := decodeWith([]byte(doc), &v, false)
		if matched && err == nil {
			t.Errorf("%q: accepted, TransactionID = %s", key, v.TransactionID)
		}
		if !matched && err != nil {
			t.Errorf("%q: encoding/json does not match it, yet it was refused: %v", key, err)
		}
	}
	// foldName agrees with encoding/json for every field name of the
	// package's response types: spot-check the folding rule itself.
	for _, tc := range [][2]string{{"ſ", "S"}, {"\u212a", "K"}, {"k", "K"}, {"é", "É"}, {"ß", "ß"}} {
		a, b := tc[0], tc[1]
		a = mustUnquote(t, a)
		b = mustUnquote(t, b)
		if foldName(a) != foldName(b) {
			t.Errorf("foldName(%q) = %q, foldName(%q) = %q", a, foldName(a), b, foldName(b))
		}
	}
}

func mustUnquote(t *testing.T, s string) string {
	t.Helper()
	var out string
	if err := json.Unmarshal([]byte(`"`+s+`"`), &out); err != nil {
		t.Fatal(err)
	}
	return out
}
