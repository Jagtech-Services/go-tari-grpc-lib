package walletd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// utxoFixture builds one stealth_utxos.list output as walletd writes it.
type utxoFixture struct {
	id, resource, value, status string
	memo, sender, auth          string // raw JSON
	burnt, frozen, onChain      bool
	extra                       string // raw members appended, e.g. `,"new":1`
}

func newUTXO(id string) utxoFixture {
	return utxoFixture{
		id: id, resource: nativeRes, value: `"1000"`, status: "Unspent",
		memo: "null", sender: "null", auth: `{"Key":"` + spendKey1 + `"}`, onChain: true,
	}
}

func (u utxoFixture) JSON() string {
	return fmt.Sprintf(`{"address":{"resource_address":%q,"id":%q},"value":%s,"status":%q,"memo":%s,"sender_address":%s,"auth":%s,"is_burnt":%t,"is_frozen":%t,"is_on_chain":%t%s}`,
		u.resource, u.id, u.value, u.status, u.memo, u.sender, u.auth, u.burnt, u.frozen, u.onChain, u.extra)
}

func utxoList(us ...utxoFixture) string {
	parts := make([]string, len(us))
	for i, u := range us {
		parts[i] = u.JSON()
	}
	return `{"utxos":[` + strings.Join(parts, ",") + `]}`
}

// tagMemo is a DestinationTagAndBytes memo carrying tag and msg.
func tagMemo(tag, msg string) string {
	body := append([]byte{byte(len(tag))}, tag...)
	return `{"DestinationTagAndBytes":"` + hex.EncodeToString(append(body, msg...)) + `"}`
}

