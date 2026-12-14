package indexer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// MaxStreamLineBytes is the longest line the client reads from a stream (an
// SSE line, an SSE event's data, or an NDJSON frame): upstream's SSE
// MAX_LINE_LEN (1 MiB). A longer one fails the stream.
const MaxStreamLineBytes = 1 << 20

var (
	errLineTooLong    = fmt.Errorf("%w: stream line longer than %d bytes", ErrInvalidResponse, MaxStreamLineBytes)
	errUnterminated   = fmt.Errorf("%w: stream ended inside a line", ErrInvalidResponse)
	utf8BOM           = []byte{0xEF, 0xBB, 0xBF}
	ndjsonMediaType   = "application/x-ndjson"
	eventStreamMedia  = "text/event-stream"
	newEpochEventName = "NewEpoch"
	txFinalizedName   = "TransactionFinalized"
)

// checkMediaType fails unless the response's Content-Type is want.
func checkMediaType(resp *http.Response, want string) error {
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mt != want {
		return fmt.Errorf("%w: Content-Type is not %s", ErrInvalidResponse, want)
	}
	return nil
}

// lineReader splits a stream into lines ending in LF, CRLF or (with cr) a
// lone CR, refusing a line longer than max and a last line without an end.
type lineReader struct {
	br     *bufio.Reader
	max    int
	cr     bool
	skipLF bool
}

func (lr *lineReader) next() ([]byte, error) {
	var line []byte
	for {
		b, err := lr.br.ReadByte()
		if err != nil {
			if err == io.EOF && len(line) > 0 {
				return nil, errUnterminated
			}
			return nil, err
		}
		if lr.skipLF {
			lr.skipLF = false
			if b == '\n' {
				continue
			}
		}
		switch {
		case b == '\n':
			return line, nil
		case b == '\r' && lr.cr:
			lr.skipLF = true
			return line, nil
		}
		if len(line) >= lr.max {
			return nil, errLineTooLong
		}
		line = append(line, b)
	}
}

// sseEvent is one dispatched server-sent event.
type sseEvent struct {
	typ   string
	data  []byte
	id    string // the last event id, as the spec keeps it across events
	ownID bool   // the event carried its own id field
}

// sseReader parses text/event-stream per the WHATWG HTML specification:
// events end at a blank line, ":" lines are comments, one space after the
// colon is dropped, and an event cut off by the end of the stream is not
// dispatched.
type sseReader struct {
	lines   lineReader
	started bool
	lastID  string
}

func newSSEReader(r io.Reader) *sseReader {
	return &sseReader{lines: lineReader{br: bufio.NewReader(r), max: MaxStreamLineBytes, cr: true}}
}

func (r *sseReader) next() (*sseEvent, error) {
	var (
		typ     string
		data    []byte
		hasData bool
		ownID   bool
	)
	for {
		line, err := r.lines.next()
		if err != nil {
			return nil, err
		}
		if !r.started {
			r.started = true
			line = bytes.TrimPrefix(line, utf8BOM)
		}
		if len(line) == 0 {
			if !hasData {
				typ, ownID = "", false
				continue
			}
			if typ == "" {
				typ = "message"
			}
			return &sseEvent{typ: typ, data: data, id: r.lastID, ownID: ownID}, nil
		}
		if line[0] == ':' {
			continue
		}
		field, value := line, []byte(nil)
		if i := bytes.IndexByte(line, ':'); i >= 0 {
			field, value = line[:i], line[i+1:]
			if len(value) > 0 && value[0] == ' ' {
				value = value[1:]
			}
		}
		switch string(field) {
		case "event":
			typ = string(value)
		case "data":
			if hasData {
				data = append(data, '\n')
			}
			data = append(data, value...)
			hasData = true
			if len(data) > MaxStreamLineBytes {
				return nil, errLineTooLong
			}
		case "id":
			if bytes.IndexByte(value, 0) < 0 {
				r.lastID = string(value)
				ownID = true
			}
		}
	}
}

// idleWatch cancels a stream that receives nothing for d while the client
// waits for it. The time the caller's callback takes does not count: the
// stream is not read then.
type idleWatch struct {
	r     io.Reader
	d     time.Duration
	timer *time.Timer
	fired atomic.Bool
}

