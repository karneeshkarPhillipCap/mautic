package config

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

type tokKind int

const (
	tEOF tokKind = iota
	tOpenTag
	tCloseTag
	tString   // value in tok.str, already unescaped
	tInt      // value in tok.i
	tFloat    // value in tok.f
	tName     // identifier or qualified name (Foo, \Foo\Bar, true, array)
	tVariable // $name, name in tok.str without "$"
	tPunct    // an operator or punctuation, see multiPunct and the single characters in run
)

// multiPunct lists the operators with more than one character, longest first.
// The parser uses only a few of them; the others let it skip the parts of a
// bundle config file that it does not read (services, closures).
var multiPunct = []string{
	"<=>", "===", "!==", "...", "?->", "**=", "??=",
	"=>", "::", "->", "??", "==", "!=", "<=", ">=", "&&", "||", "<<", ">>",
	"++", "--", ".=", "+=", "-=", "*=", "/=", "%=", "|=", "&=", "^=", "**",
}

type token struct {
	kind tokKind
	str  string
	i    int64
	f    float64
	pos  int // byte offset in the source
	// interp marks a lenient-mode string that had interpolation or was a
	// heredoc. Its str is not the PHP value, so the parser rejects it.
	interp bool
}

// lexer turns PHP source into tokens. It knows the PHP tokens that config
// files use. It rejects heredoc, nowdoc, attributes and string interpolation
// with a clear error instead of a guess.
type lexer struct {
	src  string
	file string
	pos  int
	toks []token
	err  error
	// lenient lexes any PHP file well enough to find constants in it: it
	// keeps going past interpolation, heredoc, attributes and inline HTML.
	lenient bool
}

// PosError is a parse error with a file and line.
type PosError struct {
	File string
	Line int
	Col  int
	Msg  string
}

func (e *PosError) Error() string {
	return fmt.Sprintf("%s:%d:%d: %s", e.File, e.Line, e.Col, e.Msg)
}

func posError(file, src string, pos int, format string, args ...any) error {
	if pos > len(src) {
		pos = len(src)
	}
	line := 1 + strings.Count(src[:pos], "\n")
	col := pos - strings.LastIndex(src[:pos], "\n")
	return &PosError{File: file, Line: line, Col: col, Msg: fmt.Sprintf(format, args...)}
}

func (l *lexer) errf(pos int, format string, args ...any) error {
	return posError(l.file, l.src, pos, format, args...)
}

func tokenize(file, src string) ([]token, error) {
	return lex(file, src, false)
}

// tokenizeLenient lexes a full PHP source file (a class, or a bundle config
// with closures). Strings that it cannot decode get interp=true.
func tokenizeLenient(file, src string) ([]token, error) {
	return lex(file, src, true)
}

func lex(file, src string, lenient bool) ([]token, error) {
	l := &lexer{src: src, file: file, lenient: lenient}
	if err := l.run(); err != nil {
		return nil, err
	}
	return l.toks, nil
}

func (l *lexer) emit(t token) { l.toks = append(l.toks, t) }

