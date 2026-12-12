// Package php is a small static PHP reader: a lexer, a structure parser
// (namespace, use, class, const, property, method, attribute) and an
// expression parser that turns literal-like PHP into a value tree.
// It never executes PHP. Anything it does not understand is kept as raw text.
package php

import (
	"fmt"
	"strings"
)

type Kind int

const (
	EOF        Kind = iota
	Ident           // name, possibly namespace-qualified (Foo\Bar, \Foo, namespace\Foo)
	Variable        // $name
	String          // any string literal (single, double, heredoc, nowdoc)
	Number          // integer or float literal
	Punct           // operator or punctuation
	AttrOpen        // "#["
	InlineHTML      // text outside <?php ... ?>
)

func (k Kind) String() string {
	return [...]string{"EOF", "Ident", "Variable", "String", "Number", "Punct", "AttrOpen", "InlineHTML"}[k]
}

type Token struct {
	Kind Kind
	Text string // raw source text for Ident/Var/Number/Punct; decoded value for String
	Raw  string // raw source text of a String token
	// Interp is true when a double-quoted or heredoc string has variable interpolation.
	Interp bool
	Line   int
	Pos    int // byte offset of the token start
	End    int // byte offset after the token
}

func (t Token) Is(kind Kind, text string) bool { return t.Kind == kind && t.Text == text }

func (t Token) String() string { return fmt.Sprintf("%s(%q)@%d", t.Kind, t.Text, t.Line) }

// Punctuation, longest first so the greedy match is right.
var puncts = []string{
	"<<=", ">>=", "**=", "...", "<=>", "===", "!==", "??=", "?->",
	"::", "->", "=>", "==", "!=", "<>", "<=", ">=", "&&", "||", "??", "++", "--",
	"+=", "-=", "*=", "/=", ".=", "%=", "&=", "|=", "^=", "<<", ">>", "**",
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

func isIdentChar(c byte) bool { return isIdentStart(c) || (c >= '0' && c <= '9') }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// Comment is a source comment. Doc is true for "/**" comments.
type Comment struct {
	Text string
	Line int
	Pos  int
	End  int
	Doc  bool
}

type lexer struct {
	src      string
	pos      int
	line     int
	toks     []Token
	comments []Comment
}

// Lex tokenizes PHP source. Whitespace is dropped and comments are returned apart.
func Lex(src string) ([]Token, []Comment, error) {
	l := &lexer{src: src, line: 1}
	if err := l.run(); err != nil {
		l.toks = append(l.toks, Token{Kind: EOF, Line: l.line, Pos: len(src), End: len(src)})
		return l.toks, l.comments, err
	}
	l.toks = append(l.toks, Token{Kind: EOF, Line: l.line, Pos: len(src), End: len(src)})
	return l.toks, l.comments, nil
}

func (l *lexer) emit(k Kind, text string, start, startLine int) {
	l.toks = append(l.toks, Token{Kind: k, Text: text, Line: startLine, Pos: start, End: l.pos})
}

func (l *lexer) advance(n int) {
	for i := 0; i < n && l.pos < len(l.src); i++ {
		if l.src[l.pos] == '\n' {
			l.line++
		}
		l.pos++
	}
}

func (l *lexer) html() {
	start, startLine := l.pos, l.line
	idx := strings.Index(l.src[l.pos:], "<?")
	if idx < 0 {
		l.advance(len(l.src) - l.pos)
	} else {
		l.advance(idx)
	}
	if l.pos > start {
		l.emit(InlineHTML, l.src[start:l.pos], start, startLine)
	}
	if l.pos < len(l.src) {
		switch {
		case strings.HasPrefix(l.src[l.pos:], "<?php"):
			l.advance(5)
		case strings.HasPrefix(l.src[l.pos:], "<?="):
			l.advance(3)
			l.emit(Ident, "echo", l.pos-3, l.line)
		default:
			l.advance(2)
		}
	}
}

func (l *lexer) run() error {
	l.html()
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		start, startLine := l.pos, l.line
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			l.advance(1)
		case c == '?' && strings.HasPrefix(l.src[l.pos:], "?>"):
			l.advance(2)
			l.emit(Punct, ";", start, startLine)
			l.html()
		case c == '#' && strings.HasPrefix(l.src[l.pos:], "#["):
			l.advance(2)
			l.emit(AttrOpen, "#[", start, startLine)
		case c == '#' || (c == '/' && strings.HasPrefix(l.src[l.pos:], "//")):
			l.lineComment()
		case c == '/' && strings.HasPrefix(l.src[l.pos:], "/*"):
			end := strings.Index(l.src[l.pos+2:], "*/")
			if end < 0 {
				return fmt.Errorf("line %d: unterminated comment", startLine)
			}
			l.advance(end + 4)
			text := l.src[start:l.pos]
			l.comments = append(l.comments, Comment{Text: text, Line: startLine, Pos: start, End: l.pos, Doc: strings.HasPrefix(text, "/**")})
		case c == '$' && l.pos+1 < len(l.src) && isIdentStart(l.src[l.pos+1]):
			l.advance(1)
			for l.pos < len(l.src) && isIdentChar(l.src[l.pos]) {
				l.advance(1)
			}
			l.emit(Variable, l.src[start:l.pos], start, startLine)
		case c == '\'':
			if err := l.singleQuoted(); err != nil {
				return err
			}
		case c == '"':
			if err := l.doubleQuoted(); err != nil {
				return err
			}
		case c == '`':
			end := strings.IndexByte(l.src[l.pos+1:], '`')
			if end < 0 {
				return fmt.Errorf("line %d: unterminated backtick", startLine)
			}
			l.advance(end + 2)
			l.toks = append(l.toks, Token{Kind: String, Text: l.src[start+1 : l.pos-1], Raw: l.src[start:l.pos], Interp: true, Line: startLine, Pos: start, End: l.pos})
		case c == '<' && strings.HasPrefix(l.src[l.pos:], "<<<"):
			if err := l.heredoc(); err != nil {
				return err
			}
		case isDigit(c) || (c == '.' && l.pos+1 < len(l.src) && isDigit(l.src[l.pos+1])):
			l.number()
		case isIdentStart(c) || (c == '\\' && l.pos+1 < len(l.src) && isIdentStart(l.src[l.pos+1])):
			l.name()
		default:
			matched := false
			for _, p := range puncts {
				if strings.HasPrefix(l.src[l.pos:], p) {
					l.advance(len(p))
					l.emit(Punct, p, start, startLine)
					matched = true
					break
				}
			}
			if !matched {
				l.advance(1)
				l.emit(Punct, string(c), start, startLine)
			}
		}
	}
	return nil
}

