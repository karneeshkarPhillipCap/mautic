package config

import (
	"strings"
)

// The parser reads the small part of PHP that Mautic config files use:
//
//	<?php
//	declare(strict_types=1);
//	namespace Foo;            (expression mode only)
//	use Foo\Bar [as Baz];     (expression mode only)
//	$parameters = [ ... ];    or array( ... )
//	$parameters['key'] = ...;
//	return [ ... ];
//
// Values are literals (strings, ints, floats, bools, null), arrays, the
// concat operator, simple arithmetic, getenv('X'), __DIR__ and __FILE__.
// Expression mode also reads Class::CONST, Class::class, Enum::CASE->value
// and a short allowlist of static calls. Anything else is a parse error with
// file:line:col. The parser never runs PHP.

type node interface{ at() int }

type litNode struct {
	p int
	v Value
}

type arrayNode struct {
	p     int
	items []arrayItem
}

type arrayItem struct {
	key    node // nil for "value" without a key
	val    node
	skip   bool // expression mode: value was not parsed (not needed)
	keyPos int
}

type constNode struct {
	p    int
	name string
}

type classConstNode struct {
	p     int
	class string // as written, resolved at eval time
	name  string // "class" for Foo::class
}

type propNode struct {
	p    int
	obj  node
	prop string
}

type callNode struct {
	p     int
	class string // empty for a plain function call
	fn    string
	args  []node
}

type binNode struct {
	p    int
	op   string
	l, r node
}

type unaryNode struct {
	p  int
	op string
	x  node
}

// ternaryNode is "c ? a : b"; a is nil for the short form "c ?: b".
type ternaryNode struct {
	p       int
	c, a, b node
}

// coalesceNode is "l ?? r".
type coalesceNode struct {
	p    int
	l, r node
}

// castNode is "(int) x", "(string) x" and the other scalar casts.
type castNode struct {
	p  int
	to string // int, float, string, bool, array
	x  node
}

// varNode is $name, with optional dims: $a['x'][] (a nil dim is []).
type varNode struct {
	p    int
	name string
	dims []node
}

func (n *litNode) at() int        { return n.p }
func (n *arrayNode) at() int      { return n.p }
func (n *constNode) at() int      { return n.p }
func (n *classConstNode) at() int { return n.p }
func (n *propNode) at() int       { return n.p }
func (n *callNode) at() int       { return n.p }
func (n *binNode) at() int        { return n.p }
func (n *unaryNode) at() int      { return n.p }
func (n *varNode) at() int        { return n.p }
func (n *ternaryNode) at() int    { return n.p }
func (n *coalesceNode) at() int   { return n.p }
func (n *castNode) at() int       { return n.p }

type stmtKind int

const (
	stAssign stmtKind = iota
	stReturn
	stNamespace
	stUse
)

type stmt struct {
	kind   stmtKind
	p      int
	target *varNode
	val    node
	name   string            // namespace name
	uses   map[string]string // alias (lower case) -> FQCN, for stUse
}

type parser struct {
	file string
	src  string
	toks []token
	i    int
	// expr enables expression mode (class constants, use, namespace).
	expr bool
	// keep, in expression mode, skips the value of every item of a
	// returned top-level array except those whose key is in keep.
	keep map[string]bool
}

func (p *parser) peek() token { return p.toks[p.i] }
func (p *parser) next() token {
	t := p.toks[p.i]
	if p.i < len(p.toks)-1 {
		p.i++
	}
	return t
}

func (p *parser) isPunct(s string) bool {
	t := p.peek()
	return t.kind == tPunct && t.str == s
}

func (p *parser) isName(s string) bool {
	t := p.peek()
	return t.kind == tName && strings.EqualFold(t.str, s)
}

func (p *parser) expect(s string) error {
	if !p.isPunct(s) {
		return p.errAt(p.peek(), "expected %q, found %s", s, describe(p.peek()))
	}
	p.next()
	return nil
}

