package validatornode

import (
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// TestIdentityNetwork: the network is read from the swarm protocol version
// exactly as upstream writes and parses it, and anything else fails.
func TestIdentityNetwork(t *testing.T) {
	for _, n := range ootle.Networks() {
		// As bootstrap.rs writes it: format!("/tari/{}/0.0.1", config.network).
		got, err := GetIdentityResponse{ProtocolVersion: "/tari/" + n.String() + "/0.0.1"}.Network()
		if err != nil || got != n {
			t.Errorf("%s: Network() = %v, %v", n, got, err)
		}
	}
	// The version is informational, but must parse as upstream's Version.
	for _, v := range []string{"/tari/igor/1.2.3", "/tari/igor/65535.0.0", "/tari/igor/+1.02.3"} {
		if got, err := (GetIdentityResponse{ProtocolVersion: v}).Network(); err != nil || got != ootle.Igor {
			t.Errorf("%q: Network() = %v, %v", v, got, err)
		}
	}
	for _, tc := range []struct{ version, want string }{
		{"", "is not of the form"},
		{"tari/esmeralda/0.0.1", "is not of the form"},
		{"/tari/esmeralda", "is not of the form"},
		{"/tari/esmeralda/0.0.1/", "is not of the form"},
		{"/tari/esmeralda/0.0.1/x", "is not of the form"},
		{"//esmeralda/0.0.1", "is not of the form"},
		{"/tari//0.0.1", "is not of the form"},
		{"/tari/esmeralda/0.0", "is not of the form"},
		{"/tari/esmeralda/0.0.1.4", "is not of the form"},
		{"/tari/esmeralda/0.0.65536", "is not of the form"},
		{"/tari/esmeralda/0.-1.0", "is not of the form"},
		{"/tari/esmeralda/0.++1.0", "is not of the form"},
		{"/tari/esmeralda/not-a-version", "is not of the form"},
		{"/tari/esmeralda/ 0.0.1", "is not of the form"},
		{"/ipfs/esmeralda/0.0.1", `names domain "ipfs", not tari`},
		{"/Tari/esmeralda/0.0.1", `names domain "Tari", not tari`},
		// Upstream compares the name exactly, and writes it lower-case.
		{"/tari/Esmeralda/0.0.1", `unknown network "Esmeralda"`},
		{"/tari/esme/0.0.1", `unknown network "esme"`},
		{"/tari/testnet/0.0.1", `unknown network "testnet"`},
		{"/tari/" + strings.Repeat("x", 100) + "/0.0.1", `unknown network "` + strings.Repeat("x", 32) + `"...`},
	} {
		got, err := GetIdentityResponse{ProtocolVersion: tc.version}.Network()
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "validatornode: get_identity: ") {
			t.Errorf("%q: Network() = %v, %v, want an error containing %q", tc.version, got, err, tc.want)
		}
	}
}

// TestIdentityNamesAreRedacted: the names in a protocol version are text the
// node chose, so the error that quotes one replaces anything shaped like a
// token the wallet daemon issues, also one that the cut at 32 bytes splits.
func TestIdentityNamesAreRedacted(t *testing.T) {
	const secret = "s3cr3tT0kenBody"
	for _, v := range []string{
		"/tw_" + secret + "/esmeralda/0.0.1",
		"/tari/tc_" + secret + "/0.0.1",
		"/tari/" + strings.Repeat("x", 20) + "-tw_" + secret + secret + "/0.0.1",
	} {
		_, err := GetIdentityResponse{ProtocolVersion: v}.Network()
		if err == nil || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "[redacted]") {
			t.Errorf("%q: %v", v, err)
		}
	}
}
