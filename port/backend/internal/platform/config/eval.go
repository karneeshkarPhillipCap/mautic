package config

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"strings"
)

// enumCase is a backed enum case (Order::Ascending). Only ->value and
// ->name of it can go into a config value.
type enumCase struct {
	class string
	name  string
	value Value
}

// scope is the state of one evaluated file.
type scope struct {
	file  string // absolute path, for __FILE__ and __DIR__
	src   string
	ns    string
	uses  map[string]string
	class *classInfo // the class whose constant is evaluated, or nil
	vars  map[string]Value
	// res resolves class constants. It is nil in strict mode (local.php),
	// where a class constant is an error.
	res *classResolver
	env func(string) (string, bool)
}

func (s *scope) errAt(n node, format string, args ...any) error {
	return posError(s.file, s.src, n.at(), format, args...)
}

// run executes the statements of a file. It returns the value of the first
// return statement (nil, false when the file has none).
func (s *scope) run(stmts []stmt) (Value, bool, error) {
	for _, st := range stmts {
		switch st.kind {
		case stNamespace:
			s.ns = st.name
		case stUse:
			if s.uses == nil {
				s.uses = map[string]string{}
			}
			for k, v := range st.uses {
				s.uses[k] = v
			}
		case stReturn:
			v, err := s.eval(st.val)
			return v, true, err
		case stAssign:
			v, err := s.eval(st.val)
			if err != nil {
				return nil, false, err
			}
			if err := s.assign(st.target, v); err != nil {
				return nil, false, err
			}
		}
	}
	return nil, false, nil
}

func (s *scope) assign(t *varNode, v Value) error {
	if t.name == "this" {
		return s.errAt(t, "cannot assign to $this")
	}
	if len(t.dims) == 0 {
		s.vars[t.name] = v
		return nil
	}
	cur, ok := s.vars[t.name]
	if !ok || cur == nil {
		cur = NewArray()
		s.vars[t.name] = cur
	}
	arr, ok := cur.(*Array)
	if !ok {
		return s.errAt(t, "cannot use $%s (%s) as an array", t.name, TypeName(cur))
	}
	for i, d := range t.dims {
		last := i == len(t.dims)-1
		var k Key
		if d == nil {
			if !last {
				// $a[]['x'] = v: append a new array and go into it.
				next := NewArray()
				arr.Append(next)
				arr = next
				continue
			}
			arr.Append(v)
			return nil
		}
		kv, err := s.eval(d)
		if err != nil {
			return err
		}
		if k, err = s.toKey(d, kv); err != nil {
			return err
		}
		if last {
			arr.Set(k, v)
			return nil
		}
		sub, ok := arr.Get(k)
		if !ok || sub == nil {
			next := NewArray()
			arr.Set(k, next)
			arr = next
			continue
		}
		if arr, ok = sub.(*Array); !ok {
			return s.errAt(d, "cannot use a %s value as an array", TypeName(sub))
		}
	}
	return nil
}

// toKey is the PHP array key cast. PHP 8.4 casts floats with a deprecation
// when the value has a fraction; this parser rejects that case.
func (s *scope) toKey(n node, v Value) (Key, error) {
	switch x := v.(type) {
	case string:
		return NormalizeKey(x), nil
	case int64:
		return IntKey(x), nil
	case bool:
		if x {
			return IntKey(1), nil
		}
		return IntKey(0), nil
	case nil:
		return StrKey(""), nil
	case float64:
		if x != math.Trunc(x) || math.IsInf(x, 0) || math.IsNaN(x) {
			return Key{}, s.errAt(n, "float key %s loses precision", FormatPHPFloat(x))
		}
		return IntKey(floatToIntModular(x)), nil
	}
	return Key{}, s.errAt(n, "illegal offset type %s", TypeName(v))
}