func (l *lexer) run() error {
	// A UTF-8 BOM or text before "<?php" is output by PHP (and breaks headers).
	// Mautic config files never have it, so it is an error here.
	s := l.src
	if !strings.HasPrefix(s, "<?php") {
		return l.errf(0, `file must start with "<?php"`)
	}
	l.emit(token{kind: tOpenTag, pos: 0})
	l.pos = len("<?php")
	if l.pos < len(s) && !isSpace(s[l.pos]) {
		return l.errf(l.pos, `"<?php" must be followed by white space`)
	}
	for {
		l.skipSpaceAndComments()
		if l.err != nil {
			return l.err
		}
		if l.pos >= len(s) {
			l.emit(token{kind: tEOF, pos: l.pos})
			return nil
		}
		start := l.pos
		c := s[l.pos]
		switch {
		case strings.HasPrefix(s[l.pos:], "?>"):
			l.pos += 2
			// Only white space may follow a close tag; anything else is output.
			if !l.lenient && strings.TrimSpace(s[l.pos:]) != "" {
				return l.errf(l.pos, `text after "?>" is not allowed`)
			}
			l.emit(token{kind: tCloseTag, pos: start})
			l.emit(token{kind: tEOF, pos: len(s)})
			return nil
		case c == '\'':
			str, err := l.singleQuoted()
			if err != nil {
				return err
			}
			l.emit(token{kind: tString, str: str, pos: start})
		case c == '"':
			str, interp, err := l.doubleQuoted()
			if err != nil {
				return err
			}
			l.emit(token{kind: tString, str: str, pos: start, interp: interp})
		case c == '<' && strings.HasPrefix(s[l.pos:], "<<<"):
			if !l.lenient {
				return l.errf(l.pos, "heredoc and nowdoc strings are not supported")
			}
			if err := l.skipHeredoc(); err != nil {
				return err
			}
			l.emit(token{kind: tString, pos: start, interp: true})
		case isDigit(c) || (c == '.' && l.pos+1 < len(s) && isDigit(s[l.pos+1])):
			t, err := l.number()
			if err != nil {
				return err
			}
			l.emit(t)
		case c == '$':
			l.pos++
			n := l.ident()
			if n == "" {
				if !l.lenient {
					return l.errf(start, `"$" must be followed by a variable name`)
				}
				l.emit(token{kind: tPunct, str: "$", pos: start})
				goto next
			}
			l.emit(token{kind: tVariable, str: n, pos: start})
		case c == '\\' || isIdentStart(c):
			l.emit(token{kind: tName, str: l.qualifiedName(), pos: start})
		default:
			for _, p := range multiPunct {
				if strings.HasPrefix(s[l.pos:], p) {
					l.pos += len(p)
					l.emit(token{kind: tPunct, str: p, pos: start})
					goto next
				}
			}
			if strings.ContainsRune("[](),;=.-+?:{}*/%|&!<>@^~", rune(c)) {
				l.pos++
				l.emit(token{kind: tPunct, str: string(c), pos: start})
				goto next
			}
			r, size := utf8.DecodeRuneInString(s[l.pos:])
			if l.lenient {
				l.pos += size
				l.emit(token{kind: tPunct, str: string(r), pos: start})
				goto next
			}
			return l.errf(l.pos, "unexpected character %q", r)
		}
	next:
	}
}

func (l *lexer) skipSpaceAndComments() {
	s := l.src
	for l.pos < len(s) {
		c := s[l.pos]
		switch {
		case isSpace(c):
			l.pos++
		case c == '#' && l.pos+1 < len(s) && s[l.pos+1] == '[':
			if l.lenient {
				// "#[Attr(...)]": lex the inside as normal tokens.
				l.pos++
				return
			}
			l.err = l.errf(l.pos, "attributes are not supported")
			return
		case c == '#' || strings.HasPrefix(s[l.pos:], "//"):
			// A line comment ends at a new line or at "?>".
			for l.pos < len(s) && s[l.pos] != '\n' && !strings.HasPrefix(s[l.pos:], "?>") {
				l.pos++
			}
		case strings.HasPrefix(s[l.pos:], "/*"):
			end := strings.Index(s[l.pos+2:], "*/")
			if end < 0 {
				l.err = l.errf(l.pos, "comment is not closed")
				return
			}
			l.pos += 2 + end + 2
		default:
			return
		}
	}
}

func (l *lexer) singleQuoted() (string, error) {
	start := l.pos
	l.pos++
	var b strings.Builder
	s := l.src
	for l.pos < len(s) {
		c := s[l.pos]
		switch {
		case c == '\'':
			l.pos++
			return b.String(), nil
		case c == '\\' && l.pos+1 < len(s) && (s[l.pos+1] == '\'' || s[l.pos+1] == '\\'):
			b.WriteByte(s[l.pos+1])
			l.pos += 2
		default:
			b.WriteByte(c)
			l.pos++
		}
	}
	return "", l.errf(start, "string is not closed")
}

