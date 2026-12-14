package walletd

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

const transferResult = `{"transaction_id":"` + txID1 + `","required_fees":null,"inputs":null,"dry_run_result":null}`

// faucetTransfer is the request the faucet sends to dispense 1 Tari.
func faucetTransfer(t *testing.T) StealthTransferRequest {
	return StealthTransferRequest{
		OwnerAccount:    AccountByName("faucet-operator"),
		FeeParams:       TransferFeeParams{InputSelection: InputsPreferRevealed},
		InputSelection:  InputsPreferRevealed,
		ResourceAddress: mustResource(t, nativeRes),
		Transfers: []StealthTransfer{{
			DestinationAddress:  mustAddress(t, faucetDest),
			BlindedOutputAmount: 1_000_000,
		}},
		MaxFee: 2000,
	}
}

// TestStealthTransfer_FaucetParams: the faucet's dispense call, with every
// param asserted, sent with an anonymous token for Transfer(Create).
func TestStealthTransfer_FaucetParams(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{
		MethodAuthRequest:             rawResult(`{"token":"jwt"}`),
		MethodAccountsStealthTransfer: rawResult(transferResult),
	})
	resp, err := f.client(t, WithNetwork(ootle.MainNet)).StealthTransfer(context.Background(), faucetTransfer(t))
	if err != nil {
		t.Fatal(err)
	}
	if resp.TransactionID.String() != txID1 || resp.RequiredFees != nil || resp.Inputs != nil || resp.DryRunResult != nil {
		t.Errorf("resp = %+v", resp)
	}
	if got := strings.Join(f.methods(), ","); got != "auth.request,accounts.stealth_transfer" {
		t.Fatalf("calls = %s", got)
	}
	if got := f.paramsOf(t, MethodAuthRequest); got != `{"permissions":[{"Transfer":["Create",null]}],"credentials":"None"}` {
		t.Errorf("auth.request params = %s", got)
	}
	want := `{"owner_account":{"Name":"faucet-operator"},` +
		`"fee_params":{"input_selection":"PreferRevealed","pay_fee_with_swap":null},` +
		`"input_selection":"PreferRevealed",` +
		`"resource_address":"` + nativeRes + `",` +
		`"transfers":[{"destination_address":"` + faucetDest + `","blinded_output_amount":1000000,` +
		`"revealed_output_amount":"0","pay_to":"StealthPublicKey","attach_sender_address":false}],` +
		`"max_fee":2000,"dry_run":false}`
	if got := f.paramsOf(t, MethodAccountsStealthTransfer); got != want {
		t.Errorf("params =\n%s\nwant\n%s", got, want)
	}
}

