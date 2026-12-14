package walletd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

func init() {
	registerTyped(map[string]string{MethodStealthUTXOsList: "ListStealthUTXOs"})
}

// OutputStatus is the wallet's status of one of its stealth outputs. A status
// this package does not know is kept as the daemon wrote it, and
// UTXO.CreditProblem refuses it.
//
// Upstream: crates/wallet/sdk/src/models/confidential_output.rs#OutputStatus
type OutputStatus string

// The output statuses.
const (
	// OutputUnspent: available for spending.
	OutputUnspent OutputStatus = "Unspent"
	// OutputSpent: spent. This does not show that this wallet spent it:
	// upstream also marks Spent an output it held as Invalid once whoever
	// holds its key spends it, and any output it holds, Invalid ones
	// included, when a freeze or unfreeze re-versions it. With walletd's
	// indexer_trust "verify", such a re-versioned output is held Unspent
	// again, without being validated again (see UTXO.CreditProblem).
	OutputSpent OutputStatus = "Spent"
	// OutputLockedForSpend: an input of a pending transaction of this
	// wallet; Spent once that is accepted.
	OutputLockedForSpend OutputStatus = "LockedForSpend"
	// OutputLockedUnconfirmed: an output of a pending transaction; Unspent
	// once that is accepted.
	OutputLockedUnconfirmed OutputStatus = "LockedUnconfirmed"
	// OutputInvalid: the wallet could not confirm the output as this
	// account's own, so it does not count it in the balance and will not
	// spend it. Upstream stores as Invalid an output that decrypts under
	// the account's view key but whose spend key is not the account's
	// stealth address (the Key may be the payer's own), and an output with
	// a condition tree seen by a view-only account
	// (crates/wallet/sdk/src/apis/stealth_outputs.rs, validate_utxo). Its
	// value and memo are still shown, decrypted, and someone else may be
	// able to spend it. Never credit it. With walletd's indexer_trust
	// "verify", a freeze or unfreeze turns it Spent and then Unspent
	// without validating it again, so it can later be listed Unspent (see
	// UTXO.CreditProblem).
	OutputInvalid OutputStatus = "Invalid"
	// OutputBurnt: the resource's issuer burnt the output; its value is
	// destroyed.
	OutputBurnt OutputStatus = "Burnt"
)

// UTXO is a stealth output the wallet holds, as stealth_utxos.list returns it.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#UtxoInfo
type UTXO struct {
	Address UTXOAddress `json:"address"`
	// Value is in the resource's smallest unit.
	Value  ootle.Amount `json:"value"`
	Status OutputStatus `json:"status"`
	// Memo is the memo the sender attached, decrypted, if any. It is chosen
	// by the payer and proves nothing. It is nil too when the memo did not
	// decode: MemoErr says why.
	Memo *ootle.Memo `json:"memo"`
	// SenderAddress is the Ootle address a SenderAddress memo names, as the
	// daemon wrote it, if any. It is kept as text because the payer chooses
	// its bytes: Sender parses it, and a value that does not parse must not
	// make the whole list unreadable.
	SenderAddress *string `json:"sender_address"`
	// Auth is how the output may be spent. Only ootle.SpendAuthKey leaves it
	// to a single key, and the payer chooses that key: the wallet marks an
	// output whose key is not the account's OutputInvalid (see
	// CreditProblem).
	Auth ootle.SpendAuthorization `json:"auth"`
	// IsBurnt is set when the resource's issuer burnt the output.
	IsBurnt bool `json:"is_burnt"`
	// IsFrozen is set while the resource's issuer has frozen the output:
	// nobody can spend it until it is unfrozen.
	IsFrozen bool `json:"is_frozen"`
	// IsOnChain is set once the output is confirmed on chain.
	IsOnChain bool `json:"is_on_chain"`

	// memoRaw is the memo exactly as received, for DestinationTag.
	memoRaw json.RawMessage
	// memoErr is why the received memo did not decode, if it did not.
	memoErr error
}

// utxoWire is the wire form of UTXO, decoded in one pass. An absent member
// and a null one both decode to nil, and UnmarshalJSON refuses either where
// upstream requires the member.
type utxoWire struct {
	Address       *UTXOAddress              `json:"address"`
	Value         *ootle.Amount             `json:"value"`
	Status        *OutputStatus             `json:"status"`
	Memo          json.RawMessage           `json:"memo"`
	SenderAddress *string                   `json:"sender_address"`
	Auth          *ootle.SpendAuthorization `json:"auth"`
	IsBurnt       *bool                     `json:"is_burnt"`
	IsFrozen      *bool                     `json:"is_frozen"`
	IsOnChain     *bool                     `json:"is_on_chain"`
}