func (l *lexer) lineComment() {
	start, startLine := l.pos, l.line
	defer func() {
		l.comments = append(l.comments, Comment{Text: l.src[start:l.pos], Line: startLine, Pos: start, End: l.pos})
	}()
	for l.pos < len(l.src) {
		if l.src[l.pos] == '\n' {
			return
		}
		if strings.HasPrefix(l.src[l.pos:], "?>") {
			return
		}
		l.advance(1)
	}
}

func (l *lexer) name() {
	start, startLine := l.pos, l.line
	if l.src[l.pos] == '\\' {
		l.advance(1)
	}
	for {
		for l.pos < len(l.src) && isIdentChar(l.src[l.pos]) {
			l.advance(1)
		}
		if l.pos+1 < len(l.src) && l.src[l.pos] == '\\' && isIdentStart(l.src[l.pos+1]) {
			l.advance(1)
			continue
		}
		break
	}
	l.emit(Ident, l.src[start:l.pos], start, startLine)
}

func (l *lexer) number() {
	start, startLine := l.pos, l.line
	s := l.src
	if s[l.pos] == '0' && l.pos+1 < len(s) && strings.ContainsRune("xXbBoO", rune(s[l.pos+1])) {
		l.advance(2)
		for l.pos < len(s) && (isIdentChar(s[l.pos])) {
			l.advance(1)
		}
	} else {
		for l.pos < len(s) && (isDigit(s[l.pos]) || s[l.pos] == '_') {
			l.advance(1)
		}
		if l.pos+1 < len(s) && s[l.pos] == '.' && isDigit(s[l.pos+1]) {
			l.advance(1)
			for l.pos < len(s) && (isDigit(s[l.pos]) || s[l.pos] == '_') {
				l.advance(1)
			}
		}
		if l.pos < len(s) && (s[l.pos] == 'e' || s[l.pos] == 'E') {
			j := l.pos + 1
			if j < len(s) && (s[j] == '+' || s[j] == '-') {
				j++
			}
			if j < len(s) && isDigit(s[j]) {
				l.advance(j - l.pos)
				for l.pos < len(s) && isDigit(s[l.pos]) {
					l.advance(1)
				}
			}
		}
	}
	l.emit(Number, strings.ReplaceAll(s[start:l.pos], "_", ""), start, startLine)
}

func (l *lexer) singleQuoted() error {
	start, startLine := l.pos, l.line
	l.advance(1)
	var b strings.Builder
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == '\\' && l.pos+1 < len(l.src) && (l.src[l.pos+1] == '\'' || l.src[l.pos+1] == '\\') {
			b.WriteByte(l.src[l.pos+1])
			l.advance(2)
			continue
		}
		if c == '\'' {
			l.advance(1)
			l.toks = append(l.toks, Token{Kind: String, Text: b.String(), Raw: l.src[start:l.pos], Line: startLine, Pos: start, End: l.pos})
			return nil
		}
		b.WriteByte(c)
		l.advance(1)
	}
	return fmt.Errorf("line %d: unterminated single-quoted string", startLine)
}

func (l *lexer) doubleQuoted() error {
	start, startLine := l.pos, l.line
	l.advance(1)
	end := -1
	for i := l.pos; i < len(l.src); i++ {
		if l.src[i] == '\\' {
			i++
			continue
		}
		if l.src[i] == '"' {
			end = i
			break
		}
	}
	if end < 0 {
		return fmt.Errorf("line %d: unterminated double-quoted string", startLine)
	}
	body := l.src[l.pos:end]
	l.advance(end + 1 - l.pos)
	text, interp := decodeDouble(body, '"')
	l.toks = append(l.toks, Token{Kind: String, Text: text, Raw: l.src[start:l.pos], Interp: interp, Line: startLine, Pos: start, End: l.pos})
	return nil
}

