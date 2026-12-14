package walletd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

func init() {
	registerTyped(map[string]string{
		MethodAccountsTransfer:        "Transfer",
		MethodAccountsStealthTransfer: "StealthTransfer",
	})
}

// ErrInvalidTransfer is wrapped into the error of a Transfer or
// StealthTransfer that the client refused to send. Such a call never reaches
// the daemon.
var ErrInvalidTransfer = errors.New("walletd: invalid transfer")

func invalidTransfer(method, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", ErrInvalidTransfer, method, fmt.Sprintf(format, args...))
}

// AccountsTransferRequest is the params of accounts.transfer: a revealed
// transfer of Amount of ResourceAddress to the account owned by
// DestinationPublicKey. A nil Account (sent as null) means the wallet's
// default account.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsTransferRequest
type AccountsTransferRequest struct {
	Account              *ComponentAddressOrName `json:"account"`
	Amount               ootle.Amount            `json:"amount"`
	ResourceAddress      ootle.ResourceAddress   `json:"resource_address"`
	DestinationPublicKey PublicKey               `json:"destination_public_key"`
	// MaxFee is the most the transaction may pay in fees.
	MaxFee uint64 `json:"max_fee"`
	// ProofFromBadgeResource, if set, is a resource the account proves it
	// holds to authorize the withdrawal.
	ProofFromBadgeResource *ootle.ResourceAddress `json:"proof_from_badge_resource"`
	// DryRun runs the transfer without submitting it.
	DryRun bool `json:"dry_run"`
}

// AccountsTransferResponse is the result of accounts.transfer.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsTransferResponse
type AccountsTransferResponse struct {
	TransactionID TransactionID `json:"transaction_id"`
	// RequiredFees is the fee a dry run found; nil for a submission.
	RequiredFees *uint64 `json:"required_fees"`
	// DryRunResult is a dry run's engine result (upstream ExecuteResult),
	// nil for a submission.
	DryRunResult json.RawMessage `json:"dry_run_result"`
}

// UnmarshalJSON decodes the response, requiring transaction_id.
func (r *AccountsTransferResponse) UnmarshalJSON(data []byte) error {
	type plain AccountsTransferResponse
	if err := decodeRequired("AccountsTransferResponse", data, (*plain)(r), "transaction_id"); err != nil {
		return err
	}
	r.DryRunResult = nullToNil(r.DryRunResult)
	return nil
}

// Transfer makes a revealed transfer (accounts.transfer) and, unless
// req.DryRun is set, waits for the daemon to finalize it. The daemon waits up
// to 5 minutes for finalization before answering 1003, so when ctx has no
// deadline the call gets 6 minutes (or the client's default timeout, if
// longer) instead of the default. A deadline on ctx is never extended: one
// that ends before the daemon answers makes a submitted transfer ambiguous,
// and the error then carries no transaction id (the daemon returns it only
// on success).
//
// Before sending, it refuses (with ErrInvalidTransfer) a zero amount, a zero
// destination key and an empty account reference; upstream does not check
// the first two.
//
// When the call fails but may have submitted the transaction, the error wraps
// ErrAmbiguousSubmit: a timeout or transport failure after sending, code 1003
// (the daemon stopped waiting; the transaction may still finalize), code 500
// (the daemon reports a rejection after submitting) and any other answer not
// proven to come before submission. Codes 401, -32602 and 404 (no such account)
// are raised before anything is submitted. A dry run's errors are never
// ambiguous.
func (c *Client) Transfer(ctx context.Context, req AccountsTransferRequest) (AccountsTransferResponse, error) {
	if req.Account != nil {
		if err := req.Account.validate(); err != nil {
			return AccountsTransferResponse{}, invalidTransfer(MethodAccountsTransfer, "account: %v", trimPrefix(err))
		}
	}
	switch {
	case req.Amount.IsZero():
		return AccountsTransferResponse{}, invalidTransfer(MethodAccountsTransfer, "amount is zero")
	case req.DestinationPublicKey.IsZero():
		return AccountsTransferResponse{}, invalidTransfer(MethodAccountsTransfer, "destination public key is zero")
	}
	var resp AccountsTransferResponse
	if err := c.call(ctx, MethodAccountsTransfer, req, &resp, withDryRun(req.DryRun)); err != nil {
		return AccountsTransferResponse{}, err
	}
	return resp, nil
}

