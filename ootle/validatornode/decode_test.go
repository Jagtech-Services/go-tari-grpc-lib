package validatornode

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// A minimal valid connection, epoch stats and substate answer, which the
// cases below alter.
const (
	connJSON = `{"connection_id":"7","peer_id":"p","address":"/ip4/1.2.3.4/tcp/1","direction":"Inbound",` +
		`"age":{"secs":1,"nanos":0},"ping_latency":null,"user_agent":null}`
	committeeInfoJSON = `{"num_shards":"P256","num_shard_group_members":4,"num_committees":4,` +
		`"shard_group":{"start":1,"end_inclusive":64},"epoch":7,"total_power":4}`
)

func epochStatsJSON(isValid, committeeInfo string) string {
	return `{"current_epoch":7,"current_block_height":1,"current_block_hash":` + zeros32 + `,` +
		`"is_valid":` + isValid + `,"is_initial_scanning_complete":true,"start_epoch":null,"committee_info":` + committeeInfo + `}`
}

var zeros32 = "[" + strings.TrimSuffix(strings.Repeat("0,", 32), ",") + "]"

// TestDecodeStrict checks decoding fails closed: nothing missing, null, of
// the wrong type, unknown or inconsistent is read as a zero or default value.
func TestDecodeStrict(t *testing.T) {
	type tcase struct {
		name string
		into func() any
		json string
		// ok is whether decoding must succeed (with unknown members
		// tolerated); errContains, if set, must be in the error.
		ok          bool
		errContains string
	}
	identity := func() any { return new(GetIdentityResponse) }
	conns := func() any { return new(GetConnectionsResponse) }
	stats := func() any { return new(GetEpochManagerStatsResponse) }
	consensus := func() any { return new(GetConsensusStatusResponse) }
	substate := func() any { return new(GetSubstateResponse) }
	txResult := func() any { return new(GetTransactionResultResponse) }
	diag := func() any { return new(GetDiagnosticEventsResponse) }
	blocks := func() any { return new(ListBlocksResponse) }
	committee := func() any { return new(CommitteeInfo) }
	shardKey := func() any { return new(GetShardKeyResponse) }
	vns := func() any { return new(GetAllVNsResponse) }
	state := func() any { return new(GetStateResponse) }
	mempool := func() any { return new(GetMempoolStatsResponse) }

	ident := func(mod string) string {
		fields := map[string]string{
			"peer_id": `"p"`, "public_key": `"` + pk1 + `"`, "public_addresses": `[]`, "supported_protocols": `[]`,
			"protocol_version": `"v"`, "user_agent": `"u"`, "fee_claim_public_key": `"` + pk2 + `"`,
		}
		var b strings.Builder
		b.WriteString("{")
		first := true
		for _, k := range []string{"peer_id", "public_key", "public_addresses", "supported_protocols", "protocol_version", "user_agent", "fee_claim_public_key"} {
			if strings.HasPrefix(mod, "-"+k) {
				continue
			}
			v := fields[k]
			if strings.HasPrefix(mod, k+"=") {
				v = strings.TrimPrefix(mod, k+"=")
			}
			if !first {
				b.WriteString(",")
			}
			first = false
			b.WriteString(`"` + k + `":` + v)
		}
		if strings.HasPrefix(mod, "+") {
			b.WriteString("," + strings.TrimPrefix(mod, "+"))
		}
		b.WriteString("}")
		return b.String()
	}
	connWith := func(old, new string) string {
		return `{"connections":[` + strings.Replace(connJSON, old, new, 1) + `]}`
	}
	substateWith := func(value, status string) string { return `{"value":` + value + `,"status":"` + status + `"}` }
	txResultWith := func(exec, decision, at string) string {
		return `{"transaction_execution":` + exec + `,"final_decision":` + decision + `,"finalize_at":` + at + `}`
	}
	goodAt := `"2026-11-27 14:03:11.52"`

	tests := []tcase{
		{name: "identity ok", into: identity, json: ident(""), ok: true},
		{name: "missing member", into: identity, json: ident("-user_agent"), errContains: "field user_agent is missing"},
		{name: "null member", into: identity, json: ident(`user_agent=null`), errContains: "field user_agent is null"},
		{name: "number for string", into: identity, json: ident(`user_agent=5`), errContains: "is not a string"},
		{name: "string for array", into: identity, json: ident(`public_addresses="x"`), errContains: "is not an array"},
		{name: "null array element", into: identity, json: ident(`public_addresses=[null]`), errContains: "public_addresses[0] is null"},
		{name: "case-variant member", into: identity, json: ident(`+"User_Agent":"u"`), errContains: `"User_Agent" is not "user_agent"`},
		{name: "duplicate member", into: identity, json: ident(`+"user_agent":"again"`), errContains: "duplicate member"},
		{name: "unknown member tolerated", into: identity, json: ident(`+"new_field":{"a":[1,2]}`), ok: true},
		{name: "short key", into: identity, json: ident(`public_key="abcd"`), errContains: "64 hex digits"},
		{name: "prefixed key", into: identity, json: ident(`public_key="0x` + pk1[2:] + `"`), errContains: "not hex"},
		{name: "null key", into: identity, json: ident(`public_key=null`), errContains: "is null"},
		{name: "upper-case key", into: identity, json: ident(`public_key="` + strings.ToUpper(pk1) + `"`), ok: true},
		{name: "not an object", into: identity, json: `"unexpected string"`, errContains: "is not an object"},
		{name: "null document", into: identity, json: `null`, errContains: "the value is null"},
		{name: "trailing data", into: mempool, json: `{"size":1} {}`, errContains: "trailing data"},
		{name: "fraction", into: mempool, json: `{"size":1.5}`, errContains: "field size: number out of range for uint64"},
		{name: "negative", into: mempool, json: `{"size":-1}`, errContains: "out of range"},
		{name: "exponent", into: mempool, json: `{"size":1e3}`, errContains: "out of range"},
		{name: "u64 overflow", into: mempool, json: `{"size":18446744073709551616}`, errContains: "out of range"},
		{name: "u64 max", into: mempool, json: `{"size":18446744073709551615}`, ok: true},
		{name: "string number", into: mempool, json: `{"size":"1"}`, errContains: "is not a number"},
		{name: "bool for number", into: mempool, json: `{"size":true}`, errContains: "is not a number"},

		{name: "connection ok", into: conns, json: connWith("", ""), ok: true},
		{name: "options absent", into: conns, json: connWith(`,"ping_latency":null,"user_agent":null`, ""), ok: true},
		{name: "unknown direction", into: conns, json: connWith(`"Inbound"`, `"Sideways"`), errContains: "unknown connection direction"},
		{name: "lower-case direction", into: conns, json: connWith(`"Inbound"`, `"inbound"`), errContains: "unknown connection direction"},
		{name: "duration without nanos", into: conns, json: connWith(`"age":{"secs":1,"nanos":0}`, `"age":{"secs":1}`), errContains: "age.nanos is missing"},
		{name: "duration as number", into: conns, json: connWith(`"age":{"secs":1,"nanos":0}`, `"age":1`), errContains: "is not an object"},
		{name: "nanos overflow", into: conns, json: connWith(`"nanos":0`, `"nanos":4294967296`), errContains: "field connections.age.nanos: number out of range for uint32"},

		{name: "stats registered", into: stats, json: epochStatsJSON("true", committeeInfoJSON), ok: true},
		{name: "stats unregistered", into: stats, json: epochStatsJSON("false", "null"), ok: true},
		{name: "valid without committee", into: stats, json: epochStatsJSON("true", "null"), errContains: "is_valid disagrees"},
		{name: "committee but not valid", into: stats, json: epochStatsJSON("false", committeeInfoJSON), errContains: "is_valid disagrees"},
		{name: "hash too short", into: stats, json: strings.Replace(epochStatsJSON("false", "null"), zeros32, "[0,0]", 1), errContains: "hash has 2 bytes"},
		{name: "hash byte too big", into: stats, json: strings.Replace(epochStatsJSON("false", "null"), zeros32, strings.Replace(zeros32, "0", "256", 1), 1), errContains: "integers from 0 to 255"},
		{name: "hash null byte", into: stats, json: strings.Replace(epochStatsJSON("false", "null"), zeros32, strings.Replace(zeros32, "0", "null", 1), 1), errContains: "integers from 0 to 255"},
		{name: "hash as hex", into: stats, json: strings.Replace(epochStatsJSON("false", "null"), zeros32, `"`+pk1+`"`, 1), errContains: "integers from 0 to 255"},
		{name: "hash null", into: stats, json: strings.Replace(epochStatsJSON("false", "null"), zeros32, `null`, 1), errContains: "is null"},

		{name: "shard group full range", into: committee, json: strings.Replace(committeeInfoJSON, `"start":1,"end_inclusive":64`, `"start":0,"end_inclusive":256`, 1), ok: true},
		{name: "shard group reversed", into: committee, json: strings.Replace(committeeInfoJSON, `"start":1,"end_inclusive":64`, `"start":65,"end_inclusive":64`, 1), errContains: "shard group 65-64"},
		{name: "shard group beyond max", into: committee, json: strings.Replace(committeeInfoJSON, `"end_inclusive":64`, `"end_inclusive":257`, 1), errContains: "shard group 1-257"},
		{name: "unknown preshards", into: committee, json: strings.Replace(committeeInfoJSON, `"P256"`, `"P512"`, 1), errContains: "unknown preshard count"},
		{name: "preshards as number", into: committee, json: strings.Replace(committeeInfoJSON, `"P256"`, `256`, 1), errContains: "is not a string"},

		{name: "state versions null", into: consensus, json: `{"epoch":1,"height":1,"state":"Idle","state_versions":null}`, ok: true},
		{name: "state versions absent", into: consensus, json: `{"epoch":1,"height":1,"state":"Idle"}`, ok: true},
		{name: "unknown consensus state kept", into: consensus, json: `{"epoch":1,"height":1,"state":"Dreaming","state_versions":{}}`, ok: true},
		{name: "map key leading zero", into: consensus, json: `{"epoch":1,"height":1,"state":"Running","state_versions":{"01":1}}`, errContains: "canonical"},
		{name: "map key negative", into: consensus, json: `{"epoch":1,"height":1,"state":"Running","state_versions":{"-1":1}}`, errContains: "canonical"},
		{name: "map key overflow", into: consensus, json: `{"epoch":1,"height":1,"state":"Running","state_versions":{"4294967296":1}}`, errContains: "canonical"},
		{name: "map key duplicate", into: consensus, json: `{"epoch":1,"height":1,"state":"Running","state_versions":{"1":1,"1":2}}`, errContains: "duplicate key"},
		{name: "map value null", into: consensus, json: `{"epoch":1,"height":1,"state":"Running","state_versions":{"1":null}}`, errContains: "is null"},

		{name: "substate up", into: substate, json: substateWith(`{"Vault":{}}`, "Up"), ok: true},
		{name: "substate up pruned", into: substate, json: substateWith(`null`, "Up"), ok: true},
		{name: "substate value absent", into: substate, json: `{"status":"DoesNotExist"}`, ok: true},
		{name: "down with value", into: substate, json: substateWith(`{"Vault":{}}`, "Down"), errContains: "is Down but has a value"},
		{name: "does not exist with value", into: substate, json: substateWith(`{"Vault":{}}`, "DoesNotExist"), errContains: "has a value"},
		{name: "value not an object", into: substate, json: substateWith(`5`, "Up"), errContains: "not a single-variant object"},
		{name: "value two variants", into: substate, json: substateWith(`{"Vault":{},"Component":{}}`, "Up"), errContains: "not a single-variant object"},
		{name: "unknown status", into: substate, json: substateWith(`null`, "Gone"), errContains: "unknown substate status"},
		{name: "status missing", into: substate, json: `{"value":null}`, errContains: "status is missing"},

		{name: "commit", into: txResult, json: txResultWith(`{}`, `"Commit"`, goodAt), ok: true},
		{name: "abort", into: txResult, json: txResultWith(`{}`, `{"Abort":"EpochExpired"}`, goodAt), ok: true},
		{name: "abort unknown reason kept", into: txResult, json: txResultWith(`{}`, `{"Abort":"SomethingNew"}`, goodAt), ok: true},
		{name: "decision null", into: txResult, json: txResultWith(`{}`, `null`, goodAt), errContains: "is null"},
		{name: "decision Abort string", into: txResult, json: txResultWith(`{}`, `"Abort"`, goodAt), errContains: "unknown decision"},
		{name: "decision lower case", into: txResult, json: txResultWith(`{}`, `"commit"`, goodAt), errContains: "unknown decision"},
		{name: "decision Commit object", into: txResult, json: txResultWith(`{}`, `{"Commit":null}`, goodAt), errContains: "neither"},
		{name: "abort null reason", into: txResult, json: txResultWith(`{}`, `{"Abort":null}`, goodAt), errContains: "not a JSON string"},
		{name: "abort empty reason", into: txResult, json: txResultWith(`{}`, `{"Abort":""}`, goodAt), errContains: "empty abort reason"},
		{name: "abort extra member", into: txResult, json: txResultWith(`{}`, `{"Abort":"EpochExpired","x":1}`, goodAt), errContains: "neither"},
		{name: "decision array", into: txResult, json: txResultWith(`{}`, `[]`, goodAt), errContains: "neither"},
		{name: "execution null", into: txResult, json: txResultWith(`null`, `"Commit"`, goodAt), errContains: "is null"},
		{name: "execution not object", into: txResult, json: txResultWith(`"x"`, `"Commit"`, goodAt), errContains: "not a JSON object"},
		{name: "date-time RFC 3339", into: txResult, json: txResultWith(`{}`, `"Commit"`, `"2026-11-27T14:03:11Z"`), errContains: "not YYYY-MM-DD"},
		{name: "date-time without fraction", into: txResult, json: txResultWith(`{}`, `"Commit"`, `"2026-11-27 14:03:11"`), errContains: "not YYYY-MM-DD"},
		{name: "date-time bad month", into: txResult, json: txResultWith(`{}`, `"Commit"`, `"2026-13-01 00:00:00.0"`), errContains: "not a valid date"},
		{name: "date-time nanoseconds", into: txResult, json: txResultWith(`{}`, `"Commit"`, `"2026-11-27 14:03:11.123456789"`), ok: true},
		{name: "date-time ten digits", into: txResult, json: txResultWith(`{}`, `"Commit"`, `"2026-11-27 14:03:11.1234567890"`), errContains: "not YYYY-MM-DD"},
		{name: "date-time number", into: txResult, json: txResultWith(`{}`, `"Commit"`, `1764252191`), errContains: "not a JSON string"},

		{name: "diagnostics ok", into: diag, json: `{"events":[{"id":1,"timestamp":2,"level":"error","topic":"t","message":"m","fields":{}}],"next_cursor":null,"bounds":[1,1]}`, ok: true},
		{name: "embedded member missing", into: diag, json: `{"events":[{"id":1,"level":"error","topic":"t","message":"m","fields":{}}],"next_cursor":null,"bounds":null}`, errContains: "events[0].timestamp is missing"},
		{name: "unknown level", into: diag, json: `{"events":[{"id":1,"timestamp":2,"level":"debug","topic":"t","message":"m","fields":{}}],"next_cursor":null,"bounds":null}`, errContains: "unknown diagnostic level"},
		{name: "bounds three elements", into: diag, json: `{"events":[],"next_cursor":null,"bounds":[1,2,3]}`, errContains: "has 3 elements, want 2"},
		{name: "bounds one element", into: diag, json: `{"events":[],"next_cursor":null,"bounds":[1]}`, errContains: "has 1 elements, want 2"},
		{name: "field value not a string", into: diag, json: `{"events":[{"id":1,"timestamp":2,"level":"info","topic":"t","message":"m","fields":{"a":1}}],"next_cursor":null,"bounds":null}`, errContains: "is not a string"},
		{name: "events null", into: diag, json: `{"events":null,"next_cursor":null,"bounds":null}`, errContains: "field events is null"},

		{name: "blocks ok", into: blocks, json: `{"blocks":[{}]}`, ok: true},
		{name: "block null", into: blocks, json: `{"blocks":[null]}`, errContains: "blocks[0] is null"},
		{name: "block number", into: blocks, json: `{"blocks":[1]}`, errContains: "blocks[0] is not a JSON object"},

		{name: "shard key 80 hex", into: shardKey, json: `{"shard_key":"` + shardKey1 + `"}`, ok: true},
		{name: "shard key 64 hex", into: shardKey, json: `{"shard_key":"` + objectKey + `"}`, errContains: "80 hex digits"},
		// go-tari-ootle-explorer's get_all_vns fixture has 64-hex shard
		// keys; v0.57.0 writes 80 (a SubstateAddress).
		{name: "vn shard key 64 hex", into: vns, json: `{"vns":[{"public_key":"` + pk1 + `","shard_key":"` + objectKey + `","sidechain_id":null}]}`, errContains: "80 hex digits"},

		{name: "state bytes", into: state, json: `{"data":[0,255]}`, ok: true},
		{name: "state empty", into: state, json: `{"data":[]}`, ok: true},
		{name: "state base64", into: state, json: `{"data":"AP8="}`, errContains: "integers from 0 to 255"},
		{name: "state null element", into: state, json: `{"data":[0,null]}`, errContains: "integers from 0 to 255"},
		{name: "state negative", into: state, json: `{"data":[-1]}`, errContains: "integers from 0 to 255"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := decodeStrict([]byte(tt.json), tt.into(), false)
			if tt.ok {
				if err != nil {
					t.Fatalf("decode: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("decoded without error")
			}
			if tt.errContains != "" && !strings.Contains(err.Error(), tt.errContains) {
				t.Errorf("error %q does not contain %q", err, tt.errContains)
			}
		})
	}
}

func TestDecodeRejectUnknown(t *testing.T) {
	doc := `{"size":1,"new_field":2}`
	if err := decodeStrict([]byte(doc), new(GetMempoolStatsResponse), false); err != nil {
		t.Errorf("unknown member not tolerated: %v", err)
	}
	if err := decodeStrict([]byte(doc), new(GetMempoolStatsResponse), true); err == nil || !strings.Contains(err.Error(), `unknown member "new_field"`) {
		t.Errorf("unknown member not rejected: %v", err)
	}
}

// TestDecodeErrorsBounded checks a long value the node sent is not copied
// whole into an error.
func TestDecodeErrorsBounded(t *testing.T) {
	long := strings.Repeat("x", 10000)
	for _, doc := range []string{
		`{"value":null,"status":"` + long + `"}`,
		`{"value":null,"status":"Up","` + long + `":1,"` + long + `":1}`,
	} {
		err := decodeStrict([]byte(doc), new(GetSubstateResponse), false)
		if err == nil || len(err.Error()) > 500 {
			t.Errorf("error of %d bytes: %.80v", len(err.Error()), err)
		}
	}
	for _, tc := range []struct {
		doc  string
		into any
	}{
		{`{"epoch":1,"height":1,"state":"x","state_versions":{"` + long + `":1}}`, new(GetConsensusStatusResponse)},
		{`{"size":` + strings.Repeat("9", 10000) + `}`, new(GetMempoolStatsResponse)},
		{`{"size":0.` + strings.Repeat("9", 10000) + `}`, new(GetMempoolStatsResponse)},
		{`{"data":[` + strings.Repeat("9", 10000) + `]}`, new(GetStateResponse)},
		{`{"public_key":"` + long + `"}`, new(BaseLayerValidatorNode)},
	} {
		err := decodeStrict([]byte(tc.doc), tc.into, false)
		if err == nil || len(err.Error()) > 500 {
			t.Errorf("%T: error of %d bytes", tc.into, len(err.Error()))
		}
	}
}

// TestInvalidResponseWrapped checks a typed method's undecodable answer
// wraps ErrInvalidResponse and is never a zero value.
func TestInvalidResponseWrapped(t *testing.T) {
	for name, result := range map[string]string{
		"null result":   `null`,
		"empty object":  `{}`,
		"string result": `"unexpected string, not an object"`,
		"wrong type":    `{"size":"3"}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := serveResult(t, result).client().GetMempoolStats(context.Background())
			if got != nil || !errors.Is(err, ErrInvalidResponse) {
				t.Fatalf("got %v, %v; want ErrInvalidResponse", got, err)
			}
			if !strings.HasPrefix(err.Error(), "validatornode: get_mempool_stats: invalid response: ") || strings.Count(err.Error(), "validatornode: ") != 1 {
				t.Errorf("error %q", err)
			}
		})
	}
	// A JSON-RPC answer without result is not JSON-RPC at all.
	_, err := serveBody(t, 200, []byte(`{"jsonrpc":"2.0","id":1}`)).client().GetMempoolStats(context.Background())
	if err == nil || IsNotFound(err) {
		t.Errorf("answer without result: %v", err)
	}
}