func (w *idleWatch) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if n > 0 {
		w.timer.Reset(w.d)
	}
	return n, err
}

// pause stops the idle timer while the caller's callback runs.
func (w *idleWatch) pause() { w.timer.Stop() }

// resume restarts the idle timer, with a full d, once the callback returns.
// A timer that already fired has cancelled the stream, which stays so.
func (w *idleWatch) resume() {
	if !w.fired.Load() {
		w.timer.Reset(w.d)
	}
}

// eventStream is an open SSE route.
type eventStream struct {
	*sseReader
	watch *idleWatch
	close func() error
}

// deliver calls fn with the idle timer paused.
func deliver[T any](es *eventStream, fn func(T) error, v T) error {
	es.watch.pause()
	defer es.watch.resume()
	return fn(v)
}

// openEventStream opens an SSE route and returns its parser.
func (c *Client) openEventStream(ctx context.Context, op, path string, query map[string][]string) (*eventStream, error) {
	ctx, cancel := context.WithCancel(ctx)
	// The idle timer runs from the start, so that a server that never sends
	// its headers is caught too.
	w := &idleWatch{d: c.streamIdle}
	w.timer = time.AfterFunc(c.streamIdle, func() {
		w.fired.Store(true)
		cancel()
	})
	resp, err := c.send(ctx, request{op: op, method: http.MethodGet, path: path, query: query, accept: eventStreamMedia, stream: true})
	if err != nil {
		w.timer.Stop()
		cancel()
		if w.fired.Load() {
			return nil, opErrorf(op, "%w", ErrStreamIdle)
		}
		return nil, err
	}
	if err := checkMediaType(resp.Response, eventStreamMedia); err != nil {
		w.timer.Stop()
		resp.Close()
		cancel()
		return nil, opErrorf(op, "%w", err)
	}
	w.r = resp.Body
	closeFn := func() error {
		w.timer.Stop()
		resp.Close()
		cancel()
		if w.fired.Load() {
			return ErrStreamIdle
		}
		return nil
	}
	return &eventStream{sseReader: newSSEReader(w), watch: w, close: closeFn}, nil
}

// streamError classifies the end of an event stream.
func (c *Client) streamError(ctx context.Context, op string, err error, idle error) error {
	switch {
	case idle != nil:
		return opErrorf(op, "%w", idle)
	case ctx.Err() != nil:
		return opErrorf(op, "%w", ctx.Err())
	case errors.Is(err, io.EOF):
		return opErrorf(op, "%w", ErrStreamEnded)
	}
	return opErrorf(op, "%w", c.transportError(err))
}

// IndexerEvent is an event of GET /events. Name is the SSE event name; for
// the known names exactly the matching field is set, decoded strictly. An
// event of another name has only Name and Data.
//
// Upstream: clients/tari_indexer_client/src/event.rs#IndexerEvent
type IndexerEvent struct {
	Name                 string
	NewEpoch             *NewEpochEvent
	TransactionFinalized *TransactionFinalizedEvent
	// Data is the event's data as received.
	Data []byte
}

// SubscribeEvents streams GET /events, calling fn for every event in order
// until fn returns an error, ctx ends, or the stream fails.
//
// It always returns an error: fn's own error (returned as is), ctx's error,
// one wrapping ErrStreamEnded when the indexer ends the stream (it drops a
// subscriber that falls behind, so events may have been missed), one wrapping
// ErrStreamIdle, or another failure. An event whose data does not match its
// name's type fails the stream with ErrInvalidResponse.
func (c *Client) SubscribeEvents(ctx context.Context, fn func(IndexerEvent) error) error {
	const op = "GET /events"
	sse, err := c.openEventStream(ctx, op, "/events", nil)
	if err != nil {
		return err
	}
	closeFn := sse.close
	for {
		ev, err := sse.next()
		if err != nil {
			return c.streamError(ctx, op, err, closeFn())
		}
		out := IndexerEvent{Name: ev.typ, Data: ev.data}
		switch ev.typ {
		case newEpochEventName:
			var v NewEpochEvent
			err = decodeStrict(ev.data, &v)
			out.NewEpoch = &v
		case txFinalizedName:
			var v TransactionFinalizedEvent
			err = decodeStrict(ev.data, &v)
			out.TransactionFinalized = &v
		}
		if err != nil {
			_ = closeFn()
			return opErrorf(op, "%w: %s event: %w", ErrInvalidResponse, ev.typ, err)
		}
		if err := deliver(sse, fn, out); err != nil {
			_ = closeFn()
			return err
		}
	}
}

