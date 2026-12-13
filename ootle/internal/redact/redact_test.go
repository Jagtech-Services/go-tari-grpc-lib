package redact

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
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