func (l *lexer) heredoc() error {
	start, startLine := l.pos, l.line
	l.advance(3)
	for l.pos < len(l.src) && (l.src[l.pos] == ' ' || l.src[l.pos] == '\t') {
		l.advance(1)
	}
	nowdoc := false
	quote := byte(0)
	if l.src[l.pos] == '\'' || l.src[l.pos] == '"' {
		quote = l.src[l.pos]
		nowdoc = quote == '\''
		l.advance(1)
	}
	idStart := l.pos
	for l.pos < len(l.src) && isIdentChar(l.src[l.pos]) {
		l.advance(1)
	}
	id := l.src[idStart:l.pos]
	if id == "" {
		return fmt.Errorf("line %d: bad heredoc label", startLine)
	}
	if quote != 0 {
		l.advance(1)
	}
	nl := strings.IndexByte(l.src[l.pos:], '\n')
	if nl < 0 {
		return fmt.Errorf("line %d: heredoc without body", startLine)
	}
	l.advance(nl + 1)
	bodyStart := l.pos
	// Find closing label: a line whose first non-blank text is the label,
	// followed by a non-identifier character.
	i := bodyStart
	for i <= len(l.src) {
		lineEnd := strings.IndexByte(l.src[i:], '\n')
		var line string
		if lineEnd < 0 {
			line = l.src[i:]
		} else {
			line = l.src[i : i+lineEnd]
		}
		trimmed := strings.TrimLeft(line, " \t")
		indent := len(line) - len(trimmed)
		if strings.HasPrefix(trimmed, id) && (len(trimmed) == len(id) || !isIdentChar(trimmed[len(id)])) {
			body := ""
			if i > bodyStart {
				body = l.src[bodyStart : i-1] // drop the final newline
			}
			if indent > 0 {
				lines := strings.Split(body, "\n")
				for k, ln := range lines {
					if len(ln) >= indent {
						lines[k] = ln[indent:]
					} else {
						lines[k] = strings.TrimLeft(ln, " \t")
					}
				}
				body = strings.Join(lines, "\n")
			}
			l.advance(i + indent + len(id) - l.pos)
			text, interp := body, false
			if !nowdoc {
				text, interp = decodeDouble(body, 0)
			}
			l.toks = append(l.toks, Token{Kind: String, Text: text, Raw: l.src[start:l.pos], Interp: interp, Line: startLine, Pos: start, End: l.pos})
			return nil
		}
		if lineEnd < 0 {
			break
		}
		i += lineEnd + 1
	}
	return fmt.Errorf("line %d: unterminated heredoc %s", startLine, id)
}

// decodeDouble decodes PHP double-quote escapes. It reports interpolation
// when an unescaped "$name", "{$" or "${" appears. Interpolated parts stay as raw text.
func decodeDouble(s string, quote byte) (string, bool) {
	var b strings.Builder
	interp := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '$' && i+1 < len(s) && (isIdentStart(s[i+1]) || s[i+1] == '{') {
			interp = true
		}
		if c == '{' && i+1 < len(s) && s[i+1] == '$' {
			interp = true
		}
		if c != '\\' || i+1 >= len(s) {
			b.WriteByte(c)
			continue
		}
		n := s[i+1]
		switch n {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'v':
			b.WriteByte('\v')
		case 'f':
			b.WriteByte('\f')
		case 'e':
			b.WriteByte(0x1b)
		case '\\':
			b.WriteByte('\\')
		case '$':
			b.WriteByte('$')
		case '"':
			if quote == '"' {
				b.WriteByte('"')
			} else {
				b.WriteString("\\\"")
			}
		case 'x':
			j := i + 2
			v := 0
			for j < len(s) && j < i+4 && isHex(s[j]) {
				v = v*16 + hexVal(s[j])
				j++
			}
			if j == i+2 {
				b.WriteString("\\x")
			} else {
				b.WriteByte(byte(v))
			}
			i = j - 1
			continue
		case 'u':
			if i+2 < len(s) && s[i+2] == '{' {
				end := strings.IndexByte(s[i+2:], '}')
				if end > 0 {
					v := 0
					for _, h := range []byte(s[i+3 : i+2+end]) {
						v = v*16 + hexVal(h)
					}
					b.WriteRune(rune(v))
					i = i + 2 + end
					continue
				}
			}
			b.WriteString("\\u")
		default:
			if n >= '0' && n <= '7' {
				j := i + 1
				v := 0
				for j < len(s) && j < i+4 && s[j] >= '0' && s[j] <= '7' {
					v = v*8 + int(s[j]-'0')
					j++
				}
				b.WriteByte(byte(v))
				i = j - 1
				continue
			}
			b.WriteByte('\\')
			b.WriteByte(n)
		}
		i++
	}
	return b.String(), interp
}

func isHex(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func hexVal(c byte) int {
	switch {
	case isDigit(c):
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return 0
}
