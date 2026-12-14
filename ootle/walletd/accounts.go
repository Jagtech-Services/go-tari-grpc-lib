package walletd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

func init() {
	registerTyped(map[string]string{
		MethodAccountsGet:         "GetAccount",
		MethodAccountsGetDefault:  "GetDefaultAccount",
		MethodAccountsList:        "ListAccounts",
		MethodAccountsCreate:      "CreateAccount",
		MethodAccountsCreateOrGet: "CreateOrGetAccount",
	})
}

// KeyBranch is the derivation branch of a wallet key.
//
// Upstream: crates/wallet/sdk/src/models/key.rs#KeyBranch
type KeyBranch string

// The key branches.
const (
	KeyBranchAccount                  KeyBranch = "account"
	KeyBranchTransaction              KeyBranch = "transaction"
	KeyBranchElgamalEncryptionViewKey KeyBranch = "elgamal_encryption_view_key"
	KeyBranchStealthMask              KeyBranch = "stealth_mask"
	KeyBranchConfidentialMask         KeyBranch = "confidential_mask"
	KeyBranchNonce                    KeyBranch = "nonce"
	KeyBranchViewOnlyKey              KeyBranch = "view_only_key"
)

// KeyID identifies a key in the wallet's key store: derived from the wallet
// seed (Branch and Index) or imported (LocalKeyID). Its JSON form is serde's
// externally tagged enum, {"Derived":{"key_branch":"account","index":0}} or
// {"Imported":{"local_key_id":3}}.
//
// Upstream: crates/wallet/sdk/src/models/key.rs#KeyId
type KeyID struct {
	// Imported is set for an imported key; otherwise the key is derived.
	Imported bool
	// Branch is a derived key's branch.
	Branch KeyBranch
	// Index is a derived key's index.
	Index uint64
	// LocalKeyID is an imported key's id.
	LocalKeyID uint64
}

// MarshalJSON returns the externally tagged form.
func (k KeyID) MarshalJSON() ([]byte, error) {
	if k.Imported {
		return json.Marshal(map[string]any{"Imported": map[string]uint64{"local_key_id": k.LocalKeyID}})
	}
	if k.Branch == "" {
		return nil, errors.New("walletd: derived key id has no branch")
	}
	return json.Marshal(map[string]any{"Derived": struct {
		KeyBranch KeyBranch `json:"key_branch"`
		Index     uint64    `json:"index"`
	}{k.Branch, k.Index}})
}

// UnmarshalJSON decodes the externally tagged form. Numbers may be JSON
// numbers or decimal strings, as upstream accepts.
func (k *KeyID) UnmarshalJSON(data []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || len(obj) != 1 {
		return errors.New(`walletd: key id must be {"Derived": ...} or {"Imported": ...}`)
	}
	var fields map[string]json.RawMessage
	if body, ok := obj["Derived"]; ok {
		if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
			return errors.New("walletd: derived key id must be an object")
		}
		branch, err := jsonString("key_branch", fields["key_branch"])
		if err != nil || branch == "" {
			return errors.New("walletd: derived key id needs a key_branch")
		}
		index, err := strNumber("key index", fields["index"])
		if err != nil {
			return err
		}
		*k = KeyID{Branch: KeyBranch(branch), Index: index}
		return nil
	}
	if body, ok := obj["Imported"]; ok {
		if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
			return errors.New("walletd: imported key id must be an object")
		}
		id, err := strNumber("local_key_id", fields["local_key_id"])
		if err != nil {
			return err
		}
		*k = KeyID{Imported: true, LocalKeyID: id}
		return nil
	}
	return errors.New(`walletd: key id must be {"Derived": ...} or {"Imported": ...}`)
}

// Account is a wallet account. Compare two with Equal, not with ==.
//
// Upstream: crates/wallet/sdk/src/models/account.rs#Account
type Account struct {
	Name               *string                `json:"name"`
	ComponentAddress   ootle.ComponentAddress `json:"component_address"`
	ViewOnlyKeyID      KeyID                  `json:"view_only_key_id"`
	OwnerKeyID         *KeyID                 `json:"owner_key_id"`
	OwnerPublicKey     PublicKey              `json:"owner_public_key"`
	BirthdayEpoch      uint64                 `json:"birthday_epoch"`
	IsConfirmedOnChain bool                   `json:"is_confirmed_on_chain"`
	IsDefault          bool                   `json:"is_default"`
}

