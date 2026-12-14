package walletd

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/redact"
)

func init() {
	registerTyped(map[string]string{MethodWalletGetInfo: "WalletInfo"})
}

// ErrIncompatibleVersion is wrapped into the error of
// WalletGetInfoResponse.CheckCompatible.
var ErrIncompatibleVersion = errors.New("walletd: daemon version is not the one this package was built against")

// WalletGetInfoResponse is the result of wallet.get_info.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#WalletGetInfoResponse
type WalletGetInfoResponse struct {
	// Version is the daemon's version, for example "0.57.0" (or "unknown").
	Version string `json:"version"`
	// Network is the network's name, for example "esmeralda".
	Network string `json:"network"`
	// NetworkByte is the network's byte, for example 0x26.
	NetworkByte uint8 `json:"network_byte"`
}

// UnmarshalJSON decodes the response, requiring every member.
func (r *WalletGetInfoResponse) UnmarshalJSON(data []byte) error {
	type plain WalletGetInfoResponse
	return decodeRequired("WalletGetInfoResponse", data, (*plain)(r), "version", "network", "network_byte")
}

// NetworkID returns the daemon's network, from NetworkByte. It fails when the
// byte is unknown or the name does not match it.
func (r WalletGetInfoResponse) NetworkID() (ootle.Network, error) {
	n, err := ootle.NetworkFromByte(r.NetworkByte)
	if err != nil {
		return 0, fmt.Errorf("walletd: wallet.get_info: %w", trimPrefix(err))
	}
	if !strings.EqualFold(n.String(), r.Network) {
		return 0, fmt.Errorf("walletd: wallet.get_info: network %s does not match network byte 0x%02x", quoteReported(r.Network), r.NetworkByte)
	}
	return n, nil
}

// quoteReported quotes text the daemon reported for an error message, cut so
// that an error never carries a long input, and with anything shaped like a
// token the wallet daemon issues replaced by "[redacted]", after the cut: a
// token cut short keeps the start it is recognised by.
func quoteReported(s string) string {
	const max = 32
	if len(s) > max {
		return strconv.Quote((*redact.Secrets)(nil).Scrub(strings.ToValidUTF8(s[:max], ""))) + "..."
	}
	return strconv.Quote((*redact.Secrets)(nil).Scrub(s))
}

// CheckCompatible reports whether the daemon's version has the major and
// minor version of ootle.UpstreamVersion, the release whose wire formats this
// package mirrors (the daemon's 0.x minor releases change them; see
// ootle.CheckVersion). The error wraps ErrIncompatibleVersion.
func (r WalletGetInfoResponse) CheckCompatible() error {
	if err := ootle.CheckVersion(r.Version); err != nil {
		return fmt.Errorf("%w: daemon reports %w", ErrIncompatibleVersion, err)
	}
	return nil
}

// WalletInfo returns the daemon's version and network (wallet.get_info). It
// sends no credential. Check the version with CheckCompatible.
func (c *Client) WalletInfo(ctx context.Context) (WalletGetInfoResponse, error) {
	var resp WalletGetInfoResponse
	if err := c.call(ctx, MethodWalletGetInfo, struct{}{}, &resp); err != nil {
		return WalletGetInfoResponse{}, err
	}
	return resp, nil
}
