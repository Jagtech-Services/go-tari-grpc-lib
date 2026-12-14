package validatornode

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// TestCallNullParams checks Call never sends "params":null: a nil params of
// any kind, and any value that encodes as null, is sent as {} (the node
// refuses null with CodeInvalidParams). Other params are sent as encoded.
func TestCallNullParams(t *testing.T) {
	var nilIface any = (*ClearDiagnosticEventsRequest)(nil)
	tests := []struct {
		name   string
		params any
		want   string
	}{
		{"untyped nil", nil, `{}`},
		{"nil pointer", (*ClearDiagnosticEventsRequest)(nil), `{}`},
		{"nil pointer in interface", nilIface, `{}`},
		{"nil map", map[string]any(nil), `{}`},
		{"nil slice", []any(nil), `{}`},
		{"nil raw message", json.RawMessage(nil), `{}`},
		{"raw null", json.RawMessage(`null`), `{}`},
		{"pointer to raw null", ptr(json.RawMessage(`null`)), `{}`},
		{"empty struct", struct{}{}, `{}`},
		{"zero request", ClearDiagnosticEventsRequest{}, `{"min_level":null,"topic_prefix":null,"since":null,"until":null}`},
		{"empty map", map[string]any{}, `{}`},
		{"raw object", json.RawMessage(`{"epoch":1}`), `{"epoch":1}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node := serveResult(t, `{"deleted":0}`)
			if err := node.client().Call(context.Background(), MethodClearDiagnosticEvents, tt.params, nil); err != nil {
				t.Fatal(err)
			}
			if got := string(node.last().Request.Params); got != tt.want {
				t.Errorf("params %s, want %s", got, tt.want)
			}
		})
	}
	// A params value encoding/json cannot encode is never sent.
	node := serveResult(t, `{"deleted":0}`)
	err := node.client().Call(context.Background(), MethodSubmitTransaction, map[string]any{"x": func() {}}, nil)
	if err == nil || IsAmbiguousSubmit(err) || len(node.requests()) != 0 {
		t.Errorf("unencodable params: %v (sent %d requests)", err, len(node.requests()))
	}
}

// TestAddPeerAddressesNeverNull checks a nil AddPeerRequest.Addresses is sent
// as [] (dial the peer at the addresses the node knows), never as null, which
// upstream's Vec<Multiaddr> refuses.
func TestAddPeerAddressesNeverNull(t *testing.T) {
	key := mustParse(t, ParsePublicKey, pk2)
	for _, tt := range []struct {
		req  AddPeerRequest
		want string
	}{
		{AddPeerRequest{PublicKey: key}, `{"public_key":"` + pk2 + `","addresses":[],"wait_for_dial":false}`},
		{AddPeerRequest{PublicKey: key, Addresses: []string{}, WaitForDial: true}, `{"public_key":"` + pk2 + `","addresses":[],"wait_for_dial":true}`},
		{AddPeerRequest{PublicKey: key, Addresses: []string{"/ip4/10.0.0.5/tcp/18000"}}, `{"public_key":"` + pk2 + `","addresses":["/ip4/10.0.0.5/tcp/18000"],"wait_for_dial":false}`},
	} {
		if got := string(mustJSON(t, tt.req)); got != tt.want {
			t.Errorf("json.Marshal = %s, want %s", got, tt.want)
		}
		if got := string(mustJSON(t, &tt.req)); got != tt.want {
			t.Errorf("json.Marshal of a pointer = %s, want %s", got, tt.want)
		}
		node := serveBody(t, 200, readFixture(t, "add_peer"))
		if err := node.client().Call(context.Background(), MethodAddPeer, tt.req, new(AddPeerResponse)); err != nil {
			t.Fatal(err)
		}
		if got := string(node.last().Request.Params); got != tt.want {
			t.Errorf("sent %s, want %s", got, tt.want)
		}
	}
}

// TestCallStrictForContainers checks Call decodes strictly whenever the
// result type reaches one of this package's types through pointers, slices,
// arrays or maps, and refuses a null result then (no method of the node
// answers null).
func TestCallStrictForContainers(t *testing.T) {
	ctx := context.Background()
	call := func(result string, into any) error {
		c := serveResult(t, result).client()
		c.rejectUnknown = false
		return c.Call(ctx, MethodGetConnections, nil, into)
	}
	refused := []struct {
		name   string
		result string
		into   func() any
	}{
		{"slice of empty objects", `[{}]`, func() any { return new([]Connection) }},
		{"slice element null", `[null]`, func() any { return new([]Connection) }},
		{"slice null", `null`, func() any { return new([]Connection) }},
		{"map of empty objects", `{"a":{}}`, func() any { return new(map[string]Connection) }},
		{"array of empty objects", `[{}]`, func() any { return new([1]Connection) }},
		{"pointer to pointer, null", `null`, func() any { return new(*GetIdentityResponse) }},
		{"pointer to pointer, empty", `{}`, func() any { return new(*GetIdentityResponse) }},
		{"slice of pointers, empty", `[{}]`, func() any { return new([]*Connection) }},
		{"pointer to own string type, unknown value", `"Sideways"`, func() any { return new(*ConnectionDirection) }},
		{"own type, null", `null`, func() any { return new(GetIdentityResponse) }},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			if err := call(tt.result, tt.into()); !errors.Is(err, ErrInvalidResponse) {
				t.Errorf("error %v, want ErrInvalidResponse", err)
			}
		})
	}

	conn := `{"connection_id":"7","peer_id":"p","address":"/ip4/1.2.3.4/tcp/1","direction":"Inbound","age":{"secs":1,"nanos":0},"ping_latency":null,"user_agent":null}`
	var conns []Connection
	if err := call(`[`+conn+`]`, &conns); err != nil || len(conns) != 1 || conns[0].Direction != Inbound {
		t.Errorf("slice: %+v, %v", conns, err)
	}
	var byName map[string]*Connection
	if err := call(`{"a":`+conn+`}`, &byName); err != nil || byName["a"] == nil || byName["a"].ConnectionID != "7" {
		t.Errorf("map: %+v, %v", byName, err)
	}
	var id *GetIdentityResponse
	c := serveBody(t, 200, readFixture(t, "get_identity")).client()
	if err := c.Call(ctx, MethodGetIdentity, nil, &id); err != nil || id == nil || id.PeerID != peer1 {
		t.Errorf("pointer to pointer: %+v, %v", id, err)
	}
	// Foreign types are still decoded with encoding/json.
	var foreign []map[string]any
	if err := call(`[{}]`, &foreign); err != nil || len(foreign) != 1 {
		t.Errorf("foreign: %v, %v", foreign, err)
	}
	var raw json.RawMessage
	if err := call(`null`, &raw); err != nil || string(raw) != "null" {
		t.Errorf("raw: %s, %v", raw, err)
	}
}

// TestDecodeCaseFoldedMembers checks a member that encoding/json would fold
// onto a field (it matches names with Unicode simple folding, so "ſize" with
// U+017F is "size", and "K" is "k") is refused even with unknown members
// tolerated, so an answer cannot carry two values for one field.
func TestDecodeCaseFoldedMembers(t *testing.T) {
	tests := []struct {
		name string
		into any
		json string
	}{
		{"long s after", new(GetMempoolStatsResponse), `{"size":1,"ſize":2}`},
		{"long s before", new(GetMempoolStatsResponse), `{"ſize":2,"size":1}`},
		{"long s alone", new(GetMempoolStatsResponse), `{"ſize":2}`},
		{"long s escaped", new(GetMempoolStatsResponse), `{"size":1,"ſize":2}`},
		{"long s status", new(GetSubstateResponse), `{"status":"Down","value":null,"ſtatus":"Up"}`},
		{"kelvin sign", new(GetShardKeyResponse), `{"shard_key":null,"shard_` + "K" + `ey":"` + shardKey1 + `"}`},
		{"upper case", new(GetMempoolStatsResponse), `{"size":1,"SIZE":2}`},
		{"embedded field", new(GetDiagnosticEventsResponse), `{"events":[{"id":1,"timestamp":2,"level":"info","topic":"t","message":"m","fields":{},"meſsage":"x"}],"next_cursor":null,"bounds":null}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := decodeStrict([]byte(tt.json), tt.into, false)
			if err == nil || !strings.Contains(err.Error(), " is not ") {
				t.Errorf("error %v, want a near-miss member error", err)
			}
		})
	}
	// End to end, in production mode.
	c := serveResult(t, `{"size":1,"ſize":2}`).client()
	c.rejectUnknown = false
	if got, err := c.GetMempoolStats(context.Background()); got != nil || !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("GetMempoolStats = %+v, %v; want ErrInvalidResponse", got, err)
	}
	// A member that folds onto no field is still skipped.
	if err := decodeStrict([]byte(`{"size":1,"ſizes":2}`), new(GetMempoolStatsResponse), false); err != nil {
		t.Errorf("unknown member not tolerated: %v", err)
	}
}

