package ootle

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/redact"
)

// CheckVersion reports whether version, a daemon's version as it reports it
// ("0.57.3", or "v0.57.3"), has the major and minor version of
// UpstreamVersion, the release whose wire formats this module mirrors: the
// daemons' 0.x minor releases change them, and a patch release (or a
// pre-release of one) of the same minor release keeps them. It returns nil if
// so, and otherwise an error that names the version reported and the one
// wanted. The version is text a server chose: the error quotes it cut to 64
// bytes, with anything shaped like a token the wallet daemon issues (a JSON
// Web Token, or a tw_ or tc_ token) replaced by "[redacted]". The clients'
// CheckCompatible methods wrap it with their package's ErrIncompatibleVersion.
func CheckVersion(version string) error {
	want, ok := majorMinor(UpstreamVersion)
	if !ok {
		return fmt.Errorf("cannot read UpstreamVersion %q", UpstreamVersion)
	}
	if got, ok := majorMinor(version); !ok || got != want {
		// Cut, then scrubbed: a token cut short keeps the start it is
		// recognised by, and a long version costs no more to scrub.
		cut := len(version) > 64
		if cut {
			version = strings.ToValidUTF8(version[:64], "")
		}
		version = (*redact.Secrets)(nil).Scrub(version)
		if cut {
			version += "..."
		}
		return fmt.Errorf("version %s, want %d.%d.x", strconv.Quote(version), want[0], want[1])
	}
	return nil
}

// majorMinor reads "[v]MAJOR.MINOR[.PATCH...]".
func majorMinor(v string) ([2]uint64, bool) {
	parts := strings.SplitN(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".", 3)
	if len(parts) < 2 {
		return [2]uint64{}, false
	}
	var out [2]uint64
	for i := range 2 {
		n, err := strconv.ParseUint(parts[i], 10, 64)
		if err != nil {
			return [2]uint64{}, false
		}
		out[i] = n
	}
	return out, true
}
