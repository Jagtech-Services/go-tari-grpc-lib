package walletd

import (
	"context"
	"errors"
	"fmt"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

func init() {
	registerTyped(map[string]string{
		MethodAccountsGetBalances:       "GetBalances",
		MethodAccountsGetBalanceChanges: "GetBalanceChanges",
	})
}

// AccountsGetBalancesRequest is the params of accounts.get_balances. A nil
// Account (sent as null) means the wallet's default account.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsGetBalancesRequest
type AccountsGetBalancesRequest struct {
	Account *ComponentAddressOrName `json:"account"`
	// Refresh makes the daemon rescan the account's vaults first.
	Refresh bool `json:"refresh"`
}

// AccountsGetBalancesResponse is the result of accounts.get_balances.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsGetBalancesResponse
type AccountsGetBalancesResponse struct {
	// Address is the account's component address.
	Address  ootle.ComponentAddress `json:"address"`
	Balances []BalanceEntry         `json:"balances"`
}

// UnmarshalJSON decodes the response, requiring both members.
func (r *AccountsGetBalancesResponse) UnmarshalJSON(data []byte) error {
	type plain AccountsGetBalancesResponse
	return decodeRequired("AccountsGetBalancesResponse", data, (*plain)(r), "address", "balances")
}

// Find returns the balance entry of resource, if the account has one.
func (r AccountsGetBalancesResponse) Find(resource ootle.ResourceAddress) (BalanceEntry, bool) {
	for _, b := range r.Balances {
		if b.ResourceAddress == resource {
			return b, true
		}
	}
	return BalanceEntry{}, false
}

// BalanceEntry is an account's balance of one resource. For a stealth or
// confidential resource, Balance is the revealed part and
// ConfidentialBalance the blinded part. For a stealth resource,
// ConfidentialBalance is the sum of every Unspent, non-burnt stealth output
// the wallet holds for the account (accounts.get_balances): frozen outputs,
// outputs a view-only account cannot spend and outputs whose condition tree
// a payer may still satisfy are included. Their sum (Total) is therefore
// neither a spendable nor a creditable figure. For received payments use
// ListStealthUTXOs with UTXO.CreditProblem.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#BalanceEntry
type BalanceEntry struct {
	VaultAddress        *ootle.VaultID        `json:"vault_address"`
	ResourceAddress     ootle.ResourceAddress `json:"resource_address"`
	Balance             ootle.Amount          `json:"balance"`
	ResourceType        ResourceType          `json:"resource_type"`
	ConfidentialBalance ootle.Amount          `json:"confidential_balance"`
	TokenSymbol         *string               `json:"token_symbol"`
	Divisibility        uint8                 `json:"divisibility"`
}

// UnmarshalJSON decodes the entry, requiring every non-optional member.
func (b *BalanceEntry) UnmarshalJSON(data []byte) error {
	type plain BalanceEntry
	return decodeRequired("BalanceEntry", data, (*plain)(b), "resource_address", "balance", "resource_type",
		"confidential_balance", "divisibility")
}

// Total returns Balance plus ConfidentialBalance, and false if the sum
// overflows. It is not what the wallet can spend, nor what it has received:
// see BalanceEntry.
func (b BalanceEntry) Total() (ootle.Amount, bool) { return b.Balance.Add(b.ConfidentialBalance) }

// BalanceChangeSourceType is the kind of event that changed a balance.
//
// Upstream: crates/wallet/sdk/src/models/balance_change.rs#BalanceChangeSourceType
type BalanceChangeSourceType string

// The balance change source types.
const (
	// BalanceChangeTransaction: a wallet transaction's finalized result.
	BalanceChangeTransaction BalanceChangeSourceType = "Transaction"
	// BalanceChangeScan: synchronizing the account from on-chain state.
	BalanceChangeScan BalanceChangeSourceType = "Scan"
	// BalanceChangeRecovery: restoring the account in wallet recovery.
	BalanceChangeRecovery BalanceChangeSourceType = "Recovery"
)

// BalanceChangeSource is what changed a balance. Its JSON form is serde's
// internally tagged enum: {"type":"Transaction","transaction_id":"..."},
// {"type":"Scan"} or {"type":"Recovery"}. A type this package does not know is
// kept as is.
//
// Upstream: crates/wallet/sdk/src/models/balance_change.rs#BalanceChangeSource
type BalanceChangeSource struct {
	Type BalanceChangeSourceType `json:"type"`
	// TransactionID is set for the Transaction type.
	TransactionID *TransactionID `json:"transaction_id,omitempty"`
}

// UnmarshalJSON decodes the tagged form, requiring transaction_id for the
// Transaction type.
func (s *BalanceChangeSource) UnmarshalJSON(data []byte) error {
	type plain BalanceChangeSource
	if err := decodeRequired("BalanceChangeSource", data, (*plain)(s), "type"); err != nil {
		return err
	}
	if s.Type == BalanceChangeTransaction && s.TransactionID == nil {
		return errors.New("walletd: BalanceChangeSource of type Transaction has no transaction_id")
	}
	return nil
}

// BalanceChange is one recorded change of an account's balance of a resource.
// The deltas are signed decimal strings.
//
// Upstream: crates/wallet/sdk/src/models/balance_change.rs#BalanceChange
type BalanceChange struct {
	ID                 int32                  `json:"id"`
	AccountAddress     ootle.ComponentAddress `json:"account_address"`
	VaultAddress       *ootle.VaultID         `json:"vault_address"`
	ResourceAddress    ootle.ResourceAddress  `json:"resource_address"`
	TokenSymbol        *string                `json:"token_symbol"`
	Divisibility       uint8                  `json:"divisibility"`
	RevealedBefore     ootle.Amount           `json:"revealed_before"`
	RevealedAfter      ootle.Amount           `json:"revealed_after"`
	ConfidentialBefore ootle.Amount           `json:"confidential_before"`
	ConfidentialAfter  ootle.Amount           `json:"confidential_after"`
	RevealedDelta      string                 `json:"revealed_delta"`
	ConfidentialDelta  string                 `json:"confidential_delta"`
	Source             BalanceChangeSource    `json:"source"`
	TransactionID      *TransactionID         `json:"transaction_id"`
	// CreatedAt is the daemon's local time of the change, in the form
	// "2026-01-02 03:04:05.123456789" (no zone).
	CreatedAt string `json:"created_at"`
}

// UnmarshalJSON decodes the change, requiring every non-optional member.
func (b *BalanceChange) UnmarshalJSON(data []byte) error {
	type plain BalanceChange
	return decodeRequired("BalanceChange", data, (*plain)(b), "id", "account_address", "resource_address",
		"divisibility", "revealed_before", "revealed_after", "confidential_before", "confidential_after",
		"revealed_delta", "confidential_delta", "source", "created_at")
}

// AccountsGetBalanceChangesRequest is the params of
// accounts.get_balance_changes. Nil filters are sent as null.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsGetBalanceChangesRequest
type AccountsGetBalanceChangesRequest struct {
	Account         ComponentAddressOrName   `json:"account"`
	Offset          uint32                   `json:"offset"`
	Limit           uint32                   `json:"limit"`
	ResourceAddress *ootle.ResourceAddress   `json:"resource_address"`
	TransactionID   *TransactionID           `json:"transaction_id"`
	SourceType      *BalanceChangeSourceType `json:"source_type"`
}

// AccountsGetBalanceChangesResponse is the result of
// accounts.get_balance_changes.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsGetBalanceChangesResponse
type AccountsGetBalanceChangesResponse struct {
	Changes []BalanceChange `json:"changes"`
	// Total is the number of changes matching the filters.
	Total uint64 `json:"total"`
}

// UnmarshalJSON decodes the response, requiring both members.
func (r *AccountsGetBalanceChangesResponse) UnmarshalJSON(data []byte) error {
	type plain AccountsGetBalanceChangesResponse
	return decodeRequired("AccountsGetBalanceChangesResponse", data, (*plain)(r), "changes", "total")
}

// GetBalances returns an account's balances (accounts.get_balances).
func (c *Client) GetBalances(ctx context.Context, req AccountsGetBalancesRequest) (AccountsGetBalancesResponse, error) {
	if req.Account != nil && req.Account.IsZero() {
		return AccountsGetBalancesResponse{}, errors.New("walletd: accounts.get_balances: account reference is empty")
	}
	var resp AccountsGetBalancesResponse
	if err := c.call(ctx, MethodAccountsGetBalances, req, &resp); err != nil {
		return AccountsGetBalancesResponse{}, err
	}
	return resp, nil
}

// GetBalanceChanges returns a page of an account's balance changes
// (accounts.get_balance_changes).
func (c *Client) GetBalanceChanges(ctx context.Context, req AccountsGetBalanceChangesRequest) (AccountsGetBalanceChangesResponse, error) {
	if req.Account.IsZero() {
		return AccountsGetBalanceChangesResponse{}, fmt.Errorf("walletd: %s: no account named", MethodAccountsGetBalanceChanges)
	}
	var resp AccountsGetBalanceChangesResponse
	if err := c.call(ctx, MethodAccountsGetBalanceChanges, req, &resp); err != nil {
		return AccountsGetBalanceChangesResponse{}, err
	}
	return resp, nil
}