// TestListStealthUTXOs is the gateway's TestClient_ListOutputs: the anonymous
// flow, the params, and every member of an output decoded.
func TestListStealthUTXOs(t *testing.T) {
	tagged := newUTXO(utxoID1)
	tagged.value = `"1500000"`
	tagged.memo = tagMemo(invoiceTag, "thanks!")
	f := newFakeWalletd(t, map[string]handler{
		MethodAuthRequest:      rawResult(`{"token":"short-lived"}`),
		MethodStealthUTXOsList: rawResult(utxoList(tagged)),
	})
	c, err := New(f.srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	comp := mustComponent(t, walletComponent)
	status := OutputUnspent
	utxos, err := c.ListStealthUTXOs(context.Background(), StealthUTXOsListRequest{
		ResourceAddress: mustResource(t, nativeRes),
		AccountAddress:  &comp,
		FilterByStatus:  &status,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	calls := f.Calls()
	if len(calls) != 2 || calls[0].Method != MethodAuthRequest || calls[1].Method != MethodStealthUTXOsList {
		t.Fatalf("calls = %v", f.methods())
	}
	if got := compactJSON(t, calls[0].Params); got != `{"permissions":[{"StealthUtxos":["Read",null]}],"credentials":"None"}` {
		t.Errorf("auth.request params = %s", got)
	}
	if calls[1].Auth != "Bearer short-lived" {
		t.Errorf("Authorization = %q", calls[1].Auth)
	}
	if got := compactJSON(t, calls[1].Params); got != `{"resource_address":"`+nativeRes+`","account_address":"`+walletComponent+`","filter_by_status":"Unspent"}` {
		t.Errorf("params = %s", got)
	}
	if len(utxos) != 1 {
		t.Fatalf("utxos = %+v", utxos)
	}
	u := utxos[0]
	if u.Address.ID.String() != utxoID1 || u.Address.ResourceAddress.String() != nativeRes {
		t.Errorf("address = %v", u.Address)
	}
	if u.Address.String() != "utxo_"+nativeRes[len("resource_"):]+"_"+utxoID1 {
		t.Errorf("address string = %s", u.Address)
	}
	if u.Value != mustAmount(t, "1500000") || u.Status != OutputUnspent || !u.IsOnChain || u.IsBurnt || u.IsFrozen {
		t.Errorf("utxo = %+v", u)
	}
	if string(u.DestinationTag()) != invoiceTag {
		t.Errorf("destination tag = %q", u.DestinationTag())
	}
	if u.Memo == nil || u.Memo.Kind() != ootle.MemoDestinationTagAndBytes {
		t.Errorf("memo = %+v", u.Memo)
	}
	if u.Auth.Kind != ootle.SpendAuthKey || u.CreditProblem(nativeRes) != "" {
		t.Errorf("auth = %+v, problem %q", u.Auth, u.CreditProblem(nativeRes))
	}
	if u.SenderAddress != nil {
		t.Errorf("sender = %q", *u.SenderAddress)
	}
	if _, err := u.Sender(); err == nil {
		t.Error("Sender() of an output without one succeeded")
	}
}

func TestListStealthUTXOs_SenderAndBurnt(t *testing.T) {
	withSender := newUTXO(utxoID1)
	withSender.memo = `{"SenderAddress":"` + payerKey + `` + strings.Repeat("ab", 32) + `00"}`
	withSender.sender = `"` + payerAddr + `"`
	badSender := newUTXO(utxoID2)
	badSender.sender = `"otl_esm_not-an-address"`
	burnt := newUTXO("0e5751c026e543b2e8ab2eb06099daa1d1e5df47778f7787faab45cdf12fe3a8")
	burnt.burnt = true
	burnt.status = "Burnt"
	f := newFakeWalletd(t, map[string]handler{MethodStealthUTXOsList: rawResult(utxoList(withSender, badSender, burnt))})
	utxos, err := f.client(t, WithAPIKey("k")).ListStealthUTXOs(context.Background(), StealthUTXOsListRequest{ResourceAddress: mustResource(t, nativeRes)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(utxos) != 3 {
		t.Fatalf("utxos = %+v", utxos)
	}
	sender, err := utxos[0].Sender()
	if err != nil || sender.String() != payerAddr || sender.Network() != ootle.Esmeralda {
		t.Errorf("Sender() = %v, %v", sender, err)
	}
	if utxos[0].DestinationTag() != nil {
		t.Errorf("tag = %q", utxos[0].DestinationTag())
	}
	// A sender address that does not parse does not spoil the list.
	if _, err := utxos[1].Sender(); err == nil || utxos[1].SenderAddress == nil {
		t.Errorf("bad sender: %v", err)
	}
	if !utxos[2].IsBurnt || utxos[2].Status != OutputBurnt || !strings.Contains(utxos[2].CreditProblem(nativeRes), "burnt") {
		t.Errorf("burnt = %+v", utxos[2])
	}
}

// TestUTXO_CreditProblem is the gateway's spend-authorization table, plus the
// burnt checks the library adds.
func TestUTXO_CreditProblem(t *testing.T) {
	key := strings.Repeat("ab", 32)
	const (
		authProblem    = "its spend authorization is %s, not Key: the merchant's key alone does not control it, and whoever its conditions name may take it back"
		frozenProblem  = "it is frozen: nobody can spend it until the resource's issuer unfreezes it"
		burntProblem   = "it is burnt: the resource's issuer destroyed its value"
		invalidProblem = "the wallet marked it Invalid: its spend key is not this account's stealth address (the payer may hold it), or a view-only account cannot rule out its conditions"
		spentProblem   = "it is Spent: the list cannot show that this wallet spent it, as the wallet also marks Spent an output it held as Invalid once its real key holder spends it; count it only if you counted it while it was Unspent"
	)
	for _, tc := range []struct {
		name     string
		edit     func(*utxoFixture)
		kind     ootle.SpendAuthKind
		frozen   bool
		problem  string
		anyRes   string // CreditProblem("")
		resource string
	}{
		{name: "key", edit: func(u *utxoFixture) { u.auth = `{"Key":"` + key + `"}` }, kind: ootle.SpendAuthKey},
		{name: "script", edit: func(u *utxoFixture) { u.auth = `{"Script":"` + key + `"}` }, kind: ootle.SpendAuthScript,
			problem: fmt.Sprintf(authProblem, "Script")},
		{name: "key-and-script", edit: func(u *utxoFixture) {
			u.auth = `{"KeyAndScript":{"spend_key":"` + key + `","condition_root":"` + key + `"}}`
		}, kind: ootle.SpendAuthKeyAndScript, problem: fmt.Sprintf(authProblem, "KeyAndScript")},
		{name: "unknown-variant", edit: func(u *utxoFixture) { u.auth = `{"Multisig":"` + key + `"}` }, kind: ootle.SpendAuthUnknown,
			problem: fmt.Sprintf(authProblem, "unknown")},
		{name: "two-variants", edit: func(u *utxoFixture) { u.auth = `{"Key":"` + key + `","Script":"` + key + `"}` }, kind: ootle.SpendAuthUnknown,
			problem: fmt.Sprintf(authProblem, "unknown")},
		{name: "short-key", edit: func(u *utxoFixture) { u.auth = `{"Key":"abcd"}` }, kind: ootle.SpendAuthUnknown,
			problem: fmt.Sprintf(authProblem, "unknown")},
		{name: "not-hex-key", edit: func(u *utxoFixture) { u.auth = `{"Key":"` + strings.Repeat("z", 64) + `"}` }, kind: ootle.SpendAuthUnknown,
			problem: fmt.Sprintf(authProblem, "unknown")},
		{name: "key-as-bytes", edit: func(u *utxoFixture) { u.auth = `{"Key":[1,2,3]}` }, kind: ootle.SpendAuthUnknown,
			problem: fmt.Sprintf(authProblem, "unknown")},
		{name: "frozen", edit: func(u *utxoFixture) { u.frozen = true }, kind: ootle.SpendAuthKey, frozen: true,
			problem: frozenProblem},
		{name: "frozen script", edit: func(u *utxoFixture) { u.frozen = true; u.auth = `{"Script":"` + key + `"}` },
			kind: ootle.SpendAuthScript, frozen: true, problem: fmt.Sprintf(authProblem, "Script")},
		{name: "other-resource", edit: func(u *utxoFixture) { u.resource = otherRes }, kind: ootle.SpendAuthKey,
			problem: fmt.Sprintf("it is in resource %q, not the resource invoices are paid in (%s)", otherRes, nativeRes), anyRes: "-"},
		{name: "burnt flag", edit: func(u *utxoFixture) { u.burnt = true; u.frozen = true; u.resource = otherRes },
			kind: ootle.SpendAuthKey, frozen: true, problem: burntProblem, anyRes: burntProblem},
		{name: "burnt status", edit: func(u *utxoFixture) { u.status = "Burnt"; u.auth = `{"Script":"` + key + `"}` },
			kind: ootle.SpendAuthScript, problem: burntProblem, anyRes: burntProblem},
		// PAY-1/DOC-1: a payer who pays with their own key gets an output
		// the wallet stores as Invalid, with its value and memo shown.
		{name: "invalid with the payer's key", edit: func(u *utxoFixture) {
			u.status = "Invalid"
			u.auth = `{"Key":"` + payerKey + `"}`
			u.memo = tagMemo(invoiceTag, "")
		}, kind: ootle.SpendAuthKey, problem: invalidProblem},
		{name: "invalid script", edit: func(u *utxoFixture) { u.status = "Invalid"; u.auth = `{"Script":"` + key + `"}` },
			kind: ootle.SpendAuthScript, problem: invalidProblem},
		// PAY-3: the payer's reclaim of such an output marks it Spent.
		{name: "spent is refused", edit: func(u *utxoFixture) { u.status = "Spent" }, kind: ootle.SpendAuthKey,
			problem: spentProblem},
		{name: "unknown status refused", edit: func(u *utxoFixture) { u.status = "Quarantined" }, kind: ootle.SpendAuthKey,
			problem: `its status "Quarantined" is not one this package knows to be the account's own`},
		{name: "locked for spend", edit: func(u *utxoFixture) { u.status = "LockedForSpend" }, kind: ootle.SpendAuthKey},
		{name: "locked unconfirmed", edit: func(u *utxoFixture) { u.status = "LockedUnconfirmed"; u.onChain = false }, kind: ootle.SpendAuthKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newUTXO(utxoID1)
			tc.edit(&fx)
			var u UTXO
			if err := json.Unmarshal([]byte(fx.JSON()), &u); err != nil {
				t.Fatal(err)
			}
			if u.Auth.Kind != tc.kind || u.IsFrozen != tc.frozen || string(u.Status) != fx.status {
				t.Errorf("auth %v frozen %v status %q", u.Auth.Kind, u.IsFrozen, u.Status)
			}
			if got := u.CreditProblem(nativeRes); got != tc.problem {
				t.Errorf("CreditProblem = %q\nwant            %q", got, tc.problem)
			}
			wantAny := tc.problem
			switch tc.anyRes {
			case "-":
				wantAny = ""
			case "":
			default:
				wantAny = tc.anyRes
			}
			if got := u.CreditProblem(""); got != wantAny {
				t.Errorf(`CreditProblem("") = %q, want %q`, got, wantAny)
			}
		})
	}
}

// TestUTXO_CreditProblem_ResourceSpelling: the configured resource may be in
// any spelling upstream accepts.
func TestUTXO_CreditProblem_ResourceSpelling(t *testing.T) {
	var u UTXO
	fx := newUTXO(utxoID1)
	fx.resource = otherRes
	if err := json.Unmarshal([]byte(fx.JSON()), &u); err != nil {
		t.Fatal(err)
	}
	hexPart := strings.TrimPrefix(otherRes, "resource_")
	for _, spelling := range []string{otherRes, hexPart, strings.ToUpper(hexPart), "resource_" + strings.ToUpper(hexPart)} {
		if p := u.CreditProblem(spelling); p != "" {
			t.Errorf("CreditProblem(%q) = %q", spelling, p)
		}
	}
	for _, other := range []string{nativeRes, "resource_other", " " + otherRes, "RESOURCE_" + hexPart} {
		if p := u.CreditProblem(other); !strings.Contains(p, "not the resource invoices are paid in") {
			t.Errorf("CreditProblem(%q) = %q", other, p)
		}
	}
}

func TestUTXO_Decoding(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*utxoFixture)
		value string // "" when decoding must fail
	}{
		{"string value", func(u *utxoFixture) { u.value = `"1500000"` }, "1500000"},
		{"number value", func(u *utxoFixture) { u.value = `1500000` }, "1500000"},
		{"max u64", func(u *utxoFixture) { u.value = `"18446744073709551615"` }, "18446744073709551615"},
		{"u128 as string", func(u *utxoFixture) { u.value = `"18446744073709551616"` }, "18446744073709551616"},
		{"space inside quotes", func(u *utxoFixture) { u.value = `" 7"` }, ""},
		{"plus sign", func(u *utxoFixture) { u.value = `"+7"` }, ""},
		{"fraction", func(u *utxoFixture) { u.value = `"1.0"` }, ""},
		{"exponent", func(u *utxoFixture) { u.value = `1e3` }, ""},
		{"negative", func(u *utxoFixture) { u.value = `-5` }, ""},
		{"null value", func(u *utxoFixture) { u.value = `null` }, ""},
		{"missing id", func(u *utxoFixture) { u.id = "" }, ""},
		{"short id", func(u *utxoFixture) { u.id = "aa01" }, ""},
		{"bad resource", func(u *utxoFixture) { u.resource = "resource_01" }, ""},
		{"missing auth", func(u *utxoFixture) { u.auth = `null` }, ""},
		// A memo that does not decode leaves Memo nil (see MemoErr); it
		// does not fail the output.
		{"bad memo", func(u *utxoFixture) { u.memo = `{"Nope":"00"}` }, "1000"},
		{"unknown member", func(u *utxoFixture) { u.extra = `,"spent_in":{"nested":[1,2]}` }, "1000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newUTXO(utxoID1)
			tc.edit(&fx)
			var u UTXO
			err := json.Unmarshal([]byte(fx.JSON()), &u)
			switch {
			case tc.value == "" && err == nil:
				t.Errorf("decoded %s", fx.JSON())
			case tc.value != "" && err != nil:
				t.Error(err)
			case tc.value != "" && u.Value.String() != tc.value:
				t.Errorf("value = %s", u.Value)
			}
		})
	}
	// Each required member must be present.
	full := newUTXO(utxoID1).JSON()
	for _, member := range []string{"address", "value", "status", "auth", "is_burnt", "is_frozen", "is_on_chain"} {
		var m map[string]json.RawMessage
		_ = json.Unmarshal([]byte(full), &m)
		delete(m, member)
		data, _ := json.Marshal(m)
		var u UTXO
		if err := json.Unmarshal(data, &u); err == nil || !strings.Contains(err.Error(), member) {
			t.Errorf("without %s: err = %v", member, err)
		}
	}
	// memo and sender_address are optional.
	var m map[string]json.RawMessage
	_ = json.Unmarshal([]byte(full), &m)
	delete(m, "memo")
	delete(m, "sender_address")
	data, _ := json.Marshal(m)
	var u UTXO
	if err := json.Unmarshal(data, &u); err != nil || u.Memo != nil || u.SenderAddress != nil {
		t.Errorf("without optional members: %v %+v", err, u)
	}
}

func TestListStealthUTXOs_Keep(t *testing.T) {
	var us []utxoFixture
	for i := range 6 {
		fx := newUTXO(fmt.Sprintf("%064x", i+1))
		if i%3 == 0 {
			fx.memo = tagMemo(invoiceTag, "")
		}
		us = append(us, fx)
	}
	f := newFakeWalletd(t, map[string]handler{MethodStealthUTXOsList: rawResult(utxoList(us...))})
	seen := 0
	kept, err := f.client(t, WithAPIKey("k")).ListStealthUTXOs(context.Background(),
		StealthUTXOsListRequest{ResourceAddress: mustResource(t, nativeRes)},
		func(u *UTXO) bool {
			seen++
			return string(u.DestinationTag()) == invoiceTag
		})
	if err != nil {
		t.Fatal(err)
	}
	if seen != 6 || len(kept) != 2 || kept[0].Address.ID.String() != fmt.Sprintf("%064x", 1) || kept[1].Address.ID.String() != fmt.Sprintf("%064x", 4) {
		t.Errorf("seen %d, kept %+v", seen, kept)
	}
	// A kept output's tag survives the copy.
	if string(kept[1].DestinationTag()) != invoiceTag {
		t.Errorf("tag = %q", kept[1].DestinationTag())
	}
}

// TestListStealthUTXOs_PayerKeyNotCredited (PAY-1, PAY-3, DOC-1): a payer who
// pays with an output whose Key is their own gets it listed as Invalid, with
// the value and the invoice's tag shown, and as Spent once they take it back.
// The payment-watch recipe (CreditProblem and the tag) keeps neither; it keeps
// the merchant's own Unspent output.
func TestListStealthUTXOs_PayerKeyNotCredited(t *testing.T) {
	invalid := newUTXO(utxoID1)
	invalid.status, invalid.auth, invalid.memo = "Invalid", `{"Key":"`+payerKey+`"}`, tagMemo(invoiceTag, "")
	invalid.value = `"1000000000"`
	reclaimed := invalid
	reclaimed.id, reclaimed.status = utxoID2, "Spent"
	paid := newUTXO(fmt.Sprintf("%064x", 3))
	paid.memo = tagMemo(invoiceTag, "")
	f := newFakeWalletd(t, map[string]handler{MethodStealthUTXOsList: rawResult(utxoList(invalid, reclaimed, paid))})
	kept, err := f.client(t, WithAPIKey("k")).ListStealthUTXOs(context.Background(),
		StealthUTXOsListRequest{ResourceAddress: mustResource(t, nativeRes)},
		func(u *UTXO) bool {
			return u.CreditProblem(ootle.NativeTariResourceAddress) == "" && string(u.DestinationTag()) == invoiceTag
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0].Address.ID.String() != paid.id {
		for _, u := range kept {
			t.Errorf("credited: status=%s auth=%s value=%s", u.Status, u.Auth.Kind, u.Value)
		}
	}
}

// rawServer answers every request with body.
func rawServer(t *testing.T, status int, body string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, WithAPIKey("k"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestListStealthUTXOs_ResponseErrors(t *testing.T) {
	good := newUTXO(utxoID1).JSON()
	noID := newUTXO(utxoID1)
	noID.id = ""
	badValue := newUTXO(utxoID2)
	badValue.value = `"lots"`
	for _, tc := range []struct {
		name, body, want string
	}{
		{"error after result wins", `{"jsonrpc":"2.0","id":1,"result":{"utxos":[` + good + `]},"error":{"code":401,"message":"Unauthorized"}}`, "daemon error 401: Unauthorized"},
		{"error before result wins", `{"jsonrpc":"2.0","id":1,"error":{"code":500,"message":"boom"},"result":{"utxos":[]}}`, "daemon error 500: boom"},
		{"no result", `{"jsonrpc":"2.0","id":1}`, "HTTP 200, response is not JSON-RPC"},
		{"null result", `{"jsonrpc":"2.0","id":1,"result":null}`, "HTTP 200, response is not JSON-RPC"},
		{"result not an object", `{"jsonrpc":"2.0","id":1,"result":[]}`, "result is not an object"},
		{"result a string", `{"jsonrpc":"2.0","id":1,"result":"ok"}`, "not an object or array"},
		{"no utxos", `{"jsonrpc":"2.0","id":1,"result":{}}`, "no utxos"},
		{"null utxos", `{"jsonrpc":"2.0","id":1,"result":{"utxos":null}}`, "utxos:"},
		{"utxos twice", `{"jsonrpc":"2.0","id":1,"result":{"utxos":[],"utxos":[]}}`, "utxos appears twice"},
		{"truncated", `{"jsonrpc":"2.0","id":1,"result":{"utxos":[` + good, "stealth_utxos.list"},
		{"truncated in envelope", `{"jsonrpc":"2.0","id":1,"result":{"utxos":[` + good + `]}`, "stealth_utxos.list"},
		{"missing id", `{"jsonrpc":"2.0","id":1,"result":{"utxos":[` + good + `,` + noID.JSON() + `]}}`, "utxos[1]"},
		{"unreadable amount", `{"jsonrpc":"2.0","id":1,"result":{"utxos":[` + badValue.JSON() + `]}}`, "utxos[0]"},
		{"null output", `{"jsonrpc":"2.0","id":1,"result":{"utxos":[null]}}`, "utxos[0]"},
		{"not JSON", `<html>502 Bad Gateway</html>`, "response is not JSON-RPC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := rawServer(t, 200, tc.body)
			utxos, err := c.ListStealthUTXOs(context.Background(), StealthUTXOsListRequest{ResourceAddress: mustResource(t, nativeRes)}, nil)
			if err == nil || utxos != nil {
				t.Fatalf("utxos = %+v, err = nil", utxos)
			}
			if !strings.HasPrefix(err.Error(), "walletd: stealth_utxos.list: ") || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}

	t.Run("unknown members and a null error are skipped", func(t *testing.T) {
		body := `{"extra":{"nested":[{"utxos":1}]},"jsonrpc":"2.0","error":null,"result":{"note":"x","utxos":[` + good + `],"more":[1,2]},"id":1}`
		utxos, err := rawServer(t, 200, body).ListStealthUTXOs(context.Background(), StealthUTXOsListRequest{ResourceAddress: mustResource(t, nativeRes)}, nil)
		if err != nil || len(utxos) != 1 {
			t.Fatalf("utxos = %+v, err = %v", utxos, err)
		}
	})

	t.Run("HTTP 502", func(t *testing.T) {
		_, err := rawServer(t, 502, "bad gateway").ListStealthUTXOs(context.Background(), StealthUTXOsListRequest{ResourceAddress: mustResource(t, nativeRes)}, nil)
		if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
			t.Fatalf("err = %v", err)
		}
	})
}

// TestListStealthUTXOs_StreamsAListLargerThanAnyCap: a list larger than the
// 64 MiB response limit (as dust sent to an account makes it) is decoded as it
// arrives, keeping only what keep selects, without holding the response.
func TestListStealthUTXOs_StreamsAListLargerThanAnyCap(t *testing.T) {
	if testing.Short() {
		t.Skip("streams 72 MiB")
	}
	const total = 72 << 20
	dust := newUTXO(utxoID2)
	dust.memo = `{"Bytes":"` + strings.Repeat("ab", ootle.MaxMemoLen) + `"}`
	dust.extra = `,"padding":"` + strings.Repeat("x", 300) + `"`
	item := []byte(dust.JSON())
	n := total / (len(item) + 1)
	taggedAt := map[int]bool{n / 3: true, 2 * n / 3: true}
	tagged := newUTXO(utxoID1)
	tagged.memo = tagMemo(invoiceTag, "")
	taggedItem := []byte(tagged.JSON())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bw := bufio.NewWriterSize(w, 64<<10)
		_, _ = bw.WriteString(`{"jsonrpc":"2.0","id":1,"result":{"utxos":[`)
		for i := range n {
			if i > 0 {
				_ = bw.WriteByte(',')
			}
			if taggedAt[i] {
				_, _ = bw.Write(taggedItem)
			} else {
				_, _ = bw.Write(item)
			}
		}
		_, _ = bw.WriteString(`]}}`)
		_ = bw.Flush()
	}))
	defer srv.Close()
	c, err := New(srv.URL, WithAPIKey("k"))
	if err != nil {
		t.Fatal(err)
	}

	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base := ms.HeapAlloc
	var peak uint64
	seen := 0
	kept, err := c.ListStealthUTXOs(context.Background(), StealthUTXOsListRequest{ResourceAddress: mustResource(t, nativeRes)},
		func(u *UTXO) bool {
			seen++
			if seen%4096 == 0 {
				runtime.ReadMemStats(&ms)
				peak = max(peak, ms.HeapAlloc)
			}
			return u.DestinationTag() != nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if seen != n || seen < 60000 || int64(n)*int64(len(item)) <= 64<<20 {
		t.Errorf("seen %d of %d outputs of %d bytes", seen, n, len(item))
	}
	if len(kept) != 2 || !bytes.Equal(kept[0].DestinationTag(), []byte(invoiceTag)) {
		t.Errorf("kept %d outputs", len(kept))
	}
	if peak > base && peak-base > 32<<20 {
		t.Errorf("heap grew by %d MiB while streaming", (peak-base)>>20)
	}
}

// TestListStealthUTXOs_UndecodableMemo: an output whose memo this package
// cannot decode (a kind a newer daemon added, or a malformed body) is listed
// with Memo nil and MemoErr set; it does not fail the list, which a payer
// could otherwise do to every poll by sending one such output.
func TestListStealthUTXOs_UndecodableMemo(t *testing.T) {
	tagged := newUTXO(utxoID1)
	tagged.memo = tagMemo(invoiceTag, "thanks!")
	future := newUTXO(utxoID2)
	future.memo = `{"FutureMemoKind":"00"}`
	malformed := newUTXO(strings.Repeat("ab", 32))
	malformed.memo = `{"DestinationTagAndBytes":"zz"}`
	f := newFakeWalletd(t, map[string]handler{MethodStealthUTXOsList: rawResult(utxoList(tagged, future, malformed))})
	var tags []string
	got, err := f.client(t, WithAPIKey("k")).ListStealthUTXOs(context.Background(),
		StealthUTXOsListRequest{ResourceAddress: mustResource(t, nativeRes)},
		func(u *UTXO) bool { tags = append(tags, string(u.DestinationTag())); return true })
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || len(tags) != 3 {
		t.Fatalf("kept %d outputs, %d tags", len(got), len(tags))
	}
	if got[0].Memo == nil || got[0].MemoErr() != nil || tags[0] != invoiceTag {
		t.Errorf("tagged: memo %v, err %v, tag %q", got[0].Memo, got[0].MemoErr(), tags[0])
	}
	for i, want := range map[int]string{1: `unknown memo kind "FutureMemoKind"`, 2: "DestinationTagAndBytes body"} {
		u := got[i]
		if u.Memo != nil || u.MemoErr() == nil || !strings.Contains(u.MemoErr().Error(), want) || !errors.Is(u.MemoErr(), ootle.ErrInvalidMemo) {
			t.Errorf("utxos[%d]: memo %v, err %v, want %q", i, u.Memo, u.MemoErr(), want)
		}
		if tags[i] != "" {
			t.Errorf("utxos[%d]: tag %q", i, tags[i])
		}
		if u.Value.String() != "1000" || u.Status != OutputUnspent {
			t.Errorf("utxos[%d] = %+v", i, u)
		}
	}
}

// TestUTXO_DestinationTagWithoutDecodedMemo: DestinationTag reads the memo as
// received even when Memo is nil, and reads Memo when there is no received
// form (a UTXO built in code).
func TestUTXO_DestinationTagWithoutDecodedMemo(t *testing.T) {
	var u UTXO
	fx := newUTXO(utxoID1)
	fx.memo = tagMemo(invoiceTag, "x")
	if err := json.Unmarshal([]byte(fx.JSON()), &u); err != nil {
		t.Fatal(err)
	}
	u.Memo = nil // as if it had not decoded
	if got := string(u.DestinationTag()); got != invoiceTag {
		t.Errorf("tag from the received memo = %q", got)
	}
	m, err := ootle.NewDestinationTagMemo([]byte(invoiceTag), nil)
	if err != nil {
		t.Fatal(err)
	}
	built := UTXO{Memo: &m}
	if got := string(built.DestinationTag()); got != invoiceTag {
		t.Errorf("tag from Memo = %q", got)
	}
}
