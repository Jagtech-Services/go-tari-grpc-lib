package ootle

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// Upstream crates/ootle_network network_bytes / network_from_str /
// network_from_byte tests, plus the HRPs of crates/ootle_address/src/hrp.rs.
func TestNetworkTable(t *testing.T) {
	for _, tc := range []struct {
		n    Network
		b    byte
		name string
		hrp  string
	}{
		{MainNet, 0x00, "mainnet", "otl_"},
		{StageNet, 0x01, "stagenet", "otl_stg_"},
		{NextNet, 0x02, "nextnet", "otl_nxt_"},
		{LocalNet, 0x10, "localnet", "otl_loc_"},
		{Igor, 0x24, "igor", "otl_igr_"},
		{Esmeralda, 0x26, "esmeralda", "otl_esm_"},
	} {
		if !tc.n.Valid() || tc.n.Byte() != tc.b || tc.n.String() != tc.name || tc.n.HRP() != tc.hrp {
			t.Errorf("%v: Valid %t Byte 0x%02x String %q HRP %q", tc.n, tc.n.Valid(), tc.n.Byte(), tc.n.String(), tc.n.HRP())
		}
		if got, err := NetworkFromByte(tc.b); err != nil || got != tc.n {
			t.Errorf("NetworkFromByte(0x%02x) = %v, %v", tc.b, got, err)
		}
		if got, err := ParseNetwork(tc.name); err != nil || got != tc.n {
			t.Errorf("ParseNetwork(%q) = %v, %v", tc.name, got, err)
		}
		text, err := tc.n.MarshalText()
		if err != nil || string(text) != tc.name {
			t.Errorf("MarshalText(%v) = %q, %v", tc.n, text, err)
		}
		var back Network
		if err := back.UnmarshalText(text); err != nil || back != tc.n {
			t.Errorf("UnmarshalText(%q) = %v, %v", text, back, err)
		}
	}
}

func TestNetworks(t *testing.T) {
	got := Networks()
	want := []Network{MainNet, StageNet, NextNet, LocalNet, Igor, Esmeralda}
	if len(got) != len(want) {
		t.Fatalf("Networks() = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Networks()[%d] = %v, want %v", i, got[i], want[i])
		}
	}
	got[0] = Igor // the caller's copy
	if Networks()[0] != MainNet {
		t.Error("Networks() returned shared state")
	}
}

func TestInvalidNetwork(t *testing.T) {
	for _, b := range []byte{0x03, 0x0f, 0x11, 0x25, 0x27, 0xff} {
		n := Network(b)
		if n.Valid() || n.HRP() != "" {
			t.Errorf("Network(0x%02x): Valid %t HRP %q", b, n.Valid(), n.HRP())
		}
		if _, err := NetworkFromByte(b); err == nil {
			t.Errorf("NetworkFromByte(0x%02x) succeeded", b)
		}
		if _, err := n.MarshalText(); err == nil {
			t.Errorf("Network(0x%02x).MarshalText() succeeded", b)
		}
		if !strings.HasPrefix(n.String(), "Network(0x") {
			t.Errorf("Network(0x%02x).String() = %q", b, n.String())
		}
	}
}

// ParseNetwork is upstream Network::from_str: case-insensitive, "esme" alias,
// no trimming.
func TestParseNetwork(t *testing.T) {
	for s, want := range map[string]Network{
		"MAINNET":   MainNet,
		"MainNet":   MainNet,
		"StageNet":  StageNet,
		"NEXTNET":   NextNet,
		"LocalNet":  LocalNet,
		"IGOR":      Igor,
		"Esmeralda": Esmeralda,
		"esme":      Esmeralda,
		"ESME":      Esmeralda,
	} {
		if got, err := ParseNetwork(s); err != nil || got != want {
			t.Errorf("ParseNetwork(%q) = %v, %v; want %v", s, got, err, want)
		}
	}
	for _, s := range []string{
		"", "invalid network", " mainnet", "mainnet ", "main", "mainnet\n", "esmer", "testnet", "otl_",
		"\u0130gor", // Turkish capital dotted I: Rust's to_lowercase gives "i" + U+0307 + "gor", not "igor"
		"0", "38",
	} {
		if got, err := ParseNetwork(s); err == nil {
			t.Errorf("ParseNetwork(%q) = %v, want an error", s, got)
		}
	}
	long := strings.Repeat("x", 1000)
	if _, err := ParseNetwork(long); err == nil || len(err.Error()) > 100 {
		t.Errorf("ParseNetwork(long) error = %v; want a short error", err)
	}
}