func TestStealthTransfer_OptionalParams(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{MethodAccountsStealthTransfer: rawResult(transferResult)})
	c := f.client(t, WithAPIKey("k"), WithNetwork(ootle.Esmeralda))
	msg, err := ootle.NewMessageMemo("thanks")
	if err != nil {
		t.Fatal(err)
	}
	noTag := ""
	tag := "order-7"
	conditions, err := PayToJSON(json.RawMessage(`{"Conditions":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	pool := mustComponent(t, payerComponent)
	req := StealthTransferRequest{
		OwnerAccount: AccountByAddress(mustComponent(t, walletComponent)),
		FeeParams: TransferFeeParams{InputSelection: InputsConfidentialOnly, PayFeeWithSwap: &PayFeeWithSwapParams{
			PoolAddress: pool, InputResource: mustResource(t, otherRes),
			InputAmount: mustAmount(t, "500"), MinXTROutputAmount: mustAmount(t, "100"),
		}},
		InputSelection:  InputsPreferConfidential,
		ResourceAddress: mustResource(t, otherRes),
		BadgeUsage:      BadgeAmountOfResource(mustResource(t, otherRes), mustAmount(t, "1")),
		Transfers: []StealthTransfer{
			{DestinationAddress: mustAddress(t, payerAddr), RevealedOutputAmount: mustAmount(t, "5"), OutputMemo: &msg, DestinationTag: &tag},
			{DestinationAddress: mustAddress(t, payerAddr), BlindedOutputAmount: 7, PayTo: conditions, DestinationTag: &noTag},
			{DestinationAddress: mustAddress(t, walletAddr), BlindedOutputAmount: 9, AttachSenderAddress: true},
		},
		MaxFee: 3000,
		DryRun: true,
	}
	if _, err := c.StealthTransfer(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	want := `{"owner_account":{"ComponentAddress":"` + walletComponent + `"},` +
		`"fee_params":{"input_selection":"ConfidentialOnly","pay_fee_with_swap":{"pool_address":"` + payerComponent +
		`","input_resource":"` + otherRes + `","input_amount":"500","min_xtr_output_amount":"100"}},` +
		`"input_selection":"PreferConfidential","resource_address":"` + otherRes + `",` +
		`"badge_usage":{"AmountOfResource":{"resource":"` + otherRes + `","amount":"1"}},` +
		`"transfers":[` +
		`{"destination_address":"` + payerAddr + `","blinded_output_amount":0,"revealed_output_amount":"5","output_memo":{"Message":"thanks"},"pay_to":"StealthPublicKey","attach_sender_address":false,"destination_tag":"order-7"},` +
		`{"destination_address":"` + payerAddr + `","blinded_output_amount":7,"revealed_output_amount":"0","pay_to":{"Conditions":[]},"attach_sender_address":false,"destination_tag":""},` +
		`{"destination_address":"` + walletAddr + `","blinded_output_amount":9,"revealed_output_amount":"0","pay_to":"StealthPublicKey","attach_sender_address":true}` +
		`],"max_fee":3000,"dry_run":true}`
	if got := f.paramsOf(t, MethodAccountsStealthTransfer); got != want {
		t.Errorf("params =\n%s\nwant\n%s", got, want)
	}
}

// TestStealthTransfer_Inputs: a request naming its inputs sends them and, in
// anonymous mode, asks for StealthUtxos(Read) too.
func TestStealthTransfer_Inputs(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{
		MethodAuthRequest:             rawResult(`{"token":"jwt"}`),
		MethodAccountsStealthTransfer: rawResult(transferResult),
	})
	req := faucetTransfer(t)
	id1, _ := ParseUTXOID(utxoID1)
	req.Inputs = []UTXOAddress{{ResourceAddress: mustResource(t, nativeRes), ID: id1}}
	req.MaxFee = 1234
	if _, err := f.client(t, WithNetwork(ootle.MainNet)).StealthTransfer(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if got := f.paramsOf(t, MethodAuthRequest); got != `{"permissions":[{"Transfer":["Create",null]},{"StealthUtxos":["Read",null]}],"credentials":"None"}` {
		t.Errorf("auth.request params = %s", got)
	}
	params := f.paramsOf(t, MethodAccountsStealthTransfer)
	if !strings.Contains(params, `"input_selection":"PreferRevealed","inputs":[{"resource_address":"`+nativeRes+`","id":"`+utxoID1+`"}],"resource_address"`) {
		t.Errorf("params = %s", params)
	}
}

func TestStealthTransfer_DryRunResponse(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{MethodAccountsStealthTransfer: rawResult(
		`{"transaction_id":"` + txID2 + `","required_fees":87654,"inputs":[{"resource_address":"` + nativeRes + `","id":"` + utxoID2 + `"}],"dry_run_result":{"finalize":{}}}`)})
	req := faucetTransfer(t)
	req.DryRun = true
	resp, err := f.client(t, WithAPIKey("k"), WithNetwork(ootle.MainNet)).StealthTransfer(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.RequiredFees == nil || *resp.RequiredFees != 87654 || len(resp.Inputs) != 1 || resp.Inputs[0].ID.String() != utxoID2 || string(resp.DryRunResult) != `{"finalize":{}}` {
		t.Errorf("resp = %+v", resp)
	}
}

// TestStealthTransfer_NetworkFromDaemon: without WithNetwork, the daemon's
// network is read with wallet.get_info before the transfer is checked.
func TestStealthTransfer_NetworkFromDaemon(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, info, calls string
		wantErr           error
	}{
		{"same network", `{"version":"0.57.0","network":"mainnet","network_byte":0}`, "wallet.get_info,accounts.stealth_transfer", nil},
		{"other network", `{"version":"0.57.0","network":"esmeralda","network_byte":38}`, "wallet.get_info", ErrInvalidTransfer},
		{"inconsistent info", `{"version":"0.57.0","network":"mainnet","network_byte":38}`, "wallet.get_info", nil},
		{"unknown network byte", `{"version":"0.57.0","network":"moon","network_byte":99}`, "wallet.get_info", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{
				MethodWalletGetInfo:           rawResult(tc.info),
				MethodAccountsStealthTransfer: rawResult(transferResult),
			})
			_, err := f.client(t, WithAPIKey("k")).StealthTransfer(ctx, faucetTransfer(t))
			if got := strings.Join(f.methods(), ","); got != tc.calls {
				t.Errorf("calls = %s, want %s", got, tc.calls)
			}
			switch {
			case tc.calls == "wallet.get_info,accounts.stealth_transfer" && err != nil:
				t.Fatal(err)
			case tc.calls == "wallet.get_info" && err == nil:
				t.Fatal("no error")
			case tc.wantErr != nil && !errors.Is(err, tc.wantErr):
				t.Errorf("err = %v", err)
			}
		})
	}

	f := newFakeWalletd(t, map[string]handler{MethodWalletGetInfo: rpcError(500, "boom")})
	_, err := f.client(t, WithAPIKey("k")).StealthTransfer(ctx, faucetTransfer(t))
	if err == nil || IsAmbiguousSubmit(err) || !strings.Contains(err.Error(), "reading the wallet's network") {
		t.Errorf("err = %v", err)
	}
}

func TestStealthTransfer_Validation(t *testing.T) {
	esm := func(t *testing.T) ootle.Address { return mustAddress(t, payerAddr) }
	tagged := func(t *testing.T, tag string) ootle.Address {
		a, err := esm(t).WithDestinationTag([]byte(tag))
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	memo := func(m ootle.Memo, err error) *ootle.Memo {
		if err != nil {
			t.Fatal(err)
		}
		return &m
	}
	u256 := ootle.NewU256Memo([32]byte{1})
	strp := func(s string) *string { return &s }
	conditions, _ := PayToJSON(json.RawMessage(`{"Conditions":[]}`))
	maxAmount := mustAmount(t, "340282366920938463463374607431768211455")
	transfers := func(n int) []StealthTransfer {
		out := make([]StealthTransfer, n)
		for i := range out {
			out[i] = StealthTransfer{DestinationAddress: mustAddress(t, payerAddr), BlindedOutputAmount: 1}
		}
		return out
	}
	base := func(t *testing.T) StealthTransferRequest {
		return StealthTransferRequest{
			OwnerAccount:    AccountByName("payments"),
			FeeParams:       TransferFeeParams{InputSelection: InputsPreferRevealed},
			InputSelection:  InputsPreferRevealed,
			ResourceAddress: mustResource(t, nativeRes),
			Transfers:       []StealthTransfer{{DestinationAddress: esm(t), BlindedOutputAmount: 10}},
			MaxFee:          2000,
		}
	}
	for _, tc := range []struct {
		name string
		edit func(t *testing.T, r *StealthTransferRequest)
		ok   bool
	}{
		{"valid", func(*testing.T, *StealthTransferRequest) {}, true},
		{"empty owner", func(_ *testing.T, r *StealthTransferRequest) { r.OwnerAccount = ComponentAddressOrName{} }, false},
		{"unknown input selection", func(_ *testing.T, r *StealthTransferRequest) { r.InputSelection = "Fastest" }, false},
		{"no fee input selection", func(_ *testing.T, r *StealthTransferRequest) { r.FeeParams.InputSelection = "" }, false},
		{"swap of nothing", func(t *testing.T, r *StealthTransferRequest) {
			r.FeeParams.PayFeeWithSwap = &PayFeeWithSwapParams{PoolAddress: mustComponent(t, payerComponent), InputResource: mustResource(t, otherRes)}
		}, false},
		{"empty inputs", func(_ *testing.T, r *StealthTransferRequest) { r.Inputs = []UTXOAddress{} }, false},
		{"no transfers", func(_ *testing.T, r *StealthTransferRequest) { r.Transfers = nil }, false},
		{"no destination", func(_ *testing.T, r *StealthTransferRequest) { r.Transfers[0].DestinationAddress = ootle.Address{} }, false},
		{"other network", func(t *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].DestinationAddress = mustAddress(t, faucetDest)
		}, false},
		{"zero amount", func(_ *testing.T, r *StealthTransferRequest) { r.Transfers[0].BlindedOutputAmount = 0 }, false},
		{"revealed only", func(_ *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].BlindedOutputAmount = 0
			r.Transfers[0].RevealedOutputAmount = ootle.AmountFromUint64(5)
		}, true},
		{"pay_to without a blinded output", func(_ *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].BlindedOutputAmount = 0
			r.Transfers[0].RevealedOutputAmount = ootle.AmountFromUint64(5)
			r.Transfers[0].PayTo = conditions
		}, false},
		{"pay_to with a blinded output", func(_ *testing.T, r *StealthTransferRequest) { r.Transfers[0].PayTo = conditions }, true},
		{"overflow", func(_ *testing.T, r *StealthTransferRequest) { r.Transfers[0].RevealedOutputAmount = maxAmount }, false},
		{"max amount without fee", func(_ *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].RevealedOutputAmount = maxAmount
			r.Transfers[0].BlindedOutputAmount = 0
			r.MaxFee = 0
		}, true},
		{"invalid memo", func(_ *testing.T, r *StealthTransferRequest) { r.Transfers[0].OutputMemo = &ootle.Memo{} }, false},
		{"tag too long", func(_ *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].DestinationTag = strp(strings.Repeat("t", 65))
		}, false},
		{"tag of 64", func(_ *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].DestinationTag = strp(strings.Repeat("t", 64))
		}, true},
		// encoding/json would send "inv-\uFFFD\uFFFD": another tag.
		{"tag not UTF-8", func(_ *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].DestinationTag = strp("inv-\xff\xfe")
		}, false},
		{"tag in UTF-8", func(_ *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].DestinationTag = strp("facture-№7")
		}, true},
		{"owner name not UTF-8", func(_ *testing.T, r *StealthTransferRequest) {
			r.OwnerAccount = AccountByName("pay\xffments")
		}, false},
		{"sender address replaces memo", func(_ *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].AttachSenderAddress = true
			r.Transfers[0].OutputMemo = memo(ootle.NewMessageMemo("hi"))
		}, false},
		{"sender address with tag", func(t *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].AttachSenderAddress = true
			r.Transfers[0].DestinationAddress = tagged(t, invoiceTag)
		}, true},
		{"address tag with U256 memo", func(t *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].DestinationAddress = tagged(t, invoiceTag)
			r.Transfers[0].OutputMemo = &u256
		}, false},
		{"tag disabled with U256 memo", func(t *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].DestinationAddress = tagged(t, invoiceTag)
			r.Transfers[0].DestinationTag = strp("")
			r.Transfers[0].OutputMemo = &u256
		}, true},
		{"tag and message fit exactly", func(t *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].DestinationAddress = tagged(t, invoiceTag)
			r.Transfers[0].OutputMemo = memo(ootle.NewMessageMemo(strings.Repeat("m", ootle.MaxMemoLen-1-len(invoiceTag))))
		}, true},
		{"tag and message would be truncated", func(t *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].DestinationAddress = tagged(t, invoiceTag)
			r.Transfers[0].OutputMemo = memo(ootle.NewMessageMemo(strings.Repeat("m", ootle.MaxMemoLen-len(invoiceTag))))
		}, false},
		{"tag and bytes would be truncated", func(_ *testing.T, r *StealthTransferRequest) {
			r.Transfers[0].DestinationTag = strp("abc")
			r.Transfers[0].OutputMemo = memo(ootle.NewBytesMemo(make([]byte, 250)))
		}, false},
		{"16 blinded outputs", func(_ *testing.T, r *StealthTransferRequest) { r.Transfers = transfers(16) }, true},
		{"17 blinded outputs", func(_ *testing.T, r *StealthTransferRequest) { r.Transfers = transfers(17) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{MethodAccountsStealthTransfer: rawResult(transferResult)})
			req := base(t)
			tc.edit(t, &req)
			_, err := f.client(t, WithAPIKey("k"), WithNetwork(ootle.Esmeralda)).StealthTransfer(context.Background(), req)
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidTransfer) || IsAmbiguousSubmit(err) {
				t.Fatalf("err = %v, want ErrInvalidTransfer", err)
			}
			if n := len(f.Calls()); n != 0 {
				t.Errorf("an invalid transfer was sent (%d calls)", n)
			}
		})
	}
}

