package ootle

import (
	"strings"
	"testing"
)

func TestCheckVersion(t *testing.T) {
	for _, v := range []string{UpstreamVersion, "0.57.0", "v0.57.3", "0.57.1-rc.1", " 0.57.12 ", "0.57"} {
		if err := CheckVersion(v); err != nil {
			t.Errorf("CheckVersion(%q) = %v, want nil", v, err)
		}
	}
	for _, v := range []string{"0.58.0", "0.56.9", "1.57.0", "v1.57", "garbage", "unknown", "", "0", "0.x.1", "57.0", "-0.57.0"} {
		err := CheckVersion(v)
		if err == nil {
			t.Errorf("CheckVersion(%q) = nil, want an error", v)
			continue
		}
		if want := "want 0.57.x"; !strings.HasSuffix(err.Error(), want) {
			t.Errorf("CheckVersion(%q) = %q, want it to end %q", v, err, want)
		}
	}
	// A long or odd version is quoted and cut, never written raw.
	long := "0.58.0-" + strings.Repeat("x", 100) + "\nsecond line"
	err := CheckVersion(long)
	if err == nil || strings.Contains(err.Error(), "\n") || strings.Contains(err.Error(), "second line") || !strings.Contains(err.Error(), `version "0.58.0-xxx`) {
		t.Errorf("CheckVersion(long) = %q", err)
	}
}

// TestCheckVersionRedactsTokens: the version is text a server chose, and the
// error may be logged, so it replaces anything shaped like a token the wallet
// daemon issues, also one that the cut at 64 bytes splits.
func TestCheckVersionRedactsTokens(t *testing.T) {
	const secret = "s3cr3tT0kenBody"
	for _, v := range []string{
		"0.58.0-tw_" + secret,
		"tc_" + secret,
		"0.58.0+eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiI" + secret + ".c2lnbmF0dXJl",
		// The token starts 10 bytes before the cut.
		"0.58.0-" + strings.Repeat("x", 46) + "-tw_" + secret + secret,
	} {
		err := CheckVersion(v)
		if err == nil || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "[redacted]") || !strings.HasSuffix(err.Error(), "want 0.57.x") {
			t.Errorf("CheckVersion(%q) = %v", v, err)
		}
	}
}
