package indexer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// streamServer serves body with contentType and records the request.
func streamServer(t *testing.T, status int, contentType string, body string, opts ...Option) (*Client, *seenRequest) {
	t.Helper()
	seen := &seenRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*seen = seenRequest{
			method: r.Method, path: r.URL.Path, rawPath: r.URL.EscapedPath(), query: r.URL.RawQuery,
			contentType: r.Header.Get("Content-Type"), accept: r.Header.Get("Accept"), body: b,
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c, seen
}

func collectEvents(c *Client) ([]IndexerEvent, error) {
	var got []IndexerEvent
	err := c.SubscribeEvents(context.Background(), func(e IndexerEvent) error {
		got = append(got, e)
		return nil
	})
	return got, err
}

func TestSubscribeEvents(t *testing.T) {
	body := string(fixture(t, "events.sse"))
	for name, variant := range map[string]string{
		"lf":   body,
		"crlf": strings.ReplaceAll(body, "\n", "\r\n"),
		"cr":   strings.ReplaceAll(body, "\n", "\r"),
		"bom":  "\xEF\xBB\xBF" + body,
	} {
		t.Run(name, func(t *testing.T) {
			c, seen := streamServer(t, 200, "text/event-stream; charset=utf-8", variant)
			got, err := collectEvents(c)
			if !errors.Is(err, ErrStreamEnded) {
				t.Errorf("end: %v", err)
			}
			if seen.method != "GET" || seen.path != "/events" || seen.accept != "text/event-stream" {
				t.Errorf("request %+v", seen)
			}
			if len(got) != 3 {
				t.Fatalf("got %d events: %+v", len(got), got)
			}
			if got[0].Name != "NewEpoch" || got[0].NewEpoch == nil || got[0].NewEpoch.Epoch != 1093 || got[0].TransactionFinalized != nil {
				t.Errorf("event 0 = %+v", got[0])
			}
			tf := got[1].TransactionFinalized
			if got[1].Name != "TransactionFinalized" || tf == nil || tf.Outcome != OutcomeFeeIntentCommit || tf.TransactionID.String() != hexTx {
				t.Errorf("event 1 = %+v", got[1])
			}
			if got[2].Name != "SomethingNew" || got[2].NewEpoch != nil || got[2].TransactionFinalized != nil ||
				string(got[2].Data) != "{\"x\":1}\n{\"y\":2}" {
				t.Errorf("event 2 = %+v (%q)", got[2], got[2].Data)
			}
		})
	}
}

func TestSubscribeEventsFailures(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		body        string
		check       func(error) bool
	}{
		{"bad data", 200, "text/event-stream", "event: NewEpoch\ndata: {\"epoch\":\"1\"}\n\n", func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"null epoch", 200, "text/event-stream", "event: NewEpoch\ndata: {\"epoch\":null}\n\n", func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"unknown outcome", 200, "text/event-stream", "event: TransactionFinalized\ndata: {\"transaction_id\":\"" + hexTx + "\",\"outcome\":\"Maybe\"}\n\n", func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"wrong content type", 200, "application/json", `{"epoch":1}`, func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"rate limited", 429, "application/json", `{"error":"Too many concurrent SSE connections. Please try again later."}`, func(e error) bool {
			_, ok := IsRateLimited(e)
			return ok
		}},
		{"line too long", 200, "text/event-stream", "data: " + strings.Repeat("a", MaxStreamLineBytes+1) + "\n\n", func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"data too long", 200, "text/event-stream", strings.Repeat("data: "+strings.Repeat("a", 1<<16)+"\n", 17) + "\n", func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"cut inside a line", 200, "text/event-stream", "event: NewEpoch\ndata: {\"epo", func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		// An event cut off by the end of the stream is dropped, as the spec says.
		{"cut before dispatch", 200, "text/event-stream", "event: NewEpoch\ndata: {\"epoch\":1}\n", func(e error) bool { return errors.Is(e, ErrStreamEnded) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := streamServer(t, tc.status, tc.contentType, tc.body)
			got, err := collectEvents(c)
			if !tc.check(err) {
				t.Errorf("err = %v", err)
			}
			if len(got) != 0 {
				t.Errorf("delivered %+v", got)
			}
			if err != nil && !strings.HasPrefix(err.Error(), "indexer: ") {
				t.Errorf("error text %q", err)
			}
		})
	}
}

func TestSubscribeEventsCallbackError(t *testing.T) {
	c, _ := streamServer(t, 200, "text/event-stream", string(fixture(t, "events.sse")))
	stop := errors.New("stop")
	n := 0
	err := c.SubscribeEvents(context.Background(), func(IndexerEvent) error { n++; return stop })
	if err != stop || n != 1 {
		t.Errorf("err = %v after %d events", err, n)
	}
}

func TestEventStreamIdle(t *testing.T) {
	for _, headers := range []bool{true, false} {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if headers {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, ":\n\nevent: NewEpoch\ndata: {\"epoch\":1}\n\n")
				w.(http.Flusher).Flush()
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		c, _ := New(srv.URL, WithStreamIdleTimeout(100*time.Millisecond))
		start := time.Now()
		got, err := collectEvents(c)
		if !errors.Is(err, ErrStreamIdle) || time.Since(start) > 5*time.Second {
			t.Errorf("headers=%v: err = %v after %v", headers, err, time.Since(start))
		}
		if headers && len(got) != 1 {
			t.Errorf("headers=%v: %d events", headers, len(got))
		}
		close(release)
		srv.Close()
	}
}

func TestEventStreamContextCancel(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	c, _ := New(srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := c.SubscribeEvents(ctx, func(IndexerEvent) error { return nil })
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrStreamEnded) {
		t.Errorf("err = %v", err)
	}
}

func TestStreamTransactionEvents(t *testing.T) {
	c, seen := streamServer(t, 200, "text/event-stream", string(fixture(t, "transaction_events.sse")))
	resAddr, _ := ootle.ParseResourceAddress("resource_" + hexResource)
	var got []TransactionEventMessage
	err := c.StreamTransactionEvents(context.Background(), StreamTransactionEventsRequest{
		Topic: ptr("std.vault.withdraw"), ResourceAddress: &resAddr, AfterID: ptr(int64(811)),
	}, func(m TransactionEventMessage) error {
		got = append(got, m)
		return nil
	})
	if !errors.Is(err, ErrStreamEnded) {
		t.Errorf("end: %v", err)
	}
	if want := "after_id=811&resource_address=resource_" + hexResource + "&topic=std.vault.withdraw"; seen.path != "/transactions/events/stream" || seen.query != want {
		t.Errorf("request %s?%s", seen.path, seen.query)
	}
	if len(got) != 2 || got[0].ID != 812 || got[0].Topic != "std.vault.withdraw" || got[0].TransactionID.String() != hexTx ||
		!bytes.Equal(got[0].Event, []byte("\xa2dbodyfvalue")) || got[1].ID != 813 || !bytes.Equal(got[1].Event, []byte{0x82, 1, 2}) {
		t.Errorf("got %+v", got)
	}
}

func TestStreamTransactionEventsFailures(t *testing.T) {
	ev := func(id string, data string) string {
		s := "event: std.vault.withdraw\n"
		if id != "" {
			s += "id: " + id + "\n"
		}
		return s + "data: " + data + "\n\n"
	}
	good := `{"transaction_id":"` + hexTx + `","event":"ggEC"}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
		check  func(error) bool
	}{
		{"no id", 200, ev("", good), func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"id not an integer", 200, ev("abc", good), func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"id with nul ignored", 200, ev("1\x002", good), func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"bad base64", 200, ev("1", `{"transaction_id":"`+hexTx+`","event":"ggEC\n"}`), func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"unpadded base64", 200, ev("1", `{"transaction_id":"`+hexTx+`","event":"ggE"}`), func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"missing event", 200, ev("1", `{"transaction_id":"`+hexTx+`"}`), func(e error) bool { return errors.Is(e, ErrInvalidResponse) }},
		{"pruned cursor", 410, `{"error":"Events after id 5 have aged past this indexer's event retention window"}`, IsGone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := streamServer(t, tc.status, "text/event-stream", tc.body)
			if tc.status != 200 {
				c, _ = streamServer(t, tc.status, "application/json", tc.body)
			}
			n := 0
			err := c.StreamTransactionEvents(context.Background(), StreamTransactionEventsRequest{AfterID: ptr(int64(5))}, func(TransactionEventMessage) error { n++; return nil })
			if !tc.check(err) || n != 0 {
				t.Errorf("err = %v, %d delivered", err, n)
			}
		})
	}
}

// TestStreamTransactionEventsIDOrder checks that an event id that is not
// above the previous one (or above AfterID) fails the stream instead of being
// delivered.
func TestStreamTransactionEventsIDOrder(t *testing.T) {
	ev := func(id string) string {
		return "event: std.vault.withdraw\nid: " + id + "\ndata: {\"transaction_id\":\"" + hexTx + "\",\"event\":\"ggEC\"}\n\n"
	}
	for _, tc := range []struct {
		name    string
		afterID *int64
		ids     []string
		want    []int64 // delivered before the stream fails
		invalid bool    // ErrInvalidResponse, else ErrStreamEnded
	}{
		{"increasing", ptr(int64(5)), []string{"6", "9", "10"}, []int64{6, 9, 10}, false},
		{"increasing, live only", nil, []string{"-1", "0", "7"}, []int64{-1, 0, 7}, false},
		{"repeated", ptr(int64(5)), []string{"7", "7", "8"}, []int64{7}, true},
		{"decreasing", ptr(int64(5)), []string{"7", "8", "6"}, []int64{7, 8}, true},
		{"repeated, live only", nil, []string{"7", "7"}, []int64{7}, true},
		{"decreasing, live only", nil, []string{"7", "3"}, []int64{7}, true},
		{"equal to AfterID", ptr(int64(5)), []string{"5"}, nil, true},
		{"below AfterID", ptr(int64(5)), []string{"3", "6"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body strings.Builder
			for _, id := range tc.ids {
				body.WriteString(ev(id))
			}
			c, _ := streamServer(t, 200, "text/event-stream", body.String())
			var got []int64
			err := c.StreamTransactionEvents(context.Background(), StreamTransactionEventsRequest{AfterID: tc.afterID}, func(m TransactionEventMessage) error {
				got = append(got, m.ID)
				return nil
			})
			if tc.invalid != errors.Is(err, ErrInvalidResponse) || tc.invalid == errors.Is(err, ErrStreamEnded) {
				t.Errorf("err = %v", err)
			}
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Errorf("delivered %v, want %v", got, tc.want)
			}
		})
	}
}

func utxoRequest(shards ...uint32) GetUtxoUpdatesRequest {
	resAddr, _ := ootle.ParseResourceAddress("resource_" + hexResource)
	req := GetUtxoUpdatesRequest{FromEpoch: 1000, ResourceAddress: resAddr, PerShardLimit: 100}
	for _, s := range shards {
		req.ShardStateVersions = append(req.ShardStateVersions, ShardStateVersion{Shard: s, StateVersion: 10})
	}
	return req
}

func TestStreamUTXOUpdates(t *testing.T) {
	body := fixture(t, "utxo_stream.ndjson")
	c, seen := streamServer(t, 200, "application/x-ndjson", string(body))
	var got []UtxoUpdatePayload
	err := c.StreamUTXOUpdates(context.Background(), utxoRequest(5, 9, 12, 40), func(f UtxoUpdatePayload) error {
		got = append(got, f)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantBody := `{"from_epoch":1000,"shard_state_versions":[[5,10],[9,10],[12,10],[40,10]],"resource_address":"resource_` + hexResource + `","per_shard_limit":100}`
	if seen.method != "POST" || seen.path != "/utxos/stream" || seen.accept != "application/x-ndjson" || !sameJSON(t, seen.body, []byte(wantBody)) {
		t.Errorf("request %s %s accept %q body %s", seen.method, seen.path, seen.accept, seen.body)
	}
	if len(got) != 5 {
		t.Fatalf("%d frames", len(got))
	}
	nonce, _ := ParsePublicKey(hexKey2)
	spent, _ := ParseUTXOID(hexUTXO)
	burnt, _ := ParseUTXOID(hexKey)
	if u := got[0].Update.Unspent; got[0].Sos.Shard != 5 || u == nil || u.Tag != 305419896 || u.PublicNonce != nonce {
		t.Errorf("frame 0 = %+v", got[0])
	}
	if s := got[1].Update.Spent; s == nil || s.ID != spent || s.Version != 3 {
		t.Errorf("frame 1 = %+v", got[1])
	}
	if b := got[2].Update.Burnt; b == nil || b.ID != burnt || b.Version != 7 || got[2].Eos.MaxStateVersion != 1530 {
		t.Errorf("frame 2 = %+v", got[2])
	}
	if got[4].Sos == nil || !got[4].Sos.SpendsIncomplete || got[4].Update != nil {
		t.Errorf("frame 4 = %+v", got[4])
	}
	// Round trip: re-encoding gives the fixture's frames.
	lines := strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
	for i, f := range got {
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		if !sameJSON(t, b, []byte(lines[i])) {
			t.Errorf("frame %d re-encoded\n%s\nwant\n%s", i, b, lines[i])
		}
	}
	// spends_incomplete is #[serde(default)]: an older indexer omits it.
	old := `{"sos":{"shard":5,"max_state_version":1,"num_updates":0,"has_more":false},"update":null,"eos":{"max_state_version":1}}` + "\n"
	c, _ = streamServer(t, 200, "application/x-ndjson", old)
	if err := c.StreamUTXOUpdates(context.Background(), utxoRequest(5), func(UtxoUpdatePayload) error { return nil }); err != nil {
		t.Errorf("without spends_incomplete: %v", err)
	}
	// An empty stream: no shard had anything new.
	c, _ = streamServer(t, 200, "application/x-ndjson", "")
	if err := c.StreamUTXOUpdates(context.Background(), utxoRequest(5), func(UtxoUpdatePayload) error { return nil }); err != nil {
		t.Errorf("empty stream: %v", err)
	}
}

func TestStreamUTXOUpdatesInvalid(t *testing.T) {
	nonce := "[" + strings.TrimSuffix(strings.Repeat("1,", 32), ",") + "]"
	unspent := `{"Unspent":{"tag":1,"public_nonce":` + nonce + `}}`
	sos := func(shard, version, n int) string {
		return `{"shard":` + itoa(shard) + `,"max_state_version":` + itoa(version) + `,"num_updates":` + itoa(n) + `,"has_more":false,"spends_incomplete":false}`
	}
	frame := func(s, u, e string) string {
		return `{"sos":` + s + `,"update":` + u + `,"eos":` + e + "}\n"
	}
	eos := func(version int) string { return `{"max_state_version":` + itoa(version) + `}` }
	for _, tc := range []struct {
		name string
		body string
		ct   string
		want int // frames delivered before the failure
	}{
		{"empty frame", frame("null", "null", "null"), "", 0},
		{"update outside a shard", frame("null", unspent, "null"), "", 0},
		{"shard not requested", frame(sos(6, 1, 1), unspent, eos(1)), "", 0},
		{"shard twice", frame(sos(5, 1, 1), unspent, eos(1)) + frame(sos(5, 1, 1), unspent, eos(1)), "", 1},
		{"nested shard", frame(sos(5, 1, 2), unspent, "null") + frame(sos(9, 1, 1), unspent, eos(1)), "", 1},
		{"too many updates", frame(sos(5, 1, 1), unspent, "null") + frame("null", unspent, eos(1)), "", 1},
		{"too few updates", frame(sos(5, 1, 2), unspent, eos(1)), "", 0},
		{"eos version mismatch", frame(sos(5, 1, 1), unspent, eos(2)), "", 0},
		{"ends inside a shard", frame(sos(5, 1, 2), unspent, "null"), "", 1},
		{"cut inside a frame", frame(sos(5, 1, 1), unspent, eos(1))[:40], "", 0},
		{"two variants", frame(sos(5, 1, 1), `{"Unspent":{"tag":1,"public_nonce":`+nonce+`},"Burnt":{"id":`+nonce+`,"version":1}}`, eos(1)), "", 0},
		{"unknown variant", frame(sos(5, 1, 1), `{"Frozen":{}}`, eos(1)), "", 0},
		{"short nonce", frame(sos(5, 1, 1), `{"Unspent":{"tag":1,"public_nonce":[1,2,3]}}`, eos(1)), "", 0},
		{"byte out of range", frame(sos(5, 1, 1), `{"Unspent":{"tag":1,"public_nonce":[256`+strings.Repeat(",1", 31)+`]}}`, eos(1)), "", 0},
		{"nonce as hex", frame(sos(5, 1, 1), `{"Unspent":{"tag":1,"public_nonce":"`+hexKey+`"}}`, eos(1)), "", 0},
		{"protobuf content type", frame(sos(5, 1, 1), unspent, eos(1)), "application/octet-stream", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ct := tc.ct
			if ct == "" {
				ct = "application/x-ndjson"
			}
			c, _ := streamServer(t, 200, ct, tc.body)
			n := 0
			err := c.StreamUTXOUpdates(context.Background(), utxoRequest(5, 9), func(UtxoUpdatePayload) error { n++; return nil })
			if !errors.Is(err, ErrInvalidResponse) || n != tc.want {
				t.Errorf("err = %v after %d frames (want %d)", err, n, tc.want)
			}
		})
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestStreamUTXOUpdatesLocalValidation(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	c, _ := New(srv.URL)
	zero := utxoRequest(5)
	zero.PerShardLimit = 0
	big := utxoRequest(5)
	big.PerShardLimit = 1001
	many := utxoRequest()
	for i := 0; i < 257; i++ {
		many.ShardStateVersions = append(many.ShardStateVersions, ShardStateVersion{Shard: uint32(i%256 + 1)})
	}
	noResource := utxoRequest(5)
	noResource.ResourceAddress = ootle.ResourceAddress{}
	for name, req := range map[string]GetUtxoUpdatesRequest{
		"limit 0": zero, "limit 1001": big, "shard 0": utxoRequest(0), "shard 257": utxoRequest(257),
		"duplicate": utxoRequest(5, 5), "too many": many, "zero resource": noResource,
	} {
		err := c.StreamUTXOUpdates(context.Background(), req, func(UtxoUpdatePayload) error { return nil })
		if !errors.Is(err, ErrInvalidRequest) || !errors.Is(err, ErrNotSent) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if hits != 0 {
		t.Errorf("%d requests sent", hits)
	}
}

func TestStreamUTXOUpdatesErrors(t *testing.T) {
	c, _ := streamServer(t, 400, "text/plain; charset=utf-8", "Invalid request: per_shard_limit must be between 1 and 1000")
	err := c.StreamUTXOUpdates(context.Background(), utxoRequest(5), func(UtxoUpdatePayload) error { return nil })
	var se *StatusError
	if !errors.As(err, &se) || se.StatusCode != 400 {
		t.Errorf("err = %v", err)
	}
	c, _ = streamServer(t, 200, "application/x-ndjson", string(fixture(t, "utxo_stream.ndjson")))
	stop := errors.New("stop")
	if err := c.StreamUTXOUpdates(context.Background(), utxoRequest(5, 9, 12), func(UtxoUpdatePayload) error { return stop }); err != stop {
		t.Errorf("callback error: %v", err)
	}
	c, _ = streamServer(t, 200, "application/x-ndjson", strings.Repeat("x", MaxStreamLineBytes+1)+"\n")
	if err := c.StreamUTXOUpdates(context.Background(), utxoRequest(5), func(UtxoUpdatePayload) error { return nil }); !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("long line: %v", err)
	}
}

func TestSSEReader(t *testing.T) {
	in := "data\n\n" + // a field with no colon: empty data
		"data:x\n\n" + // no space after the colon
		"data:  two spaces\n\n" + // only one space is dropped
		"id: 7\nevent: e\n\n" + // no data: not dispatched, but the id is kept
		"data: after\n\n" +
		"retry: 100\nunknown: z\ndata: last\n\n"
	r := newSSEReader(strings.NewReader(in))
	var got []sseEvent
	for {
		ev, err := r.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, *ev)
	}
	want := []sseEvent{
		{typ: "message", data: []byte{}},
		{typ: "message", data: []byte("x")},
		{typ: "message", data: []byte(" two spaces")},
		{typ: "message", data: []byte("after"), id: "7"},
		{typ: "message", data: []byte("last"), id: "7"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d events: %+v", len(got), got)
	}
	for i := range want {
		if got[i].typ != want[i].typ || string(got[i].data) != string(want[i].data) || got[i].id != want[i].id || got[i].ownID {
			t.Errorf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestSlowCallbackIsNotIdle: the idle timeout measures the indexer's
// silence, not the caller's callback. A callback slower than the timeout on a
// healthy stream (an event every 20 ms) must not end it with ErrStreamIdle.
func TestSlowCallbackIsNotIdle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 1; ; i++ {
			var ev string
			if r.URL.Path == "/events" {
				ev = fmt.Sprintf("event: NewEpoch\ndata: {\"epoch\":%d}\n\n", i)
			} else {
				ev = fmt.Sprintf("event: std.vault.deposit\nid: %d\ndata: {\"transaction_id\":\"%s\",\"event\":\"ggEC\"}\n\n", i, hexTx)
			}
			if _, err := io.WriteString(w, ev); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-time.After(20 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	}))
	defer srv.Close()
	c, _ := New(srv.URL, WithStreamIdleTimeout(150*time.Millisecond))
	stop := errors.New("stop")
	slow := func(n int) error {
		if n == 2 {
			time.Sleep(400 * time.Millisecond)
		}
		if n == 5 {
			return stop
		}
		return nil
	}
	n := 0
	if err := c.SubscribeEvents(context.Background(), func(IndexerEvent) error { n++; return slow(n) }); err != stop {
		t.Errorf("SubscribeEvents: %v after %d events", err, n)
	}
	n = 0
	if err := c.StreamTransactionEvents(context.Background(), StreamTransactionEventsRequest{}, func(TransactionEventMessage) error { n++; return slow(n) }); err != stop {
		t.Errorf("StreamTransactionEvents: %v after %d events", err, n)
	}
}