func (s *scope) eval(n node) (Value, error) {
	switch x := n.(type) {
	case *litNode:
		return x.v, nil
	case *arrayNode:
		out := NewArray()
		for _, it := range x.items {
			if it.skip {
				continue
			}
			v, err := s.eval(it.val)
			if err != nil {
				return nil, err
			}
			if it.key == nil {
				out.Append(v)
				continue
			}
			kv, err := s.eval(it.key)
			if err != nil {
				return nil, err
			}
			k, err := s.toKey(it.key, kv)
			if err != nil {
				return nil, err
			}
			out.Set(k, v)
		}
		return out, nil
	case *varNode:
		v, ok, err := s.lookup(x)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, s.errAt(x, "undefined variable or key in $%s", x.name)
		}
		return v, nil
	case *constNode:
		return s.constant(x)
	case *classConstNode:
		return s.classConst(x)
	case *propNode:
		obj, err := s.eval(x.obj)
		if err != nil {
			return nil, err
		}
		ec, ok := obj.(enumCase)
		if !ok {
			return nil, s.errAt(x, "->%s on a %s value", x.prop, TypeName(obj))
		}
		switch x.prop {
		case "value":
			return ec.value, nil
		case "name":
			return ec.name, nil
		}
		return nil, s.errAt(x, "enum case %s::%s has no property %s", ec.class, ec.name, x.prop)
	case *callNode:
		return s.call(x)
	case *unaryNode:
		v, err := s.eval(x.x)
		if err != nil {
			return nil, err
		}
		if x.op == "-" {
			return s.arith(x, "*", int64(-1), v)
		}
		return s.arith(x, "*", int64(1), v)
	case *binNode:
		l, err := s.eval(x.l)
		if err != nil {
			return nil, err
		}
		r, err := s.eval(x.r)
		if err != nil {
			return nil, err
		}
		if x.op == "." {
			ls, err := s.str(x.l, l)
			if err != nil {
				return nil, err
			}
			rs, err := s.str(x.r, r)
			if err != nil {
				return nil, err
			}
			return ls + rs, nil
		}
		return s.arith(x, x.op, l, r)
	case *ternaryNode:
		c, err := s.eval(x.c)
		if err != nil {
			return nil, err
		}
		if Truthy(c) {
			if x.a == nil {
				return c, nil
			}
			return s.eval(x.a)
		}
		return s.eval(x.b)
	case *coalesceNode:
		var l Value
		if v, isVar := x.l.(*varNode); isVar {
			got, ok, err := s.lookup(v)
			if err != nil {
				return nil, err
			}
			if ok {
				l = got
			}
		} else {
			got, err := s.eval(x.l)
			if err != nil {
				return nil, err
			}
			l = got
		}
		if l != nil {
			return l, nil
		}
		return s.eval(x.r)
	case *castNode:
		v, err := s.eval(x.x)
		if err != nil {
			return nil, err
		}
		return s.cast(x, v)
	}
	return nil, s.errAt(n, "unsupported expression")
}

// lookup reads $name[dims]. ok is false when the variable or a key is
// missing (isset semantics), so "??" can use it.
func (s *scope) lookup(v *varNode) (Value, bool, error) {
	cur, ok := s.vars[v.name]
	if !ok {
		return nil, false, nil
	}
	for _, d := range v.dims {
		if d == nil {
			return nil, false, s.errAt(v, "cannot use [] for reading")
		}
		kv, err := s.eval(d)
		if err != nil {
			return nil, false, err
		}
		arr, isArr := cur.(*Array)
		if !isArr {
			return nil, false, nil
		}
		k, err := s.toKey(d, kv)
		if err != nil {
			return nil, false, err
		}
		if cur, ok = arr.Get(k); !ok {
			return nil, false, nil
		}
	}
	if a, isArr := cur.(*Array); isArr {
		return a.Clone(), true, nil // PHP arrays are values
	}
	return cur, true, nil
}