// UTXOInputSelection is how a transfer chooses the inputs it spends.
//
// Upstream: crates/wallet/sdk/src/apis/confidential_transfer.rs#UtxoInputSelection
type UTXOInputSelection string

// The input selection strategies.
const (
	// InputsConfidentialOnly spends only blinded outputs.
	InputsConfidentialOnly UTXOInputSelection = "ConfidentialOnly"
	// InputsRevealedOnly spends only revealed funds.
	InputsRevealedOnly UTXOInputSelection = "RevealedOnly"
	// InputsPreferRevealed spends revealed funds first.
	InputsPreferRevealed UTXOInputSelection = "PreferRevealed"
	// InputsPreferConfidential spends blinded outputs first.
	InputsPreferConfidential UTXOInputSelection = "PreferConfidential"
)

func (s UTXOInputSelection) valid() bool {
	switch s {
	case InputsConfidentialOnly, InputsRevealedOnly, InputsPreferRevealed, InputsPreferConfidential:
		return true
	}
	return false
}

// PayFeeWithSwapParams pays a transfer's fee by swapping another resource for
// Tari in a swap pool.
//
// Upstream: crates/wallet/sdk/src/apis/stealth_transfer/params.rs#PayFeeWithSwapParams
type PayFeeWithSwapParams struct {
	PoolAddress   ootle.ComponentAddress `json:"pool_address"`
	InputResource ootle.ResourceAddress  `json:"input_resource"`
	// InputAmount is exactly how much of InputResource is swapped; it must
	// be positive (estimate it with swap_pools.get_exchange_rate).
	InputAmount        ootle.Amount `json:"input_amount"`
	MinXTROutputAmount ootle.Amount `json:"min_xtr_output_amount"`
}

// TransferFeeParams is how a stealth transfer pays its fee. A nil
// PayFeeWithSwap is sent as null.
//
// Upstream: crates/wallet/sdk/src/apis/stealth_transfer/params.rs#TransferFeeParams
type TransferFeeParams struct {
	InputSelection UTXOInputSelection    `json:"input_selection"`
	PayFeeWithSwap *PayFeeWithSwapParams `json:"pay_fee_with_swap"`
}

// BadgeUsage is the badge a stealth transfer proves it holds. The zero value
// is None (no badge). Build others with BadgeResource, BadgeNonFungible and
// BadgeAmountOfResource.
//
// Upstream: crates/wallet/sdk/src/apis/stealth_transfer/params.rs#BadgeUsage
type BadgeUsage struct {
	kind     string
	resource ootle.ResourceAddress
	amount   ootle.Amount
	nft      json.RawMessage
}

// BadgeResource uses a resource as the badge.
func BadgeResource(r ootle.ResourceAddress) BadgeUsage {
	return BadgeUsage{kind: "Resource", resource: r}
}

// BadgeAmountOfResource uses amount of resource as the badge.
func BadgeAmountOfResource(resource ootle.ResourceAddress, amount ootle.Amount) BadgeUsage {
	return BadgeUsage{kind: "AmountOfResource", resource: resource, amount: amount}
}

// BadgeNonFungible uses one NFT as the badge. nft is the upstream
// NonFungibleAddress in its JSON form ({"resource_address": ..., "id": ...}).
func BadgeNonFungible(nft json.RawMessage) (BadgeUsage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(nft, &obj); err != nil || obj == nil {
		return BadgeUsage{}, errors.New("walletd: a non-fungible badge must be a JSON object")
	}
	return BadgeUsage{kind: "NonFungible", nft: append(json.RawMessage(nil), bytes.TrimSpace(nft)...)}, nil
}

// IsNone reports whether b is None (no badge).
func (b BadgeUsage) IsNone() bool { return b.kind == "" }

