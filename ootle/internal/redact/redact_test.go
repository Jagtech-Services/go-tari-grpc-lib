package redact

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestFromURL(t *testing.T) {
	u, err := url.Parse("https://alice:s3cret-pw@example.com/tok/0123456789abcdef/api?key=q-secret-1&x=ab")
	if err != nil {
		t.Fatal(err)
	}
	s := FromURL(u)
	basic := base64.StdEncoding.EncodeToString([]byte("alice:s3cret-pw"))
	for _, secret := range []string{
		"alice", "s3cret-pw", basic,
		"/tok/0123456789abcdef/api", "0123456789abcdef",
		"key=q-secret-1&x=ab", "q-secret-1",
		url.QueryEscape(basic),
	} {
		text := "before " + secret + " after"
		if got := s.Scrub(text); strings.Contains(got, secret) || !strings.Contains(got, Replacement) {
			t.Errorf("Scrub(%q) = %q, want the secret replaced", text, got)
		}
	}
	// Short path segments and values are ordinary words, kept.
	for _, keep := range []string{"api", "tok", "ab"} {
		if got := s.Scrub("the " + keep + " word"); got != "the "+keep+" word" {
			t.Errorf("Scrub kept %q? got %q", keep, got)
		}
	}
}

func TestLongestFirst(t *testing.T) {
	s := (*Secrets)(nil).With("abc", "abcdef")
	if got := s.Scrub("xabcdefx"); got != "x"+Replacement+"x" {
		t.Errorf("Scrub = %q, want the longer secret replaced whole", got)
	}
	if s.Longest() != len("abcdef") {
		t.Errorf("Longest = %d", s.Longest())
	}
}

func TestWithDoesNotModify(t *testing.T) {
	base := (*Secrets)(nil).With("first-secret")
	more := base.With("second-secret")
	if got := base.Scrub("second-secret"); got != "second-secret" {
		t.Errorf("base was modified: %q", got)
	}
	if got := more.Scrub("first-secret second-secret"); got != Replacement+" "+Replacement {
		t.Errorf("With = %q", got)
	}
}

func TestNilAndShort(t *testing.T) {
	var s *Secrets
	if s.Scrub("text") != "text" || s.Longest() != 0 {
		t.Error("nil Secrets must hold none")
	}
	if got := s.With("", "ab").Scrub("ab"); got != "ab" {
		t.Errorf("short strings must be ignored, got %q", got)
	}
	if got := FromURL(nil).Scrub("x"); got != "x" {
		t.Errorf("FromURL(nil) = %q", got)
	}
}

// clean is the per-rune cleaner the clients pass to ScrubPrefix.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == utf8.RuneError || (unicode.IsControl(r) && r != ' ') {
			return -1
		}
		return r
	}, s)
}

// leak reports the first 6-byte piece of secret that text contains.
func leak(text, secret string) (string, bool) {
	for i := 0; i+6 <= len(secret); i++ {
		if strings.Contains(text, secret[i:i+6]) {
			return secret[i : i+6], true
		}
	}
	return "", false
}

// TestScrubPrefixDropsACutSecret: text cut inside a secret must not keep the
// start of it, however much the text before it shrinks when cleaned and
// scrubbed, and however the start of the secret is itself changed by a
// shorter secret inside it.
func TestScrubPrefixDropsACutSecret(t *testing.T) {
	const token = "tok-0123456789abcdef-alice-ghijklmnop-alice-qrstuv"
	s := (*Secrets)(nil).With(token, "alice")
	cases := map[string]string{
		"plain":                    strings.Repeat("a", 100),
		"after control characters": strings.Repeat("\n\x00", 100) + "a",
		"after whole echoes":       strings.Repeat(token+" ", 5),
		"split by control chars":   "a",
	}
	for name, lead := range cases {
		// Every cut inside the last copy of the token.
		for cutAt := 1; cutAt < len(token); cutAt++ {
			tok := token
			if name == "split by control chars" {
				tok = strings.Join(strings.Split(token, ""), "\x00")
			}
			text := lead + tok
			text = text[:len(lead)+min(cutAt, len(tok))]
			got := s.ScrubPrefix(text, true, clean)
			if piece, ok := leak(got, token); ok {
				t.Fatalf("%s, cut after %d bytes: %q leaks %q", name, cutAt, got, piece)
			}
			if !utf8.ValidString(got) {
				t.Errorf("%s: %q is not valid UTF-8", name, got)
			}
		}
	}
}

func TestScrubPrefix(t *testing.T) {
	s := (*Secrets)(nil).With("secret-token")
	// Not cut: the same as scrubbing before and after clean.
	text := "a secret-\x00token and secret-token\n"
	if got, want := s.ScrubPrefix(text, false, clean), "a [redacted] and [redacted]"; got != want {
		t.Errorf("ScrubPrefix(not cut) = %q, want %q", got, want)
	}
	// A secret ending in the dropped end is replaced whole, not cut.
	text = "head secret-token" + strings.Repeat("x", 5)
	if got, want := s.ScrubPrefix(text, true, clean), "head [redacted]"; got != want {
		t.Errorf("ScrubPrefix = %q, want %q", got, want)
	}
	// Only the last Longest kept bytes are dropped.
	text = strings.Repeat("k", 20) + strings.Repeat("d", len("secret-token"))
	if got, want := s.ScrubPrefix(text, true, clean), strings.Repeat("k", 20); got != want {
		t.Errorf("ScrubPrefix = %q, want %q", got, want)
	}
	// No secrets: nothing to drop.
	if got := (*Secrets)(nil).ScrubPrefix("abc\x00", true, clean); got != "abc" {
		t.Errorf("ScrubPrefix with no secrets = %q", got)
	}
}
