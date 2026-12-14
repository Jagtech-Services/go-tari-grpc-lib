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