// UnmarshalJSON decodes the account, requiring every non-optional member.
func (a *Account) UnmarshalJSON(data []byte) error {
	type plain Account
	return decodeRequired("Account", data, (*plain)(a), "component_address", "view_only_key_id",
		"owner_public_key", "birthday_epoch", "is_confirmed_on_chain", "is_default")
}

// IsViewOnly reports whether the wallet holds only the account's view key
// (no owner key), so it can see but not spend the account's funds.
func (a Account) IsViewOnly() bool { return a.OwnerKeyID == nil }

// Equal reports whether a and b hold the same values. Compare accounts with
// it, not with ==: Name and OwnerKeyID are pointers, so == compares where
// they are stored, and two decodes of the same daemon answer are never ==.
func (a Account) Equal(b Account) bool {
	return equalPtr(a.Name, b.Name) &&
		a.ComponentAddress == b.ComponentAddress &&
		a.ViewOnlyKeyID == b.ViewOnlyKeyID &&
		equalPtr(a.OwnerKeyID, b.OwnerKeyID) &&
		a.OwnerPublicKey == b.OwnerPublicKey &&
		a.BirthdayEpoch == b.BirthdayEpoch &&
		a.IsConfirmedOnChain == b.IsConfirmedOnChain &&
		a.IsDefault == b.IsDefault
}

// equalPtr reports whether a and b are both nil or point to equal values.
func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// accountWithAddress is the shape shared by the account responses.
func decodeAccountWithAddress(what string, data []byte, v any, extra ...string) error {
	return decodeRequired(what, data, v, append([]string{"account", "address"}, extra...)...)
}

// AccountInfo is an account and its Ootle address, as accounts.list returns
// them.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountInfo
type AccountInfo struct {
	Account Account       `json:"account"`
	Address ootle.Address `json:"address"`
}

// UnmarshalJSON decodes the entry, requiring both members.
func (r *AccountInfo) UnmarshalJSON(data []byte) error {
	type plain AccountInfo
	return decodeAccountWithAddress("AccountInfo", data, (*plain)(r))
}

// AccountGetResponse is the result of accounts.get and accounts.get_default.
// Compare two with Equal or SameAccount, not with ==.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountGetResponse
type AccountGetResponse struct {
	Account Account       `json:"account"`
	Address ootle.Address `json:"address"`
}

// Equal reports whether r and o hold the same values (see Account.Equal: do
// not compare responses with ==, which compares the account's pointers).
func (r AccountGetResponse) Equal(o AccountGetResponse) bool {
	return r.Account.Equal(o.Account) && r.Address == o.Address
}

// SameAccount reports whether r and o are the same on-chain account: the same
// component address, Ootle address and owner public key. Unlike Equal it
// ignores what the wallet may change while the account stays the same: its
// name, key ids, whether it is the default and whether it is confirmed on
// chain. Use it to notice that a daemon now serves another account.
func (r AccountGetResponse) SameAccount(o AccountGetResponse) bool {
	return r.Account.ComponentAddress == o.Account.ComponentAddress &&
		r.Address == o.Address &&
		r.Account.OwnerPublicKey == o.Account.OwnerPublicKey
}

// UnmarshalJSON decodes the response, requiring both members.
func (r *AccountGetResponse) UnmarshalJSON(data []byte) error {
	type plain AccountGetResponse
	return decodeAccountWithAddress("AccountGetResponse", data, (*plain)(r))
}

// AccountGetRequest is the params of accounts.get.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountGetRequest
type AccountGetRequest struct {
	NameOrAddress ComponentAddressOrName `json:"name_or_address"`
}

// AccountsListRequest is the params of accounts.list.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsListRequest
type AccountsListRequest struct {
	Offset uint32 `json:"offset"`
	Limit  uint32 `json:"limit"`
}