// MarshalJSON returns the externally tagged form: "None",
// {"Resource":"resource_..."}, {"NonFungible":{...}} or
// {"AmountOfResource":{"resource":"resource_...","amount":"..."}}.
func (b BadgeUsage) MarshalJSON() ([]byte, error) {
	switch b.kind {
	case "":
		return []byte(`"None"`), nil
	case "Resource":
		return json.Marshal(map[string]ootle.ResourceAddress{"Resource": b.resource})
	case "NonFungible":
		return json.Marshal(map[string]json.RawMessage{"NonFungible": b.nft})
	case "AmountOfResource":
		return json.Marshal(map[string]any{"AmountOfResource": struct {
			Resource ootle.ResourceAddress `json:"resource"`
			Amount   ootle.Amount          `json:"amount"`
		}{b.resource, b.amount}})
	}
	return nil, fmt.Errorf("walletd: unknown badge usage %q", b.kind)
}

// PayTo is how a created stealth output is gated for spending. The zero value
// is StealthPublicKey, upstream's default and the only form that leaves the
// output to the recipient's key alone. The condition-tree variants
// (AccessRule, TemplateFunction, Conditions) are built from their upstream
// JSON with PayToJSON.
//
// Upstream: crates/wallet/crypto/src/pay_to.rs#PayTo
type PayTo struct {
	raw json.RawMessage
}

// PayToStealthPublicKey is the StealthPublicKey variant (the zero PayTo).
func PayToStealthPublicKey() PayTo { return PayTo{} }