func (p *parser) errAt(t token, format string, args ...any) error {
	return posError(p.file, p.src, t.pos, format, args...)
}

func describe(t token) string {
	switch t.kind {
	case tEOF:
		return "end of file"
	case tString:
		return "string"
	case tInt, tFloat:
		return "number"
	case tName:
		return "name " + t.str
	case tVariable:
		return "variable $" + t.str
	case tCloseTag:
		return `"?>"`
	default:
		return "\"" + t.str + "\""
	}
}

// parseMode selects what the parser accepts.
type parseMode int

const (
	// modeStrict is for local.php, parameters_local.php and
	// paths_local.php: assignments and return with literal values,
	// getenv, dirname, __DIR__, casts, "?:" and "??".
	modeStrict parseMode = iota
	// modeExpr is for bundle config.php and class files: namespace, use,
	// class constants and the static call allowlist. It lexes leniently.
	modeExpr
)

func parseFile(file, src string, mode parseMode, keep map[string]bool) ([]stmt, error) {
	var toks []token
	var err error
	if mode == modeExpr {
		toks, err = tokenizeLenient(file, src)
	} else {
		toks, err = tokenize(file, src)
	}
	if err != nil {
		return nil, err
	}
	p := &parser{file: file, src: src, toks: toks, expr: mode == modeExpr, keep: keep}
	p.next() // open tag
	var out []stmt
	for {
		t := p.peek()
		if t.kind == tEOF || t.kind == tCloseTag {
			return out, nil
		}
		s, err := p.statement()
		if err != nil {
			return nil, err
		}
		if s != nil {
			out = append(out, *s)
		}
	}
}

