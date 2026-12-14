package redact

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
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

// TestScrubJWTShapes: a JSON Web Token, or the start of one, is redacted by
// its shape, whatever secrets are known, and ordinary words are kept.
func TestScrubTokenShapes(t *testing.T) {
	const (
		jwt    = "eyJ0eXAiOiJKV1QiLCJhbGciOiJFZERTQSJ9.eyJpZCI6NDJ9.c2lnbmF0dXJl"
		apiKey = "tw_q83vEi8d0lKQ_-Xy1aYJcV5Vt2WkJ0fH3n9sNcR7uZM"
		cookie = "tc_A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8S9t0U1v"
	)
	for _, s := range []*Secrets{nil, (*Secrets)(nil).With("other-secret")} {
		for _, tc := range []struct{ text, want string }{
			{jwt, Replacement},
			{apiKey, Replacement},
			{cookie, Replacement},
			{`{"token":"` + jwt + `"}`, `{"token":"` + Replacement + `"}`},
			{`{"api_key":"` + apiKey + `","id":3}`, `{"api_key":"` + Replacement + `","id":3}`},
			{`{\"token\":\"` + jwt + `\"}`, `{\"token\":\"` + Replacement + `\"}`},
			{"Bearer " + jwt + " refused", "Bearer " + Replacement + " refused"},
			{"Authorization=Bearer%20" + apiKey + "&x=1", "Authorization=Bearer%20" + Replacement + "&x=1"},
			{"%22" + jwt + "%22", "%22" + Replacement + "%22"},
			{"key_" + cookie, "key_" + Replacement},
			{jwt[:20], Replacement},
			{jwt[:3], Replacement},
			{apiKey[:3], Replacement},
			{"a " + jwt + ", b " + apiKey + "; c " + cookie, "a " + Replacement + ", b " + Replacement + "; c " + Replacement},
			// A token split by a character a clean function would remove is
			// replaced whole.
			{jwt[:10] + "\x01" + jwt[10:], Replacement},
			{apiKey[:10] + "\xff" + apiKey[10:], Replacement},
		} {
			if got := s.Scrub(tc.text); got != tc.want {
				t.Errorf("Scrub(%q) = %q, want %q", tc.text, got, tc.want)
			}
		}
		for _, keep := range []string{"they eye a jet", "keyJam", "EYJ0", "eyj0eXAi", "etc_x", "stw_x", "Tw_x", "network tw", "tc", "a tc-b",
			`keys:\nother`, `a\tb`, `key\u003dvalue`, `\u0027tw\u0027`, `\ntc-x`} {
			if got := s.Scrub(keep); got != keep {
				t.Errorf("Scrub(%q) = %q, want it kept", keep, got)
			}
		}

		// In raw JSON text (an error object's data, a JSON error page) a
		// token can follow a string escape that ends in a letter or digit:
		// \n, \t and \r\n, and the \u escapes an HTML-safe encoder writes
		// for '=', an apostrophe and a double quote. The backslashes here are
		// literal.
		for _, esc := range []string{`\n`, `\t`, `\r\n`, `\b`, `\f`, `\u003d`, `\u003D`, `\u0027`, `\u0022`} {
			for _, token := range []string{jwt, apiKey, cookie} {
				for _, text := range []string{
					`{"data":"keys:` + esc + token + `"}`,
					`{"error":"api_key` + esc + token + `"}`,
					esc + token,
					`bad key ` + esc + token + esc + ` refused`,
				} {
					got := s.Scrub(text)
					if piece, ok := leak(got, token); ok {
						t.Errorf("Scrub(%q) = %q, keeps %q of the token", text, got, piece)
					}
					if !strings.Contains(got, esc+Replacement) {
						t.Errorf("Scrub(%q) = %q, want the escape kept and the token replaced", text, got)
					}
				}
			}
		}
	}

	// Cut inside the token, or split by a removed character: nothing of the
	// token is kept.
	clean := func(x string) string {
		return strings.Map(func(r rune) rune {
			if r == utf8.RuneError || unicode.IsControl(r) {
				return -1
			}
			return r
		}, x)
	}
	s := (*Secrets)(nil).With("0123456789abcdef")
	for _, token := range []string{jwt, apiKey, cookie} {
		for cut := 3; cut <= len(token); cut++ {
			for _, text := range []string{"token " + token[:cut], "token\n" + token[:cut], "token " + token[:cut/2] + "\x00" + token[cut/2:cut]} {
				got := s.ScrubPrefix(text, true, clean)
				for _, part := range []string{token[:3], token[3:cut]} {
					if len(part) >= 3 && strings.Contains(got, part) {
						t.Errorf("ScrubPrefix(%q) = %q, keeps %q", text, got, part)
					}
				}
				if got := s.ScrubPrefix(text, false, clean); got != "token"+Replacement && got != "token "+Replacement {
					t.Errorf("ScrubPrefix(%q, whole) = %q", text, got)
				}
			}
		}
	}
}

// TestQuotedSecrets: net/http's own errors quote what a server sent back
// with %q, which escapes a quote or backslash in a secret; the secret is
// replaced in that form too.
func TestQuotedSecrets(t *testing.T) {
	u, err := url.Parse(`http://example.com/a"b\c-path/json_rpc?token=qu"ote\querytoken0123456789`)
	if err != nil {
		t.Fatal(err)
	}
	s := FromURL(u)
	text := fmt.Sprintf("malformed HTTP status code %q", u.RequestURI())
	got := s.Scrub(text)
	if got != `malformed HTTP status code "`+Replacement+`?`+Replacement+`"` {
		t.Errorf("Scrub(%q) = %q, want the path and query replaced", text, got)
	}
}

type testError struct{ text string }

func (e *testError) Error() string { return e.text }

// TestScrubError: an error whose text holds a secret comes back with the
// secret replaced in its text; errors.Is and errors.As still see the error
// and what it wraps, but errors.Unwrap does not return it, so no reporter
// that walks the chain records the text that was replaced. Any other error
// comes back as it is.
func TestScrubError(t *testing.T) {
	s := (*Secrets)(nil).With("querytoken0123456789")
	if s.ScrubError(nil) != nil {
		t.Error("ScrubError(nil) is not nil")
	}
	clean := fmt.Errorf("dial tcp 10.0.0.5:18000: %w", context.DeadlineExceeded)
	if got := s.ScrubError(clean); got != clean {
		t.Errorf("ScrubError(%v) = %v, want it as it is", clean, got)
	}

	inner := &testError{text: `proxy refused "/json_rpc?token=querytoken0123456789"`}
	err := fmt.Errorf("transport: %w: %w", inner, context.DeadlineExceeded)
	got := s.ScrubError(err)
	if want := `transport: proxy refused "/json_rpc?token=` + Replacement + `": context deadline exceeded`; got.Error() != want {
		t.Errorf("ScrubError text = %q, want %q", got, want)
	}
	if !errors.Is(got, context.DeadlineExceeded) {
		t.Error("errors.Is does not see the wrapped context.DeadlineExceeded")
	}
	var te *testError
	if !errors.As(got, &te) || te != inner {
		t.Error("errors.As does not find the wrapped *testError")
	}
	if errors.Unwrap(got) != nil {
		t.Error("errors.Unwrap returns the error whose text was replaced")
	}
	if got := Reword(err, "other text"); got.Error() != "other text" || !errors.Is(got, context.DeadlineExceeded) || errors.Unwrap(got) != nil {
		t.Errorf("Reword = %v", got)
	}
}
