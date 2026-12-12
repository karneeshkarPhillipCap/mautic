package php

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// ParseFile reads and parses one PHP file.
func ParseFile(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(path, string(b)), nil
}

// Parse parses PHP source. Errors are collected in File.Errors and do not stop the parse.
func Parse(path, src string) *File {
	toks, comments, err := Lex(src)
	f := &File{
		Path: path, Src: src, Toks: toks, Comments: comments,
		Uses: map[string]string{}, FuncUses: map[string]string{}, ConstUses: map[string]string{},
	}
	if err != nil {
		f.Errors = append(f.Errors, err.Error())
	}
	p := &Parser{F: f, toks: toks}
	p.parseTop()
	return f
}

// Parser walks the token list of one file.
type Parser struct {
	F    *File
	toks []Token
	i    int
	// class context for self/static/parent resolution
	curClass  string
	curParent string
}

// parseError is raised with panic inside expression parsing and caught per expression.
type parseError struct{ msg string }

func (p *Parser) fail(format string, a ...any) {
	panic(parseError{fmt.Sprintf("%s:%d: %s", p.F.Path, p.peek().Line, fmt.Sprintf(format, a...))})
}

func (p *Parser) peek() Token { return p.at(p.i) }

func (p *Parser) at(i int) Token {
	if i < 0 {
		return Token{Kind: EOF}
	}
	if i < len(p.toks) {
		return p.toks[i]
	}
	return p.toks[len(p.toks)-1]
}

func (p *Parser) next() Token {
	t := p.peek()
	if p.i < len(p.toks)-1 {
		p.i++
	}
	return t
}

func (p *Parser) isP(s string) bool { t := p.peek(); return t.Kind == Punct && t.Text == s }

func (p *Parser) isKw(s string) bool {
	t := p.peek()
	return t.Kind == Ident && strings.EqualFold(t.Text, s)
}

func (p *Parser) accept(s string) bool {
	if p.isP(s) {
		p.next()
		return true
	}
	return false
}

func (p *Parser) expect(s string) {
	if !p.accept(s) {
		p.fail("expected %q, got %s", s, p.peek())
	}
}

func isOpen(t Token) bool {
	return t.Kind == AttrOpen || (t.Kind == Punct && (t.Text == "(" || t.Text == "[" || t.Text == "{"))
}

func isClose(t Token) bool {
	return t.Kind == Punct && (t.Text == ")" || t.Text == "]" || t.Text == "}")
}

// skipBalanced skips from an open bracket to after its matching close.
func (p *Parser) skipBalanced() {
	depth := 0
	for p.peek().Kind != EOF {
		t := p.next()
		if isOpen(t) {
			depth++
		} else if isClose(t) {
			depth--
			if depth <= 0 {
				return
			}
		}
	}
}

