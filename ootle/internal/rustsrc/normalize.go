package rustsrc

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// mergingPairs are the two-character tokens (and comment openers) that two
// punctuation characters separated by whitespace would form if the
// whitespace were dropped: `a & &b` is not `a && b`.
var mergingPairs = map[string]bool{
	"&&": true, "||": true, "<<": true, ">>": true, "==": true, "!=": true, "<=": true, ">=": true,
	"->": true, "=>": true, "::": true, "..": true, ".=": true, "+=": true, "-=": true, "*=": true,
	"/=": true, "%=": true, "^=": true, "&=": true, "|=": true, "<-": true, "//": true, "/*": true, "*/": true,
}

// notCalls are the keywords after which a parenthesis is a tuple or a group,
// not a call's arguments: `return (x,)` returns a one-element tuple.
var notCalls = map[string]bool{
	"as": true, "async": true, "await": true, "box": true, "break": true, "const": true, "dyn": true,
	"else": true, "for": true, "if": true, "impl": true, "in": true, "let": true, "loop": true,
	"match": true, "move": true, "mut": true, "ref": true, "return": true, "static": true,
	"type": true, "unsafe": true, "where": true, "while": true, "yield": true,
}

// Normalize reduces comment-free Rust code to the form fingerprints are taken
// of, so that rustfmt's re-indenting and re-wrapping do not change them. It
// drops whitespace outside literals, keeping one space only between two words
// (identifiers, keywords, numbers, literals) and between two punctuation
// characters that would otherwise read as one token. It drops a trailing comma
// before a closing ']' or '}', and before a ')' that closes a call's (or a
// tuple struct's, a macro's, a signature's) arguments or holds another comma,
// so a one-element tuple (T,) is still told from (T). Literals are kept as
// they are.
func Normalize(code string) string {
	type group struct {
		call   bool // a call's arguments: f(x,) is f(x)
		commas int  // commas directly inside the group, outside generics
		angles int  // depth of generics open inside the group
	}
	var b []byte
	stack := []group{{}} // the code outside any bracket, then each open one
	var prev byte        // the last character written that is not a space
	wordStart := 0       // where in b the last word written starts
	// closedGenerics reports that prev is a '>' closing generics, as in
	// fn f<T>( or f::<T>(.
	closedGenerics := false
	space, lastWord := false, false
	for i := 0; i < len(code); i++ {
		if end, ok, err := literalEnd(code, i); err == nil && ok {
			if space && lastWord {
				b = append(b, ' ')
			}
			b = append(b, code[i:end]...)
			i = end - 1
			prev, space, lastWord, closedGenerics = code[end-1], false, true, false
			continue
		}
		c := code[i]
		if c < utf8.RuneSelf && unicode.IsSpace(rune(c)) {
			space = true
			continue
		}
		word := isIdentByte(c) || c >= utf8.RuneSelf
		if space && len(b) > 0 && ((lastWord && word) || (!lastWord && !word && mergingPairs[string([]byte{prev, c})])) {
			b = append(b, ' ')
		}
		if word && (!lastWord || len(b) > 0 && b[len(b)-1] == ' ') {
			wordStart = len(b)
		}
		space = false
		top := len(stack) - 1
		closed := false
		switch c {
		case '(', '[', '{':
			call := false
			if c == '(' {
				switch {
				case lastWord && isIdentByte(prev):
					call = !notCalls[string(b[wordStart:])]
				case !lastWord:
					call = prev == ')' || prev == ']' || prev == '!' || closedGenerics
				}
			}
			stack = append(stack, group{call: call})
		case ')', ']', '}':
			if top > 0 {
				if prev == ',' && (c != ')' || stack[top].call || stack[top].commas > 1) {
					b = b[:len(b)-1]
				}
				stack = stack[:top]
			}
		case ',':
			if stack[top].angles == 0 {
				stack[top].commas++
			}
		case '<':
			// Generics (Vec<, ::<) and qualified paths (<T as Trait>) open
			// here; a comparison follows an operand. An operand that looks
			// like a path (a < b) is taken for generics: the group's commas
			// then count as nested, which only keeps a trailing comma.
			if lastWord && isIdentByte(prev) || !lastWord && strings.IndexByte(")]}?", prev) < 0 {
				stack[top].angles++
			}
		case '>':
			if stack[top].angles > 0 && prev != '-' && prev != '=' {
				stack[top].angles--
				closed = true
			}
		}
		b = append(b, c)
		prev, lastWord, closedGenerics = c, word, closed
	}
	return string(b)
}
