package walletd

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// slowly answers with result after delay, as a daemon handler that waits for
// its transaction to finalize does.
func slowly(delay time.Duration, result string) handler {
	return func(rpcCall) reply {
		time.Sleep(delay)
		return reply{result: json.RawMessage(result)}
	}
}

// TestFinalizingMethods_OutwaitTheDefaultTimeout: a method whose handler waits
// for finalization (up to 5 minutes in the daemon) is not cut off by the
// client's default timeout when ctx has no deadline, so a definitive answer
// that comes late is not turned into an ambiguous error.
func TestFinalizingMethods_OutwaitTheDefaultTimeout(t *testing.T) {
	const defaultTimeout, delay = 100 * time.Millisecond, 400 * time.Millisecond
	transferResult := `{"transaction_id":"` + txID1 + `","required_fees":null,"dry_run_result":null}`
	payer, _ := ParsePublicKey(payerKey)
	transfer := AccountsTransferRequest{
		Amount: mustAmount(t, "1000"), ResourceAddress: mustResource(t, nativeRes), DestinationPublicKey: payer, MaxFee: 2000,
	}
	f := newFakeWalletd(t, map[string]handler{
		MethodAccountsTransfer: slowly(delay, transferResult),
		MethodNFTsTransfer:     slowly(delay, `{"transaction_id":"`+txID1+`"}`),
		MethodAccountsGet:      slowly(delay, accountJSON),
	})
	c := f.client(t, WithAPIKey("tw_key"), WithDefaultTimeout(defaultTimeout))

	t.Run("Transfer", func(t *testing.T) {
		resp, err := c.Transfer(context.Background(), transfer)
		if err != nil || resp.TransactionID.String() != txID1 {
			t.Fatalf("Transfer = %+v, %v", resp, err)
		}
	})
	t.Run("Call", func(t *testing.T) {
		var out json.RawMessage
		if err := c.Call(context.Background(), MethodNFTsTransfer, map[string]any{}, &out); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a deadline on ctx is kept", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
		defer cancel()
		_, err := c.Transfer(ctx, transfer)
		if err == nil || !IsAmbiguousSubmit(err) {
			t.Fatalf("err = %v, want an ambiguous timeout", err)
		}
	})
	t.Run("other methods keep the default timeout", func(t *testing.T) {
		_, err := c.GetAccount(context.Background(), AccountByName("payments"))
		if err == nil || !isContextError(err) {
			t.Fatalf("err = %v, want the default timeout", err)
		}
	})
}

func TestFinalizeDeadline(t *testing.T) {
	c := &Client{defaultTimeout: time.Minute}
	deadlineIn := func(ctx context.Context) time.Duration {
		d, ok := ctx.Deadline()
		if !ok {
			return 0
		}
		return time.Until(d).Round(time.Minute)
	}
	for method := range finalizingMethods {
		ctx, cancel := c.finalizeDeadline(context.Background(), method)
		if got := deadlineIn(ctx); got != 6*time.Minute {
			t.Errorf("%s: deadline in %s", method, got)
		}
		cancel()
		if mi, _ := lookupMethod(method); !mi.Submits {
			t.Errorf("%s does not submit", method)
		}
	}
	long := &Client{defaultTimeout: 10 * time.Minute}
	ctx, cancel := long.finalizeDeadline(context.Background(), MethodAccountsTransfer)
	if got := deadlineIn(ctx); got != 10*time.Minute {
		t.Errorf("a longer default timeout is shortened to %s", got)
	}
	cancel()
	ctx, cancel = c.finalizeDeadline(context.Background(), MethodTransactionsSubmit)
	if _, ok := ctx.Deadline(); ok {
		t.Error("transactions.submit does not wait for finalization")
	}
	cancel()
}
