package rustsrc

import (
	"fmt"
	"regexp"
	"strings"
)

// block is a brace-delimited block of the comment-free source, with the
// header that introduces it: everything since the previous ';', '{' or '}'
// outside brackets, attributes included.
type block struct {
	start       int // where the header starts
	open, close int // the braces
	// kind is the item the block belongs to: "mod", "fn", "impl", "trait",
	// "macro" (a macro_rules! definition), "struct", "enum", "union", or ""
	// for any other block (an expression, a macro invocation).
	kind string
	// name is a mod's, fn's, trait's, macro's, struct's or enum's name.
	name string
	// trait and self are an impl's trait (last path segment, generics
	// removed; "" for an inherent impl) and type (likewise).
	trait, self string
	// test reports that the block is compiled only for tests: its header
	// carries a test-only cfg (see TestOnlyCfg), or an enclosing block's
	// does.
	test bool
}

// cfgAttrRE matches a cfg attribute, capturing its predicate.
var cfgAttrRE = regexp.MustCompile(`^#\s*\[\s*cfg\s*\(([\s\S]*)\)\s*\]$`)

// TestOnlyCfg reports whether attr (an outer attribute, #[...]) is a cfg
// whose predicate holds only when compiling tests: #[cfg(test)], or
// #[cfg(all(...))] with such a predicate among its arguments, as in
// #[cfg(all(test, feature = "x"))]. #[cfg(any(test, ...))] and
// #[cfg(not(test))] also hold outside tests, so they are not test-only.
func TestOnlyCfg(attr string) bool {
	m := cfgAttrRE.FindStringSubmatch(strings.TrimSpace(attr))
	return m != nil && testOnlyPredicate(m[1])
}

func testOnlyPredicate(p string) bool {
	p = strings.TrimSpace(p)
	if p == "test" {
		return true
	}
	rest, ok := strings.CutPrefix(p, "all")
	if rest = strings.TrimSpace(rest); !ok || !strings.HasPrefix(rest, "(") || !strings.HasSuffix(rest, ")") {
		return false
	}
	if end, err := matchClose(rest, 0); err != nil || end != len(rest)-1 {
		return false
	}
	for _, arg := range splitTop(rest[1 : len(rest)-1]) {
		if testOnlyPredicate(arg) {
			return true
		}
	}
	return false
}

// scanBlocks returns every brace-delimited block of the comment-free source
// src, in order of their opening brace. It is tolerant like the rest of the
// scanner: a stray '}' is ignored and a block left open ends with the source.
//
// Braces inside brackets (a closure in call arguments, an array length
// [u8; { N }]) and inside the generics of an item's header (a const argument,
// fn f() -> Bytes<{ N }> { ... }) do not open a block: they are part of the
// expression or header around them, so the item's block is its body.
func scanBlocks(src string) ([]block, error) {
	var out []block
	var stack []int    // indexes into out of the open blocks
	parens := []int{0} // bracket depth (braces in brackets included) inside each open block
	boundary := -1     // the last ';', '{' or '}' outside brackets
	for i := 0; i < len(src); i++ {
		if end, ok, err := literalEnd(src, i); err != nil {
			return nil, err
		} else if ok {
			i = end - 1
			continue
		}
		top := len(parens) - 1
		switch src[i] {
		case '(', '[':
			parens[top]++
		case ')', ']':
			if parens[top] > 0 {
				parens[top]--
			}
		case ';':
			if parens[top] == 0 {
				boundary = i
			}
		case '{':
			if parens[top] > 0 {
				parens[top]++
				continue
			}
			b := block{start: boundary + 1, open: i}
			classify(&b, src[boundary+1:i])
			switch b.kind {
			case "fn", "impl", "trait", "struct", "enum", "union":
				if openGenerics(src[boundary+1 : i]) {
					parens[top]++
					continue
				}
			}
			if len(stack) > 0 && out[stack[len(stack)-1]].test {
				b.test = true
			}
			out = append(out, b)
			stack = append(stack, len(out)-1)
			parens = append(parens, 0)
			boundary = i
		case '}':
			if parens[top] > 0 {
				parens[top]--
				continue
			}
			if len(stack) == 0 {
				continue
			}
			out[stack[len(stack)-1]].close = i
			stack = stack[:len(stack)-1]
			parens = parens[:len(parens)-1]
			boundary = i
		}
	}
	for _, i := range stack {
		out[i].close = len(src) - 1
	}
	return out, nil
}

