package walletd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

func init() {
	registerTyped(map[string]string{
		MethodAuthMethod:       "AuthMethod",
		MethodAuthRequest:      "RequestToken",
		MethodAuthCreateAPIKey: "CreateAPIKey",
		MethodAuthListAPIKeys:  "ListAPIKeys",
		MethodAuthRevokeAPIKey: "RevokeAPIKey",
	})
}

// AuthMode is how a daemon authenticates callers (auth.method).
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AuthMethod
type AuthMode string

// The authentication modes.
const (
	// AuthModeNone: auth.request hands a token with any permissions,
	// Admin included, to anyone who can reach the daemon.
	AuthModeNone AuthMode = "none"
	// AuthModeWebauthn: tokens need a passkey assertion; tools use API
	// keys.
	AuthModeWebauthn AuthMode = "webauthn"
)

// authGetMethodResponse is the result of auth.method.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AuthGetMethodResponse
type authGetMethodResponse struct {
	Method AuthMode `json:"method"`
}

// AuthCredentials is the credential auth.request presents. This package only
// builds the None variant (serialized as "None"), which a daemon running with
// authentication "none" accepts; WebAuthn assertions come from a browser.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AuthCredentials
type AuthCredentials struct{}

// MarshalJSON returns "None".
func (AuthCredentials) MarshalJSON() ([]byte, error) { return []byte(`"None"`), nil }

// AuthLoginRequest is the params of auth.request.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AuthLoginRequest
type AuthLoginRequest struct {
	Permissions []Permission    `json:"permissions"`
	Credentials AuthCredentials `json:"credentials"`
}

// authLoginResponse is the result of auth.request.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AuthLoginResponse
type authLoginResponse struct {
	Token string `json:"token"`
}

func (r *authLoginResponse) UnmarshalJSON(data []byte) error {
	type plain authLoginResponse
	if err := decodeRequired("auth.request result", data, (*plain)(r), "token"); err != nil {
		return err
	}
	if r.Token == "" {
		return errors.New("walletd: auth.request returned an empty token")
	}
	return nil
}

// AuthMethod returns how the daemon authenticates callers (auth.method). It
// sends no credential. It reports configuration; AnonymousAuthAccepted tests
// behaviour.
func (c *Client) AuthMethod(ctx context.Context) (AuthMode, error) {
	var resp authGetMethodResponse
	if err := c.call(ctx, MethodAuthMethod, struct{}{}, &resp); err != nil {
		return "", err
	}
	if resp.Method == "" {
		return "", errors.New("walletd: auth.method returned no method")
	}
	return resp.Method, nil
}

// RequestToken calls auth.request with credentials "None" and no
// Authorization header, and returns the JWT the daemon grants for perms. Only
// a daemon running with authentication "none" grants one; it grants whatever
// is asked, Admin included. The token is not cached: the client's own
// anonymous mode caches tokens itself. Each call also opens a refresh session
// on the daemon (an in-memory store capped at 1024 sessions that evicts the
// one closest to expiry), so do not call it in a loop.
func (c *Client) RequestToken(ctx context.Context, perms ...Permission) (string, error) {
	token, err := c.requestToken(ctx, perms)
	if err != nil {
		return "", fmt.Errorf("walletd: %w", trimPrefix(err))
	}
	return token, nil
}

// AnonymousAuthAccepted probes whether the daemon hands out tokens to anyone:
// it calls auth.request with credentials "None", no Authorization header (even
// when the client has an API key) and only the read permissions
// StealthUtxos(Read) and Accounts(Read). It returns:
//
//   - true, nil: the daemon issued a token. Anyone who can reach it can get
//     any permission, Admin included, and spend its funds.
//   - false, nil: the daemon's own answer (HTTP 200) refused the
//     credentials: JSON-RPC code 500 (how a daemon with WebAuthn
//     authentication answers credentials "None", "No webauthn finish login
//     request present in request!") or 401.
//   - false, err: unknown. The daemon could not be asked (transport failure,
//     an answer that is not JSON-RPC, an oversize answer), a JSON-RPC error
//     came with a status other than 200 (a proxy's, jsonrpc.Error.Relayed,
//     whatever its code: the daemon answers every JSON-RPC call with 200),
//     or the daemon answered with a JSON-RPC error that does not say it
//     refused the credentials: for example -32601 (no such method), -32602
//     (the request does not deserialize, as after a newer daemon renames a
//     permission) or -32600. A daemon with authentication off whose wire
//     format has drifted answers those, so they must not be read as
//     "authentication is on".
//
// The token is discarded. Like RequestToken, a successful probe opens a
// refresh session on the daemon.
func (c *Client) AnonymousAuthAccepted(ctx context.Context) (bool, error) {
	_, err := c.requestToken(ctx, []Permission{PermStealthUtxos(CrudRead, nil), PermAccounts(CrudRead, nil)})
	if err == nil {
		return true, nil
	}
	if code, ok := rpcCode(err); ok && (code == CodeGeneralError || code == CodeUnauthorized) {
		return false, nil
	}
	return false, fmt.Errorf("walletd: %w", trimPrefix(err))
}

// AuthCreateAPIKeyRequest is the params of auth.create_api_key.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AuthCreateApiKeyRequest
type AuthCreateAPIKeyRequest struct {
	// Name labels the key in listings and in requests it approves.
	Name string `json:"name"`
	// Permissions are in the daemon's string grammar (Permission.String),
	// for example "stealth_utxos:read".
	Permissions []string `json:"permissions"`
	// ConfirmAdmin must be true to grant "admin".
	ConfirmAdmin bool `json:"confirm_admin"`
	// ExpiresAt is an optional expiry, in Unix seconds; it must be in the
	// future.
	ExpiresAt *int64 `json:"expires_at"`
}