func (p *parser) statement() (*stmt, error) {
	t := p.peek()
	switch {
	case p.isPunct(";"):
		p.next()
		return nil, nil
	case t.kind == tName && strings.EqualFold(t.str, "declare"):
		p.next()
		if err := p.expect("("); err != nil {
			return nil, err
		}
		n := p.next()
		if n.kind != tName || !strings.EqualFold(n.str, "strict_types") {
			return nil, p.errAt(n, "only declare(strict_types=...) is supported")
		}
		if err := p.expect("="); err != nil {
			return nil, err
		}
		if v := p.next(); v.kind != tInt {
			return nil, p.errAt(v, "strict_types must be 0 or 1")
		}
		if err := p.expect(")"); err != nil {
			return nil, err
		}
		return nil, p.endStatement()
	case t.kind == tName && strings.EqualFold(t.str, "namespace") && p.expr:
		p.next()
		n := p.next()
		if n.kind != tName {
			return nil, p.errAt(n, "expected a namespace name")
		}
		return &stmt{kind: stNamespace, p: t.pos, name: strings.TrimPrefix(n.str, `\`)}, p.endStatement()
	case t.kind == tName && strings.EqualFold(t.str, "use") && p.expr:
		p.next()
		uses, err := p.useList()
		if err != nil {
			return nil, err
		}
		return &stmt{kind: stUse, p: t.pos, uses: uses}, p.endStatement()
	case t.kind == tName && strings.EqualFold(t.str, "return"):
		p.next()
		v, err := p.expression(true)
		if err != nil {
			return nil, err
		}
		return &stmt{kind: stReturn, p: t.pos, val: v}, p.endStatement()
	case t.kind == tVariable:
		target, err := p.variable()
		if err != nil {
			return nil, err
		}
		if err := p.expect("="); err != nil {
			return nil, err
		}
		v, err := p.expression(false)
		if err != nil {
			return nil, err
		}
		return &stmt{kind: stAssign, p: t.pos, target: target, val: v}, p.endStatement()
	default:
		return nil, p.errAt(t, "unsupported statement starting with %s (only assignments to variables and return are allowed)", describe(t))
	}
}

func (p *parser) endStatement() error {
	if p.peek().kind == tCloseTag {
		return nil // "?>" ends the statement, as in PHP
	}
	return p.expect(";")
}

// useList reads: A\B [as C] {, D\E [as F]} and the group form A\{B, C as D}.
func (p *parser) useList() (map[string]string, error) {
	out := map[string]string{}
	if p.isName("function") || p.isName("const") {
		return nil, p.errAt(p.peek(), "use function and use const are not supported")
	}
	for {
		n := p.next()
		if n.kind != tName {
			return nil, p.errAt(n, "expected a class name after use")
		}
		full := strings.TrimPrefix(n.str, `\`)
		if strings.HasSuffix(full, `\`) && p.isPunct("{") {
			p.next()
			for {
				m := p.next()
				if m.kind != tName {
					return nil, p.errAt(m, "expected a class name in group use")
				}
				fq := full + m.str
				alias, err := p.useAlias(fq)
				if err != nil {
					return nil, err
				}
				out[strings.ToLower(alias)] = fq
				if p.isPunct(",") {
					p.next()
					if p.isPunct("}") {
						break
					}
					continue
				}
				break
			}
			if err := p.expect("}"); err != nil {
				return nil, err
			}
		} else {
			alias, err := p.useAlias(full)
			if err != nil {
				return nil, err
			}
			out[strings.ToLower(alias)] = full
		}
		if !p.isPunct(",") {
			return out, nil
		}
		p.next()
	}
}

func (p *parser) useAlias(fq string) (string, error) {
	if p.isName("as") {
		p.next()
		a := p.next()
		if a.kind != tName {
			return "", p.errAt(a, "expected an alias after as")
		}
		return a.str, nil
	}
	if i := strings.LastIndex(fq, `\`); i >= 0 {
		return fq[i+1:], nil
	}
	return fq, nil
}

func (p *parser) variable() (*varNode, error) {
	t := p.next()
	v := &varNode{p: t.pos, name: t.str}
	for p.isPunct("[") {
		p.next()
		if p.isPunct("]") {
			p.next()
			v.dims = append(v.dims, nil)
			continue
		}
		k, err := p.expression(false)
		if err != nil {
			return nil, err
		}
		if err := p.expect("]"); err != nil {
			return nil, err
		}
		v.dims = append(v.dims, k)
	}
	return v, nil
}

// expression: the ternary level. top is true for the value of "return",
// where expression mode may skip unneeded array items.
//
// Precedence, low to high: ternary, ??, concat, + -, * / %, unary and casts,
// "->", primary. PHP has more levels between these; config files do not use them.
func (p *parser) expression(top bool) (node, error) {
	c, err := p.coalesce(top)
	if err != nil {
		return nil, err
	}
	if !p.isPunct("?") {
		return c, nil
	}
	t := p.next()
	n := &ternaryNode{p: t.pos, c: c}
	if p.isPunct(":") {
		p.next()
	} else {
		if n.a, err = p.coalesce(false); err != nil {
			return nil, err
		}
		if err := p.expect(":"); err != nil {
			return nil, err
		}
	}
	if n.b, err = p.coalesce(false); err != nil {
		return nil, err
	}
	if p.isPunct("?") {
		// PHP 8 rejects nested ternaries without parentheses.
		return nil, p.errAt(p.peek(), "nested ternary operators need parentheses")
	}
	return n, nil
}

// coalesce is right associative: a ?? b ?? c is a ?? (b ?? c).
func (p *parser) coalesce(top bool) (node, error) {
	l, err := p.concat(top)
	if err != nil {
		return nil, err
	}
	if !p.isPunct("??") {
		return l, nil
	}
	t := p.next()
	r, err := p.coalesce(false)
	if err != nil {
		return nil, err
	}
	return &coalesceNode{p: t.pos, l: l, r: r}, nil
}

// castNames maps the PHP cast spellings to the cast type.
var castNames = map[string]string{
	"int": "int", "integer": "int", "bool": "bool", "boolean": "bool",
	"float": "float", "double": "float", "string": "string", "array": "array",
}

// castAhead reports a cast "(" name ")" at the current position.
func (p *parser) castAhead() (string, bool) {
	if !p.isPunct("(") || p.i+2 >= len(p.toks) {
		return "", false
	}
	n, c := p.toks[p.i+1], p.toks[p.i+2]
	if n.kind != tName || c.kind != tPunct || c.str != ")" {
		return "", false
	}
	to, ok := castNames[strings.ToLower(n.str)]
	return to, ok
}

func (p *parser) concat(top bool) (node, error) {
	l, err := p.additive(top)
	if err != nil {
		return nil, err
	}
	for p.isPunct(".") {
		t := p.next()
		r, err := p.additive(false)
		if err != nil {
			return nil, err
		}
		l = &binNode{p: t.pos, op: ".", l: l, r: r}
	}
	return l, nil
}

func (p *parser) additive(top bool) (node, error) {
	l, err := p.multiplicative(top)
	if err != nil {
		return nil, err
	}
	for p.isPunct("+") || p.isPunct("-") {
		t := p.next()
		r, err := p.multiplicative(false)
		if err != nil {
			return nil, err
		}
		l = &binNode{p: t.pos, op: t.str, l: l, r: r}
	}
	return l, nil
}

func (p *parser) multiplicative(top bool) (node, error) {
	l, err := p.unary(top)
	if err != nil {
		return nil, err
	}
	for p.isPunct("*") || p.isPunct("/") || p.isPunct("%") {
		t := p.next()
		r, err := p.unary(false)
		if err != nil {
			return nil, err
		}
		l = &binNode{p: t.pos, op: t.str, l: l, r: r}
	}
	return l, nil
}

func (p *parser) unary(top bool) (node, error) {
	if to, ok := p.castAhead(); ok {
		t := p.next()
		p.next()
		p.next()
		x, err := p.unary(false)
		if err != nil {
			return nil, err
		}
		return &castNode{p: t.pos, to: to, x: x}, nil
	}
	if p.isPunct("-") || p.isPunct("+") {
		t := p.next()
		x, err := p.unary(false)
		if err != nil {
			return nil, err
		}
		return &unaryNode{p: t.pos, op: t.str, x: x}, nil
	}
	return p.postfix(top)
}

func (p *parser) postfix(top bool) (node, error) {
	x, err := p.primary(top)
	if err != nil {
		return nil, err
	}
	for p.isPunct("->") {
		t := p.next()
		if !p.expr {
			return nil, p.errAt(t, `"->" is not allowed in a config file`)
		}
		n := p.next()
		if n.kind != tName {
			return nil, p.errAt(n, `expected a property name after "->"`)
		}
		x = &propNode{p: t.pos, obj: x, prop: n.str}
	}
	return x, nil
}

func (p *parser) primary(top bool) (node, error) {
	t := p.peek()
	switch t.kind {
	case tString:
		p.next()
		if t.interp {
			return nil, p.errAt(t, "strings with interpolation or heredoc are not supported here")
		}
		return &litNode{p: t.pos, v: t.str}, nil
	case tInt:
		p.next()
		return &litNode{p: t.pos, v: t.i}, nil
	case tFloat:
		p.next()
		return &litNode{p: t.pos, v: t.f}, nil
	case tVariable:
		return p.variable()
	case tPunct:
		switch t.str {
		case "[":
			p.next()
			return p.arrayBody(t.pos, "]", top)
		case "(":
			p.next()
			x, err := p.expression(false)
			if err != nil {
				return nil, err
			}
			return x, p.expect(")")
		}
	case tName:
		p.next()
		name := t.str
		lower := strings.ToLower(name)
		switch lower {
		case "true", `\true`:
			return &litNode{p: t.pos, v: true}, nil
		case "false", `\false`:
			return &litNode{p: t.pos, v: false}, nil
		case "null", `\null`:
			return &litNode{p: t.pos, v: nil}, nil
		case "array":
			if p.isPunct("(") {
				p.next()
				return p.arrayBody(t.pos, ")", top)
			}
		}
		if p.isPunct("::") {
			p.next()
			n := p.next()
			if n.kind != tName {
				return nil, p.errAt(n, `expected a name after "::"`)
			}
			if !p.expr {
				return nil, p.errAt(t, "class constants (%s::%s) are not allowed in this file; write the value", name, n.str)
			}
			if p.isPunct("(") {
				args, err := p.args()
				if err != nil {
					return nil, err
				}
				return &callNode{p: t.pos, class: name, fn: n.str, args: args}, nil
			}
			return &classConstNode{p: t.pos, class: name, name: n.str}, nil
		}
		if p.isPunct("(") {
			args, err := p.args()
			if err != nil {
				return nil, err
			}
			return &callNode{p: t.pos, fn: name, args: args}, nil
		}
		return &constNode{p: t.pos, name: name}, nil
	}
	return nil, p.errAt(t, "unexpected %s", describe(t))
}

// parseExprTokens parses one expression from a token slice of a lenient
// file (a class constant value).
func parseExprTokens(file, src string, toks []token) (node, error) {
	end := token{kind: tEOF, pos: len(src)}
	if len(toks) > 0 {
		end.pos = toks[len(toks)-1].pos
	}
	p := &parser{file: file, src: src, toks: append(append([]token(nil), toks...), end), expr: true}
	n, err := p.expression(false)
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tEOF {
		return nil, p.errAt(p.peek(), "unexpected %s after the constant value", describe(p.peek()))
	}
	return n, nil
}

func (p *parser) args() ([]node, error) {
	if err := p.expect("("); err != nil {
		return nil, err
	}
	var out []node
	for !p.isPunct(")") {
		a, err := p.expression(false)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
		if !p.isPunct(",") {
			break
		}
		p.next()
	}
	return out, p.expect(")")
}

func (p *parser) arrayBody(pos int, closeTok string, top bool) (node, error) {
	a := &arrayNode{p: pos}
	for !p.isPunct(closeTok) {
		if p.peek().kind == tEOF {
			return nil, p.errAt(p.peek(), "array is not closed")
		}
		if p.isPunct("...") || p.isPunct(".") {
			return nil, p.errAt(p.peek(), "array unpacking is not supported")
		}
		keyPos := p.peek().pos
		first, err := p.expression(false)
		if err != nil {
			return nil, err
		}
		item := arrayItem{val: first, keyPos: keyPos}
		if p.isPunct("=>") {
			p.next()
			item.key = first
			if top && p.expr && p.keep != nil && !p.keepKey(first) {
				if err := p.skipValue(closeTok); err != nil {
					return nil, err
				}
				item.val = nil
				item.skip = true
			} else {
				v, err := p.expression(false)
				if err != nil {
					return nil, err
				}
				item.val = v
			}
		}
		a.items = append(a.items, item)
		if !p.isPunct(",") {
			break
		}
		p.next()
	}
	return a, p.expect(closeTok)
}

func (p *parser) keepKey(k node) bool {
	l, ok := k.(*litNode)
	if !ok {
		return true // a computed key could be a kept key; parse it
	}
	s, ok := l.v.(string)
	return ok && p.keep[s]
}

// skipValue skips tokens up to the next "," or the array close at depth 0.
// It lets expression mode ignore parts of a bundle config (services,
// routes) that may use PHP the parser does not read.
func (p *parser) skipValue(closeTok string) error {
	depth := 0
	start := p.peek()
	for {
		t := p.peek()
		switch {
		case t.kind == tEOF:
			return p.errAt(start, "value is not closed")
		case t.kind == tPunct && (t.str == "[" || t.str == "(" || t.str == "{"):
			depth++
		case t.kind == tPunct && (t.str == "]" || t.str == ")" || t.str == "}"):
			if depth == 0 {
				if t.str != closeTok {
					return p.errAt(t, "unbalanced %q", t.str)
				}
				return nil
			}
			depth--
		case t.kind == tPunct && t.str == "," && depth == 0:
			return nil
		}
		p.next()
	}
}