// UnmarshalJSON decodes the output, requiring every non-optional member.
//
// The memo is decoded tolerantly: one that does not decode (for example a
// kind a newer daemon added) leaves Memo nil and is reported by MemoErr, so
// one odd output does not fail a whole list. DestinationTag still reads it.
func (u *UTXO) UnmarshalJSON(data []byte) error {
	if isJSONNull(data) {
		return errors.New("walletd: UTXO is null")
	}
	var w utxoWire
	if err := json.Unmarshal(data, &w); err != nil {
		return fmt.Errorf("walletd: UTXO: %w", trimPrefix(err))
	}
	for _, m := range []struct {
		name    string
		missing bool
	}{
		{"address", w.Address == nil},
		{"value", w.Value == nil},
		{"status", w.Status == nil},
		{"auth", w.Auth == nil},
		{"is_burnt", w.IsBurnt == nil},
		{"is_frozen", w.IsFrozen == nil},
		{"is_on_chain", w.IsOnChain == nil},
	} {
		if m.missing {
			return fmt.Errorf("walletd: UTXO is missing %q, or it is null", m.name)
		}
	}
	*u = UTXO{
		Address:       *w.Address,
		Value:         *w.Value,
		Status:        *w.Status,
		SenderAddress: w.SenderAddress,
		Auth:          *w.Auth,
		IsBurnt:       *w.IsBurnt,
		IsFrozen:      *w.IsFrozen,
		IsOnChain:     *w.IsOnChain,
		memoRaw:       nullToNil(w.Memo),
	}
	if u.memoRaw != nil {
		var m ootle.Memo
		if err := json.Unmarshal(u.memoRaw, &m); err != nil {
			u.memoErr = fmt.Errorf("walletd: UTXO memo: %w", trimPrefix(err))
		} else {
			u.Memo = &m
		}
	}
	return nil
}

// MemoErr returns why the output's memo did not decode, or nil when it
// decoded or there is none. Memo is then nil, but DestinationTag still reads
// the memo as received.
func (u UTXO) MemoErr() error { return u.memoErr }

// Sender parses SenderAddress. It fails when there is none or it is not a
// valid Ootle address (ootle.ParseAddress also refuses keys that are not valid
// curve points, which upstream does not check). The address is the payer's
// claim, not proof of who paid.
func (u UTXO) Sender() (ootle.Address, error) {
	if u.SenderAddress == nil {
		return ootle.Address{}, errors.New("walletd: the output names no sender")
	}
	a, err := ootle.ParseAddress(*u.SenderAddress)
	if err != nil {
		return ootle.Address{}, fmt.Errorf("walletd: sender address: %w", err)
	}
	return a, nil
}

// DestinationTag returns the destination tag the output's memo carries, or
// nil (see ootle.MemoDestinationTag for the rules and caveats). It reads the
// memo as received, even one Memo could not hold (see MemoErr). It is chosen
// by the payer.
func (u UTXO) DestinationTag() []byte {
	raw := u.memoRaw
	if raw == nil {
		if u.Memo == nil {
			return nil
		}
		var err error
		if raw, err = u.Memo.MarshalJSON(); err != nil {
			return nil
		}
	}
	return ootle.MemoDestinationTag(raw)
}