// openGenerics reports whether an item header ends inside generics: it has
// more '<' than '>' outside literals and brackets, "->" and "=>" aside.
func openGenerics(header string) bool {
	depth, angles := 0, 0
	for i := 0; i < len(header); i++ {
		if end, ok, err := literalEnd(header, i); err == nil && ok {
			i = end - 1
			continue
		}
		switch c := header[i]; c {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '<':
			if depth == 0 {
				angles++
			}
		case '>':
			if depth == 0 && (i == 0 || (header[i-1] != '-' && header[i-1] != '=')) {
				angles--
			}
		}
	}
	return angles > 0
}

var (
	qualifierRE = regexp.MustCompile(`^(?:pub(?:\s*\([^)]*\))?|default|const|async|unsafe|auto|extern(?:\s*"[^"]*")?)\s+`)
	headRE      = regexp.MustCompile(`^(mod|fn|trait|struct|enum|union)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	macroHeadRE = regexp.MustCompile(`^macro_rules!\s*([A-Za-z_][A-Za-z0-9_]*)\s*$`)
	implHeadRE  = regexp.MustCompile(`^impl(?:\s|<|$)`)
)

// classify sets a block's kind, name and test flag from its header.
func classify(b *block, header string) {
	attrs, rest := leadingAttrs(strings.TrimLeft(header, " \t\r\n"))
	for strings.HasPrefix(rest, "#![") {
		// An inner attribute at the start of a file.
		end, err := matchClose(rest, 2)
		if err != nil {
			break
		}
		var more []string
		more, rest = leadingAttrs(rest[end+1:])
		attrs = append(attrs, more...)
	}
	for _, a := range attrs {
		if TestOnlyCfg(a) {
			b.test = true
		}
	}
	rest = strings.TrimSpace(rest)
	for {
		loc := qualifierRE.FindStringIndex(rest)
		if loc == nil {
			break
		}
		rest = rest[loc[1]:]
	}
	if m := macroHeadRE.FindStringSubmatch(rest); m != nil {
		b.kind, b.name = "macro", m[1]
		return
	}
	if m := headRE.FindStringSubmatch(rest); m != nil {
		b.kind, b.name = m[1], m[2]
		return
	}
	if implHeadRE.MatchString(rest) {
		b.kind = "impl"
		b.trait, b.self = implTarget(rest[len("impl"):])
	}
}

// implTarget splits the part of an impl header after the impl keyword into
// its trait and self type, each reduced to its last path segment without
// generics.
func implTarget(s string) (trait, self string) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "<") {
		end, err := matchAngle(s, 0)
		if err != nil {
			return "", ""
		}
		s = strings.TrimSpace(s[end+1:])
	}
	// Split at the first top-level `for` and cut a where clause.
	forAt, whereAt := -1, len(s)
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<', '(', '[':
			depth++
		case '>':
			if i > 0 && s[i-1] == '-' {
				continue
			}
			depth--
		case ')', ']':
			depth--
		}
		if depth != 0 || (i > 0 && isIdentByte(s[i-1])) {
			continue
		}
		word := func(w string) bool {
			return strings.HasPrefix(s[i:], w) && (i+len(w) == len(s) || !isIdentByte(s[i+len(w)]))
		}
		if forAt < 0 && word("for") {
			forAt = i
		}
		if word("where") {
			whereAt = i
			break
		}
	}
	head := s[:whereAt]
	if forAt >= 0 && forAt < whereAt {
		trait = baseName(strings.TrimPrefix(strings.TrimSpace(head[:forAt]), "!"))
		self = baseName(head[forAt+len("for"):])
	} else {
		self = baseName(head)
	}
	return trait, self
}

// baseName reduces a path type to its last segment without generics:
// serde::Deserialize<'de> becomes Deserialize, &'a foo::Bar<N> becomes Bar.
func baseName(t string) string {
	t = strings.TrimSpace(t)
	for {
		switch {
		case strings.HasPrefix(t, "&"):
			t = strings.TrimSpace(t[1:])
			if strings.HasPrefix(t, "'") {
				i := 1
				for i < len(t) && isIdentByte(t[i]) {
					i++
				}
				t = strings.TrimSpace(t[i:])
			}
			continue
		case strings.HasPrefix(t, "mut "), strings.HasPrefix(t, "dyn "):
			t = strings.TrimSpace(t[4:])
			continue
		}
		break
	}
	if i := strings.IndexByte(t, '<'); i >= 0 {
		t = t[:i]
	}
	if i := strings.LastIndex(t, "::"); i >= 0 {
		t = t[i+2:]
	}
	return strings.TrimSpace(t)
}

// enclosing returns the blocks that contain position pos, outermost first.
func (f *File) enclosing(pos int) []block {
	var out []block
	for _, b := range f.blocks {
		if b.open < pos && pos < b.close {
			out = append(out, b)
		}
	}
	return out
}

// inTest reports whether position pos lies in a block compiled only for
// tests (including the header of such a block).
func (f *File) inTest(pos int) bool {
	for _, b := range f.blocks {
		if b.test && b.start <= pos && pos <= b.close {
			return true
		}
	}
	return false
}

// Select returns the text of the code that a selector names, outside test-only
// code, each piece with its attributes, comments removed and whitespace
// collapsed, in source order. Selectors:
//
//	mod:NAME          every `mod NAME { ... }`
//	fn:NAME           every `fn NAME` with a body (free function or method)
//	macro:NAME        the `macro_rules! NAME { ... }` definition
//	impl:TRAIT:TYPE   every `impl ... TRAIT for TYPE { ... }`, TRAIT and TYPE
//	                  compared by last path segment without generics, so
//	                  impl:Deserialize:MaxBytes selects
//	                  `impl<'de, const N: usize> serde::Deserialize<'de> for MaxBytes<N>`
//	call:MACRO:IDENT  every invocation `MACRO!(...)` (with any path, any
//	                  brackets) whose arguments contain the identifier IDENT
//	file:*            the whole file
//
// It fails when the selector is malformed or selects nothing, so that code
// that has moved or been removed is reported rather than ignored.
func (f *File) Select(sel string) ([]string, error) {
	kind, arg, ok := strings.Cut(sel, ":")
	if !ok || arg == "" {
		return nil, fmt.Errorf("rustsrc: malformed selector %q", sel)
	}
	text := func(b block) string { return collapse(f.clean[b.start : b.close+1]) }
	var out []string
	switch kind {
	case "mod", "fn", "macro":
		for _, b := range f.blocks {
			if b.kind == kind && b.name == arg && !b.test {
				out = append(out, text(b))
			}
		}
	case "impl":
		trait, self, ok := strings.Cut(arg, ":")
		if !ok || trait == "" || self == "" {
			return nil, fmt.Errorf("rustsrc: malformed selector %q, want impl:TRAIT:TYPE", sel)
		}
		for _, b := range f.blocks {
			if b.kind == "impl" && b.trait == trait && b.self == self && !b.test {
				out = append(out, text(b))
			}
		}
	case "call":
		name, ident, ok := strings.Cut(arg, ":")
		if !ok || name == "" || ident == "" {
			return nil, fmt.Errorf("rustsrc: malformed selector %q, want call:MACRO:IDENT", sel)
		}
		callRE := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*!\s*[({\[]`)
		identRE := regexp.MustCompile(`\b` + regexp.QuoteMeta(ident) + `\b`)
		for _, m := range callRE.FindAllStringIndex(f.clean, -1) {
			if inLiteral(f.clean, m[0]) || f.inTest(m[0]) {
				continue
			}
			end, err := matchClose(f.clean, m[1]-1)
			if err != nil {
				return nil, err
			}
			if identRE.MatchString(f.clean[m[1]:end]) {
				// Include the macro's path (crate::name!), which says which
				// macro of that name is called.
				from := m[0]
				for from > 0 && (isIdentByte(f.clean[from-1]) || f.clean[from-1] == ':') {
					from--
				}
				out = append(out, collapse(f.clean[from:end+1]))
			}
		}
	case "file":
		if arg != "*" {
			return nil, fmt.Errorf("rustsrc: malformed selector %q, want file:*", sel)
		}
		b := []byte(f.clean)
		for _, blk := range f.blocks {
			if blk.test {
				for i := blk.start; i <= blk.close; i++ {
					b[i] = ' '
				}
			}
		}
		out = append(out, collapse(string(b)))
	default:
		return nil, fmt.Errorf("rustsrc: unknown selector kind %q in %q", kind, sel)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("nothing matches %s", sel)
	}
	return out, nil
}
