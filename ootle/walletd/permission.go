package walletd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// Crud is the action of a permission on a resource that supports create, read,
// update and delete. A mutation (Create, Update, Delete) also grants Read on the
// same resource.
//
// Upstream: clients/wallet_daemon_client/src/permissions.rs#Crud
type Crud string

// The Crud actions.
const (
	CrudRead   Crud = "Read"
	CrudCreate Crud = "Create"
	CrudUpdate Crud = "Update"
	CrudDelete Crud = "Delete"
)

// TxRequestAction is the action of a permission on transaction requests or
// signing requests. Create and Approve also grant Read; Create never grants
// Approve.
//
// Upstream: clients/wallet_daemon_client/src/permissions.rs#TxRequestAction
type TxRequestAction string

// The TxRequestAction actions.
const (
	TxRequestRead    TxRequestAction = "Read"
	TxRequestCreate  TxRequestAction = "Create"
	TxRequestApprove TxRequestAction = "Approve"
)

// VnFeesAction is the action of a permission on validator fee pools. Claim also
// grants Read.
//
// Upstream: clients/wallet_daemon_client/src/permissions.rs#VnFeesAction
type VnFeesAction string

// The VnFeesAction actions.
const (
	VnFeesRead  VnFeesAction = "Read"
	VnFeesClaim VnFeesAction = "Claim"
)

// permKind describes one Permission variant: its serde name, its name in the
// API-key string grammar, the actions it takes and what scopes it.
type permKind struct {
	variant string
	grammar string
	// actions maps the serde name of each action to its grammar name; nil for
	// a variant without data (Admin, Webrtc).
	actions map[string]string
	// scope is the kind of entity the variant can be scoped to, scopeNone if
	// it takes no scope.
	scope scopeKind
}

type scopeKind int

const (
	scopeNone scopeKind = iota
	scopeComponent
	scopeResource
	scopePublicKey
)

var (
	crudActions     = map[string]string{"Read": "read", "Create": "create", "Update": "update", "Delete": "delete"}
	txActions       = map[string]string{"Read": "read", "Create": "create", "Approve": "approve"}
	vnFeesActions   = map[string]string{"Read": "read", "Claim": "claim"}
	readOnlyActions = map[string]string{"Read": "read"}
)

// permKinds lists every Permission variant in upstream declaration order.
var permKinds = []permKind{
	{variant: "Admin", grammar: "admin"},
	{variant: "Accounts", grammar: "accounts", actions: crudActions, scope: scopeComponent},
	{variant: "Keys", grammar: "keys", actions: crudActions},
	{variant: "Transactions", grammar: "transactions", actions: crudActions},
	{variant: "TransactionRequests", grammar: "transaction_requests", actions: txActions},
	{variant: "SigningRequests", grammar: "signing_requests", actions: txActions},
	{variant: "Transfer", grammar: "transfer", actions: crudActions, scope: scopeComponent},
	{variant: "Templates", grammar: "templates", actions: crudActions},
	{variant: "Nfts", grammar: "nfts", actions: crudActions, scope: scopeResource},
	{variant: "Confidential", grammar: "confidential", actions: crudActions, scope: scopeComponent},
	{variant: "StealthUtxos", grammar: "stealth_utxos", actions: crudActions, scope: scopeComponent},
	{variant: "VnFees", grammar: "vn_fees", actions: vnFeesActions, scope: scopePublicKey},
	{variant: "Settings", grammar: "settings", actions: crudActions},
	{variant: "AddressBook", grammar: "address_book", actions: crudActions},
	{variant: "Substates", grammar: "substates", actions: readOnlyActions},
	{variant: "BurnProofs", grammar: "burn_proofs", actions: readOnlyActions},
	{variant: "SwapPools", grammar: "swap_pools", actions: readOnlyActions},
	{variant: "Resources", grammar: "resources", actions: readOnlyActions},
	{variant: "Webrtc", grammar: "webrtc"},
}

func kindByVariant(variant string) (permKind, bool) {
	for _, k := range permKinds {
		if k.variant == variant {
			return k, true
		}
	}
	return permKind{}, false
}

