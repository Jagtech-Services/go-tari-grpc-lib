package validatornode

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// Fixture values used by the golden fixtures (testdata/*.json) and the
// requests the tests expect. Keys, ids and addresses have upstream's
// encodings: 64 hex digits, and 80 for a SubstateAddress (a 32-byte object
// key followed by the big-endian u64 version).
const (
	pk1       = "10780fe1b4d31f8350e4b881dccd8f8210ce056050ac6dd8cca88ca16710b044"
	pk2       = "c480fe3a76f03dcdce8d7c85ac7d0001ec97b667260172709b23818c8707e503"
	feeKey    = "3c6eebdcb2939ebad646a9d464874005aa979f1e575b72cd2a690289f10e5e50"
	objectKey = "5b0dbb3f5e0b04fc3d0e4b5e1c1b4c6a7e8f9a0b1c2d3e4f5061728394a5b6c7"
	saV3      = objectKey + "0000000000000003"
	shardKey1 = "0f37a1c90e6d2b4f81c3d5e7f9a1b3c5d7e9f1a3b5c7d9e1f3a5b7c9d1e3f5a7" + "0000000000000000"
	txID      = "8c1b7e2a5d6f4e3c9b0a1d2e3f405162738495a6b7c8d9eaf0b1c2d3e4f50617"
	// blockID is block1 of the block fixtures (testdata/gen_block_fixtures.rs),
	// genesisBlockID its parent and tipBlockID its child.
	blockID        = "f49bbfed00f89f20c44a56c748ef09225bc8ef70f74baba6f910af78a62f3fe0"
	genesisBlockID = "d586ea9d7a77d75fb7d5784fa051cb074d53a0c008cc6205bd528d1bd67e96ff"
	tipBlockID     = "fcb93a959e2b8c92ad137f3f6bfe6296eb516c8f9386e24ba46bbb52faf3370e"
	template       = "8f3e5f6c1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5"
	component      = "component_" + objectKey
	peer1          = "12D3L7AUxJ5fk7wTmMEW9cZ1g8q2kUj3rXbN4sYv6pHa9dWeRtQ"
)

// rpcRequest is a JSON-RPC request as the fake node receives it.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// received is one HTTP request the fake node received.
type received struct {
	HTTPMethod  string
	Path        string
	ContentType string
	Request     rpcRequest
}

// answer is how the fake node answers: an HTTP status and a body.
type answer struct {
	status int
	body   []byte
}

// fakeNode stands in for tari_validator_node: it records each request and
// answers with whatever the test's function returns.
type fakeNode struct {
	t   *testing.T
	srv *httptest.Server

	mu   sync.Mutex
	reqs []received
}

func newFakeNode(t *testing.T, respond func(req rpcRequest) answer) *fakeNode {
	t.Helper()
	f := &fakeNode{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("fake node: read body: %v", err)
			return
		}
		var req rpcRequest
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			t.Errorf("fake node: request is not a JSON-RPC request: %v", err)
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, received{HTTPMethod: r.Method, Path: r.URL.Path, ContentType: r.Header.Get("Content-Type"), Request: req})
		f.mu.Unlock()
		a := respond(req)
		if a.status == 0 {
			a.status = http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(a.status)
		_, _ = w.Write(a.body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// serveBody answers every request with status and body.
func serveBody(t *testing.T, status int, body []byte) *fakeNode {
	return newFakeNode(t, func(rpcRequest) answer { return answer{status: status, body: body} })
}

// serveResult answers every request with a JSON-RPC result.
func serveResult(t *testing.T, result string) *fakeNode {
	return serveBody(t, http.StatusOK, []byte(`{"jsonrpc":"2.0","id":1,"result":`+result+`}`))
}

// serveError answers every request with a JSON-RPC error, as the node does:
// with HTTP status 200.
func serveError(t *testing.T, code int, message string) *fakeNode {
	return serveBody(t, http.StatusOK, rpcErrorBody(code, message))
}

func rpcErrorBody(code int, message string) []byte {
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1,
		"error": jsonrpc.Error{Code: code, Message: message, Data: json.RawMessage("null")},
	})
	return b
}

// client returns a client for the fake that refuses unknown members, so that
// a fixture member the Go types lack fails the test.
func (f *fakeNode) client(opts ...Option) *Client {
	f.t.Helper()
	c, err := New(f.srv.URL, opts...)
	if err != nil {
		f.t.Fatalf("New: %v", err)
	}
	c.rejectUnknown = true
	return c
}

func (f *fakeNode) requests() []received {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]received(nil), f.reqs...)
}

func (f *fakeNode) last() received {
	f.t.Helper()
	reqs := f.requests()
	if len(reqs) == 0 {
		f.t.Fatal("the fake node received no request")
	}
	return reqs[len(reqs)-1]
}

// readFixture returns testdata/<name>.json.
func readFixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fixtureResult returns the result member of a fixture envelope.
func fixtureResult(t testing.TB, name string) json.RawMessage {
	t.Helper()
	var env struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.Number     `json:"id"`
		Result  json.RawMessage `json:"result"`
	}
	dec := json.NewDecoder(bytes.NewReader(readFixture(t, name)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	if env.JSONRPC != "2.0" || len(env.Result) == 0 {
		t.Fatalf("fixture %s is not a JSON-RPC 2.0 result", name)
	}
	return env.Result
}

// canonical re-encodes a JSON document with sorted object members and no
// insignificant white space, keeping numbers as written.
func canonical(t testing.TB, b []byte) string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("canonical: %v in %s", err, b)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func mustJSON(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func ptr[T any](v T) *T { return &v }

func mustParse[T any](t testing.TB, parse func(string) (T, error), s string) T {
	t.Helper()
	v, err := parse(s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return v
}

func itoa(n int) string { return strconv.Itoa(n) }