// TransactionEventMessage is an event of GET /transactions/events/stream.
type TransactionEventMessage struct {
	// ID is the event's id; resume after it with
	// StreamTransactionEventsRequest.AfterID.
	ID int64
	// Topic is the event's topic, its SSE event name (e.g.
	// "std.vault.withdraw").
	Topic string
	StreamedTransactionEvent
}

// StreamTransactionEvents streams GET /transactions/events/stream, calling fn
// for every event in order until fn returns an error, ctx ends, or the
// stream fails. It returns the same kinds of error as SubscribeEvents. A
// stream whose catch-up reaches pruned events ends (ErrStreamEnded), and
// reconnecting with that cursor is refused with 410 (IsGone). Every event
// must carry an integer id and valid data, and its id must be greater than
// the one before it and than req.AfterID (upstream's ids are strictly
// increasing), or the stream fails with ErrInvalidResponse. A repeated or
// decreasing id is never delivered, so a cursor kept from the IDs received
// never moves backwards.
//
// The stream is not gap-free, and a gap is not reported. Without
// req.AfterID it is live only, and events the indexer drops for a
// subscriber that falls behind are skipped silently. With AfterID the
// replay of stored events is capped at 20 pages (10,000 events), after
// which the stream switches to live events and the stored events in
// between are never sent (upstream
// rest_api/handlers/transaction_events.rs). Always pass AfterID (the last
// ID received), treat the stream as a hint, and reconcile anything that
// matters (a payment, say) with QueryTransactionEvents, the transaction
// receipts or GetTransactionResult.
func (c *Client) StreamTransactionEvents(ctx context.Context, req StreamTransactionEventsRequest, fn func(TransactionEventMessage) error) error {
	const op = "GET /transactions/events/stream"
	q, err := queryOf(req)
	if err != nil {
		return invalidRequest(op, "%v", err)
	}
	sse, err := c.openEventStream(ctx, op, "/transactions/events/stream", q)
	if err != nil {
		return err
	}
	closeFn := sse.close
	// The ids upstream sends are strictly increasing, and above AfterID.
	last, hasLast := int64(0), req.AfterID != nil
	if hasLast {
		last = *req.AfterID
	}
	for {
		ev, err := sse.next()
		if err != nil {
			return c.streamError(ctx, op, err, closeFn())
		}
		msg := TransactionEventMessage{Topic: ev.typ}
		if !ev.ownID {
			err = errors.New("event has no id")
		} else if msg.ID, err = strconv.ParseInt(ev.id, 10, 64); err != nil {
			err = errors.New("event id is not an integer")
		} else if hasLast && msg.ID <= last {
			err = fmt.Errorf("event id %d not after %d", msg.ID, last)
		} else {
			last, hasLast = msg.ID, true
			err = decodeStrict(ev.data, &msg.StreamedTransactionEvent)
		}
		if err != nil {
			_ = closeFn()
			return opErrorf(op, "%w: %w", ErrInvalidResponse, err)
		}
		if err := deliver(sse, fn, msg); err != nil {
			_ = closeFn()
			return err
		}
	}
}

// UtxoUpdatePayload is one frame of POST /utxos/stream. A shard's frames run
// from the one carrying its Sos (which also carries its first update) to the
// one carrying its Eos (which also carries its last update); a frame may hold
// all three.
//
// Upstream: clients/tari_indexer_client/src/protobuf.rs#UtxoUpdatePayload
type UtxoUpdatePayload struct {
	Sos    *StartOfShard     `json:"sos"`
	Update *WalletUtxoUpdate `json:"update"`
	Eos    *EndOfShard       `json:"eos"`
}