// TestDecodeErrorPrefixedOnce checks the package prefix appears once in a
// decode error.
func TestDecodeErrorPrefixedOnce(t *testing.T) {
	result := `{"connections":[{"connection_id":"7","peer_id":"p","address":"a","direction":"Sideways","age":{"secs":1,"nanos":0},"ping_latency":null,"user_agent":null}]}`
	_, err := serveResult(t, result).client().GetConnections(context.Background())
	const want = `validatornode: get_connections: invalid response: field connections[0].direction: invalid value: unknown connection direction "Sideways"`
	if err == nil || err.Error() != want {
		t.Errorf("error\n got %v\nwant %s", err, want)
	}
	if !errors.Is(err, ErrInvalidResponse) || !errors.Is(err, ErrInvalidValue) {
		t.Errorf("error %v does not wrap ErrInvalidResponse and ErrInvalidValue", err)
	}
	// A custom decoder's error, a shape error, a range error, a
	// consistency error.
	for _, tt := range []struct {
		method, result, want string
		into                 any
	}{
		{MethodGetShardKey, `{"shard_key":"abcd"}`, `validatornode: get_shard_key: invalid response: invalid value: substate address must be 80 hex digits, got 4 characters`, new(GetShardKeyResponse)},
		{MethodGetShardKey, `{"shard_key":5}`, `validatornode: get_shard_key: invalid response: invalid value: substate address is not a JSON string`, new(GetShardKeyResponse)},
		{MethodGetMempoolStats, `{}`, `validatornode: get_mempool_stats: invalid response: field size is missing`, new(GetMempoolStatsResponse)},
		{MethodGetMempoolStats, `{"size":-1}`, `validatornode: get_mempool_stats: invalid response: field size: number out of range for uint64`, new(GetMempoolStatsResponse)},
		{MethodGetEpochManagerStats, epochStatsJSON("true", "null"), `validatornode: get_epoch_manager_stats: invalid response: invalid value: is_valid disagrees with committee_info`, new(GetEpochManagerStatsResponse)},
	} {
		err := serveResult(t, tt.result).client().Call(context.Background(), tt.method, nil, tt.into)
		if err == nil || err.Error() != tt.want {
			t.Errorf("result %s: error\n got %v\nwant %s", tt.result, err, tt.want)
		}
	}
	// Parse errors of the value types keep the prefix.
	if _, err := ParsePublicKey("ab"); err == nil || !strings.HasPrefix(err.Error(), "validatornode: invalid value: ") {
		t.Errorf("ParsePublicKey error %v", err)
	}
}