func kindByGrammar(name string) (permKind, bool) {
	for _, k := range permKinds {
		if k.grammar == name {
			return k, true
		}
	}
	return permKind{}, false
}

// Permission is a capability the wallet daemon grants to a token or API key,
// or requires of a caller. Build one with the Perm* constructors or
// ParsePermission. Permissions are comparable with ==.
//
// Its JSON form is serde's externally tagged enum: "Admin", "Webrtc",
// {"Keys":"Read"}, {"Substates":"Read"}, {"Accounts":["Read",null]} or
// {"Accounts":["Read","component_..."]}. The zero Permission is invalid and
// does not marshal.
//
// An unscoped grant satisfies a requirement of any scope; a scoped grant only
// the same scope. Admin satisfies everything.
//
// Upstream: clients/wallet_daemon_client/src/permissions.rs#Permission
type Permission struct {
	variant string
	action  string
	// scope is the canonical text of the scope entity, "" when unscoped.
	scope string
}

// PermAdmin is the Admin permission: every capability, including minting API
// keys and managing sessions.
func PermAdmin() Permission { return Permission{variant: "Admin"} }

// PermWebrtc is the permission to start a WebRTC session (webrtc.start).
func PermWebrtc() Permission { return Permission{variant: "Webrtc"} }

// PermAccounts is Accounts(action, scope); a nil scope covers every account.
func PermAccounts(action Crud, account *ootle.ComponentAddress) Permission {
	return scoped("Accounts", string(action), componentScope(account))
}

// PermKeys is Keys(action).
func PermKeys(action Crud) Permission { return unscoped("Keys", string(action)) }

// PermTransactions is Transactions(action).
func PermTransactions(action Crud) Permission { return unscoped("Transactions", string(action)) }

// PermTransactionRequests is TransactionRequests(action).
func PermTransactionRequests(action TxRequestAction) Permission {
	return unscoped("TransactionRequests", string(action))
}

// PermSigningRequests is SigningRequests(action).
func PermSigningRequests(action TxRequestAction) Permission {
	return unscoped("SigningRequests", string(action))
}

// PermTransfer is Transfer(action, scope); a nil scope covers every account.
func PermTransfer(action Crud, account *ootle.ComponentAddress) Permission {
	return scoped("Transfer", string(action), componentScope(account))
}

// PermTemplates is Templates(action).
func PermTemplates(action Crud) Permission { return unscoped("Templates", string(action)) }

// PermNfts is Nfts(action, scope); a nil scope covers every resource.
func PermNfts(action Crud, resource *ootle.ResourceAddress) Permission {
	s := ""
	if resource != nil {
		s = resource.String()
	}
	return scoped("Nfts", string(action), s)
}

// PermConfidential is Confidential(action, scope); a nil scope covers every
// account.
func PermConfidential(action Crud, account *ootle.ComponentAddress) Permission {
	return scoped("Confidential", string(action), componentScope(account))
}

// PermStealthUtxos is StealthUtxos(action, scope); a nil scope covers every
// account.
func PermStealthUtxos(action Crud, account *ootle.ComponentAddress) Permission {
	return scoped("StealthUtxos", string(action), componentScope(account))
}

// PermVnFees is VnFees(action, scope), scoped by the validator's fee claim
// public key; a nil scope covers every key in the wallet.
func PermVnFees(action VnFeesAction, claimKey *PublicKey) Permission {
	s := ""
	if claimKey != nil {
		s = claimKey.String()
	}
	return scoped("VnFees", string(action), s)
}

// PermSettings is Settings(action).
func PermSettings(action Crud) Permission { return unscoped("Settings", string(action)) }

// PermAddressBook is AddressBook(action).
func PermAddressBook(action Crud) Permission { return unscoped("AddressBook", string(action)) }

// PermSubstates is Substates(Read), the only Substates permission.
func PermSubstates() Permission { return unscoped("Substates", "Read") }

// PermBurnProofs is BurnProofs(Read), the only BurnProofs permission.
func PermBurnProofs() Permission { return unscoped("BurnProofs", "Read") }

// PermSwapPools is SwapPools(Read), the only SwapPools permission.
func PermSwapPools() Permission { return unscoped("SwapPools", "Read") }

// PermResources is Resources(Read), the only Resources permission.
func PermResources() Permission { return unscoped("Resources", "Read") }