// StartOfShard opens a shard's updates.
//
// Upstream: clients/tari_indexer_client/src/protobuf.rs#StartOfShard
type StartOfShard struct {
	Shard uint32 `json:"shard"`
	// MaxStateVersion is the version this read reached: the shard's next
	// resume cursor once its EndOfShard arrives.
	MaxStateVersion uint64 `json:"max_state_version"`
	// NumUpdates is how many updates follow (including the one in this
	// frame).
	NumUpdates uint32 `json:"num_updates"`
	// HasMore means more updates are past MaxStateVersion: ask again from it.
	HasMore bool `json:"has_more"`
	// SpendsIncomplete means this indexer may lack the tombstones of outputs
	// spent in the shard between the request's cursor and its tombstone
	// horizon (UtxoTombstoneHorizons in GetInfo), so a held output that is
	// not reported spent may still be spent. It is set only when the
	// request includes spends. Rescanning from cursor 0 does not help: a
	// full scan misses those spends just the same. Before storing the
	// shard's cursor, check every output held in the shard (for example
	// with FetchUTXOs and UnspentAt). A pass that reaches the end of the
	// shard reports at least the horizon as its MaxStateVersion, so
	// resuming from it clears the flag.
	SpendsIncomplete bool `json:"spends_incomplete" serde:"default"`
}

// EndOfShard closes a shard's updates.
//
// Upstream: clients/tari_indexer_client/src/protobuf.rs#EndOfShard
type EndOfShard struct {
	MaxStateVersion uint64 `json:"max_state_version"`
}

// WalletUtxoUpdate is one UTXO update: exactly one field is set. JSON:
// {"Unspent":{...}}, {"Spent":{...}} or {"Burnt":{...}}.
//
// Upstream: clients/tari_indexer_client/src/protobuf.rs#WalletUtxoUpdate
type WalletUtxoUpdate struct {
	Unspent *UtxoUnspent
	Spent   *UtxoSpent
	Burnt   *UtxoBurnt
}

// UnmarshalJSON reads exactly one known variant; an unknown one is an error,
// so that a wallet never skips an update it does not understand.
func (u *WalletUtxoUpdate) UnmarshalJSON(data []byte) error {
	var v struct {
		Unspent *UtxoUnspent `json:"Unspent"`
		Spent   *UtxoSpent   `json:"Spent"`
		Burnt   *UtxoBurnt   `json:"Burnt"`
	}
	if err := decodeWith(data, &v, true); err != nil {
		return fmt.Errorf("utxo update: %w", err)
	}
	n := 0
	for _, set := range []bool{v.Unspent != nil, v.Spent != nil, v.Burnt != nil} {
		if set {
			n++
		}
	}
	if n != 1 {
		return errors.New("utxo update: want exactly one of Unspent, Spent and Burnt")
	}
	*u = WalletUtxoUpdate{Unspent: v.Unspent, Spent: v.Spent, Burnt: v.Burnt}
	return nil
}

// MarshalJSON writes upstream's form.
func (u WalletUtxoUpdate) MarshalJSON() ([]byte, error) {
	switch {
	case u.Unspent != nil && u.Spent == nil && u.Burnt == nil:
		return json.Marshal(map[string]*UtxoUnspent{"Unspent": u.Unspent})
	case u.Spent != nil && u.Unspent == nil && u.Burnt == nil:
		return json.Marshal(map[string]*UtxoSpent{"Spent": u.Spent})
	case u.Burnt != nil && u.Unspent == nil && u.Spent == nil:
		return json.Marshal(map[string]*UtxoBurnt{"Burnt": u.Burnt})
	}
	return nil, errors.New("indexer: cannot marshal a UTXO update that is not exactly one variant")
}

// byteSeq is a protobuf bytes field as serde_json writes it in the NDJSON
// stream: an array of numbers.
type byteSeq []byte

func (b *byteSeq) UnmarshalJSON(data []byte) error {
	var nums []uint16
	if err := decodeStrict(data, &nums); err != nil {
		return err
	}
	out := make([]byte, len(nums))
	for i, n := range nums {
		if n > 255 {
			return fmt.Errorf("byte %d is not 0 to 255", i)
		}
		out[i] = byte(n)
	}
	*b = out
	return nil
}

func (b byteSeq) MarshalJSON() ([]byte, error) {
	nums := make([]int, len(b))
	for i, v := range b {
		nums[i] = int(v)
	}
	return json.Marshal(nums)
}