// AuthCreateAPIKeyResponse is the result of auth.create_api_key. APIKey, the
// tw_ secret, is shown only here; String and GoString redact it, so printing a
// response with fmt does not leak it.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AuthCreateApiKeyResponse
type AuthCreateAPIKeyResponse struct {
	ID          int32        `json:"id"`
	Name        string       `json:"name"`
	Permissions []Permission `json:"permissions"`
	APIKey      string       `json:"api_key"`
	CreatedAt   int64        `json:"created_at"`
}

// UnmarshalJSON decodes the response, requiring every member.
func (r *AuthCreateAPIKeyResponse) UnmarshalJSON(data []byte) error {
	type plain AuthCreateAPIKeyResponse
	if err := decodeRequired("AuthCreateAPIKeyResponse", data, (*plain)(r),
		"id", "name", "permissions", "api_key", "created_at"); err != nil {
		return err
	}
	if r.APIKey == "" {
		return errors.New("walletd: auth.create_api_key returned an empty key")
	}
	return nil
}

// String describes the response with the key redacted.
func (r AuthCreateAPIKeyResponse) String() string {
	return fmt.Sprintf("AuthCreateAPIKeyResponse{ID:%d Name:%q Permissions:%v APIKey:<redacted> CreatedAt:%d}",
		r.ID, r.Name, r.Permissions, r.CreatedAt)
}

// GoString is String, so %#v redacts the key too.
func (r AuthCreateAPIKeyResponse) GoString() string { return r.String() }

// AuthListAPIKeysRequest is the params of auth.list_api_keys.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AuthListApiKeysRequest
type AuthListAPIKeysRequest struct {
	IncludeRevoked bool `json:"include_revoked"`
}

// AuthListAPIKeysResponse is the result of auth.list_api_keys.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AuthListApiKeysResponse
type AuthListAPIKeysResponse struct {
	Keys []IssuedAPIKey `json:"keys"`
}

// UnmarshalJSON decodes the response, requiring keys.
func (r *AuthListAPIKeysResponse) UnmarshalJSON(data []byte) error {
	type plain AuthListAPIKeysResponse
	return decodeRequired("AuthListAPIKeysResponse", data, (*plain)(r), "keys")
}

// IssuedAPIKey describes an API key (never the key itself). Times are Unix
// seconds.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#IssuedApiKey
type IssuedAPIKey struct {
	ID          int32        `json:"id"`
	Name        string       `json:"name"`
	Permissions []Permission `json:"permissions"`
	CreatedAt   int64        `json:"created_at"`
	LastUsedAt  *int64       `json:"last_used_at"`
	RevokedAt   *int64       `json:"revoked_at"`
	ExpiresAt   *int64       `json:"expires_at"`
}

// UnmarshalJSON decodes the key description, requiring its non-optional
// members.
func (k *IssuedAPIKey) UnmarshalJSON(data []byte) error {
	type plain IssuedAPIKey
	return decodeRequired("IssuedAPIKey", data, (*plain)(k), "id", "name", "permissions", "created_at")
}

// AuthRevokeAPIKeyRequest is the params of auth.revoke_api_key.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#AuthRevokeApiKeyRequest
type AuthRevokeAPIKeyRequest struct {
	ID int32 `json:"id"`
}

// CreateAPIKey mints an API key (auth.create_api_key). The daemon requires an
// Admin user session: it refuses API keys for this method, so a client
// configured with one gets IsUnauthorized. A name or permission that is not
// valid UTF-8 is refused before sending.
func (c *Client) CreateAPIKey(ctx context.Context, req AuthCreateAPIKeyRequest) (AuthCreateAPIKeyResponse, error) {
	// encoding/json would send text that is not valid UTF-8 altered.
	if !utf8.ValidString(req.Name) {
		return AuthCreateAPIKeyResponse{}, errors.New("walletd: auth.create_api_key: name is not valid UTF-8")
	}
	for _, p := range req.Permissions {
		if !utf8.ValidString(p) {
			return AuthCreateAPIKeyResponse{}, errors.New("walletd: auth.create_api_key: a permission is not valid UTF-8")
		}
	}
	if req.Permissions == nil {
		req.Permissions = []string{}
	}
	var resp AuthCreateAPIKeyResponse
	if err := c.call(ctx, MethodAuthCreateAPIKey, req, &resp); err != nil {
		return AuthCreateAPIKeyResponse{}, err
	}
	return resp, nil
}

// ListAPIKeys lists the daemon's API keys (auth.list_api_keys), revoked ones
// too when includeRevoked is set. It needs an Admin user session.
func (c *Client) ListAPIKeys(ctx context.Context, includeRevoked bool) ([]IssuedAPIKey, error) {
	var resp AuthListAPIKeysResponse
	if err := c.call(ctx, MethodAuthListAPIKeys, AuthListAPIKeysRequest{IncludeRevoked: includeRevoked}, &resp); err != nil {
		return nil, err
	}
	return resp.Keys, nil
}

// RevokeAPIKey revokes the API key with the given id (auth.revoke_api_key). It
// needs an Admin user session.
func (c *Client) RevokeAPIKey(ctx context.Context, id int32) error {
	var resp json.RawMessage
	return c.call(ctx, MethodAuthRevokeAPIKey, AuthRevokeAPIKeyRequest{ID: id}, &resp)
}
