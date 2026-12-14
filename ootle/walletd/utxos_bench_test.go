package walletd

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// utxoListBody returns a stealth_utxos.list response with n outputs in the
// shape a payment gateway sees: each with a DestinationTagAndBytes memo and a
// Key spend authorization.
func utxoListBody(n int) []byte {
	var buf bytes.Buffer
	buf.WriteString(`{"jsonrpc":"2.0","id":1,"result":{"utxos":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			buf.WriteByte(',')
		}
		fmt.Fprintf(&buf, `{"address":{"resource_address":"resource_0101010101010101010101010101010101010101010101010101010101010101","id":"%064x"},`+
			`"value":"%d","status":"Unspent","memo":{"DestinationTagAndBytes":"2430643866376130652d366630622d346335332d396430652d3266316635663766316131317468616e6b7321"},`+
			`"sender_address":null,"auth":{"Key":"26c6ca8d553ebf5633cad2f5becd608acb99bfade1005254aa59bc4fc372985a"},`+
			`"is_burnt":false,"is_frozen":false,"is_on_chain":true}`, i+1, 1000+i)
	}
	buf.WriteString(`]}}`)
	return buf.Bytes()
}

// BenchmarkListStealthUTXOs decodes a 60 000-output list, the size a dust
// flood can push an account's list to, keeping outputs by destination tag.
func BenchmarkListStealthUTXOs(b *testing.B) {
	body := utxoListBody(60000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	c, err := New(srv.URL, WithAPIKey("tw_key"))
	if err != nil {
		b.Fatal(err)
	}
	keep := func(u *UTXO) bool { return string(u.DestinationTag()) == "none" }
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.ListStealthUTXOs(context.Background(), StealthUTXOsListRequest{}, keep); err != nil {
			b.Fatal(err)
		}
	}
}

// utxoDecodeAllocBudget bounds the allocations of decoding one output in the
// gateway's shape. Decoding the output and its address twice each (a member
// map, then the struct) took 126; one pass takes 83 (most of the rest is
// ootle's memo and spend authorization decoding).
const utxoDecodeAllocBudget = 100

// TestUTXO_DecodeAllocations guards the single-pass decode of a listed output:
// the list is the path anyone can lengthen by sending dust, so a return to
// decoding every object twice must fail here.
func TestUTXO_DecodeAllocations(t *testing.T) {
	body := utxoListBody(1)
	start := bytes.Index(body, []byte(`[`)) + 1
	data := body[start : len(body)-len(`]}}`)]
	var u UTXO
	if err := u.UnmarshalJSON(data); err != nil {
		t.Fatal(err)
	}
	n := testing.AllocsPerRun(100, func() {
		var u UTXO
		if err := u.UnmarshalJSON(data); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("%.0f allocations per output", n)
	if n > utxoDecodeAllocBudget {
		t.Errorf("decoding one output allocates %.0f times, more than %d", n, utxoDecodeAllocBudget)
	}
}
