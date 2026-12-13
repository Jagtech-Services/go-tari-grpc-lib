package walletd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// TestErrors_PrefixedOnce: an error a Client method or UTXO.Sender returns
// starts with "walletd: " exactly once, however deeply the failure was nested,
// and still unwraps to the underlying error.
func TestErrors_PrefixedOnce(t *testing.T) {
	ctx := context.Background()
	noAddressID := newUTXO(utxoID2)
	noAddressID.id = ""
	for _, tc := range []struct {
		name string
		run  func(t *testing.T) error
		want string
	}{
		{"an output of a list", func(t *testing.T) error {
			f := newFakeWalletd(t, map[string]handler{MethodStealthUTXOsList: rawResult(utxoList(newUTXO(utxoID1), noAddressID))})
			_, err := f.client(t, WithAPIKey("k")).ListStealthUTXOs(ctx, StealthUTXOsListRequest{}, nil)
			return err
		}, `walletd: stealth_utxos.list: decode result: utxos[1]: UTXO: UTXOAddress: not 64 hex characters: utxo id`},
		{"an output's required member", func(t *testing.T) error {
			bad := newUTXO(utxoID2)
			bad.auth = "null"
			f := newFakeWalletd(t, map[string]handler{MethodStealthUTXOsList: rawResult(utxoList(bad))})
			_, err := f.client(t, WithAPIKey("k")).ListStealthUTXOs(ctx, StealthUTXOsListRequest{}, nil)
			return err
		}, `walletd: stealth_utxos.list: decode result: utxos[0]: UTXO is missing "auth"`},
		{"a result type's own decode error", func(t *testing.T) error {
			f := newFakeWalletd(t, map[string]handler{MethodAccountsGet: rawResult(`{"address":"` + walletAddr + `"}`)})
			_, err := f.client(t, WithAPIKey("k")).GetAccount(ctx, AccountByName("payments"))
			return err
		}, `walletd: accounts.get: decode result: AccountGetResponse is missing "account"`},
		{"the network read before a stealth transfer", func(t *testing.T) error {
			f := newFakeWalletd(t, map[string]handler{})
			_, err := f.client(t, WithAPIKey("k")).StealthTransfer(ctx, faucetTransfer(t))
			return err
		}, `walletd: accounts.stealth_transfer: reading the wallet's network: wallet.get_info: daemon error -32601`},
		{"anonymous auth", func(t *testing.T) error {
			f := newFakeWalletd(t, map[string]handler{MethodAuthRequest: rawResult(`{"token":null}`)})
			_, err := f.client(t).GetAccount(ctx, AccountByName("payments"))
			return err
		}, `walletd: accounts.get: anonymous auth: auth.request: decode result:`},
		{"a sender address", func(t *testing.T) error {
			_, err := UTXO{SenderAddress: new(string)}.Sender()
			if !errors.Is(err, ootle.ErrInvalidAddress) {
				t.Errorf("Sender error %v does not wrap ootle.ErrInvalidAddress", err)
			}
			return err
		}, `walletd: sender address: ootle: invalid address`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run(t)
			if err == nil {
				t.Fatal("no error")
			}
			msg := err.Error()
			if !strings.HasPrefix(msg, tc.want) {
				t.Errorf("err = %q, want it to start %q", msg, tc.want)
			}
			if n := strings.Count(msg, "walletd: "); n != 1 {
				t.Errorf("err = %q holds the prefix %d times", msg, n)
			}
		})
	}
}

// TestTrimPrefix_KeepsTheChain: removing a nested prefix from the text keeps
// errors.Is and errors.As working, and never touches the daemon's message.
func TestTrimPrefix_KeepsTheChain(t *testing.T) {
	// The daemon's message is kept as sent, even when it mimics the texts
	// that are trimmed.
	for _, inner := range []error{
		&jsonrpc.Error{Code: CodeNotFound, Message: "walletd: decode result: walletd: not ours"},
		fmt.Errorf("%s: %w", MethodAccountsGet, &jsonrpc.Error{Code: CodeNotFound, Message: "walletd: decode result: walletd: not ours"}),
	} {
		wrapped := wrapCallError(MethodAccountsGet, false, inner)
		if want := "walletd: " + inner.Error(); wrapped.Error() != want {
			t.Errorf("err = %q, want %q", wrapped, want)
		}
		if !IsNotFound(wrapped) {
			t.Errorf("IsNotFound(%v) = false", wrapped)
		}
	}
	decodeErr := fmt.Errorf("%s: decode result: %w", MethodAccountsGet, errors.New("walletd: T is null"))
	if got := wrapCallError(MethodAccountsGet, false, decodeErr); got.Error() != "walletd: accounts.get: decode result: T is null" || !errors.Is(got, decodeErr) {
		t.Errorf("err = %q", got)
	}

	sentinel := errors.New("walletd: boom")
	err := trimPrefix(sentinel)
	if err.Error() != "boom" || !errors.Is(err, sentinel) {
		t.Errorf("trimPrefix = %q, Is = %v", err, errors.Is(err, sentinel))
	}
	if mid := errors.New("x: walletd: y"); trimPrefix(mid) != mid {
		t.Error("trimPrefix changed text after the start")
	}
	plain := errors.New("plain")
	if trimPrefix(plain) != plain || trimPrefix(nil) != nil {
		t.Error("trimPrefix changed an error without the prefix")
	}
	// The same applies when a value is decoded on its own.
	var u UTXO
	err = json.Unmarshal([]byte(`{"address":{"resource_address":"`+nativeRes+`"}}`), &u)
	if err == nil || strings.Count(err.Error(), "walletd: ") != 1 {
		t.Errorf("err = %v", err)
	}
}