func componentScope(a *ootle.ComponentAddress) string {
	if a == nil {
		return ""
	}
	return a.String()
}

func unscoped(variant, action string) Permission {
	return Permission{variant: variant, action: action}
}

func scoped(variant, action, scope string) Permission {
	return Permission{variant: variant, action: action, scope: scope}
}

// Variant returns the upstream variant name ("Admin", "Accounts", ...), or ""
// for the zero Permission.
func (p Permission) Variant() string { return p.variant }

// Action returns the serde name of the permission's action ("Read",
// "Create", ...), or "" for Admin and Webrtc.
func (p Permission) Action() string { return p.action }

// Scope returns the entity a scoped permission is limited to (a component
// address, a resource address, or a claim public key in hex), or "" when it is
// unscoped or its variant takes no scope.
func (p Permission) Scope() string { return p.scope }

// IsZero reports whether p is the zero (invalid) Permission.
func (p Permission) IsZero() bool { return p == Permission{} }

// validate checks p against its variant's shape.
func (p Permission) validate() error {
	k, ok := kindByVariant(p.variant)
	if !ok {
		if p.variant == "" {
			return errors.New("walletd: permission is empty")
		}
		return fmt.Errorf("walletd: unknown permission %q", p.variant)
	}
	if k.actions == nil {
		if p.action != "" || p.scope != "" {
			return fmt.Errorf("walletd: permission %s takes no action or scope", p.variant)
		}
		return nil
	}
	if _, ok := k.actions[p.action]; !ok {
		return fmt.Errorf("walletd: permission %s has no action %q", p.variant, p.action)
	}
	if p.scope != "" {
		if k.scope == scopeNone {
			return fmt.Errorf("walletd: permission %s takes no scope", p.variant)
		}
		if _, err := canonicalScope(k.scope, p.scope); err != nil {
			return err
		}
	}
	return nil
}

func canonicalScope(kind scopeKind, s string) (string, error) {
	switch kind {
	case scopeComponent:
		a, err := ootle.ParseComponentAddress(s)
		if err != nil {
			return "", fmt.Errorf("walletd: invalid permission scope: %w", trimPrefix(err))
		}
		return a.String(), nil
	case scopeResource:
		a, err := ootle.ParseResourceAddress(s)
		if err != nil {
			return "", fmt.Errorf("walletd: invalid permission scope: %w", trimPrefix(err))
		}
		return a.String(), nil
	case scopePublicKey:
		k, err := ParsePublicKey(s)
		if err != nil {
			return "", fmt.Errorf("walletd: invalid permission scope: %w", trimPrefix(err))
		}
		return k.String(), nil
	}
	return "", errors.New("walletd: permission takes no scope")
}

// String returns the permission in the daemon's string grammar, the form
// auth.create_api_key takes: "admin", "webrtc", or
// "<resource>:<action>[:<entity>]", for example "accounts:read" or
// "stealth_utxos:read:component_...". The zero Permission prints as
// "invalid".
func (p Permission) String() string {
	if p.validate() != nil {
		return "invalid"
	}
	k, _ := kindByVariant(p.variant)
	if k.actions == nil {
		return k.grammar
	}
	s := k.grammar + ":" + k.actions[p.action]
	if p.scope != "" {
		s += ":" + p.scope
	}
	return s
}