func (l *lexer) doubleQuoted() (string, bool, error) {
	start := l.pos
	l.pos++
	var b strings.Builder
	interp := false
	s := l.src
	for l.pos < len(s) {
		c := s[l.pos]
		switch c {
		case '"':
			l.pos++
			return b.String(), interp, nil
		case '$':
			if l.pos+1 < len(s) && (isIdentStart(s[l.pos+1]) || s[l.pos+1] == '{') {
				if !l.lenient {
					return "", false, l.errf(l.pos, "variable interpolation in strings is not supported")
				}
				interp = true
			}
			b.WriteByte(c)
			l.pos++
		case '{':
			if l.pos+1 < len(s) && s[l.pos+1] == '$' {
				if !l.lenient {
					return "", false, l.errf(l.pos, "variable interpolation in strings is not supported")
				}
				// "{$a["k"]}" may hold quotes: skip to the matching brace.
				interp = true
				depth := 0
				for l.pos < len(s) {
					ch := s[l.pos]
					l.pos++
					if ch == '{' {
						depth++
					} else if ch == '}' {
						if depth--; depth == 0 {
							break
						}
					}
				}
				continue
			}
			b.WriteByte(c)
			l.pos++
		case '\\':
			if l.pos+1 >= len(s) {
				b.WriteByte(c)
				l.pos++
				continue
			}
			e := s[l.pos+1]
			simple := map[byte]byte{'n': '\n', 't': '\t', 'r': '\r', 'v': '\v', 'e': 0x1b, 'f': '\f', '\\': '\\', '$': '$', '"': '"'}
			if r, ok := simple[e]; ok {
				b.WriteByte(r)
				l.pos += 2
				continue
			}
			switch {
			case e >= '0' && e <= '7':
				j := l.pos + 1
				n := 0
				for j < len(s) && j < l.pos+4 && s[j] >= '0' && s[j] <= '7' {
					n = n*8 + int(s[j]-'0')
					j++
				}
				b.WriteByte(byte(n)) // PHP keeps the low 8 bits ("\400" is "\0")
				l.pos = j
			case e == 'x' && l.pos+2 < len(s) && isHex(s[l.pos+2]):
				j := l.pos + 2
				n := 0
				for j < len(s) && j < l.pos+4 && isHex(s[j]) {
					n = n*16 + hexVal(s[j])
					j++
				}
				b.WriteByte(byte(n))
				l.pos = j
			case e == 'u' && l.pos+2 < len(s) && s[l.pos+2] == '{':
				end := strings.IndexByte(s[l.pos+3:], '}')
				if end < 0 {
					return "", false, l.errf(l.pos, `"\u{" escape is not closed`)
				}
				hex := s[l.pos+3 : l.pos+3+end]
				cp, err := strconv.ParseUint(hex, 16, 32)
				if err != nil || hex == "" || cp > 0x10FFFF {
					return "", false, l.errf(l.pos, "invalid UTF-8 codepoint escape sequence")
				}
				b.WriteString(encodeUTF8(rune(cp)))
				l.pos += 3 + end + 1
			default:
				// PHP keeps unknown escapes as they are.
				b.WriteByte('\\')
				l.pos++
			}
		default:
			b.WriteByte(c)
			l.pos++
		}
	}
	return "", false, l.errf(start, "string is not closed")
}

// skipHeredoc skips a heredoc or nowdoc (lenient mode only). The closing
// label may be indented (PHP 7.3).
func (l *lexer) skipHeredoc() error {
	s := l.src
	start := l.pos
	j := l.pos + 3
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	k := j
	for k < len(s) && s[k] != '\n' {
		k++
	}
	label := strings.Trim(strings.TrimSpace(s[j:k]), `'"`)
	if label == "" || k >= len(s) {
		return l.errf(start, "heredoc label is not valid")
	}
	pos := k + 1
	for pos < len(s) {
		e := strings.IndexByte(s[pos:], '\n')
		line := s[pos:]
		if e >= 0 {
			line = s[pos : pos+e]
		}
		t := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(t, label) && (len(t) == len(label) || !(isIdentStart(t[len(label)]) || isDigit(t[len(label)]))) {
			l.pos = pos + (len(line) - len(t)) + len(label)
			return nil
		}
		if e < 0 {
			break
		}
		pos += e + 1
	}
	return l.errf(start, "heredoc is not closed")
}

// encodeUTF8 encodes cp as PHP does for "\u{...}", which also encodes surrogates.
func encodeUTF8(cp rune) string {
	if cp >= 0xD800 && cp <= 0xDFFF {
		return string([]byte{0xE0 | byte(cp>>12), 0x80 | byte(cp>>6)&0x3F, 0x80 | byte(cp)&0x3F})
	}
	return string(cp)
}

