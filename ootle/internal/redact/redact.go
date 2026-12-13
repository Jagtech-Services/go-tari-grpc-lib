// Package redact removes credentials from text that may reach an error
// message: a server's answer can echo the request (a proxy's error page, a
// debugging endpoint), and with it the token or URL credentials the client
// sent. Errors from the Ootle clients end up in logs, so the clients scrub
// every server-supplied text they put in one.
package redact

import (
	"encoding/base64"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"
)

// Replacement is what Scrub puts in place of a secret.
const Replacement = "[redacted]"

// minSecretBytes is the shortest string treated as a secret. Shorter strings
// are too common in ordinary text to redact without garbling it.
const minSecretBytes = 3

// minPathSegmentBytes is the shortest path segment FromURL treats as a
// possible secret. Tokens are longer; shorter segments ("api", "v1",
// "indexer") are common words that redacting would only garble messages with.
// The whole path is redacted whatever its length.
const minPathSegmentBytes = 8

// Secrets is a set of strings that must not reach an error message. The zero
// value and nil hold none. A Secrets is not modified after it is built, so it
// is safe for concurrent use.
type Secrets struct {
	// list is sorted longest first, so that a secret inside another is not
	// replaced first, leaving the rest of the longer one.
	list []string
}

// FromURL returns the secrets of u: its userinfo, the Basic Authorization
// value net/http derives from it (base64 of "user:password"), its path and
// the path segments of 8 bytes or more, and its query and query values (a
// token is often passed in any of these). Each is held as given and in its
// query- and path-escaped forms.
func FromURL(u *url.URL) *Secrets {
	var b builder
	if u == nil {
		return b.done()
	}
	if u.User != nil {
		user := u.User.Username()
		pass, _ := u.User.Password()
		b.add(user, minSecretBytes)
		b.add(pass, minSecretBytes)
		// net/http sends userinfo as "Authorization: Basic <this>", which a
		// proxy may echo.
		b.add(base64.StdEncoding.EncodeToString([]byte(user+":"+pass)), minSecretBytes)
	}
	if escaped := strings.TrimRight(u.EscapedPath(), "/"); escaped != "" {
		b.add(escaped, minSecretBytes)
		b.add(strings.TrimRight(u.Path, "/"), minSecretBytes)
		for _, seg := range strings.Split(strings.Trim(u.Path, "/"), "/") {
			b.add(seg, minPathSegmentBytes)
		}
	}
	if u.RawQuery != "" {
		b.add(u.RawQuery, minSecretBytes)
		q, _ := url.ParseQuery(u.RawQuery)
		for _, vs := range q {
			for _, v := range vs {
				b.add(v, minSecretBytes)
			}
		}
	}
	return b.done()
}

// With returns a Secrets holding s's secrets and more (each as given and in
// its escaped forms). s is not modified. Strings shorter than 3 bytes are
// ignored.
func (s *Secrets) With(more ...string) *Secrets {
	var b builder
	if s != nil {
		for _, v := range s.list {
			b.addOne(v)
		}
	}
	for _, v := range more {
		b.add(v, minSecretBytes)
	}
	return b.done()
}

// Scrub returns text with every secret replaced by Replacement.
func (s *Secrets) Scrub(text string) string {
	if s == nil {
		return text
	}
	for _, secret := range s.list {
		if strings.Contains(text, secret) {
			text = strings.ReplaceAll(text, secret, Replacement)
		}
	}
	return text
}

// Longest returns the length in bytes of the longest secret (0 when there
// are none): a caller that truncates scrubbed text keeps this much more
// before scrubbing, so that a secret cut in two is still found whole.
func (s *Secrets) Longest() int {
	if s == nil || len(s.list) == 0 {
		return 0
	}
	return len(s.list[0])
}

// ScrubPrefix scrubs text a server sent. It scrubs before and after clean,
// which removes characters (control characters, say) that could split a
// secret, so that a secret split by one is still found. clean must keep or
// remove each rune on its own, as strings.Map does, or remove more.
//
// cut reports that text is only the start of what the server sent: it was
// cut at a byte limit, or reading stopped there. The cut may split a secret,
// and Scrub cannot recognise the start of one, which other text shortened by
// clean and Scrub could then pull into what a caller keeps. So for a cut text
// ScrubPrefix drops the end where such a start can lie: the last Longest
// bytes that clean keeps. A secret that runs from before that point into the
// dropped end is replaced whole, not cut again.
func (s *Secrets) ScrubPrefix(text string, cut bool, clean func(string) string) string {
	whole := s.Scrub(clean(s.Scrub(text)))
	if !cut || s.Longest() == 0 {
		return whole
	}
	// The start of a cut secret is shorter than Longest once cleaned, so it
	// lies within the last Longest bytes clean keeps.
	end := len(text)
	for kept := 0; end > 0 && kept < s.Longest(); {
		_, size := utf8.DecodeLastRuneInString(text[:end])
		kept += len(clean(text[end-size : end]))
		end -= size
	}
	short := s.Scrub(clean(s.Scrub(text[:end])))
	// short is whole without the dropped end, except where a secret runs past
	// end: short has the start of it and whole has it replaced. Keep what the
	// two share, and the replacement where they part.
	n := 0
	for n < len(short) && n < len(whole) && short[n] == whole[n] {
		n++
	}
	if strings.HasPrefix(whole[n:], Replacement) {
		n += len(Replacement)
	}
	return strings.ToValidUTF8(whole[:n], "")
}

type builder struct {
	seen map[string]bool
	list []string
}

func (b *builder) add(s string, min int) {
	if len(s) < min {
		return
	}
	for _, v := range []string{s, url.QueryEscape(s), url.PathEscape(s)} {
		b.addOne(v)
	}
}

func (b *builder) addOne(v string) {
	if b.seen == nil {
		b.seen = map[string]bool{}
	}
	if !b.seen[v] {
		b.seen[v] = true
		b.list = append(b.list, v)
	}
}

func (b *builder) done() *Secrets {
	sort.SliceStable(b.list, func(i, j int) bool { return len(b.list[i]) > len(b.list[j]) })
	return &Secrets{list: b.list}
}