func (s *scope) str(n node, v Value) (string, error) {
	if ec, ok := v.(enumCase); ok {
		return "", s.errAt(n, "enum case %s::%s cannot be converted to string; use ->value", ec.class, ec.name)
	}
	out, err := ToPHPString(v)
	if err != nil {
		return "", s.errAt(n, "%v", err)
	}
	return out, nil
}

func (s *scope) constant(c *constNode) (Value, error) {
	name := strings.TrimPrefix(c.name, `\`)
	switch name {
	case "__DIR__":
		return filepath.Dir(s.file), nil
	case "__FILE__":
		return s.file, nil
	case "__LINE__":
		return int64(1 + strings.Count(s.src[:c.p], "\n")), nil
	case "__NAMESPACE__":
		return s.ns, nil
	case "__CLASS__":
		if s.class != nil {
			return s.class.fqcn, nil
		}
		return "", nil
	}
	switch strings.ToUpper(name) {
	case "PHP_EOL":
		return "\n", nil
	case "PHP_INT_MAX":
		return int64(math.MaxInt64), nil
	case "PHP_INT_MIN":
		return int64(math.MinInt64), nil
	case "PHP_INT_SIZE":
		return int64(8), nil
	case "DIRECTORY_SEPARATOR":
		return "/", nil
	}
	return nil, s.errAt(c, "undefined constant %s (only __DIR__, __FILE__ and a few PHP_* constants are known)", c.name)
}

// resolveClass gives the fully qualified class name, as PHP name resolution does.
func (s *scope) resolveClass(name string) string {
	if strings.HasPrefix(name, `\`) {
		return name[1:]
	}
	switch strings.ToLower(name) {
	case "self", "static":
		if s.class != nil {
			return s.class.fqcn
		}
	case "parent":
		if s.class != nil && s.class.parent != "" {
			return s.class.parent
		}
	}
	first, rest, hasRest := strings.Cut(name, `\`)
	if fq, ok := s.uses[strings.ToLower(first)]; ok {
		if hasRest {
			return fq + `\` + rest
		}
		return fq
	}
	if s.ns == "" {
		return name
	}
	return s.ns + `\` + name
}

func (s *scope) classConst(c *classConstNode) (Value, error) {
	fq := s.resolveClass(c.class)
	if strings.EqualFold(c.name, "class") {
		return fq, nil
	}
	if s.res == nil {
		return nil, s.errAt(c, "class constants are not allowed here")
	}
	v, err := s.res.constant(fq, c.name)
	if err != nil {
		return nil, s.errAt(c, "%s::%s: %v", fq, c.name, err)
	}
	return v, nil
}

func (s *scope) call(c *callNode) (Value, error) {
	args := make([]Value, len(c.args))
	for i, a := range c.args {
		v, err := s.eval(a)
		if err != nil {
			return nil, err
		}
		args[i] = v
	}
	if c.class != "" {
		if s.res == nil {
			return nil, s.errAt(c, "static calls are not allowed here")
		}
		fq := s.resolveClass(c.class)
		fn, ok := staticCalls[strings.ToLower(fq+"::"+c.fn)]
		if !ok {
			return nil, s.errAt(c, "static call %s::%s() is not in the allowlist of calls that can be read statically", fq, c.fn)
		}
		v, err := fn(s.res, args)
		if err != nil {
			return nil, s.errAt(c, "%s::%s(): %v", fq, c.fn, err)
		}
		return v, nil
	}
	name := strings.ToLower(strings.TrimPrefix(c.fn, `\`))
	if i := strings.LastIndex(name, `\`); i >= 0 {
		// A namespaced call falls back to the global function, as in PHP.
		name = name[i+1:]
	}
	switch name {
	case "getenv":
		if len(args) < 1 || len(args) > 2 {
			return nil, s.errAt(c, "getenv() needs one name")
		}
		key, ok := args[0].(string)
		if !ok {
			return nil, s.errAt(c, "getenv() name must be a string")
		}
		if v, set := s.env(key); set {
			return v, nil
		}
		return false, nil
	case "dirname":
		if len(args) < 1 || len(args) > 2 {
			return nil, s.errAt(c, "dirname() needs a path")
		}
		p, ok := args[0].(string)
		if !ok {
			return nil, s.errAt(c, "dirname() path must be a string")
		}
		levels := int64(1)
		if len(args) == 2 {
			if levels, ok = args[1].(int64); !ok || levels < 1 {
				return nil, s.errAt(c, "dirname() levels must be an int of 1 or more")
			}
		}
		for i := int64(0); i < levels; i++ {
			p = phpDirname(p)
		}
		return p, nil
	}
	return nil, s.errAt(c, "function %s() is not supported (only getenv and dirname)", c.fn)
}

// phpDirname is PHP's dirname() for "/" separated paths.
func phpDirname(p string) string {
	if p == "" {
		return ""
	}
	abs := strings.HasPrefix(p, "/")
	t := strings.TrimRight(p, "/")
	if t == "" {
		return "/"
	}
	i := strings.LastIndex(t, "/")
	if i < 0 {
		return "."
	}
	t = strings.TrimRight(t[:i], "/")
	if t == "" {
		if abs {
			return "/"
		}
		return "."
	}
	return t
}

func (s *scope) cast(n *castNode, v Value) (Value, error) {
	if _, isEnum := v.(enumCase); isEnum && n.to != "bool" && n.to != "array" {
		return nil, s.errAt(n, "cannot cast an enum case to %s", n.to)
	}
	switch n.to {
	case "int":
		return phpIntCast(v), nil
	case "float":
		return phpFloatCast(v), nil
	case "string":
		return s.str(n, v)
	case "bool":
		return Truthy(v), nil
	case "array":
		if a, ok := v.(*Array); ok {
			return a, nil
		}
		out := NewArray()
		if v != nil {
			out.Append(v)
		}
		return out, nil
	}
	return nil, s.errAt(n, "unsupported cast")
}

// phpFloatCast is the PHP (float) cast.
func phpFloatCast(v Value) float64 {
	switch x := v.(type) {
	case bool:
		if x {
			return 1
		}
	case int64:
		return float64(x)
	case float64:
		return x
	case string:
		isF, i, f, _, ok := numericPrefix(x)
		if !ok {
			return 0
		}
		if isF {
			return f
		}
		return float64(i)
	case *Array:
		if x.Len() > 0 {
			return 1
		}
	}
	return 0
}

// toNumber converts an arithmetic operand as PHP 8 does. Strings must be
// fully numeric (PHP accepts leading-numeric strings with a warning; this
// parser rejects them).
func (s *scope) toNumber(n node, v Value) (Value, error) {
	switch x := v.(type) {
	case nil:
		return int64(0), nil
	case bool:
		if x {
			return int64(1), nil
		}
		return int64(0), nil
	case int64, float64:
		return x, nil
	case string:
		isF, i, f, whole, ok := numericPrefix(x)
		if !ok || !whole {
			return nil, s.errAt(n, "non-numeric string %q in arithmetic", x)
		}
		if isF {
			return f, nil
		}
		return i, nil
	}
	return nil, s.errAt(n, "unsupported operand type %s", TypeName(v))
}

func (s *scope) arith(n node, op string, l, r Value) (Value, error) {
	if la, ok := l.(*Array); ok && op == "+" {
		ra, ok := r.(*Array)
		if !ok {
			return nil, s.errAt(n, "unsupported operand types: array + %s", TypeName(r))
		}
		out := la.Clone()
		ra.Each(func(k Key, v Value) {
			if _, exists := out.Get(k); !exists {
				out.Set(k, v)
			}
		})
		return out, nil
	}
	ln, err := s.toNumber(n, l)
	if err != nil {
		return nil, err
	}
	rn, err := s.toNumber(n, r)
	if err != nil {
		return nil, err
	}
	li, lInt := ln.(int64)
	ri, rInt := rn.(int64)
	if op == "%" {
		a, b := phpIntCast(ln), phpIntCast(rn)
		if b == 0 {
			return nil, s.errAt(n, "modulo by zero")
		}
		if b == -1 {
			return int64(0), nil
		}
		return a % b, nil
	}
	if lInt && rInt {
		switch op {
		case "+":
			sum := li + ri
			if (li >= 0) == (ri >= 0) && (sum >= 0) != (li >= 0) {
				return float64(li) + float64(ri), nil
			}
			return sum, nil
		case "-":
			d := li - ri
			if (li >= 0) != (ri >= 0) && (d >= 0) != (li >= 0) {
				return float64(li) - float64(ri), nil
			}
			return d, nil
		case "*":
			hi, lo := bits.Mul64(uint64(abs64(li)), uint64(abs64(ri)))
			neg := (li < 0) != (ri < 0)
			if hi != 0 || lo > math.MaxInt64 || li == math.MinInt64 || ri == math.MinInt64 {
				if !(neg && hi == 0 && lo == 1<<63) {
					return float64(li) * float64(ri), nil
				}
				return int64(math.MinInt64), nil
			}
			if neg {
				return -int64(lo), nil
			}
			return int64(lo), nil
		case "/":
			if ri == 0 {
				return nil, s.errAt(n, "division by zero")
			}
			if li%ri == 0 && !(li == math.MinInt64 && ri == -1) {
				return li / ri, nil
			}
			return float64(li) / float64(ri), nil
		}
	}
	lf, rf := phpFloatCast(ln), phpFloatCast(rn)
	switch op {
	case "+":
		return lf + rf, nil
	case "-":
		return lf - rf, nil
	case "*":
		return lf * rf, nil
	case "/":
		if rf == 0 {
			return nil, s.errAt(n, "division by zero")
		}
		return lf / rf, nil
	}
	return nil, s.errAt(n, "unsupported operator %s", op)
}

func abs64(i int64) int64 {
	if i < 0 {
		return -i
	}
	return i
}

// checkPlain returns an error if v holds a value that PHP would not store
// as plain data (an enum case without ->value).
func checkPlain(v Value) error {
	switch x := v.(type) {
	case enumCase:
		return fmt.Errorf("enum case %s::%s needs ->value", x.class, x.name)
	case *Array:
		var err error
		x.Each(func(k Key, e Value) {
			if err == nil {
				if e2 := checkPlain(e); e2 != nil {
					err = fmt.Errorf("[%s]: %w", k, e2)
				}
			}
		})
		return err
	}
	return nil
}

// staticCalls is the allowlist of static calls that a bundle config may
// use in its parameters. Each one copies the PHP method without running PHP.
var staticCalls = map[string]func(r *classResolver, args []Value) (Value, error){
	`mautic\formbundle\helper\blockedfreeemailprovidershelper::load`: blockedFreeEmailProviders,
}

// blockedFreeEmailProviders copies BlockedFreeEmailProvidersHelper::load():
// the JSON list with each entry in lower case, or [] if the file is not a JSON array.
func blockedFreeEmailProviders(r *classResolver, args []Value) (Value, error) {
	if len(args) != 0 {
		return nil, errors.New("takes no arguments")
	}
	file, err := r.classFile(`Mautic\FormBundle\Helper\BlockedFreeEmailProvidersHelper`)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "Assets", "json", "blocked_free_email_providers.json"))
	if err != nil {
		return NewArray(), nil
	}
	v, err := JSONDecode(string(data))
	arr, ok := v.(*Array)
	if err != nil || !ok {
		return NewArray(), nil
	}
	out := NewArray()
	var convErr error
	arr.Each(func(k Key, e Value) {
		str, err := ToPHPString(e)
		if err != nil && convErr == nil {
			convErr = err
		}
		out.Set(k, asciiLower(str))
	})
	return out, convErr
}

// asciiLower is PHP 8.2+ strtolower, which changes only ASCII letters.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