// droppingServer reads each request and then drops the connection without
// answering, as a daemon that crashed mid-call would.
func droppingServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("cannot hijack")
			return
		}
		conn, _, err := hj.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// closedURL returns the URL of a server that is no longer listening.
func closedURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + l.Addr().String()
	_ = l.Close()
	return url
}

func TestStealthTransfer_Ambiguity(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name      string
		h         handler
		dryRun    bool
		ambiguous bool
	}{
		{"pending", rpcError(1003, "Transaction did not finalize within 30s"), false, true},
		{"rejected after submission", rpcError(500, "Transaction rejected: fee"), false, true},
		{"result not serializable", rpcError(-32603, "Internal error"), false, true},
		{"unknown code", rpcError(1000, "rejected"), false, true},
		{"unauthorized", rpcError(401, "Unauthorized"), false, false},
		{"invalid params", rpcError(-32602, "Invalid manifest value"), false, false},
		{"method not found", rpcError(-32601, "Method not found"), false, false},
		{"dry run failure", rpcError(500, "boom"), true, false},
		{"missing transaction id", rawResult(`{"required_fees":null}`), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{MethodAccountsStealthTransfer: tc.h})
			req := faucetTransfer(t)
			req.DryRun = tc.dryRun
			_, err := f.client(t, WithAPIKey("k"), WithNetwork(ootle.MainNet)).StealthTransfer(ctx, req)
			if err == nil {
				t.Fatal("no error")
			}
			if IsAmbiguousSubmit(err) != tc.ambiguous {
				t.Errorf("IsAmbiguousSubmit = %v for %v", !tc.ambiguous, err)
			}
		})
	}

	t.Run("invalid params message surfaces", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodAccountsStealthTransfer: rpcError(-32602, "Invalid manifest value")})
		_, err := f.client(t, WithAPIKey("k"), WithNetwork(ootle.MainNet)).StealthTransfer(ctx, faucetTransfer(t))
		if !IsInvalidParams(err) || !strings.Contains(err.Error(), "Invalid manifest value") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("connection dropped after sending", func(t *testing.T) {
		c, _ := New(droppingServer(t), WithAPIKey("k"), WithNetwork(ootle.MainNet))
		_, err := c.StealthTransfer(ctx, faucetTransfer(t))
		if !IsAmbiguousSubmit(err) || errors.Is(err, jsonrpc.ErrNotSent) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("daemon down", func(t *testing.T) {
		c, _ := New(closedURL(t), WithAPIKey("k"), WithNetwork(ootle.MainNet))
		_, err := c.StealthTransfer(ctx, faucetTransfer(t))
		if err == nil || IsAmbiguousSubmit(err) || !errors.Is(err, jsonrpc.ErrNotSent) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("anonymous auth fails", func(t *testing.T) {
		f := newFakeWalletd(t, map[string]handler{MethodAuthRequest: rpcError(500, "No webauthn finish login request present in request!")})
		_, err := f.client(t, WithNetwork(ootle.MainNet)).StealthTransfer(ctx, faucetTransfer(t))
		if err == nil || IsAmbiguousSubmit(err) || f.count(MethodAccountsStealthTransfer) != 0 {
			t.Errorf("err = %v", err)
		}
	})
}

func TestTransfer(t *testing.T) {
	ctx := context.Background()
	key, err := ParsePublicKey(payerKey)
	if err != nil {
		t.Fatal(err)
	}
	badge := mustResource(t, otherRes)
	acct := AccountByName("payments")
	req := AccountsTransferRequest{
		Amount:               mustAmount(t, "1000"),
		ResourceAddress:      mustResource(t, nativeRes),
		DestinationPublicKey: key,
		MaxFee:               2000,
	}

	f := newFakeWalletd(t, map[string]handler{
		MethodAuthRequest:      rawResult(`{"token":"jwt"}`),
		MethodAccountsTransfer: rawResult(`{"transaction_id":"` + txID1 + `","required_fees":null,"dry_run_result":null}`),
	})
	resp, err := f.client(t).Transfer(ctx, req)
	if err != nil || resp.TransactionID.String() != txID1 || resp.RequiredFees != nil || resp.DryRunResult != nil {
		t.Fatalf("Transfer = %+v, %v", resp, err)
	}
	if got := f.paramsOf(t, MethodAccountsTransfer); got != `{"account":null,"amount":"1000","resource_address":"`+nativeRes+`","destination_public_key":"`+payerKey+`","max_fee":2000,"proof_from_badge_resource":null,"dry_run":false}` {
		t.Errorf("params = %s", got)
	}
	if got := f.paramsOf(t, MethodAuthRequest); got != `{"permissions":[{"Transfer":["Create",null]}],"credentials":"None"}` {
		t.Errorf("auth.request params = %s", got)
	}

	named := req
	named.Account = &acct
	named.ProofFromBadgeResource = &badge
	named.DryRun = true
	f.setHandler(MethodAccountsTransfer, rawResult(`{"transaction_id":"`+txID2+`","required_fees":1500,"dry_run_result":{"fee_receipt":{}}}`))
	resp, err = f.client(t).Transfer(ctx, named)
	if err != nil || resp.RequiredFees == nil || *resp.RequiredFees != 1500 || string(resp.DryRunResult) != `{"fee_receipt":{}}` {
		t.Fatalf("dry run = %+v, %v", resp, err)
	}
	if got := f.paramsOf(t, MethodAccountsTransfer); got != `{"account":{"Name":"payments"},"amount":"1000","resource_address":"`+nativeRes+`","destination_public_key":"`+payerKey+`","max_fee":2000,"proof_from_badge_resource":"`+otherRes+`","dry_run":true}` {
		t.Errorf("params = %s", got)
	}

	// Refused before sending.
	n := len(f.Calls())
	for name, edit := range map[string]func(*AccountsTransferRequest){
		"zero amount":   func(r *AccountsTransferRequest) { r.Amount = ootle.Amount{} },
		"zero key":      func(r *AccountsTransferRequest) { r.DestinationPublicKey = PublicKey{} },
		"empty account": func(r *AccountsTransferRequest) { r.Account = &ComponentAddressOrName{} },
		"account name not UTF-8": func(r *AccountsTransferRequest) {
			ref := AccountByName("pay\xffments")
			r.Account = &ref
		},
	} {
		bad := req
		edit(&bad)
		if _, err := f.client(t).Transfer(ctx, bad); !errors.Is(err, ErrInvalidTransfer) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if len(f.Calls()) != n {
		t.Errorf("an invalid transfer was sent")
	}

	// Ambiguity.
	for code, ambiguous := range map[int]bool{404: false, 401: false, -32602: false, 1003: true, 500: true, 400: true} {
		f.setHandler(MethodAccountsTransfer, rpcError(code, "x"))
		_, err := f.client(t, WithAPIKey("k")).Transfer(ctx, req)
		if IsAmbiguousSubmit(err) != ambiguous {
			t.Errorf("code %d: err = %v, want ambiguous %v", code, err, ambiguous)
		}
		_, err = f.client(t, WithAPIKey("k")).Transfer(ctx, named) // a dry run
		if IsAmbiguousSubmit(err) {
			t.Errorf("code %d: dry run err = %v is ambiguous", code, err)
		}
	}
}

func TestBadgeUsageAndPayTo_JSON(t *testing.T) {
	res := mustResource(t, otherRes)
	nft, err := BadgeNonFungible(json.RawMessage(` {"resource_address":"` + otherRes + `","id":"str:gold"} `))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		v    any
		want string
	}{
		{BadgeUsage{}, `"None"`},
		{BadgeResource(res), `{"Resource":"` + otherRes + `"}`},
		{BadgeAmountOfResource(res, mustAmount(t, "3")), `{"AmountOfResource":{"resource":"` + otherRes + `","amount":"3"}}`},
		{nft, `{"NonFungible":{"resource_address":"` + otherRes + `","id":"str:gold"}}`},
		{PayTo{}, `"StealthPublicKey"`},
		{PayToStealthPublicKey(), `"StealthPublicKey"`},
	} {
		got, err := json.Marshal(tc.v)
		if err != nil || string(got) != tc.want {
			t.Errorf("Marshal(%#v) = %s, %v; want %s", tc.v, got, err, tc.want)
		}
	}
	if !(BadgeUsage{}).IsNone() || BadgeResource(res).IsNone() {
		t.Error("IsNone")
	}
	for _, bad := range []string{`null`, `[]`, `"x"`} {
		if _, err := BadgeNonFungible(json.RawMessage(bad)); err == nil {
			t.Errorf("BadgeNonFungible(%s) succeeded", bad)
		}
	}

	for _, ok := range []string{`"StealthPublicKey"`, `{"AccessRule":"AllowAll"}`, `{"TemplateFunction":{"template_address":"x","function":"f"}}`, `{"Conditions":[]}`} {
		p, err := PayToJSON(json.RawMessage(ok))
		if err != nil {
			t.Errorf("PayToJSON(%s): %v", ok, err)
			continue
		}
		var back PayTo
		if err := json.Unmarshal([]byte(ok), &back); err != nil || back.IsStealthPublicKey() != (ok == `"StealthPublicKey"`) {
			t.Errorf("Unmarshal(%s) = %+v, %v", ok, back, err)
		}
		if got, _ := json.Marshal(p); string(got) != ok {
			t.Errorf("round trip of %s = %s", ok, got)
		}
	}
	for _, bad := range []string{`null`, `"Other"`, `{}`, `{"Nope":1}`, `{"Conditions":null}`, `{"Conditions":[],"AccessRule":"AllowAll"}`} {
		if _, err := PayToJSON(json.RawMessage(bad)); err == nil {
			t.Errorf("PayToJSON(%s) succeeded", bad)
		}
	}
}