// ParsePermission parses the daemon's permission string grammar (see String),
// as upstream Permission::from_str does, including the legacy
// "validators:<action>" grants, which mean unscoped vn_fees permissions.
func ParsePermission(s string) (Permission, error) {
	s = strings.TrimSpace(s)
	switch s {
	case "admin":
		return PermAdmin(), nil
	case "webrtc":
		return PermWebrtc(), nil
	}
	parts := strings.SplitN(s, ":", 3)
	if len(parts) < 2 {
		return Permission{}, fmt.Errorf("walletd: invalid permission %q: want <resource>:<action>[:<entity>]", s)
	}
	resource, actionName := parts[0], parts[1]
	if resource == "validators" {
		if len(parts) == 3 {
			return Permission{}, fmt.Errorf("walletd: invalid permission %q: validators takes no scope", s)
		}
		switch actionName {
		case "read", "create", "delete":
			return PermVnFees(VnFeesRead, nil), nil
		case "update":
			return PermVnFees(VnFeesClaim, nil), nil
		}
		return Permission{}, fmt.Errorf("walletd: invalid permission %q: unknown action", s)
	}
	k, ok := kindByGrammar(resource)
	if !ok || k.actions == nil {
		return Permission{}, fmt.Errorf("walletd: invalid permission %q: unknown resource", s)
	}
	action := ""
	for serdeName, grammarName := range k.actions {
		if grammarName == actionName {
			action = serdeName
		}
	}
	if action == "" {
		return Permission{}, fmt.Errorf("walletd: invalid permission %q: unknown action", s)
	}
	p := Permission{variant: k.variant, action: action}
	if len(parts) == 3 {
		if k.scope == scopeNone {
			return Permission{}, fmt.Errorf("walletd: invalid permission %q: %s takes no scope", s, resource)
		}
		scope, err := canonicalScope(k.scope, parts[2])
		if err != nil {
			return Permission{}, err
		}
		p.scope = scope
	}
	return p, nil
}

// MarshalJSON returns the serde form of p. It refuses the zero Permission and
// any Permission not built by this package's constructors.
func (p Permission) MarshalJSON() ([]byte, error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	k, _ := kindByVariant(p.variant)
	variant, _ := json.Marshal(p.variant)
	if k.actions == nil {
		return variant, nil
	}
	action, _ := json.Marshal(p.action)
	var body []byte
	if k.scope == scopeNone {
		body = action
	} else {
		scope := []byte("null")
		if p.scope != "" {
			scope, _ = json.Marshal(p.scope)
		}
		body = append(append(append(append([]byte{'['}, action...), ','), scope...), ']')
	}
	out := append([]byte{'{'}, variant...)
	out = append(out, ':')
	out = append(out, body...)
	return append(out, '}'), nil
}

// UnmarshalJSON decodes the serde form of a Permission. It refuses null, an
// unknown variant or action, and a scope that does not parse.
func (p *Permission) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) > 0 && data[0] == '"' {
		var variant string
		if err := json.Unmarshal(data, &variant); err != nil {
			return fmt.Errorf("walletd: permission: %w", trimPrefix(err))
		}
		k, ok := kindByVariant(variant)
		if !ok || k.actions != nil {
			return fmt.Errorf("walletd: permission %q is not a unit variant", variant)
		}
		*p = Permission{variant: variant}
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return fmt.Errorf("walletd: permission: %w", trimPrefix(err))
	}
	if len(obj) != 1 {
		return errors.New("walletd: permission must be a string or an object with one member")
	}
	for variant, body := range obj {
		k, ok := kindByVariant(variant)
		if !ok || k.actions == nil {
			return fmt.Errorf("walletd: unknown permission %q", variant)
		}
		out := Permission{variant: variant}
		if k.scope == scopeNone {
			if err := json.Unmarshal(body, &out.action); err != nil || isJSONNull(body) {
				return fmt.Errorf("walletd: permission %s: action must be a string", variant)
			}
		} else {
			var pair []json.RawMessage
			if err := json.Unmarshal(body, &pair); err != nil || len(pair) != 2 {
				return fmt.Errorf("walletd: permission %s: want [action, scope]", variant)
			}
			if err := json.Unmarshal(pair[0], &out.action); err != nil || isJSONNull(pair[0]) {
				return fmt.Errorf("walletd: permission %s: action must be a string", variant)
			}
			if !isJSONNull(pair[1]) {
				var scope string
				if err := json.Unmarshal(pair[1], &scope); err != nil {
					return fmt.Errorf("walletd: permission %s: scope must be a string or null", variant)
				}
				canon, err := canonicalScope(k.scope, scope)
				if err != nil {
					return err
				}
				out.scope = canon
			}
		}
		if err := out.validate(); err != nil {
			return err
		}
		*p = out
	}
	return nil
}

// permissionsKey returns a key identifying an ordered permission list, for
// the anonymous token cache.
func permissionsKey(perms []Permission) string {
	var b strings.Builder
	for i, p := range perms {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(p.String())
	}
	return b.String()
}
