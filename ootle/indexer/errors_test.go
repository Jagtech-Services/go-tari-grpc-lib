package indexer

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// TestErrorsPrefixedOnce: an error a Client method returns starts with
// "indexer: <route>: " and names the package once, however deeply the
// failure was nested (a sentinel of this package, a value type's own decode
// error, a submission's ambiguity), and still unwraps to every error it
// carries.
func TestErrorsPrefixedOnce(t *testing.T) {
	ctx := context.Background()
	submit := SubmitTransactionRequest{Transaction: []byte{1}}
	for _, tc := range []struct {
		name   string
		run    func(t *testing.T) error
		want   string
		wraps  []error
		status int
	}{
		{"a status error", func(t *testing.T) error {
			c, _ := fakeIndexer(t, 500, "application/json", []byte(`{"error":"boom"}`))
			_, err := c.GetIdentity(ctx)
			return err
		}, `indexer: GET /identity: HTTP 500 Internal Server Error: boom`, nil, 500},
		{"a value type's decode error", func(t *testing.T) error {
			body := strings.Replace(string(fixture(t, "identity.json")), hexKey, "ab", 1)
			c, _ := fakeIndexer(t, 200, "application/json", []byte(body))
			_, err := c.GetIdentity(ctx)
			return err
		}, `indexer: GET /identity: invalid response: invalid public key: want 64 hex digits`, []error{ErrInvalidResponse}, 0},
		{"a shape error", func(t *testing.T) error {
			c, _ := fakeIndexer(t, 200, "application/json", []byte(`{"peer_id":"p","public_addresses":[]}`))
			_, err := c.GetIdentity(ctx)
			return err
		}, `indexer: GET /identity: invalid response: field public_key is missing`, []error{ErrInvalidResponse}, 0},
		{"an oversize answer", func(t *testing.T) error {
			c, _ := fakeIndexer(t, 200, "application/json", fixture(t, "identity.json"))
			c.maxResponseBytes = 8
			_, err := c.GetIdentity(ctx)
			return err
		}, `indexer: GET /identity: response is larger than the client reads (limit 8 bytes)`, []error{ErrResponseTooLarge}, 0},
		{"a refused request", func(t *testing.T) error {
			c, _ := fakeIndexer(t, 200, "application/json", nil)
			_, err := c.SubmitTransaction(ctx, SubmitTransactionRequest{})
			return err
		}, `indexer: POST /transactions: invalid request: request was not sent: empty transaction`, []error{ErrInvalidRequest, ErrNotSent}, 0},
		{"an ambiguous submission", func(t *testing.T) error {
			c, _ := fakeIndexer(t, 500, "application/json", []byte(`{"error":"boom"}`))
			_, err := c.SubmitTransaction(ctx, submit)
			if !IsAmbiguousSubmit(err) {
				t.Errorf("IsAmbiguousSubmit(%v) = false", err)
			}
			return err
		}, `indexer: POST /transactions: HTTP 500 Internal Server Error: boom (the transaction may have been submitted; look it up before replacing it)`, []error{ErrAmbiguousSubmit}, 500},
		{"an ambiguous submission's undecodable answer", func(t *testing.T) error {
			c, _ := fakeIndexer(t, 200, "application/json", []byte(`[]`))
			_, err := c.SubmitTransaction(ctx, submit)
			return err
		}, `indexer: POST /transactions: invalid response: the value is not an object (the transaction may have been submitted; look it up before replacing it)`, []error{ErrAmbiguousSubmit, ErrInvalidResponse}, 0},
		{"a network mismatch", func(t *testing.T) error {
			c, _ := fakeIndexer(t, 200, "application/json", fixture(t, "info.json"))
			_, err := c.VerifyNetwork(ctx, ootle.MainNet)
			return err
		}, `indexer: GET /info: network mismatch: indexer serves `, []error{ErrNetworkMismatch}, 0},
		{"an inconsistent network byte", func(t *testing.T) error {
			c, _ := fakeIndexer(t, 200, "application/json", []byte(`{"network":"mainnet","network_byte":38}`))
			_, err := c.VerifyNetwork(ctx, ootle.MainNet)
			return err
		}, `indexer: GET /info: invalid response: network mismatch: network mainnet but network_byte 0x26`, []error{ErrInvalidResponse, ErrNetworkMismatch}, 0},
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
			if n := strings.Count(msg, errPrefix); n != 1 {
				t.Errorf("err = %q holds the prefix %d times", msg, n)
			}
			for _, w := range tc.wraps {
				if !errors.Is(err, w) {
					t.Errorf("err = %q does not wrap %q", msg, w)
				}
			}
			var se *StatusError
			if got := errors.As(err, &se); got != (tc.status != 0) || (got && se.StatusCode != tc.status) {
				t.Errorf("err = %q: errors.As(*StatusError) = %v, want status %d", msg, got, tc.status)
			}
		})
	}
}

// TestUnprefixedKeepsTheChain: removing the prefix from a nested error's text
// keeps errors.Is and errors.As working, and never alters a server's message,
// which follows "HTTP <code> <text>: ".
func TestUnprefixedKeepsTheChain(t *testing.T) {
	se := &StatusError{StatusCode: http.StatusBadRequest, Message: "indexer: the server's own words", FromIndexer: true}
	err := opErrorf("GET /x", "%w", se)
	if want := "indexer: GET /x: HTTP 400 Bad Request: indexer: the server's own words"; err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
	var got *StatusError
	if !errors.As(err, &got) || got != se {
		t.Error("errors.As lost the *StatusError")
	}
	nested := opErrorf("GET /y", "%w: %w", ErrInvalidResponse, errors.New("indexer: invalid hash"))
	if want := "indexer: GET /y: invalid response: invalid hash"; nested.Error() != want {
		t.Errorf("err = %q, want %q", nested, want)
	}
	if !errors.Is(nested, ErrInvalidResponse) {
		t.Error("errors.Is lost ErrInvalidResponse")
	}
	if unprefixed(nil) != nil {
		t.Error("unprefixed(nil) != nil")
	}
}
