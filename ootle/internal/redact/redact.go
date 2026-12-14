// Package redact removes credentials from text that may reach an error
// message: a server's answer can echo the request (a proxy's error page, a
// debugging endpoint), and with it the token or URL credentials the client
// sent. Errors from the Ootle clients end up in logs, so the clients scrub
// every server-supplied text they put in one.
package redact

import (
	"encoding/base64"
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strconv"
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
// token is often passed in any of these). Each is held as given, in its
// query- and path-escaped forms, and as Go's %q verb writes it between the
// quotes (net/http's own errors quote what a server sent back that way).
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

// tokenShape matches a bearer token the Ootle wallet daemon issues, or the
// start of one: a JSON Web Token (a base64url run beginning "eyJ", the
// encoding of `{"` with which every JWT header starts, and its other
// dot-separated parts), or an API key or cookie token ("tw_" or "tc_" and a
// base64url run: applications/tari_walletd/src/handlers/auth/api_keys.rs and
// cookie.rs). The daemon issues such tokens (auth.request answers with a JWT,
// auth.create_api_key with an API key) that a client cannot know in advance,
// so they are recognised by their shape.
//
// A token starts a word: group 1, kept, is the start of the text, a character
// that is not a letter or digit, a percent-encoded byte ("%20eyJ..."), or a
// JSON string escape. In raw JSON text (an error object's data, a JSON error
// page) a token can follow an escape that ends in a letter or digit: "\n",
// "\t", or "\u003d" for '=' as an HTML-safe encoder writes it. Its run takes
// in the characters a caller's clean function removes (control characters
// and invalid UTF-8, see ScrubPrefix), so a token split by one is replaced
// whole. A token cut short keeps its prefix, so its start is replaced too.
var tokenShape = regexp.MustCompile(`(^|[^A-Za-z0-9]|%[0-9A-Fa-f]{2}|\\[bfnrt/"\\]|\\u[0-9A-Fa-f]{4})` +
	`(?:eyJ[A-Za-z0-9_\-\x00-\x1f\x7f-\x9f\x{FFFD}]*(?:\.[A-Za-z0-9_\-\x00-\x1f\x7f-\x9f\x{FFFD}]*){0,2}` +
	`|t[wc]_[A-Za-z0-9_\-\x00-\x1f\x7f-\x9f\x{FFFD}]*)`)

// Scrub returns text with every secret, and anything shaped like a token the
// wallet daemon issues (a JSON Web Token, or a "tw_" or "tc_" token), replaced
// by Replacement. A nil Secrets still replaces the latter.
func (s *Secrets) Scrub(text string) string {
	if s != nil {
		for _, secret := range s.list {
			if strings.Contains(text, secret) {
				text = strings.ReplaceAll(text, secret, Replacement)
			}
		}
	}
	if strings.Contains(text, "eyJ") || strings.Contains(text, "tw_") || strings.Contains(text, "tc_") {
		text = tokenShape.ReplaceAllString(text, "${1}"+Replacement)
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

// ScrubError returns err with its text scrubbed (see Scrub): err itself when
// Scrub leaves the text as it is, otherwise Reword(err, the scrubbed text).
// A nil err gives nil. A transport or read error is Go's own text, which can
// quote what a server sent back: a server that echoes the request line makes
// net/http quote the request target, path and query included.
func (s *Secrets) ScrubError(err error) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	if msg := s.Scrub(text); msg != text {
		return Reword(err, msg)
	}
	return err
}

// Reword returns err with its text replaced by msg. errors.Is and errors.As
// still match err and the errors it wraps, but the result has no Unwrap
// method: walking the chain with errors.Unwrap never reaches err, whose text
// msg replaced, so an error reporter that records the text of every error in
// a chain (as sentry-go does) does not record it. An error errors.As finds in
// err's chain keeps its own text.
func Reword(err error, msg string) error { return &reworded{err: err, msg: msg} }

// reworded is err with its text replaced by msg (see Reword).
type reworded struct {
	err error
	msg string
}

func (e *reworded) Error() string        { return e.msg }
func (e *reworded) Is(target error) bool { return errors.Is(e.err, target) }
func (e *reworded) As(target any) bool   { return errors.As(e.err, target) }

type builder struct {
	seen map[string]bool
	list []string
}

func (b *builder) add(s string, min int) {
	if len(s) < min {
		return
	}
	quoted := strconv.Quote(s)
	for _, v := range []string{s, url.QueryEscape(s), url.PathEscape(s), quoted[1 : len(quoted)-1]} {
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
