package walletd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// Fixture values. The addresses and keys are real: walletAddr is an address a
// tari_ootle_walletd 0.57.0 created on Esmeralda, with its owner (account)
// key and the component address derived from that key; payerAddr is the
// tari-ootle address codec fixture on Esmeralda. Ids are 64 hex characters.
const (
	walletAddr      = "otl_esm_18ptyr4z8zsqrmwj3hqfyy7r29q6dl629ennm9d245sqc49qyh4amyevtufsueguhjt0x6zncau52nysx6307227knfng2ejfr80r7pslxnqwf"
	walletOwnerKey  = "385641d44714003dba51b81242786a2834dfe945cce7b2b555a4018a9404bd7b"
	walletComponent = "component_066beff582e1f7eebe63968f552d0f63f7643366c1474c34b60ea6165e34f31c"
	payerAddr       = "otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sep2qlu"
	payerKey        = "f6f89e316e6ba5f05e5250ddd4a5d3ed39dcd038cf812cc6a154b6ec0951d25f"
	payerComponent  = "component_26cf65a80010d961aa64950a5677fd9d3852adcf3618aa7fe171f6dda8b961ae"
	// faucetDest is the faucet test's destination, on mainnet.
	faucetDest = "otl_1eg0fvvc8kng4p8lq0yamd86tsuxaph0zy3gqdcdnkphg2actsg3av66dqtyr6d29jn59fyh4dvcnwpue34pm0ztk7vwhkcnlt6dukrs207ahw"
	nativeRes  = ootle.NativeTariResourceAddress
	otherRes   = "resource_6517650813b32254ff0f0947f509762d2663ea70586091654a94d4d255ba7a38"
	txID1      = "709b55bd3da0f5a838125bd0ee20c5bfdd7caba173912d4281cae816b79a201b"
	txID2      = "27ca64c092a959c7edc525ed45e845b1de6a7590d173fd2fad9133c8a779a1e3"
	utxoID1    = "f7a4e07c2d70b435819517067ba090f93f12d133928bcdd3ee6d744cedc01138"
	utxoID2    = "64e38c088099d731713823c06b379ca71b6546c6ccb51b4b6a8ba3aa391ca4a9"
	vaultID1   = "vault_082ff5139ff184ee2a3e5c03bbf020a2805be5bc647c7fa1a169a520e2e094fd"
	spendKey1  = "26c6ca8d553ebf5633cad2f5becd608acb99bfade1005254aa59bc4fc372985a"
	condRoot1  = "6517650813b32254ff0f0947f509762d2663ea70586091654a94d4d255ba7a38"
	claimKey   = "acde27f66664f298fe1920eb6b4f3c65070d85650329656f01419323bdff2f1c"
	// invoiceTag is the taripay gateway's destination tag shape (a UUID).
	invoiceTag = "0d8f7a0e-6f0b-4c53-9d0e-2f1f5f7f1a11"
)

// accountJSON is an accounts.get result for walletAddr.
const accountJSON = `{"account":{"name":"payments","component_address":"` + walletComponent + `",` +
	`"view_only_key_id":{"Derived":{"key_branch":"view_only_key","index":0}},` +
	`"owner_key_id":{"Derived":{"key_branch":"account","index":0}},` +
	`"owner_public_key":"` + walletOwnerKey + `","birthday_epoch":1234,"is_confirmed_on_chain":true,"is_default":true},` +
	`"address":"` + walletAddr + `"}`

// rpcCall is one request the fake received.
type rpcCall struct {
	Method string
	Params json.RawMessage
	// Auth is the Authorization header, "" when absent.
	Auth string
}

// reply is a fake method's answer: a result (marshalled with encoding/json;
// a json.RawMessage is sent as is) or a JSON-RPC error.
type reply struct {
	result any
	err    *jsonrpc.Error
}

type handler func(call rpcCall) reply

func result(v any) handler { return func(rpcCall) reply { return reply{result: v} } }

func rawResult(s string) handler { return result(json.RawMessage(s)) }

func rpcError(code int, msg string) handler {
	return func(rpcCall) reply { return reply{err: &jsonrpc.Error{Code: code, Message: msg}} }
}

// fakeWalletd is a JSON-RPC 2.0 server standing in for tari_ootle_walletd. It
// records every call's method, params and Authorization header, answers
// unknown methods with -32601 as the daemon does, and refuses anything that
// is not a JSON-RPC 2.0 POST to /json_rpc.
type fakeWalletd struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	calls    []rpcCall
	handlers map[string]handler
}

func newFakeWalletd(t *testing.T, handlers map[string]handler) *fakeWalletd {
	t.Helper()
	f := &fakeWalletd{t: t, handlers: handlers}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeWalletd) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/json_rpc" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.JSONRPC != "2.0" || len(req.ID) == 0 {
		f.t.Errorf("fake walletd: malformed request (%v)", err)
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	call := rpcCall{Method: req.Method, Params: req.Params, Auth: r.Header.Get("Authorization")}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	h := f.handlers[req.Method]
	f.mu.Unlock()

	rep := reply{err: &jsonrpc.Error{Code: CodeMethodNotFound, Message: "Method not found"}}
	if h != nil {
		rep = h(call)
	}
	resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	if rep.err != nil {
		resp["error"] = rep.err
	} else {
		resp["result"] = rep.result
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// setHandler replaces one method's handler.
func (f *fakeWalletd) setHandler(method string, h handler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[method] = h
}

func (f *fakeWalletd) client(t *testing.T, opts ...Option) *Client {
	t.Helper()
	c, err := New(f.srv.URL, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f *fakeWalletd) Calls() []rpcCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]rpcCall(nil), f.calls...)
}

func (f *fakeWalletd) methods() []string {
	var out []string
	for _, c := range f.Calls() {
		out = append(out, c.Method)
	}
	return out
}

func (f *fakeWalletd) count(method string) int {
	n := 0
	for _, c := range f.Calls() {
		if c.Method == method {
			n++
		}
	}
	return n
}

// paramsOf returns the params of the last call of method, compacted.
func (f *fakeWalletd) paramsOf(t *testing.T, method string) string {
	t.Helper()
	calls := f.Calls()
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].Method == method {
			return compactJSON(t, calls[i].Params)
		}
	}
	t.Fatalf("no %s call; calls: %v", method, f.methods())
	return ""
}

func compactJSON(t *testing.T, data []byte) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		t.Fatalf("not JSON: %v: %s", err, data)
	}
	return buf.String()
}

func mustAddress(t *testing.T, s string) ootle.Address {
	t.Helper()
	a, err := ootle.ParseAddress(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func mustResource(t *testing.T, s string) ootle.ResourceAddress {
	t.Helper()
	r, err := ootle.ParseResourceAddress(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mustComponent(t *testing.T, s string) ootle.ComponentAddress {
	t.Helper()
	c, err := ootle.ParseComponentAddress(s)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func mustAmount(t *testing.T, s string) ootle.Amount {
	t.Helper()
	a, err := ootle.ParseAmount(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