func to32(b byteSeq, what string) ([32]byte, error) {
	var out [32]byte
	if len(b) != 32 {
		return out, fmt.Errorf("%s has %d bytes, want 32", what, len(b))
	}
	copy(out[:], b)
	return out, nil
}

// UtxoUnspent is a new unspent UTXO, identified by its tag and public nonce.
//
// Upstream: clients/tari_indexer_client/src/protobuf.rs#UtxoUnspent
type UtxoUnspent struct {
	Tag         uint32    `json:"tag"`
	PublicNonce PublicKey `json:"public_nonce"`
}

// UnmarshalJSON reads the NDJSON form (public_nonce as 32 numbers).
func (u *UtxoUnspent) UnmarshalJSON(data []byte) error {
	var v struct {
		Tag         uint32  `json:"tag"`
		PublicNonce byteSeq `json:"public_nonce"`
	}
	if err := decodeStrict(data, &v); err != nil {
		return fmt.Errorf("unspent: %w", err)
	}
	nonce, err := to32(v.PublicNonce, "public_nonce")
	if err != nil {
		return fmt.Errorf("unspent: %w", err)
	}
	*u = UtxoUnspent{Tag: v.Tag, PublicNonce: nonce}
	return nil
}

// MarshalJSON writes the NDJSON form.
func (u UtxoUnspent) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Tag         uint32  `json:"tag"`
		PublicNonce byteSeq `json:"public_nonce"`
	}{u.Tag, u.PublicNonce[:]})
}

// UtxoSpent is a spent UTXO.
//
// Upstream: clients/tari_indexer_client/src/protobuf.rs#UtxoSpent
type UtxoSpent struct {
	ID      UTXOID `json:"id"`
	Version uint64 `json:"version"`
}

// UtxoBurnt is a burnt UTXO.
//
// Upstream: clients/tari_indexer_client/src/protobuf.rs#UtxoBurnt
type UtxoBurnt struct {
	ID      UTXOID `json:"id"`
	Version uint64 `json:"version"`
}

type idVersion struct {
	ID      byteSeq `json:"id"`
	Version uint64  `json:"version"`
}

func decodeIDVersion(data []byte, what string) (UTXOID, uint64, error) {
	var v idVersion
	if err := decodeStrict(data, &v); err != nil {
		return UTXOID{}, 0, fmt.Errorf("%s: %w", what, err)
	}
	id, err := to32(v.ID, "id")
	if err != nil {
		return UTXOID{}, 0, fmt.Errorf("%s: %w", what, err)
	}
	return id, v.Version, nil
}

// UnmarshalJSON reads the NDJSON form (id as 32 numbers).
func (u *UtxoSpent) UnmarshalJSON(data []byte) error {
	id, version, err := decodeIDVersion(data, "spent")
	if err != nil {
		return err
	}
	*u = UtxoSpent{ID: id, Version: version}
	return nil
}

// MarshalJSON writes the NDJSON form.
func (u UtxoSpent) MarshalJSON() ([]byte, error) { return json.Marshal(idVersion{u.ID[:], u.Version}) }

// UnmarshalJSON reads the NDJSON form (id as 32 numbers).
func (u *UtxoBurnt) UnmarshalJSON(data []byte) error {
	id, version, err := decodeIDVersion(data, "burnt")
	if err != nil {
		return err
	}
	*u = UtxoBurnt{ID: id, Version: version}
	return nil
}

// MarshalJSON writes the NDJSON form.
func (u UtxoBurnt) MarshalJSON() ([]byte, error) { return json.Marshal(idVersion{u.ID[:], u.Version}) }

// utxoStreamChecker enforces the framing of POST /utxos/stream.
type utxoStreamChecker struct {
	requested map[uint32]bool
	done      map[uint32]bool
	open      *StartOfShard
	remaining uint32
}

