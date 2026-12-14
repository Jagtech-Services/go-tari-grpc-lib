package ootle

import (
	"fmt"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/redact"
)

// Network is a Tari network, upstream crates/ootle_network Network. Its value
// is the network byte, which matches the Tari layer-1 network enum and is what
// upstream's binary address form carries.
//
// The zero value is MainNet, so a Network field that may be absent needs its
// own presence check; Network's JSON decoding refuses null for that reason.
//
// Upstream: crates/ootle_network/src/lib.rs#Network
type Network uint8

// The Tari networks, with their upstream byte values.
const (
	MainNet   Network = 0x00
	StageNet  Network = 0x01
	NextNet   Network = 0x02
	LocalNet  Network = 0x10
	Igor      Network = 0x24
	Esmeralda Network = 0x26
)

// networkInfo holds the upstream names of a network: its serde/Display name
// (as_key_str) and its address HRP (crates/ootle_address/src/hrp.rs).
type networkInfo struct {
	name string
	hrp  string
}

var networkInfos = map[Network]networkInfo{
	MainNet:   {"mainnet", "otl_"},
	StageNet:  {"stagenet", "otl_stg_"},
	NextNet:   {"nextnet", "otl_nxt_"},
	LocalNet:  {"localnet", "otl_loc_"},
	Igor:      {"igor", "otl_igr_"},
	Esmeralda: {"esmeralda", "otl_esm_"},
}

// Networks returns every network, ordered by network byte.
func Networks() []Network {
	return []Network{MainNet, StageNet, NextNet, LocalNet, Igor, Esmeralda}
}

// ParseNetwork parses a network name exactly as upstream Network::from_str
// does: case-insensitively, one of "mainnet", "stagenet", "nextnet",
// "localnet", "igor", "esmeralda", or the alias "esme" for Esmeralda. There is
// no whitespace trimming.
//
// This is the lenient form for configuration and user input. JSON uses the
// exact lower-case names only (see UnmarshalText).
func ParseNetwork(s string) (Network, error) {
	// Upstream lower-cases with Unicode rules; the only non-ASCII letter whose
	// lower case is ASCII is the Kelvin sign (to 'k'), which no network name
	// contains, so ASCII lower-casing accepts exactly the same strings.
	if n, ok := parseNetworkNames[asciiLower(s)]; ok {
		return n, nil
	}
	return 0, fmt.Errorf("ootle: unknown network %s", quoteShort(s))
}

// parseNetworkNames are the lower-case names upstream Network::from_str
// accepts.
var parseNetworkNames = map[string]Network{
	"mainnet":   MainNet,
	"stagenet":  StageNet,
	"nextnet":   NextNet,
	"localnet":  LocalNet,
	"igor":      Igor,
	"esmeralda": Esmeralda,
	"esme":      Esmeralda,
}

// NetworkFromByte returns the network with network byte b, as upstream
// Network::try_from(u8).
func NetworkFromByte(b byte) (Network, error) {
	n := Network(b)
	if !n.Valid() {
		return 0, fmt.Errorf("ootle: unknown network byte 0x%02x", b)
	}
	return n, nil
}

// Valid reports whether n is one of the six networks.
func (n Network) Valid() bool {
	_, ok := networkInfos[n]
	return ok
}

// String returns the upstream name of the network ("mainnet", "stagenet",
// "nextnet", "localnet", "igor" or "esmeralda"), which is also its JSON form.
// An invalid Network prints as "Network(0x..)".
func (n Network) String() string {
	if info, ok := networkInfos[n]; ok {
		return info.name
	}
	return fmt.Sprintf("Network(0x%02x)", uint8(n))
}

// Byte returns the network byte.
func (n Network) Byte() byte {
	return byte(n)
}

// HRP returns the human-readable prefix of the network's Ootle addresses
// ("otl_" for mainnet, "otl_stg_", "otl_nxt_", "otl_loc_", "otl_igr_",
// "otl_esm_"), or "" for an invalid Network.
func (n Network) HRP() string {
	return networkInfos[n].hrp
}

// MarshalText returns the serde form of the network: its lower-case name.
func (n Network) MarshalText() ([]byte, error) {
	info, ok := networkInfos[n]
	if !ok {
		return nil, fmt.Errorf("ootle: cannot marshal invalid network byte 0x%02x", uint8(n))
	}
	return []byte(info.name), nil
}

// UnmarshalText parses the serde string form of a network: exactly one of the
// lower-case names String returns. Unlike ParseNetwork it is case-sensitive and
// does not accept "esme", as upstream serde (rename_all = "lowercase") does
// not.
func (n *Network) UnmarshalText(text []byte) error {
	for net, info := range networkInfos {
		if string(text) == info.name {
			*n = net
			return nil
		}
	}
	return fmt.Errorf("ootle: unknown network %s", quoteShort(string(text)))
}

// UnmarshalJSON decodes a JSON string with UnmarshalText. It refuses null and
// any other JSON type, so a missing network is never read as MainNet.
//
// It also refuses the one other form upstream accepts: serde_json reads a unit
// variant written as a one-member object with a null value, so upstream
// decodes {"mainnet":null} as MainNet. No upstream serializer writes that
// form, and a value in it is refused here rather than guessed at.
func (n *Network) UnmarshalJSON(data []byte) error {
	s, err := jsonString(data)
	if err != nil {
		return fmt.Errorf("ootle: network %w", err)
	}
	return n.UnmarshalText([]byte(s))
}

// asciiLower lower-cases the ASCII letters of s and leaves every other byte.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// quoteShort quotes s for an error message, truncated so that an error never
// carries a large input. s may be text a server chose (an indexer's network
// name, a memo's kind), so anything shaped like a token the wallet daemon
// issues is replaced by "[redacted]", after the cut: a token cut short keeps
// the start it is recognised by.
func quoteShort(s string) string {
	const max = 32
	if len(s) > max {
		return fmt.Sprintf("%q...", (*redact.Secrets)(nil).Scrub(s[:max]))
	}
	return fmt.Sprintf("%q", (*redact.Secrets)(nil).Scrub(s))
}