// MatchClose returns the index of the token that closes the bracket at index i.
func MatchClose(toks []Token, i int) int {
	depth := 0
	for j := i; j < len(toks); j++ {
		if isOpen(toks[j]) {
			depth++
		} else if isClose(toks[j]) {
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return len(toks) - 1
}

// skipStatement skips to after the next ";" at depth 0, or after a top-level block.
func (p *Parser) skipStatement() {
	for p.peek().Kind != EOF {
		t := p.peek()
		if t.Kind == Punct && t.Text == ";" {
			p.next()
			return
		}
		if isClose(t) {
			return
		}
		if isOpen(t) {
			isBrace := t.Text == "{"
			p.skipBalanced()
			if isBrace {
				return
			}
			continue
		}
		p.next()
	}
}

func (p *Parser) src(from, to int) string {
	if from >= len(p.toks) || to <= from {
		return ""
	}
	return p.F.Src[p.toks[from].Pos:p.toks[to-1].End]
}

// docBefore returns the doc comment that ends just before byte offset pos.
func (p *Parser) docBefore(pos, after int) string {
	cs := p.F.Comments
	k := sort.Search(len(cs), func(i int) bool { return cs[i].Pos >= pos })
	for k--; k >= 0; k-- {
		if cs[k].End <= after {
			return ""
		}
		if cs[k].Doc {
			return cs[k].Text
		}
	}
	return ""
}

// ---------------------------------------------------------------- names

var builtinTypes = map[string]bool{
	"int": true, "integer": true, "float": true, "double": true, "string": true, "bool": true, "boolean": true,
	"array": true, "object": true, "mixed": true, "void": true, "null": true, "callable": true, "iterable": true,
	"never": true, "false": true, "true": true, "self": true, "static": true, "parent": true,
}

// ResolveClass resolves a class name against the file namespace and use statements.
func (p *Parser) ResolveClass(name string) string {
	return resolveClass(p.F, name, p.curClass, p.curParent)
}

func resolveClass(f *File, name, cur, parent string) string {
	if name == "" {
		return ""
	}
	if name[0] == '\\' {
		return name[1:]
	}
	low := strings.ToLower(name)
	switch low {
	case "self", "static":
		if cur != "" {
			return cur
		}
		return low
	case "parent":
		if parent != "" {
			return parent
		}
		return low
	}
	if strings.HasPrefix(low, "namespace\\") {
		return joinNS(f.Namespace, name[10:])
	}
	first, rest, has := strings.Cut(name, "\\")
	if full, ok := f.Uses[strings.ToLower(first)]; ok {
		if has {
			return full + "\\" + rest
		}
		return full
	}
	return joinNS(f.Namespace, name)
}

func joinNS(ns, name string) string {
	if ns == "" {
		return name
	}
	return ns + "\\" + name
}

func (p *Parser) resolveType(t string) string {
	var b strings.Builder
	cur := strings.Builder{}
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		n := cur.String()
		if builtinTypes[strings.ToLower(n)] {
			b.WriteString(strings.ToLower(n))
		} else {
			b.WriteString(p.ResolveClass(n))
		}
		cur.Reset()
	}
	for i := 0; i < len(t); i++ {
		c := t[i]
		if c == '?' || c == '|' || c == '&' || c == '(' || c == ')' {
			flush()
			b.WriteByte(c)
			continue
		}
		cur.WriteByte(c)
	}
	flush()
	return b.String()
}

// ---------------------------------------------------------------- top level

func (p *Parser) parseTop() {
	defer func() {
		if r := recover(); r != nil {
			if pe, ok := r.(parseError); ok {
				p.F.Errors = append(p.F.Errors, pe.msg)
				return
			}
			panic(r)
		}
	}()
	var attrs []Attribute
	lastEnd := 0
	for p.peek().Kind != EOF {
		t := p.peek()
		switch {
		case t.Kind == AttrOpen:
			attrs = append(attrs, p.parseAttrGroup()...)
			continue
		case t.Kind == InlineHTML:
			p.next()
		case t.Kind == Punct && (t.Text == ";" || t.Text == "}" || t.Text == "{"):
			p.next()
		case t.Kind == Ident:
			low := strings.ToLower(t.Text)
			prev := p.at(p.i - 1)
			afterArrow := p.i > 0 && prev.Kind == Punct && (prev.Text == "::" || prev.Text == "->" || prev.Text == "?->")
			switch {
			case low == "namespace" && !p.at(p.i+1).Is(Punct, "\\") && !afterArrow:
				p.next()
				if p.peek().Kind == Ident {
					p.F.Namespace = strings.TrimPrefix(p.next().Text, "\\")
				} else {
					p.F.Namespace = ""
				}
				if p.isP(";") {
					p.next()
				} else if p.isP("{") {
					p.next()
				}
			case low == "use" && !afterArrow && !p.at(p.i+1).Is(Punct, "("):
				p.next()
				p.parseUse()
			case (low == "abstract" || low == "final" || low == "readonly") && !afterArrow:
				start := p.i
				var mods []string
				for p.isKw("abstract") || p.isKw("final") || p.isKw("readonly") {
					mods = append(mods, strings.ToLower(p.next().Text))
				}
				if p.isKw("class") {
					c := p.parseClass(attrs, start, lastEnd)
					for _, m := range mods {
						c.Abstract = c.Abstract || m == "abstract"
						c.Final = c.Final || m == "final"
					}
					attrs = nil
					lastEnd = p.at(p.i - 1).End
				}
			case (low == "class" || low == "interface" || low == "trait") && !afterArrow && p.at(p.i+1).Kind == Ident:
				p.parseClass(attrs, p.i, lastEnd)
				attrs = nil
				lastEnd = p.at(p.i - 1).End
			case low == "enum" && !afterArrow && p.at(p.i+1).Kind == Ident && (p.at(p.i+2).Is(Punct, "{") || p.at(p.i+2).Is(Punct, ":") || strings.EqualFold(p.at(p.i+2).Text, "implements")):
				p.parseClass(attrs, p.i, lastEnd)
				attrs = nil
				lastEnd = p.at(p.i - 1).End
			case low == "function" && p.at(p.i+1).Kind == Ident:
				p.next()
				p.next()
				p.parseParams()
				p.parseReturnType()
				if p.isP("{") {
					p.skipBalanced()
				}
				attrs = nil
			case low == "return" && p.F.Return == nil:
				p.next()
				p.F.Return = p.ParseExprSafe()
				p.skipStatement()
			case low == "declare":
				p.next()
				p.skipBalanced()
			default:
				p.skipStatement()
				attrs = nil
			}
		default:
			if isOpen(t) {
				p.skipBalanced()
			} else {
				p.next()
			}
		}
	}
}

func (p *Parser) parseUse() {
	kind := "class"
	if p.isKw("function") {
		kind = "function"
		p.next()
	} else if p.isKw("const") {
		kind = "const"
		p.next()
	}
	add := func(kind, full, alias string) {
		full = strings.TrimPrefix(full, "\\")
		if alias == "" {
			alias = full[strings.LastIndex(full, "\\")+1:]
		}
		switch kind {
		case "class":
			p.F.Uses[strings.ToLower(alias)] = full
			p.F.UseList = append(p.F.UseList, full)
		case "function":
			p.F.FuncUses[strings.ToLower(alias)] = full
		case "const":
			p.F.ConstUses[alias] = full
		}
	}
	for p.peek().Kind != EOF {
		if p.peek().Kind != Ident {
			p.skipStatement()
			return
		}
		name := p.next().Text
		if p.isP("\\") || p.isP("{") || strings.HasSuffix(name, "\\") {
			// group use: Prefix\{A, B as C, function d}
			p.accept("\\")
			p.expect("{")
			prefix := strings.TrimSuffix(name, "\\")
			for !p.isP("}") && p.peek().Kind != EOF {
				k := kind
				if p.isKw("function") {
					k = "function"
					p.next()
				} else if p.isKw("const") {
					k = "const"
					p.next()
				}
				n := p.next().Text
				alias := ""
				if p.isKw("as") {
					p.next()
					alias = p.next().Text
				}
				add(k, prefix+"\\"+n, alias)
				if !p.accept(",") {
					break
				}
			}
			p.expect("}")
		} else {
			alias := ""
			if p.isKw("as") {
				p.next()
				alias = p.next().Text
			}
			add(kind, name, alias)
		}
		if p.accept(",") {
			continue
		}
		p.accept(";")
		return
	}
}

// parseAttrGroup parses "#[A(...), B]" and returns the attributes.
func (p *Parser) parseAttrGroup() []Attribute {
	start := p.i
	if p.peek().Kind != AttrOpen {
		p.fail("expected #[")
	}
	p.next()
	var out []Attribute
	for !p.isP("]") && p.peek().Kind != EOF {
		a := Attribute{Line: p.peek().Line}
		as := p.i
		if p.peek().Kind != Ident {
			p.fail("attribute name expected, got %s", p.peek())
		}
		raw := p.next().Text
		a.Name = p.ResolveClass(raw)
		a.Short = raw[strings.LastIndex(raw, "\\")+1:]
		if p.isP("(") {
			a.Args, _ = p.parseArgs()
		}
		a.Src = p.src(as, p.i)
		out = append(out, a)
		if !p.accept(",") {
			break
		}
	}
	if !p.accept("]") {
		p.i = MatchClose(p.toks, start) + 1
	}
	return out
}

func (p *Parser) parseAttrs() []Attribute {
	var out []Attribute
	for p.peek().Kind == AttrOpen {
		out = append(out, p.parseAttrGroup()...)
	}
	return out
}

func (p *Parser) parseNameList() []string {
	var out []string
	for p.peek().Kind == Ident {
		out = append(out, p.ResolveClass(p.next().Text))
		if !p.accept(",") {
			break
		}
	}
	return out
}

func (p *Parser) parseClass(attrs []Attribute, start, lastEnd int) *Class {
	kw := strings.ToLower(p.next().Text)
	c := &Class{Kind: kw, Attrs: attrs, Line: p.toks[start].Line, File: p.F}
	firstPos := p.toks[start].Pos
	if len(attrs) > 0 {
		// doc comment may precede the attributes
		for k := start - 1; k >= 0 && p.toks[k].Kind != EOF; k-- {
			if p.toks[k].End <= lastEnd {
				break
			}
			if p.toks[k].Kind == AttrOpen {
				firstPos = p.toks[k].Pos
			}
		}
	}
	c.Doc = p.docBefore(firstPos, lastEnd)
	c.Name = p.next().Text
	c.FQCN = joinNS(p.F.Namespace, c.Name)
	if kw == "enum" && p.accept(":") {
		p.parseType()
	}
	if p.isKw("extends") {
		p.next()
		c.Extends = p.parseNameList()
	}
	if p.isKw("implements") {
		p.next()
		c.Implements = p.parseNameList()
	}
	prevC, prevP := p.curClass, p.curParent
	p.curClass, p.curParent = c.FQCN, c.Parent()
	defer func() { p.curClass, p.curParent = prevC, prevP }()
	p.F.Classes = append(p.F.Classes, c)
	p.expect("{")
	p.parseClassBody(c)
	return c
}

func (p *Parser) parseClassBody(c *Class) {
	lastEnd := p.at(p.i - 1).End
	for !p.isP("}") && p.peek().Kind != EOF {
		memberStart := p.peek().Pos
		attrs := p.parseAttrs()
		if p.isKw("use") {
			p.next()
			c.Traits = append(c.Traits, p.parseNameList()...)
			if p.isP("{") {
				p.skipBalanced()
			} else {
				p.accept(";")
			}
			lastEnd = p.at(p.i - 1).End
			continue
		}
		vis := ""
		static, abstract := false, false
		for {
			t := p.peek()
			if t.Kind != Ident {
				break
			}
			low := strings.ToLower(t.Text)
			if low == "public" || low == "private" || low == "protected" {
				p.next()
				if p.isP("(") && strings.EqualFold(p.at(p.i+1).Text, "set") {
					p.skipBalanced() // asymmetric visibility
				} else {
					vis = low
				}
				continue
			}
			if low == "static" || low == "abstract" || low == "final" || low == "readonly" || low == "var" {
				p.next()
				static = static || low == "static"
				abstract = abstract || low == "abstract"
				continue
			}
			break
		}
		doc := p.docBefore(memberStart, lastEnd)
		switch {
		case p.isKw("const"):
			p.next()
			for {
				// optional type, then NAME = expr
				j := p.i
				for !p.at(j).Is(Punct, "=") && p.at(j).Kind != EOF {
					j++
				}
				name := p.at(j - 1).Text
				line := p.at(j - 1).Line
				p.i = j + 1
				e := p.ParseExprSafe()
				c.Consts = append(c.Consts, ClassConstDecl{Name: name, Expr: e, Attrs: attrs, Line: line})
				if !p.accept(",") {
					break
				}
			}
			p.accept(";")
		case p.isKw("case") && c.Kind == "enum":
			p.next()
			name := p.next().Text
			line := p.at(p.i - 1).Line
			var e Expr
			if p.accept("=") {
				e = p.ParseExprSafe()
			}
			c.Consts = append(c.Consts, ClassConstDecl{Name: name, Expr: e, Attrs: attrs, Line: line, Case: true})
			p.accept(";")
		case p.isKw("function"):
			p.next()
			p.accept("&")
			m := Method{Visibility: vis, Static: static, Abstract: abstract, Attrs: attrs, Doc: doc}
			m.Line = p.peek().Line
			m.Name = p.next().Text
			m.Params = p.parseParams()
			m.ReturnType = p.parseReturnType()
			if p.isP("{") {
				open := p.i
				close := MatchClose(p.toks, open)
				m.BodyStart, m.BodyEnd = open+1, close
				p.i = close + 1
			} else {
				p.accept(";")
			}
			if m.Visibility == "" {
				m.Visibility = "public"
			}
			c.Methods = append(c.Methods, m)
			if strings.EqualFold(m.Name, "__construct") {
				for _, pr := range m.Params {
					if pr.Promoted != "" {
						c.Props = append(c.Props, Property{Name: pr.Name, Type: pr.Type, Default: pr.Default, Attrs: pr.Attrs, Promoted: true, Line: m.Line})
					}
				}
			}
		default:
			typ := ""
			if p.peek().Kind != Variable {
				typ = p.parseType()
			}
			if p.peek().Kind != Variable {
				p.F.Errors = append(p.F.Errors, fmt.Sprintf("%s:%d: unexpected class member token %s", p.F.Path, p.peek().Line, p.peek()))
				p.skipStatement()
				break
			}
			for p.peek().Kind == Variable {
				pr := Property{Name: p.next().Text[1:], Type: typ, Attrs: attrs, Static: static, Line: p.at(p.i - 1).Line, Doc: doc}
				if p.accept("=") {
					pr.Default = p.ParseExprSafe()
				}
				c.Props = append(c.Props, pr)
				if p.isP("{") { // property hooks
					p.skipBalanced()
					break
				}
				if !p.accept(",") {
					break
				}
			}
			p.accept(";")
		}
		lastEnd = p.at(p.i - 1).End
	}
	p.accept("}")
}

// parseType reads a type declaration and returns it resolved.
func (p *Parser) parseType() string {
	var b strings.Builder
	for {
		if p.accept("?") {
			b.WriteByte('?')
		}
		if p.isP("(") {
			p.next()
			b.WriteByte('(')
			b.WriteString(p.parseType())
			p.accept(")")
			b.WriteByte(')')
		} else if p.peek().Kind == Ident {
			b.WriteString(p.next().Text)
		} else {
			break
		}
		if p.isP("|") {
			p.next()
			b.WriteByte('|')
			continue
		}
		if p.isP("&") && p.at(p.i+1).Kind != Variable && !p.at(p.i+1).Is(Punct, "...") && !p.at(p.i+1).Is(Punct, "&") {
			p.next()
			b.WriteByte('&')
			continue
		}
		break
	}
	return p.resolveType(b.String())
}

func (p *Parser) parseReturnType() string {
	if p.accept(":") {
		return p.parseType()
	}
	return ""
}

func (p *Parser) parseParams() []Param {
	p.expect("(")
	var out []Param
	for !p.isP(")") && p.peek().Kind != EOF {
		pr := Param{Attrs: p.parseAttrs()}
		for p.peek().Kind == Ident {
			low := strings.ToLower(p.peek().Text)
			if low == "public" || low == "private" || low == "protected" {
				p.next()
				if p.isP("(") {
					p.skipBalanced()
					continue
				}
				pr.Promoted = low
				continue
			}
			if low == "readonly" {
				p.next()
				if pr.Promoted == "" {
					pr.Promoted = "public"
				}
				continue
			}
			break
		}
		if p.peek().Kind != Variable && !p.isP("&") && !p.isP("...") {
			pr.Type = p.parseType()
		}
		if p.accept("&") {
			pr.ByRef = true
		}
		if p.accept("...") {
			pr.Variadic = true
		}
		if p.peek().Kind != Variable {
			p.fail("parameter variable expected, got %s", p.peek())
		}
		pr.Name = p.next().Text[1:]
		if p.accept("=") {
			pr.Default = p.ParseExpr()
		}
		if p.isP("{") { // promoted property hooks
			p.skipBalanced()
		}
		out = append(out, pr)
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
	return out
}

// ---------------------------------------------------------------- expressions

// ParseExprSafe parses one expression. On failure it returns a Raw node and
// moves to the next ",", ";" or closing bracket at depth 0.
func (p *Parser) ParseExprSafe() (e Expr) {
	start := p.i
	defer func() {
		if r := recover(); r != nil {
			pe, ok := r.(parseError)
			if !ok {
				panic(r)
			}
			p.F.Errors = append(p.F.Errors, pe.msg)
			p.i = start
			for p.peek().Kind != EOF {
				t := p.peek()
				if isClose(t) || (t.Kind == Punct && (t.Text == "," || t.Text == ";")) {
					break
				}
				if isOpen(t) {
					p.skipBalanced()
					continue
				}
				p.next()
			}
			e = &Raw{node{p.src(start, p.i), p.at(start).Line}}
		}
	}()
	return p.ParseExpr()
}

// ParseExprAt parses an expression that starts at token index i and returns it
// with the index of the first token after it.
func (p *Parser) ParseExprAt(i int) (Expr, int) {
	p.i = i
	e := p.ParseExprSafe()
	return e, p.i
}

// ParseArgsAt parses a call argument list whose "(" is at token index i.
func (p *Parser) ParseArgsAt(i int) (args []Arg, firstClass bool, end int) {
	p.i = i
	defer func() {
		if r := recover(); r != nil {
			pe, ok := r.(parseError)
			if !ok {
				panic(r)
			}
			p.F.Errors = append(p.F.Errors, pe.msg)
			end = MatchClose(p.toks, i) + 1
			args, firstClass = nil, false
		}
	}()
	args, firstClass = p.parseArgs()
	return args, firstClass, p.i
}

// NewParser returns a parser over an already parsed file, for body scans.
func NewParser(f *File, class *Class) *Parser {
	p := &Parser{F: f, toks: f.Toks}
	if class != nil {
		p.curClass, p.curParent = class.FQCN, class.Parent()
	}
	return p
}

func (p *Parser) ParseExpr() Expr { return p.expr(0) }

var binPrec = map[string]int{
	"or": 1, "xor": 2, "and": 3,
	"??": 6, "||": 7, "&&": 8, "|": 9, "^": 10, "&": 11,
	"==": 12, "!=": 12, "===": 12, "!==": 12, "<>": 12, "<=>": 12,
	"<": 13, "<=": 13, ">": 13, ">=": 13,
	".": 14, "<<": 15, ">>": 15, "+": 16, "-": 16, "*": 17, "/": 17, "%": 17,
	"instanceof": 19, "**": 20,
}

var assignOps = map[string]bool{
	"=": true, "+=": true, "-=": true, "*=": true, "/=": true, ".=": true, "%=": true, "**=": true,
	"&=": true, "|=": true, "^=": true, "<<=": true, ">>=": true, "??=": true,
}

const precAssign, precTernary = 4, 5

func (p *Parser) expr(minPrec int) Expr {
	start := p.i
	left := p.unary()
	for {
		t := p.peek()
		op := ""
		if t.Kind == Punct {
			op = t.Text
		} else if t.Kind == Ident {
			low := strings.ToLower(t.Text)
			if low == "and" || low == "or" || low == "xor" || low == "instanceof" {
				op = low
			}
		}
		if op == "" {
			return left
		}
		if assignOps[op] {
			if minPrec > precAssign && !isLValue(left) {
				return left
			}
			p.next()
			if op == "=" && p.isP("&") {
				p.next()
			}
			r := p.expr(precAssign)
			left = &Assign{node{p.src(start, p.i), p.at(start).Line}, op, left, r}
			continue
		}
		if op == "?" {
			if minPrec > precTernary {
				return left
			}
			p.next()
			var then Expr
			if !p.isP(":") {
				then = p.expr(precTernary + 1)
			}
			p.expect(":")
			els := p.expr(precTernary + 1)
			left = &Ternary{node{p.src(start, p.i), p.at(start).Line}, left, then, els}
			continue
		}
		prec, ok := binPrec[op]
		if !ok || prec < minPrec {
			return left
		}
		p.next()
		next := prec + 1
		if op == "??" || op == "**" {
			next = prec // right associative
		}
		var r Expr
		if op == "instanceof" {
			r = p.unary()
		} else {
			r = p.expr(next)
		}
		left = &Binary{node{p.src(start, p.i), p.at(start).Line}, op, left, r}
	}
}

func isLValue(e Expr) bool {
	switch e.(type) {
	case *Var, *Index, *Prop, *StaticProp, *ArrayLit:
		return true
	}
	return false
}

var castTypes = map[string]string{
	"int": "int", "integer": "int", "bool": "bool", "boolean": "bool", "float": "float", "double": "float",
	"real": "float", "string": "string", "array": "array", "object": "object", "unset": "unset", "binary": "string",
}

func (p *Parser) unary() Expr {
	start := p.i
	t := p.peek()
	mk := func() node { return node{p.src(start, p.i), t.Line} }
	if t.Kind == Punct {
		switch t.Text {
		case "!":
			p.next()
			x := p.expr(18)
			return &Unary{mk(), "!", x}
		case "-", "+", "~", "@":
			p.next()
			x := p.expr(21)
			n := mk()
			if l, ok := x.(*Lit); ok && t.Text == "-" {
				switch v := l.Val.(type) {
				case int64:
					return &Lit{node: n, Val: -v}
				case float64:
					return &Lit{node: n, Val: -v}
				}
			}
			return &Unary{n, t.Text, x}
		case "&":
			p.next()
			return p.unary()
		case "++", "--":
			p.next()
			x := p.unary()
			return &Unary{mk(), t.Text, x}
		case "(":
			if nt := p.at(p.i + 1); nt.Kind == Ident && p.at(p.i+2).Is(Punct, ")") {
				if ct, ok := castTypes[strings.ToLower(nt.Text)]; ok {
					p.i += 3
					x := p.expr(21)
					return &Cast{mk(), ct, x}
				}
			}
		}
	}
	if t.Kind == Ident {
		switch strings.ToLower(t.Text) {
		case "new":
			return p.postfix(p.parseNew(), start)
		case "clone", "print", "throw", "yield", "include", "include_once", "require", "require_once":
			p.next()
			if strings.EqualFold(t.Text, "yield") && (p.isP(";") || p.isP(")") || p.isP(",")) {
				return &Unary{mk(), "yield", nil}
			}
			if strings.EqualFold(t.Text, "yield") && p.isKw("from") {
				p.next()
			}
			x := p.expr(precAssign)
			return &Unary{mk(), strings.ToLower(t.Text), x}
		}
	}
	return p.postfix(p.primary(), start)
}

func (p *Parser) parseNew() Expr {
	start := p.i
	line := p.next().Line
	n := &New{}
	if p.isKw("class") {
		p.next()
		if p.isP("(") {
			n.Args, _ = p.parseArgs()
		}
		if p.isKw("extends") {
			p.next()
			p.parseNameList()
		}
		if p.isKw("implements") {
			p.next()
			p.parseNameList()
		}
		if p.isP("{") {
			c := &Class{Kind: "class", Name: "class@anonymous", FQCN: "", File: p.F}
			p.next()
			p.parseClassBody(c)
		}
		n.node = node{p.src(start, p.i), line}
		return n
	}
	for p.peek().Kind == AttrOpen {
		p.parseAttrGroup()
	}
	switch tk := p.peek(); {
	case tk.Kind == Ident:
		n.Class = p.ResolveClass(p.next().Text)
	case tk.Kind == Variable:
		p.next()
		for p.isP("->") || p.isP("::") {
			p.next()
			p.next()
		}
	case tk.Is(Punct, "("):
		p.next()
		p.expr(0)
		p.expect(")")
	default:
		p.fail("class name expected after new, got %s", tk)
	}
	if p.isP("(") {
		n.Args, _ = p.parseArgs()
	}
	n.node = node{p.src(start, p.i), line}
	return n
}

func (p *Parser) primary() Expr {
	start := p.i
	t := p.next()
	mk := func() node { return node{p.src(start, p.i), t.Line} }
	switch t.Kind {
	case Number:
		return &Lit{node: mk(), Val: parseNumber(t.Text)}
	case String:
		return &Lit{node: mk(), Val: t.Text, Interp: t.Interp}
	case Variable:
		return &Var{mk(), t.Text[1:]}
	case AttrOpen:
		p.i = start
		p.parseAttrs()
		return p.primary()
	case Punct:
		switch t.Text {
		case "[":
			return p.arrayItems("]", start)
		case "(":
			e := p.expr(0)
			p.expect(")")
			return e
		case "$":
			// variable variable: $$x or ${expr}
			if p.isP("{") {
				p.skipBalanced()
			} else {
				p.unary()
			}
			return &Raw{mk()}
		}
		p.fail("unexpected %s", t)
	case Ident:
		low := strings.ToLower(t.Text)
		switch low {
		case "true":
			return &Lit{node: mk(), Val: true}
		case "false":
			return &Lit{node: mk(), Val: false}
		case "null":
			return &Lit{node: mk(), Val: nil}
		case "array", "list":
			if p.isP("(") {
				p.next()
				return p.arrayItems(")", start)
			}
		case "isset", "empty", "exit", "die", "eval", "unset":
			if p.isP("(") {
				p.skipBalanced()
			}
			return &Raw{mk()}
		case "static":
			if p.isKw("function") || p.isKw("fn") {
				p.next()
				return p.closure(start, strings.EqualFold(p.at(p.i-1).Text, "fn"))
			}
		case "function":
			if p.isP("(") || p.isP("&") {
				return p.closure(start, false)
			}
		case "fn":
			if p.isP("(") || p.isP("&") {
				return p.closure(start, true)
			}
		case "match":
			if p.isP("(") {
				p.skipBalanced()
				if p.isP("{") {
					p.skipBalanced()
				}
				return &Match{mk()}
			}
		}
		// a name: constant, function call, or class for "::"
		if p.isP("::") {
			return &Name{mk(), t.Text, p.ResolveClass(t.Text)}
		}
		if p.isP("(") {
			return &Name{mk(), t.Text, p.resolveFunc(t.Text)}
		}
		return &Name{mk(), t.Text, p.resolveConst(t.Text)}
	}
	p.fail("unexpected %s", t)
	return nil
}

func (p *Parser) resolveFunc(n string) string {
	if strings.HasPrefix(n, "\\") {
		return n[1:]
	}
	if full, ok := p.F.FuncUses[strings.ToLower(n)]; ok {
		return full
	}
	if strings.Contains(n, "\\") {
		return p.ResolveClass(n)
	}
	return n
}

func (p *Parser) resolveConst(n string) string {
	if strings.HasPrefix(n, "\\") {
		return n[1:]
	}
	if full, ok := p.F.ConstUses[n]; ok {
		return full
	}
	if strings.Contains(n, "\\") {
		return p.ResolveClass(n)
	}
	return n
}

func parseNumber(s string) any {
	ls := strings.ToLower(s)
	if strings.HasPrefix(ls, "0x") || strings.HasPrefix(ls, "0b") || strings.HasPrefix(ls, "0o") {
		v, err := strconv.ParseInt(ls, 0, 64)
		if err == nil {
			return v
		}
	}
	if !strings.ContainsAny(ls, ".e") {
		if len(ls) > 1 && ls[0] == '0' {
			if v, err := strconv.ParseInt(ls[1:], 8, 64); err == nil {
				return v
			}
		}
		if v, err := strconv.ParseInt(ls, 10, 64); err == nil {
			return v
		}
	}
	v, _ := strconv.ParseFloat(ls, 64)
	return v
}

func (p *Parser) arrayItems(close string, start int) Expr {
	line := p.at(start).Line
	a := &ArrayLit{}
	for !p.isP(close) && p.peek().Kind != EOF {
		if p.isP(",") { // list() skip
			p.next()
			continue
		}
		it := ArrayItem{}
		if p.accept("...") {
			it.Spread = true
		}
		if p.accept("&") {
			it.ByRef = true
		}
		v := p.expr(0)
		if p.accept("=>") {
			it.Key = v
			if p.accept("&") {
				it.ByRef = true
			}
			v = p.expr(0)
		}
		it.Val = v
		a.Items = append(a.Items, it)
		if !p.accept(",") {
			break
		}
	}
	p.expect(close)
	a.node = node{p.src(start, p.i), line}
	return a
}

func (p *Parser) closure(start int, arrow bool) Expr {
	line := p.at(start).Line
	// p.i is just after the "function" or "fn" keyword
	p.accept("&")
	c := &Closure{Arrow: arrow}
	c.Params = p.parseParams()
	if !arrow && p.isKw("use") {
		p.next()
		p.skipBalanced()
	}
	p.parseReturnType()
	if arrow {
		p.expect("=>")
		bs := p.i
		p.expr(precAssign)
		c.BodyStart, c.BodyEnd = bs, p.i
	} else {
		if !p.isP("{") {
			p.fail("closure body expected")
		}
		open := p.i
		close := MatchClose(p.toks, open)
		c.BodyStart, c.BodyEnd = open+1, close
		p.i = close + 1
	}
	c.node = node{p.src(start, p.i), line}
	return c
}

// parseArgs parses "(...)" call arguments.
func (p *Parser) parseArgs() ([]Arg, bool) {
	p.expect("(")
	if p.isP("...") && p.at(p.i+1).Is(Punct, ")") {
		p.i += 2
		return nil, true
	}
	var out []Arg
	for !p.isP(")") && p.peek().Kind != EOF {
		a := Arg{}
		if t := p.peek(); t.Kind == Ident && p.at(p.i+1).Is(Punct, ":") && !p.at(p.i+1).Is(Punct, "::") {
			a.Name = t.Text
			p.i += 2
		}
		if p.accept("...") {
			a.Spread = true
		}
		a.Val = p.expr(0)
		out = append(out, a)
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
	return out, false
}

func (p *Parser) postfix(x Expr, start int) Expr {
	for {
		t := p.peek()
		mk := func() node { return node{p.src(start, p.i), p.at(start).Line} }
		if t.Kind != Punct {
			return x
		}
		switch t.Text {
		case "[":
			p.next()
			var k Expr
			if !p.isP("]") {
				k = p.expr(0)
			}
			p.expect("]")
			x = &Index{mk(), x, k}
		case "{":
			return x
		case "->", "?->":
			p.next()
			name := ""
			nt := p.peek()
			switch {
			case nt.Kind == Ident:
				name = p.next().Text
			case nt.Kind == Variable:
				p.next()
				name = nt.Text
			case nt.Is(Punct, "{"):
				p.skipBalanced()
				name = "{dynamic}"
			default:
				p.fail("member name expected, got %s", nt)
			}
			if p.isP("(") {
				args, fc := p.parseArgs()
				x = &Call{node: mk(), Obj: x, Method: name, Args: args, FirstClass: fc}
			} else {
				x = &Prop{mk(), x, name}
			}
		case "::":
			p.next()
			cls := ""
			var clsExpr Expr
			if n, ok := x.(*Name); ok {
				cls = n.Resolved
			} else {
				clsExpr = x
			}
			nt := p.peek()
			switch {
			case nt.Kind == Variable:
				p.next()
				if p.isP("(") {
					args, fc := p.parseArgs()
					x = &Call{node: mk(), Class: cls, Method: nt.Text, Args: args, FirstClass: fc}
				} else {
					x = &StaticProp{mk(), cls, nt.Text[1:]}
				}
			case nt.Kind == Ident:
				p.next()
				if p.isP("(") {
					args, fc := p.parseArgs()
					x = &Call{node: mk(), Class: cls, Obj: clsExpr, Method: nt.Text, Args: args, FirstClass: fc}
				} else {
					name := nt.Text
					if strings.EqualFold(name, "class") {
						name = "class"
					}
					x = &ClassConst{mk(), cls, clsExpr, name}
				}
			case nt.Is(Punct, "{"):
				p.skipBalanced()
				x = &Raw{mk()}
			default:
				p.fail("member expected after ::, got %s", nt)
			}
		case "(":
			args, fc := p.parseArgs()
			c := &Call{Args: args, FirstClass: fc}
			if n, ok := x.(*Name); ok {
				c.Func = n.Resolved
				if c.Func == "" {
					c.Func = n.Name
				}
			} else {
				c.Callee = x
			}
			c.node = mk()
			x = c
		case "++", "--":
			p.next()
			x = &Unary{mk(), t.Text + "post", x}
		default:
			return x
		}
	}
}
