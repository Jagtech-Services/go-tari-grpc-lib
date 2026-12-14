package walletd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// TestInvalidUTF8_RefusedBeforeSending checks that text which encoding/json
// would send altered (each invalid byte replaced by U+FFFD) is refused before
// anything is sent: the daemon would otherwise act on another tag, account
// name, manifest or key name than the caller gave.
func TestInvalidUTF8_RefusedBeforeSending(t *testing.T) {
	const bad = "caf\xe9" // Latin-1, not UTF-8
	ctx := context.Background()
	name := bad
	okManifest := TransactionSubmitManifestRequest{Manifest: "fn main() {}", MaxFee: 10}
	for _, tc := range []struct {
		name string
		call func(*Client) error
		want string
		// sentinel, when set, is an error errors.Is must find.
		sentinel error
	}{
		{"stealth destination tag", func(c *Client) error {
			req := faucetTransfer(t)
			req.Transfers[0].DestinationAddress = mustAddress(t, payerAddr) // on esmeralda
			req.Transfers[0].DestinationTag = &name
			_, err := c.StealthTransfer(ctx, req)
			return err
		}, "destination tag is not valid UTF-8", ErrInvalidTransfer},
		{"transfer account name", func(c *Client) error {
			key, err := ParsePublicKey(payerKey)
			if err != nil {
				return err
			}
			ref := AccountByName(bad)
			req := AccountsTransferRequest{
				Account:              &ref,
				Amount:               mustAmount(t, "1000"),
				ResourceAddress:      mustResource(t, nativeRes),
				DestinationPublicKey: key,
				MaxFee:               2000,
			}
			_, err = c.Transfer(ctx, req)
			return err
		}, "not valid UTF-8", ErrInvalidTransfer},
		{"get account name", func(c *Client) error {
			_, err := c.GetAccount(ctx, AccountByName(bad))
			return err
		}, "not valid UTF-8", nil},
		{"create_or_get account name", func(c *Client) error {
			ref := AccountByName(bad)
			_, err := c.CreateOrGetAccount(ctx, AccountsCreateOrGetRequest{Account: &ref})
			return err
		}, "not valid UTF-8", nil},
		{"create account name", func(c *Client) error {
			_, err := c.CreateAccount(ctx, AccountsCreateRequest{AccountName: &name})
			return err
		}, "not valid UTF-8", nil},
		{"manifest", func(c *Client) error {
			req := okManifest
			req.Manifest = "fn main() { let s = \"" + bad + "\"; }"
			_, err := c.SubmitManifest(ctx, req)
			return err
		}, "manifest is not valid UTF-8", ErrInvalidSubmission},
		{"manifest variable value", func(c *Client) error {
			req := okManifest
			req.Variables = map[string]string{"memo": bad}
			_, err := c.SubmitManifest(ctx, req)
			return err
		}, "variable", ErrInvalidSubmission},
		{"manifest variable name", func(c *Client) error {
			req := okManifest
			req.Variables = map[string]string{bad: "x"}
			_, err := c.SubmitManifest(ctx, req)
			return err
		}, "variable", ErrInvalidSubmission},
		{"blob name", func(c *Client) error {
			req := okManifest
			req.Blobs = map[string][]byte{bad: {1}}
			_, err := c.SubmitManifest(ctx, req)
			return err
		}, "blob name", ErrInvalidSubmission},
		{"api key name", func(c *Client) error {
			_, err := c.CreateAPIKey(ctx, AuthCreateAPIKeyRequest{Name: bad, Permissions: []string{"accounts:read"}})
			return err
		}, "name is not valid UTF-8", nil},
		{"api key permission", func(c *Client) error {
			_, err := c.CreateAPIKey(ctx, AuthCreateAPIKeyRequest{Name: "gw", Permissions: []string{bad}})
			return err
		}, "permission is not valid UTF-8", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWalletd(t, map[string]handler{})
			err := tc.call(f.client(t, WithAPIKey("k"), WithNetwork(ootle.Esmeralda)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if tc.sentinel != nil && !errors.Is(err, tc.sentinel) {
				t.Errorf("err = %v, want errors.Is %v", err, tc.sentinel)
			}
			if IsAmbiguousSubmit(err) {
				t.Errorf("a refusal before sending is ambiguous: %v", err)
			}
			if strings.Count(err.Error(), "walletd: ") != 1 {
				t.Errorf("prefix repeated: %v", err)
			}
			if n := len(f.Calls()); n != 0 {
				t.Errorf("%d calls sent", n)
			}
		})
	}
}

// TestInvalidUTF8_WouldBeAltered pins why the checks exist: encoding/json
// sends invalid UTF-8 replaced by U+FFFD, without an error.
func TestInvalidUTF8_WouldBeAltered(t *testing.T) {
	b, err := json.Marshal("caf\xe9")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "\"caf\\ufffd\"" {
		t.Errorf("json.Marshal = %s; if encoding/json now refuses invalid UTF-8, the checks are redundant but harmless", b)
	}
	// ComponentAddressOrName refuses it when marshalled on its own too.
	if _, err := json.Marshal(AccountByName("caf\xe9")); err == nil {
		t.Error("AccountByName with invalid UTF-8 marshalled")
	}
	if b, err := json.Marshal(AccountByName("café")); err != nil || string(b) != `{"Name":"café"}` {
		t.Errorf("AccountByName(café) = %s, %v", b, err)
	}
}
