package ootle

import (
	"fmt"
	"strconv"
	"strings"
)

// CheckVersion reports whether version, a daemon's version as it reports it
// ("0.57.3", or "v0.57.3"), has the major and minor version of
// UpstreamVersion, the release whose wire formats this module mirrors: the
// daemons' 0.x minor releases change them, and a patch release (or a
// pre-release of one) of the same minor release keeps them. It returns nil if
// so, and otherwise an error that names the version reported (quoted and cut
// to 64 bytes) and the one wanted. The clients' CheckCompatible methods wrap
// it with their package's ErrIncompatibleVersion.
func CheckVersion(version string) error {
	want, ok := majorMinor(UpstreamVersion)
	if !ok {
		return fmt.Errorf("cannot read UpstreamVersion %q", UpstreamVersion)
	}
	if got, ok := majorMinor(version); !ok || got != want {
		if len(version) > 64 {
			version = strings.ToValidUTF8(version[:64], "") + "..."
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