func (l *lexer) number() (token, error) {
	s := l.src
	start := l.pos
	lower := strings.ToLower(s[l.pos:min(l.pos+2, len(s))])
	base := 10
	switch {
	case lower == "0x":
		base = 16
	case lower == "0b":
		base = 2
	case lower == "0o":
		base = 8
	}
	if base != 10 {
		l.pos += 2
		ds := l.pos
		for l.pos < len(s) && (isHex(s[l.pos]) || s[l.pos] == '_') {
			l.pos++
		}
		return l.intToken(start, s[ds:l.pos], base)
	}
	isFloat := false
	digits := func() {
		for l.pos < len(s) && (isDigit(s[l.pos]) || s[l.pos] == '_') {
			l.pos++
		}
	}
	digits()
	if l.pos < len(s) && s[l.pos] == '.' && !(l.pos+1 < len(s) && s[l.pos+1] == '.') {
		// "1." is a float, but "1 . 'a'" is a concat. PHP reads "1." as a float too.
		isFloat = true
		l.pos++
		digits()
	}
	if l.pos < len(s) && (s[l.pos] == 'e' || s[l.pos] == 'E') {
		j := l.pos + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		if j < len(s) && isDigit(s[j]) {
			isFloat = true
			l.pos = j
			digits()
		}
	}
	if l.pos < len(s) && (isIdentStart(s[l.pos]) || isDigit(s[l.pos])) {
		return token{}, l.errf(start, "invalid number %q", s[start:l.pos+1])
	}
	raw := s[start:l.pos]
	if !underscoresOK(raw) {
		return token{}, l.errf(start, "invalid number %q", raw)
	}
	text := strings.ReplaceAll(raw, "_", "")
	if isFloat {
		f, err := strconv.ParseFloat(text, 64)
		if err != nil && !isRangeErr(err) {
			return token{}, l.errf(start, "invalid float %q", text)
		}
		return token{kind: tFloat, f: f, pos: start}, nil
	}
	if len(text) > 1 && text[0] == '0' {
		// Legacy octal: 0755.
		return l.intToken(start, text[1:], 8)
	}
	return l.intToken(start, text, 10)
}

func (l *lexer) intToken(start int, digits string, base int) (token, error) {
	clean := strings.ReplaceAll(digits, "_", "")
	if clean == "" || !underscoresOK(digits) {
		return token{}, l.errf(start, "invalid number %q", l.src[start:l.pos])
	}
	i, err := strconv.ParseInt(clean, base, 64)
	if err == nil {
		return token{kind: tInt, i: i, pos: start}, nil
	}
	if !isRangeErr(err) {
		return token{}, l.errf(start, "invalid number %q", l.src[start:l.pos])
	}
	// PHP turns an int literal that does not fit into a float.
	u, uerr := strconv.ParseUint(clean, base, 64)
	if uerr == nil {
		return token{kind: tFloat, f: float64(u), pos: start}, nil
	}
	f := 0.0
	for _, c := range clean {
		f = f*float64(base) + float64(hexVal(byte(c)))
	}
	if math.IsInf(f, 0) {
		return token{kind: tFloat, f: math.Inf(1), pos: start}, nil
	}
	return token{kind: tFloat, f: f, pos: start}, nil
}

// underscoresOK reports if every "_" in a number has a digit on both sides (PHP 7.4 numeric separator).
func underscoresOK(raw string) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] == '_' && (i == 0 || i == len(raw)-1 || !isHex(raw[i-1]) || !isHex(raw[i+1])) {
			return false
		}
	}
	return true
}

func isRangeErr(err error) bool {
	ne, ok := err.(*strconv.NumError)
	return ok && ne.Err == strconv.ErrRange
}

func (l *lexer) ident() string {
	start := l.pos
	for l.pos < len(l.src) && (isIdentStart(l.src[l.pos]) || isDigit(l.src[l.pos])) {
		l.pos++
	}
	return l.src[start:l.pos]
}

func (l *lexer) qualifiedName() string {
	start := l.pos
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == '\\' {
			l.pos++
			continue
		}
		if isIdentStart(c) || isDigit(c) {
			l.pos++
			continue
		}
		break
	}
	return l.src[start:l.pos]
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}
func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isHex(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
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