// CreditProblem says why u must not be counted as a payment to the wallet's
// owner, or "" if it may be. resource is the resource payments are accepted
// in, in any form ootle.SameResource reads; "" skips that check. An output is
// counted only if it is not burnt, the wallet holds it as the account's own
// (status Unspent, LockedForSpend or LockedUnconfirmed), only a key can spend
// it (ootle.SpendAuthKey: a payer who pays with a condition tree naming their
// own key can take the output back after the goods have shipped), it is not
// frozen, and it is in resource. The checks run in that order and the first
// failing one is reported.
//
// SpendAuthKey alone does not show whose key it is: the payer chooses it. The
// wallet stores an output whose key is not the account's stealth address as
// Invalid, with its value and memo still shown, so Invalid is refused, as is
// any status this package does not know.
//
// Spent is refused too, because the list cannot show that this wallet spent
// the output: upstream also marks Spent an output it held as Invalid once its
// real key holder spends it, so a payer who paid with their own key and took
// the output back shows as Spent, Key, with the expected value and
// destination tag. Count an output when you first see it Unspent (or
// LockedForSpend) with no problem; one first seen Spent or Invalid needs
// manual review. An output counted that way stays counted when it later turns
// Spent: do not call CreditProblem again to take the count back.
//
// With walletd's indexer_trust "verify" (the default is "trust"), an Unspent
// Key output can still carry the payer's key when the payer can freeze or
// unfreeze it: the resource's Freeze rule admits them, or they own the
// resource. A freeze or unfreeze re-versions the UTXO; the wallet marks the
// output it holds Spent, an Invalid one included, and holds it Unspent again
// once the indexer proves the new version, without validating it again
// (tari-ootle crates/wallet/sdk_services/src/utxo_scanner/utxo_recovery.rs,
// settle_held_spent and store_found_utxo). Neither the list nor a record of
// the outputs once seen Invalid or Spent catches this: both states may last
// less than one poll. With "verify", accept payments only in a resource that
// no payer can freeze (its owner and Freeze rule admit only a party you
// trust; native XTR's Freeze rule is DenyAll), or review them by hand.
//
// IsOnChain is the caller's business: an output not yet on chain (for example
// LockedUnconfirmed, an output of the wallet's own pending transaction) may
// never be. Treat it as received only once IsOnChain is set.
func (u UTXO) CreditProblem(resource string) string {
	switch {
	case u.IsBurnt || u.Status == OutputBurnt:
		return "it is burnt: the resource's issuer destroyed its value"
	case u.Status == OutputInvalid:
		return "the wallet marked it Invalid: its spend key is not this account's stealth address (the payer may hold it), or a view-only account cannot rule out its conditions"
	case u.Status == OutputSpent:
		return "it is Spent: the list cannot show that this wallet spent it, as the wallet also marks Spent an output it held as Invalid once its real key holder spends it; count it only if you counted it while it was Unspent"
	case u.Status != OutputUnspent && u.Status != OutputLockedForSpend && u.Status != OutputLockedUnconfirmed:
		return fmt.Sprintf("its status %q is not one this package knows to be the account's own", u.Status)
	case u.Auth.Kind != ootle.SpendAuthKey:
		return fmt.Sprintf("its spend authorization is %s, not Key: the merchant's key alone does not control it, and whoever its conditions name may take it back", u.Auth.Kind)
	case u.IsFrozen:
		return "it is frozen: nobody can spend it until the resource's issuer unfreezes it"
	case resource != "" && !ootle.SameResource(u.Address.ResourceAddress.String(), resource):
		return fmt.Sprintf("it is in resource %q, not the resource invoices are paid in (%s)", u.Address.ResourceAddress.String(), resource)
	}
	return ""
}

// StealthUTXOsListRequest is the params of stealth_utxos.list. Nil filters are
// sent as null: every account, every status.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#StealthUtxosListRequest
type StealthUTXOsListRequest struct {
	ResourceAddress ootle.ResourceAddress   `json:"resource_address"`
	AccountAddress  *ootle.ComponentAddress `json:"account_address"`
	FilterByStatus  *OutputStatus           `json:"filter_by_status"`
}

// StealthUTXOsListResponse is the result of stealth_utxos.list, for use with
// Call. ListStealthUTXOs decodes it as a stream instead.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#StealthUtxosListResponse
type StealthUTXOsListResponse struct {
	UTXOs []UTXO `json:"utxos"`
}

// UnmarshalJSON decodes the response, requiring utxos.
func (r *StealthUTXOsListResponse) UnmarshalJSON(data []byte) error {
	type plain StealthUTXOsListResponse
	return decodeRequired("StealthUTXOsListResponse", data, (*plain)(r), "utxos")
}

// ListStealthUTXOs lists the wallet's stealth outputs of req.ResourceAddress
// (stealth_utxos.list), spent ones included unless req filters them, and
// returns those for which keep returns true (every one when keep is nil), in
// the daemon's order.
//
// The list is decoded as it arrives and only kept outputs are retained: it
// grows with every output an account has ever received, and anyone who knows
// an account's address can add to it by sending dust, so it can exceed any
// fixed response limit. The list as a whole is not limited by
// WithMaxResponseBytes, but each output is: one larger fails with
// jsonrpc.ErrResponseTooLarge. Bound the call with ctx. Every output is still checked for its required members; one that
// is malformed fails the whole call, so a partial list is never returned.
// keep must not retain the pointer it is given.
func (c *Client) ListStealthUTXOs(ctx context.Context, req StealthUTXOsListRequest, keep func(*UTXO) bool) ([]UTXO, error) {
	var kept []UTXO
	decode := streamListMember("utxos", func(_ int, raw json.RawMessage) error {
		var u UTXO
		// raw is one complete JSON value from the decoder: decode it
		// directly, without json.Unmarshal's second validity scan.
		if err := u.UnmarshalJSON(raw); err != nil {
			return err
		}
		if keep == nil || keep(&u) {
			kept = append(kept, u)
		}
		return nil
	})
	if err := c.callStream(ctx, MethodStealthUTXOsList, req, decode); err != nil {
		return nil, err
	}
	return kept, nil
}