// AccountsListResponse is the result of accounts.list.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsListResponse
type AccountsListResponse struct {
	Accounts []AccountInfo `json:"accounts"`
	// Total is the number of accounts in the wallet.
	Total uint64 `json:"total"`
}

// UnmarshalJSON decodes the response, requiring both members.
func (r *AccountsListResponse) UnmarshalJSON(data []byte) error {
	type plain AccountsListResponse
	return decodeRequired("AccountsListResponse", data, (*plain)(r), "accounts", "total")
}

// AccountsCreateRequest is the params of accounts.create. Nil fields are sent
// as null: the daemon then chooses (no name, not the default unless it is the
// first account, the next key index).
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsCreateRequest
type AccountsCreateRequest struct {
	AccountName *string `json:"account_name"`
	IsDefault   *bool   `json:"is_default"`
	KeyIndex    *uint64 `json:"key_index"`
}

// AccountsCreateResponse is the result of accounts.create.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsCreateResponse
type AccountsCreateResponse struct {
	Account Account       `json:"account"`
	Address ootle.Address `json:"address"`
}

// UnmarshalJSON decodes the response, requiring both members.
func (r *AccountsCreateResponse) UnmarshalJSON(data []byte) error {
	type plain AccountsCreateResponse
	return decodeAccountWithAddress("AccountsCreateResponse", data, (*plain)(r))
}

// AccountsCreateOrGetRequest is the params of accounts.create_or_get. A nil
// Account is sent as null.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsCreateOrGetRequest
type AccountsCreateOrGetRequest struct {
	Account   *ComponentAddressOrName `json:"account"`
	IsDefault *bool                   `json:"is_default"`
	KeyIndex  *uint64                 `json:"key_index"`
}

// AccountsCreateOrGetResponse is the result of accounts.create_or_get.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AccountsCreateOrGetResponse
type AccountsCreateOrGetResponse struct {
	Account Account       `json:"account"`
	Address ootle.Address `json:"address"`
	// Created reports whether the call created the account.
	Created bool `json:"created"`
}

// UnmarshalJSON decodes the response, requiring every member.
func (r *AccountsCreateOrGetResponse) UnmarshalJSON(data []byte) error {
	type plain AccountsCreateOrGetResponse
	return decodeAccountWithAddress("AccountsCreateOrGetResponse", data, (*plain)(r), "created")
}

// checkAccount checks that a response's address and account agree. The
// daemon builds an account's address from the account's owner public key
// (AccountsApi::get_address_for_account), so the address's account key must
// be that key. And the account's component address must be the one that key
// derives: the wallet derives it so whenever it stores an account, whether it
// creates, recovers or imports one (derive_account_address_from_public_key in
// crates/wallet/sdk/src/apis/accounts.rs), a sender derives it so to pay the
// address (stealth_transfer/api.rs), and the wallet credits a stealth output
// to that component (stealth_outputs.rs). A daemon answering otherwise is
// broken: a payment to the address would land in another component than the
// one reported, and a payment system must not hand out such an address.
func checkAccount(method string, account Account, address ootle.Address) error {
	if address.IsZero() {
		return fmt.Errorf("walletd: %s: the daemon returned an account without an address", method)
	}
	if PublicKey(address.AccountKey()) != account.OwnerPublicKey {
		return fmt.Errorf("walletd: %s: the address of account %s does not carry its owner public key",
			method, account.ComponentAddress)
	}
	if derived := address.AccountComponentAddress(); account.ComponentAddress != derived {
		return fmt.Errorf("walletd: %s: account %s is not the component its owner public key derives (%s)",
			method, account.ComponentAddress, derived)
	}
	return nil
}