// The serde form is exact: lower-case names only, no alias.
func TestNetworkUnmarshalTextIsStrict(t *testing.T) {
	for _, s := range []string{"Mainnet", "MAINNET", "esme", "", " mainnet", "otl_esm_"} {
		n := Igor
		if err := n.UnmarshalText([]byte(s)); err == nil {
			t.Errorf("UnmarshalText(%q) succeeded", s)
		}
		if n != Igor {
			t.Errorf("UnmarshalText(%q) changed the receiver to %v", s, n)
		}
	}
}

func TestNetworkJSON(t *testing.T) {
	type wrapper struct {
		Network Network `json:"network"`
	}
	b, err := json.Marshal(wrapper{Esmeralda})
	if err != nil || string(b) != `{"network":"esmeralda"}` {
		t.Fatalf("Marshal = %s, %v", b, err)
	}
	var w wrapper
	if err := json.Unmarshal([]byte(`{"network":"localnet"}`), &w); err != nil || w.Network != LocalNet {
		t.Fatalf("Unmarshal = %v, %v", w.Network, err)
	}
	// null must not silently become MainNet (the zero value).
	for _, in := range []string{`{"network":null}`, `{"network":0}`, `{"network":16}`, `{"network":"Esmeralda"}`, `{"network":["mainnet"]}`} {
		w := wrapper{Network: Igor}
		if err := json.Unmarshal([]byte(in), &w); err == nil {
			t.Errorf("Unmarshal(%s) succeeded with %v", in, w.Network)
		}
	}
	// serde_json also reads a unit variant as {"<variant>":null}
	// (serde_json 1.0.149 de.rs deserialize_enum and VariantAccess::unit_variant),
	// so upstream decodes these as networks. No upstream serializer writes that
	// form; it is deliberately refused (see the package documentation).
	for _, in := range []string{
		`{"network":{"mainnet":null}}`,
		`{"network":{"esmeralda":null}}`,
		`{"network":{"localnet":null}}`,
		`{"network":{"mainnet":"mainnet"}}`,
		`{"network":{}}`,
	} {
		w := wrapper{Network: Igor}
		if err := json.Unmarshal([]byte(in), &w); err == nil || w.Network != Igor {
			t.Errorf("Unmarshal(%s) = %v, %v; want an error and the receiver unchanged", in, w.Network, err)
		}
	}
	// An optional network is a pointer: null leaves it nil.
	var opt struct {
		Network *Network `json:"network"`
	}
	if err := json.Unmarshal([]byte(`{"network":null}`), &opt); err != nil || opt.Network != nil {
		t.Errorf("optional null: %v, %v", opt.Network, err)
	}
	if _, err := json.Marshal(wrapper{Network(0x99)}); err == nil {
		t.Error("Marshal(invalid network) succeeded")
	}
}

// TestUnknownNamesAreRedacted: a network name or memo kind may be text a
// server chose (an indexer's /info, a payer's memo), so the error that quotes
// it replaces anything shaped like a token the wallet daemon issues, also one
// that the cut at 32 bytes splits.
func TestUnknownNamesAreRedacted(t *testing.T) {
	const secret = "s3cr3tT0kenBody"
	for _, s := range []string{"tw_" + secret, "esmeralda tc_" + secret, strings.Repeat("x", 12) + " tw_" + secret + secret} {
		_, err1 := ParseNetwork(s)
		var n Network
		err2 := n.UnmarshalText([]byte(s))
		var m Memo
		err3 := m.UnmarshalJSON([]byte(`{` + strconv.Quote(s) + `:"x"}`))
		for i, err := range []error{err1, err2, err3} {
			if err == nil || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "[redacted]") {
				t.Errorf("%q, error %d: %v", s, i+1, err)
			}
		}
	}
}