// PayToJSON builds a PayTo from its upstream JSON form: "StealthPublicKey",
// or a one-member object {"AccessRule": ...}, {"TemplateFunction": ...} or
// {"Conditions": [...]}. The variant's body is not checked here; the daemon
// checks it.
func PayToJSON(raw json.RawMessage) (PayTo, error) {
	raw = bytes.TrimSpace(raw)
	if string(raw) == `"StealthPublicKey"` {
		return PayTo{}, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || len(obj) != 1 {
		return PayTo{}, errors.New(`walletd: pay_to must be "StealthPublicKey" or a one-member object`)
	}
	for variant, body := range obj {
		switch variant {
		case "AccessRule", "TemplateFunction", "Conditions":
			if isJSONNull(body) {
				return PayTo{}, fmt.Errorf("walletd: pay_to %s has no body", variant)
			}
		default:
			return PayTo{}, fmt.Errorf("walletd: unknown pay_to variant %q", variant)
		}
	}
	return PayTo{raw: append(json.RawMessage(nil), raw...)}, nil
}

// IsStealthPublicKey reports whether p is the StealthPublicKey variant.
func (p PayTo) IsStealthPublicKey() bool { return p.raw == nil }

// MarshalJSON returns the upstream JSON form.
func (p PayTo) MarshalJSON() ([]byte, error) {
	if p.raw == nil {
		return []byte(`"StealthPublicKey"`), nil
	}
	return p.raw, nil
}

// UnmarshalJSON reads the upstream JSON form (see PayToJSON).
func (p *PayTo) UnmarshalJSON(data []byte) error {
	v, err := PayToJSON(data)
	if err != nil {
		return err
	}
	*p = v
	return nil
}

// StealthTransfer is one output of a stealth transfer. The daemon refuses
// unknown members for this type, so it is sent with exactly these seven (the
// optional ones omitted when unset).
//
// Upstream: clients/wallet_daemon_client/src/types.rs#StealthTransfer
type StealthTransfer struct {
	// DestinationAddress is the recipient. Its destination tag, if any, is
	// used when DestinationTag is nil.
	DestinationAddress ootle.Address `json:"destination_address"`
	// BlindedOutputAmount goes to a new stealth output.
	BlindedOutputAmount uint64 `json:"blinded_output_amount"`
	// RevealedOutputAmount is deposited in the recipient's account.
	RevealedOutputAmount ootle.Amount `json:"revealed_output_amount"`
	// OutputMemo is encrypted to the recipient.
	OutputMemo *ootle.Memo `json:"output_memo,omitempty"`
	// PayTo gates the blinded output's spending.
	PayTo PayTo `json:"pay_to"`
	// AttachSenderAddress replaces the memo with the sender's address (and
	// the destination tag).
	AttachSenderAddress bool `json:"attach_sender_address"`
	// DestinationTag overrides the destination address's tag; "" sends no
	// tag at all.
	DestinationTag *string `json:"destination_tag,omitempty"`
}

// StealthTransferRequest is the params of accounts.stealth_transfer.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#StealthTransferRequest
type StealthTransferRequest struct {
	OwnerAccount   ComponentAddressOrName `json:"owner_account"`
	FeeParams      TransferFeeParams      `json:"fee_params"`
	InputSelection UTXOInputSelection     `json:"input_selection"`
	// Inputs, if set, are the only UTXOs input selection may spend: the
	// inputs a dry run reported, sent with MaxFee set to its RequiredFees.
	// Omitted when nil.
	Inputs          []UTXOAddress         `json:"inputs,omitempty"`
	ResourceAddress ootle.ResourceAddress `json:"resource_address"`
	// BadgeUsage is omitted when None.
	BadgeUsage BadgeUsage        `json:"badge_usage,omitempty"`
	Transfers  []StealthTransfer `json:"transfers"`
	// MaxFee is the most the transaction may pay in fees.
	MaxFee uint64 `json:"max_fee"`
	// DryRun builds and runs the transfer without submitting it.
	DryRun bool `json:"dry_run"`
}

// MarshalJSON writes the request as upstream serializes it: inputs omitted
// when nil and badge_usage omitted when None.
func (r StealthTransferRequest) MarshalJSON() ([]byte, error) {
	type wire struct {
		OwnerAccount    ComponentAddressOrName `json:"owner_account"`
		FeeParams       TransferFeeParams      `json:"fee_params"`
		InputSelection  UTXOInputSelection     `json:"input_selection"`
		Inputs          []UTXOAddress          `json:"inputs,omitempty"`
		ResourceAddress ootle.ResourceAddress  `json:"resource_address"`
		BadgeUsage      *BadgeUsage            `json:"badge_usage,omitempty"`
		Transfers       []StealthTransfer      `json:"transfers"`
		MaxFee          uint64                 `json:"max_fee"`
		DryRun          bool                   `json:"dry_run"`
	}
	w := wire{
		OwnerAccount:    r.OwnerAccount,
		FeeParams:       r.FeeParams,
		InputSelection:  r.InputSelection,
		Inputs:          r.Inputs,
		ResourceAddress: r.ResourceAddress,
		Transfers:       r.Transfers,
		MaxFee:          r.MaxFee,
		DryRun:          r.DryRun,
	}
	if !r.BadgeUsage.IsNone() {
		b := r.BadgeUsage
		w.BadgeUsage = &b
	}
	if w.Transfers == nil {
		w.Transfers = []StealthTransfer{}
	}
	return json.Marshal(w)
}

// StealthTransferResponse is the result of accounts.stealth_transfer.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#StealthTransferResponse
type StealthTransferResponse struct {
	TransactionID TransactionID `json:"transaction_id"`
	// RequiredFees is the fee to submit this transfer with; dry runs only.
	RequiredFees *uint64 `json:"required_fees"`
	// Inputs are the UTXOs the dry run spent; pass them back as
	// StealthTransferRequest.Inputs (with MaxFee set to RequiredFees) to
	// spend exactly those. Dry runs only.
	Inputs []UTXOAddress `json:"inputs"`
	// DryRunResult is a dry run's engine result (upstream ExecuteResult).
	DryRunResult json.RawMessage `json:"dry_run_result"`
}

// UnmarshalJSON decodes the response, requiring transaction_id.
func (r *StealthTransferResponse) UnmarshalJSON(data []byte) error {
	type plain StealthTransferResponse
	if err := decodeRequired("StealthTransferResponse", data, (*plain)(r), "transaction_id"); err != nil {
		return err
	}
	r.DryRunResult = nullToNil(r.DryRunResult)
	return nil
}

// maxBlindedOutputs is upstream MAX_LAZY_BP_AGG_FACTORS
// (crates/engine_types/src/crypto/helpers.rs): the most outputs with a blinded
// amount one request may name, which the daemon checks before it spawns the
// build (a -32602 refusal; crates/wallet/sdk/src/apis/stealth_transfer/
// params.rs).
//
// It is not the whole limit. When the daemon builds the transfer it adds a
// change output to the transfer statement whenever the inputs exceed what the
// statement spends (crates/wallet/sdk/src/apis/stealth_transfer/api.rs,
// transfer), and the statement's range proof cannot aggregate more than 16
// outputs (crates/wallet/crypto/src/bullet_proof.rs). That failure comes from
// the spawned build, so 16 blinded outputs plus change fail as a 500, which
// is ambiguous. This package cannot tell whether there will be change (input
// selection and the fee's shape are the daemon's), so it checks only the 16.
const maxBlindedOutputs = 16

// validateStealthTransfer checks req as upstream's handler does before it
// builds anything (prepare_stealth_transfer_params and
// StealthTransferParams::validate), plus the stricter checks noted inline.
func validateStealthTransfer(req StealthTransferRequest, network ootle.Network) error {
	const m = MethodAccountsStealthTransfer
	if err := req.OwnerAccount.validate(); err != nil {
		return invalidTransfer(m, "owner_account: %v", trimPrefix(err))
	}
	if !req.InputSelection.valid() {
		return invalidTransfer(m, "unknown input_selection %q", req.InputSelection)
	}
	if !req.FeeParams.InputSelection.valid() {
		return invalidTransfer(m, "unknown fee_params.input_selection %q", req.FeeParams.InputSelection)
	}
	if swap := req.FeeParams.PayFeeWithSwap; swap != nil && swap.InputAmount.IsZero() {
		return invalidTransfer(m, "pay_fee_with_swap.input_amount must be positive")
	}
	// Stricter than upstream: an empty (not nil) inputs list cannot be
	// sent, since nil is how "no restriction" is spelled and the two would
	// be easy to confuse.
	if req.Inputs != nil && len(req.Inputs) == 0 {
		return invalidTransfer(m, "inputs is empty; use nil to let selection choose")
	}
	if len(req.Transfers) == 0 {
		return invalidTransfer(m, "at least one transfer is required")
	}
	blinded := 0
	total := ootle.AmountFromUint64(req.MaxFee)
	for i, t := range req.Transfers {
		if t.DestinationAddress.IsZero() {
			return invalidTransfer(m, "transfers[%d]: no destination address", i)
		}
		if got := t.DestinationAddress.Network(); got != network {
			return invalidTransfer(m, "transfers[%d]: destination address is on %s, the wallet is on %s", i, got, network)
		}
		if t.BlindedOutputAmount == 0 && t.RevealedOutputAmount.IsZero() {
			return invalidTransfer(m, "transfers[%d]: amount is zero", i)
		}
		if t.BlindedOutputAmount > 0 {
			blinded++
		} else if !t.PayTo.IsStealthPublicKey() {
			return invalidTransfer(m, "transfers[%d]: pay_to gates a blinded output, and this transfer has none", i)
		}
		var ok bool
		if total, ok = total.Add(t.RevealedOutputAmount); ok {
			total, ok = total.Add(ootle.AmountFromUint64(t.BlindedOutputAmount))
		}
		if !ok {
			return invalidTransfer(m, "total amount plus max_fee overflows")
		}
		if t.OutputMemo != nil {
			if err := t.OutputMemo.Validate(); err != nil {
				return invalidTransfer(m, "transfers[%d]: output_memo: %v", i, err)
			}
		}
		// The tag the daemon will use: an explicit one ("" for none), or
		// the destination address's own.
		var tag []byte
		if t.DestinationTag != nil {
			// encoding/json would replace each invalid byte with U+FFFD,
			// so the recipient's output would carry another tag than
			// the one the caller passed.
			if !utf8.ValidString(*t.DestinationTag) {
				return invalidTransfer(m, "transfers[%d]: destination tag is not valid UTF-8", i)
			}
			tag = []byte(*t.DestinationTag)
		} else {
			tag = t.DestinationAddress.DestinationTag()
		}
		if len(tag) > ootle.MaxDestinationTagLen {
			return invalidTransfer(m, "transfers[%d]: destination tag is %d bytes, more than %d", i, len(tag), ootle.MaxDestinationTagLen)
		}
		if t.AttachSenderAddress {
			// Stricter than upstream, which silently drops output_memo
			// when it attaches the sender's address.
			if t.OutputMemo != nil {
				return invalidTransfer(m, "transfers[%d]: output_memo would be replaced by the sender address", i)
			}
			continue
		}
		if len(tag) > 0 && t.OutputMemo != nil {
			// The daemon combines the tag with the memo's bytes, which must
			// be a Message or Bytes memo, and truncates bytes that do not
			// fit. Stricter than upstream: refuse instead of truncating.
			var body []byte
			switch t.OutputMemo.Kind() {
			case ootle.MemoMessage, ootle.MemoBytes:
				body = t.OutputMemo.Bytes()
			default:
				return invalidTransfer(m, "transfers[%d]: a destination tag can only be combined with a Message or Bytes memo", i)
			}
			if 1+len(tag)+len(body) > ootle.MaxMemoLen {
				return invalidTransfer(m, "transfers[%d]: destination tag and memo are %d bytes, more than %d", i, 1+len(tag)+len(body), ootle.MaxMemoLen)
			}
		}
	}
	if blinded > maxBlindedOutputs {
		return invalidTransfer(m, "%d outputs have a blinded amount, more than %d", blinded, maxBlindedOutputs)
	}
	return nil
}

// StealthTransfer makes a stealth transfer (accounts.stealth_transfer) and,
// unless req.DryRun is set, submits it.
//
// Before sending, it checks req as the daemon would and refuses (with
// ErrInvalidTransfer) what the daemon would refuse or silently change: an
// empty owner account or transfer list, an account name or destination tag
// that is not valid UTF-8 (encoding/json would send it altered), a
// destination on another network
// than the daemon's (from WithNetwork, or else asked with wallet.get_info), a
// zero amount, a pay_to condition on a transfer with no blinded output, an
// invalid memo, a destination tag over 64 bytes, a memo the destination tag
// cannot be combined with or that would be truncated, a memo that the sender
// address would replace, more than 16 blinded outputs, and amounts that
// overflow.
//
// The daemon counts the change output too: a statement holds at most 16
// blinded outputs including change, and the daemon finds out only when it
// builds the transfer, in a task that outlives the call. Over that limit a
// dry run fails (not ambiguous), but a submission fails with a 500 that is
// reported as ambiguous, though nothing was submitted. Send at most 15
// blinded outputs unless you know there will be no change.
//
// In anonymous mode it also requests StealthUtxos(Read) when req.Inputs is
// set, as the daemon then requires.
//
// When the call fails but may have submitted the transaction, the error wraps
// ErrAmbiguousSubmit. Only codes 401 and -32602 (and failures before sending)
// are certain to come before submission: an unknown owner account is a 500,
// which is reported as ambiguous. A dry run's errors are never ambiguous.
func (c *Client) StealthTransfer(ctx context.Context, req StealthTransferRequest) (StealthTransferResponse, error) {
	var network ootle.Network
	if c.network != nil {
		network = *c.network
	} else {
		info, err := c.WalletInfo(ctx)
		if err != nil {
			return StealthTransferResponse{}, fmt.Errorf("walletd: %s: reading the wallet's network: %w", MethodAccountsStealthTransfer, trimPrefix(err))
		}
		if network, err = info.NetworkID(); err != nil {
			return StealthTransferResponse{}, fmt.Errorf("walletd: %s: %w", MethodAccountsStealthTransfer, trimPrefix(err))
		}
	}
	if err := validateStealthTransfer(req, network); err != nil {
		return StealthTransferResponse{}, err
	}
	opts := []CallOption{withDryRun(req.DryRun)}
	if req.Inputs != nil {
		opts = append(opts, WithAnonymousPermissions(PermTransfer(CrudCreate, nil), PermStealthUtxos(CrudRead, nil)))
	}
	var resp StealthTransferResponse
	if err := c.call(ctx, MethodAccountsStealthTransfer, req, &resp, opts...); err != nil {
		return StealthTransferResponse{}, err
	}
	return resp, nil
}