// GetAccount returns the account named by nameOrAddress (accounts.get), and
// its Ootle address. A missing account is IsNotFound. The client checks that
// the address's account key is the account's owner public key, and that the
// account's component address is the one that key derives
// (ootle.AccountComponentAddress), and fails otherwise.
//
// The reference is always sent in its tagged form, so a name that looks like
// a component address is still looked up as a name. To read a setting that
// may hold either, as the daemon reads a bare string, build the reference with
// ParseComponentAddressOrName. An empty setting does not mean the default
// account here: call GetDefaultAccount for that.
func (c *Client) GetAccount(ctx context.Context, nameOrAddress ComponentAddressOrName) (AccountGetResponse, error) {
	if err := nameOrAddress.validate(); err != nil {
		return AccountGetResponse{}, fmt.Errorf("walletd: accounts.get: %w", trimPrefix(err))
	}
	var resp AccountGetResponse
	if err := c.call(ctx, MethodAccountsGet, AccountGetRequest{NameOrAddress: nameOrAddress}, &resp); err != nil {
		return AccountGetResponse{}, err
	}
	if err := checkAccount(MethodAccountsGet, resp.Account, resp.Address); err != nil {
		return AccountGetResponse{}, err
	}
	return resp, nil
}

// GetDefaultAccount returns the wallet's default account
// (accounts.get_default), checked as GetAccount checks. A wallet without one
// is IsNotFound. Call it where a hand-written client sent accounts.get with an
// empty account name to mean the default account.
func (c *Client) GetDefaultAccount(ctx context.Context) (AccountGetResponse, error) {
	var resp AccountGetResponse
	if err := c.call(ctx, MethodAccountsGetDefault, struct{}{}, &resp); err != nil {
		return AccountGetResponse{}, err
	}
	if err := checkAccount(MethodAccountsGetDefault, resp.Account, resp.Address); err != nil {
		return AccountGetResponse{}, err
	}
	return resp, nil
}

// ListAccounts returns up to limit accounts starting at offset
// (accounts.list), each checked as GetAccount checks, and the wallet's total.
func (c *Client) ListAccounts(ctx context.Context, offset, limit uint32) (AccountsListResponse, error) {
	var resp AccountsListResponse
	if err := c.call(ctx, MethodAccountsList, AccountsListRequest{Offset: offset, Limit: limit}, &resp); err != nil {
		return AccountsListResponse{}, err
	}
	for _, a := range resp.Accounts {
		if err := checkAccount(MethodAccountsList, a.Account, a.Address); err != nil {
			return AccountsListResponse{}, err
		}
	}
	return resp, nil
}

// CreateAccount creates an account (accounts.create), checked as GetAccount
// checks. A name that is not valid UTF-8 is refused before sending.
func (c *Client) CreateAccount(ctx context.Context, req AccountsCreateRequest) (AccountsCreateResponse, error) {
	if req.AccountName != nil && !utf8.ValidString(*req.AccountName) {
		// encoding/json would create the account under another name.
		return AccountsCreateResponse{}, errors.New("walletd: accounts.create: account name is not valid UTF-8")
	}
	var resp AccountsCreateResponse
	if err := c.call(ctx, MethodAccountsCreate, req, &resp); err != nil {
		return AccountsCreateResponse{}, err
	}
	if err := checkAccount(MethodAccountsCreate, resp.Account, resp.Address); err != nil {
		return AccountsCreateResponse{}, err
	}
	return resp, nil
}

// CreateOrGetAccount returns the account req names, creating it first if it
// does not exist (accounts.create_or_get), checked as GetAccount checks.
func (c *Client) CreateOrGetAccount(ctx context.Context, req AccountsCreateOrGetRequest) (AccountsCreateOrGetResponse, error) {
	if req.Account != nil {
		if err := req.Account.validate(); err != nil {
			return AccountsCreateOrGetResponse{}, fmt.Errorf("walletd: accounts.create_or_get: %w", trimPrefix(err))
		}
	}
	var resp AccountsCreateOrGetResponse
	if err := c.call(ctx, MethodAccountsCreateOrGet, req, &resp); err != nil {
		return AccountsCreateOrGetResponse{}, err
	}
	if err := checkAccount(MethodAccountsCreateOrGet, resp.Account, resp.Address); err != nil {
		return AccountsCreateOrGetResponse{}, err
	}
	return resp, nil
}