func (s *utxoStreamChecker) frame(f *UtxoUpdatePayload) error {
	if f.Sos == nil && f.Update == nil && f.Eos == nil {
		return errors.New("empty frame")
	}
	if f.Sos != nil {
		if s.open != nil {
			return fmt.Errorf("start of shard %d inside shard %d", f.Sos.Shard, s.open.Shard)
		}
		if !s.requested[f.Sos.Shard] {
			return fmt.Errorf("start of shard %d, which was not requested", f.Sos.Shard)
		}
		if s.done[f.Sos.Shard] {
			return fmt.Errorf("shard %d started twice", f.Sos.Shard)
		}
		sos := *f.Sos
		s.open, s.remaining = &sos, sos.NumUpdates
		s.done[sos.Shard] = true
	}
	if s.open == nil {
		return errors.New("frame outside a shard")
	}
	if f.Update != nil {
		if s.remaining == 0 {
			return fmt.Errorf("shard %d: more updates than its num_updates (%d)", s.open.Shard, s.open.NumUpdates)
		}
		s.remaining--
	}
	if f.Eos != nil {
		if s.remaining != 0 {
			return fmt.Errorf("shard %d: end of shard with %d updates missing", s.open.Shard, s.remaining)
		}
		if f.Eos.MaxStateVersion != s.open.MaxStateVersion {
			return fmt.Errorf("shard %d: end of shard max_state_version %d, start said %d", s.open.Shard, f.Eos.MaxStateVersion, s.open.MaxStateVersion)
		}
		s.open = nil
	}
	return nil
}

// StreamUTXOUpdates calls POST /utxos/stream with the newline-delimited JSON
// framing and calls fn for every frame, in order, after checking it: every
// shard starts at most once, only if requested, carries exactly the
// num_updates its StartOfShard announced and ends with the same
// max_state_version. A shard with nothing new sends no frames at all.
//
// The request is checked locally first (PerShardLimit 1 to 1000, at most 256
// distinct shards from 1 to 256), as upstream does.
//
// Frames already passed to fn are valid, but a stream can fail later (it ends
// inside a shard, a frame is malformed, the connection drops): then the error
// wraps ErrInvalidResponse or is the transport's, and a caller must advance a
// shard's cursor only to the MaxStateVersion of an EndOfShard it received.
// The client's default timeout applies when ctx has no deadline.
func (c *Client) StreamUTXOUpdates(ctx context.Context, req GetUtxoUpdatesRequest, fn func(UtxoUpdatePayload) error) error {
	const op = "POST /utxos/stream"
	if req.ResourceAddress == (ootle.ResourceAddress{}) {
		return invalidRequest(op, "resource_address is not set")
	}
	if req.PerShardLimit == 0 || req.PerShardLimit > 1000 {
		return invalidRequest(op, "per_shard_limit must be 1 to 1000")
	}
	if len(req.ShardStateVersions) > MaxShard {
		return invalidRequest(op, "at most %d shards", MaxShard)
	}
	check := utxoStreamChecker{requested: map[uint32]bool{}, done: map[uint32]bool{}}
	for _, sv := range req.ShardStateVersions {
		if sv.Shard == 0 || sv.Shard > MaxShard {
			return invalidRequest(op, "shard %d is not 1 to %d", sv.Shard, MaxShard)
		}
		if check.requested[sv.Shard] {
			return invalidRequest(op, "duplicate shard %d", sv.Shard)
		}
		check.requested[sv.Shard] = true
	}
	resp, err := c.send(ctx, request{op: op, method: http.MethodPost, path: "/utxos/stream", body: req, accept: ndjsonMediaType})
	if err != nil {
		return err
	}
	defer resp.Close()
	if err := checkMediaType(resp.Response, ndjsonMediaType); err != nil {
		return opErrorf(op, "%w", err)
	}
	lines := lineReader{br: bufio.NewReader(resp.Body), max: MaxStreamLineBytes}
	for n := 0; ; n++ {
		line, err := lines.next()
		if err == io.EOF {
			if check.open != nil {
				return opErrorf(op, "%w: stream ended inside shard %d", ErrInvalidResponse, check.open.Shard)
			}
			return nil
		}
		if err != nil {
			return opErrorf(op, "%w", c.transportError(err))
		}
		var f UtxoUpdatePayload
		if err := decodeStrict(line, &f); err != nil {
			return opErrorf(op, "%w: frame %d: %w", ErrInvalidResponse, n, err)
		}
		if err := check.frame(&f); err != nil {
			return opErrorf(op, "%w: frame %d: %w", ErrInvalidResponse, n, err)
		}
		if err := fn(f); err != nil {
			return err
		}
	}
}