// TestListBlocksNoLeaf checks list_blocks without from_id sends null, and a
// node with no leaf block for its epoch answers CodeNotFound, which reaches
// the caller as an error, not as an empty page.
func TestListBlocksNoLeaf(t *testing.T) {
	node := serveError(t, CodeNotFound, "No leaf block for epoch 10990")
	got, err := node.client().ListBlocks(context.Background(), ListBlocksRequest{Limit: 5})
	if got != nil || !IsNotFound(err) {
		t.Errorf("ListBlocks = %v, %v; want CodeNotFound", got, err)
	}
	if p := string(node.last().Request.Params); p != `{"from_id":null,"limit":5}` {
		t.Errorf("params %s", p)
	}
}

// TestWebUIFallback checks the answer a validator node gives on a wrong URL
// path (its web UI: HTTP 200, HTML) is an *jsonrpc.HTTPError with status
// 200, not "not found", and leaves a submission ambiguous.
func TestWebUIFallback(t *testing.T) {
	html := []byte("<!doctype html><html><head><title>Validator Node</title></head><body></body></html>")
	node := newFakeNode(t, func(rpcRequest) answer { return answer{status: http.StatusOK, body: html} })
	c := node.client()
	_, err := c.GetIdentity(context.Background())
	if status, ok := httpStatus(err); !ok || status != http.StatusOK || IsNotFound(err) || IsHostRefused(err) {
		t.Errorf("GetIdentity: %v", err)
	}
	err = c.Call(context.Background(), MethodSubmitTransaction, SubmitTransactionRequest{Transaction: json.RawMessage(`{"V1":{}}`)}, new(SubmitTransactionResponse))
	if !IsAmbiguousSubmit(err) {
		t.Errorf("submit: %v, want ambiguous", err)
	}
}
