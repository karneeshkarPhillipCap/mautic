package repo

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"mauticinventory/internal/php"
)

// Value is the evaluated form of a PHP expression:
// nil, bool, int64, float64, string, *Array, or Expr (not evaluable).
type Value any

// Array is an ordered PHP array.
type Array struct {
	Keys   []Value // string or int64
	Vals   []Value
	nextIx int64
}

func (a *Array) Set(k, v Value) {
	if k == nil {
		k = a.nextIx
	}
	if s, ok := k.(string); ok {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && strconv.FormatInt(n, 10) == s {
			k = n
		}
	}
	if n, ok := k.(int64); ok && n >= a.nextIx {
		a.nextIx = n + 1
	}
	for i, ek := range a.Keys {
		if ek == k {
			a.Vals[i] = v
			return
		}
	}
	a.Keys = append(a.Keys, k)
	a.Vals = append(a.Vals, v)
}

func (a *Array) Get(k string) (Value, bool) {
	if a == nil {
		return nil, false
	}
	for i, ek := range a.Keys {
		if KeyString(ek) == k {
			return a.Vals[i], true
		}
	}
	return nil, false
}

func (a *Array) Len() int {
	if a == nil {
		return 0
	}
	return len(a.Keys)
}

// IsList reports whether the keys are 0..n-1.
func (a *Array) IsList() bool {
	for i, k := range a.Keys {
		if n, ok := k.(int64); !ok || n != int64(i) {
			return false
		}
	}
	return true
}

func KeyString(k Value) string {
	switch v := k.(type) {
	case string:
		return v
	case int64:
		return strconv.FormatInt(v, 10)
	}
	return fmt.Sprint(k)
}

// Expr is a value the evaluator cannot reduce. Src is the PHP source text.
type Expr struct {
	Src string `json:"expr"`
}

// MarshalJSON keeps key order and writes lists as JSON arrays.
func (a *Array) MarshalJSON() ([]byte, error) {
	if a.Len() == 0 || a.IsList() {
		return json.Marshal(a.Vals)
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range a.Keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(KeyString(k))
		b.Write(kb)
		b.WriteByte(':')
		vb, err := json.Marshal(a.Vals[i])
		if err != nil {
			return nil, err
		}
		b.Write(vb)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

// Vendor constants that Mautic code reads. vendor/ may be missing, so these
// values are copied by hand from the locked package versions.
var vendorConsts = map[string]Value{
	`Doctrine\DBAL\Types\Types::ARRAY`:              "array",
	`Doctrine\DBAL\Types\Types::ASCII_STRING`:       "ascii_string",
	`Doctrine\DBAL\Types\Types::BIGINT`:             "bigint",
	`Doctrine\DBAL\Types\Types::BINARY`:             "binary",
	`Doctrine\DBAL\Types\Types::BLOB`:               "blob",
	`Doctrine\DBAL\Types\Types::BOOLEAN`:            "boolean",
	`Doctrine\DBAL\Types\Types::DATE_MUTABLE`:       "date",
	`Doctrine\DBAL\Types\Types::DATE_IMMUTABLE`:     "date_immutable",
	`Doctrine\DBAL\Types\Types::DATEINTERVAL`:       "dateinterval",
	`Doctrine\DBAL\Types\Types::DATETIME_MUTABLE`:   "datetime",
	`Doctrine\DBAL\Types\Types::DATETIME_IMMUTABLE`: "datetime_immutable",
	`Doctrine\DBAL\Types\Types::DATETIMETZ_MUTABLE`: "datetimetz",
	`Doctrine\DBAL\Types\Types::DECIMAL`:            "decimal",
	`Doctrine\DBAL\Types\Types::FLOAT`:              "float",
	`Doctrine\DBAL\Types\Types::GUID`:               "guid",
	`Doctrine\DBAL\Types\Types::INTEGER`:            "integer",
	`Doctrine\DBAL\Types\Types::JSON`:               "json",
	`Doctrine\DBAL\Types\Types::SIMPLE_ARRAY`:       "simple_array",
	`Doctrine\DBAL\Types\Types::SMALLINT`:           "smallint",
	`Doctrine\DBAL\Types\Types::STRING`:             "string",
	`Doctrine\DBAL\Types\Types::TEXT`:               "text",
	`Doctrine\DBAL\Types\Types::TIME_MUTABLE`:       "time",
	`Doctrine\DBAL\Types\Types::TIME_IMMUTABLE`:     "time_immutable",

	`Doctrine\DBAL\Query\Expression\CompositeExpression::TYPE_AND`: "AND",
	`Doctrine\DBAL\Query\Expression\CompositeExpression::TYPE_OR`:  "OR",

	`Doctrine\ORM\Events::loadClassMetadata`:                 "loadClassMetadata",
	`Doctrine\ORM\Events::prePersist`:                        "prePersist",
	`Doctrine\ORM\Events::postPersist`:                       "postPersist",
	`Doctrine\ORM\Events::preUpdate`:                         "preUpdate",
	`Doctrine\ORM\Events::postUpdate`:                        "postUpdate",
	`Doctrine\ORM\Events::preRemove`:                         "preRemove",
	`Doctrine\ORM\Events::postRemove`:                        "postRemove",
	`Doctrine\ORM\Events::postLoad`:                          "postLoad",
	`Doctrine\ORM\Events::onFlush`:                           "onFlush",
	`Doctrine\ORM\Events::postFlush`:                         "postFlush",
	`Doctrine\ORM\Events::onClear`:                           "onClear",
	`Doctrine\ORM\Tools\ToolEvents::postGenerateSchema`:      "postGenerateSchema",
	`Doctrine\ORM\Tools\ToolEvents::postGenerateSchemaTable`: "postGenerateSchemaTable",

	`Symfony\Component\HttpKernel\KernelEvents::REQUEST`:                "kernel.request",
	`Symfony\Component\HttpKernel\KernelEvents::EXCEPTION`:              "kernel.exception",
	`Symfony\Component\HttpKernel\KernelEvents::CONTROLLER`:             "kernel.controller",
	`Symfony\Component\HttpKernel\KernelEvents::CONTROLLER_ARGUMENTS`:   "kernel.controller_arguments",
	`Symfony\Component\HttpKernel\KernelEvents::VIEW`:                   "kernel.view",
	`Symfony\Component\HttpKernel\KernelEvents::RESPONSE`:               "kernel.response",
	`Symfony\Component\HttpKernel\KernelEvents::FINISH_REQUEST`:         "kernel.finish_request",
	`Symfony\Component\HttpKernel\KernelEvents::TERMINATE`:              "kernel.terminate",
	`Symfony\Component\Console\ConsoleEvents::COMMAND`:                  "console.command",
	`Symfony\Component\Console\ConsoleEvents::TERMINATE`:                "console.terminate",
	`Symfony\Component\Console\ConsoleEvents::ERROR`:                    "console.error",
	`Symfony\Component\Console\ConsoleEvents::SIGNAL`:                   "console.signal",
	`Symfony\Component\Security\Http\SecurityEvents::INTERACTIVE_LOGIN`: "security.interactive_login",
	`Symfony\Component\Security\Http\SecurityEvents::SWITCH_USER`:       "security.switch_user",

	`Symfony\Component\Form\FormEvents::PRE_SUBMIT`:    "form.pre_submit",
	`Symfony\Component\Form\FormEvents::SUBMIT`:        "form.submit",
	`Symfony\Component\Form\FormEvents::POST_SUBMIT`:   "form.post_submit",
	`Symfony\Component\Form\FormEvents::PRE_SET_DATA`:  "form.pre_set_data",
	`Symfony\Component\Form\FormEvents::POST_SET_DATA`: "form.post_set_data",

	`Oneup\UploaderBundle\UploadEvents::POST_UPLOAD`:                     "oneup_uploader.post_upload",
	`Oneup\UploaderBundle\UploadEvents::VALIDATION`:                      "oneup_uploader.validation",
	`FOS\OAuthServerBundle\Event\OAuthEvent::PRE_AUTHORIZATION_PROCESS`:  "fos_oauth_server.pre_authorization_process",
	`FOS\OAuthServerBundle\Event\OAuthEvent::POST_AUTHORIZATION_PROCESS`: "fos_oauth_server.post_authorization_process",

	`JMS\Serializer\EventDispatcher\Events::PRE_SERIALIZE`:    "serializer.pre_serialize",
	`JMS\Serializer\EventDispatcher\Events::POST_SERIALIZE`:   "serializer.post_serialize",
	`JMS\Serializer\EventDispatcher\Events::PRE_DESERIALIZE`:  "serializer.pre_deserialize",
	`JMS\Serializer\EventDispatcher\Events::POST_DESERIALIZE`: "serializer.post_deserialize",

	`Symfony\Component\Console\Input\InputOption::VALUE_NONE`:      int64(1),
	`Symfony\Component\Console\Input\InputOption::VALUE_REQUIRED`:  int64(2),
	`Symfony\Component\Console\Input\InputOption::VALUE_OPTIONAL`:  int64(4),
	`Symfony\Component\Console\Input\InputOption::VALUE_IS_ARRAY`:  int64(8),
	`Symfony\Component\Console\Input\InputOption::VALUE_NEGATABLE`: int64(16),
	`Symfony\Component\Console\Input\InputArgument::REQUIRED`:      int64(1),
	`Symfony\Component\Console\Input\InputArgument::OPTIONAL`:      int64(2),
	`Symfony\Component\Console\Input\InputArgument::IS_ARRAY`:      int64(4),

	`Doctrine\Common\Collections\Order::Ascending`:  &EnumCase{"Doctrine\\Common\\Collections\\Order", "Ascending", "ASC"},
	`Doctrine\Common\Collections\Order::Descending`: &EnumCase{"Doctrine\\Common\\Collections\\Order", "Descending", "DESC"},

	`Symfony\Component\HttpFoundation\Request::METHOD_GET`:    "GET",
	`Symfony\Component\HttpFoundation\Request::METHOD_POST`:   "POST",
	`Symfony\Component\HttpFoundation\Request::METHOD_PUT`:    "PUT",
	`Symfony\Component\HttpFoundation\Request::METHOD_PATCH`:  "PATCH",
	`Symfony\Component\HttpFoundation\Request::METHOD_DELETE`: "DELETE",
	`Symfony\Component\HttpFoundation\Request::METHOD_HEAD`:   "HEAD",
}

// EnumCase is an enum case value.
type EnumCase struct {
	Enum, Case string
	Backing    Value
}

func (e *EnumCase) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{"enum": e.Enum + "::" + e.Case, "value": e.Backing})
}

// Ctx is the scope of an evaluation.
type Ctx struct {
	File  *php.File
	Class *php.Class // for self:: and static::
}

// ClassConst evaluates CLASS::NAME. ok is false when it is unknown.
func (r *Repo) ClassConst(class, name string) (Value, bool) {
	class = strings.TrimPrefix(class, "\\")
	key := strings.ToLower(class) + "::" + name
	if v, ok := r.constCache[key]; ok {
		return v, true
	}
	if v, ok := vendorConsts[class+"::"+name]; ok {
		return v, true
	}
	if r.constBusy[key] {
		return nil, false
	}
	r.constBusy[key] = true
	defer delete(r.constBusy, key)
	seen := map[string]bool{}
	var look func(c *php.Class) (Value, bool)
	look = func(c *php.Class) (Value, bool) {
		if c == nil || seen[c.FQCN] {
			return nil, false
		}
		seen[c.FQCN] = true
		for _, k := range c.Consts {
			if k.Name != name {
				continue
			}
			if k.Case {
				var back Value
				if k.Expr != nil {
					back = r.Eval(k.Expr, Ctx{File: c.File, Class: c})
				}
				return &EnumCase{c.FQCN, k.Name, back}, true
			}
			v := r.Eval(k.Expr, Ctx{File: c.File, Class: c})
			if _, isExpr := v.(Expr); isExpr {
				return v, false
			}
			return v, true
		}
		if v, ok := look(r.Class(c.Parent())); ok {
			return v, true
		}
		for _, i := range append(append([]string{}, c.Implements...), c.Extends...) {
			if v, ok := look(r.Class(i)); ok {
				return v, true
			}
		}
		return nil, false
	}
	v, ok := look(r.Class(class))
	if ok {
		r.constCache[key] = v
	}
	return v, ok
}

// Eval reduces an expression to a Value. Unknown parts become Expr.
func (r *Repo) Eval(e php.Expr, ctx Ctx) Value {
	if e == nil {
		return nil
	}
	raw := Expr{Src: e.Source()}
	switch x := e.(type) {
	case *php.Lit:
		if x.Interp {
			return raw
		}
		return x.Val
	case *php.ArrayLit:
		a := &Array{}
		for _, it := range x.Items {
			if it.Spread {
				if sub, ok := r.Eval(it.Val, ctx).(*Array); ok {
					for i, k := range sub.Keys {
						if _, isInt := k.(int64); isInt {
							a.Set(nil, sub.Vals[i])
						} else {
							a.Set(k, sub.Vals[i])
						}
					}
					continue
				}
				a.Set(nil, raw)
				continue
			}
			var k Value
			if it.Key != nil {
				k = r.Eval(it.Key, ctx)
				switch kv := k.(type) {
				case string, int64:
				case bool:
					if kv {
						k = int64(1)
					} else {
						k = int64(0)
					}
				case nil:
					k = ""
				case *EnumCase:
					k = Expr{Src: it.Key.Source()}
				default:
					k = it.Key.Source()
				}
				if ex, ok := k.(Expr); ok {
					k = ex.Src
				}
			}
			a.Set(k, r.Eval(it.Val, ctx))
		}
		return a
	case *php.ClassConst:
		cls := r.ctxClass(x.Class, ctx)
		if x.ClassExpr != nil {
			return raw
		}
		if x.Name == "class" {
			return cls
		}
		if v, ok := r.ClassConst(cls, x.Name); ok {
			return v
		}
		return raw
	case *php.Prop:
		if x.Name == "value" {
			if ec, ok := r.Eval(x.Obj, ctx).(*EnumCase); ok && ec.Backing != nil {
				return ec.Backing
			}
		}
		if x.Name == "name" {
			if ec, ok := r.Eval(x.Obj, ctx).(*EnumCase); ok {
				return ec.Case
			}
		}
		return raw
	case *php.Name:
		switch x.Resolved {
		case "PHP_INT_MAX":
			return int64(9223372036854775807)
		case "PHP_EOL":
			return "\n"
		case "DIRECTORY_SEPARATOR":
			return "/"
		}
		return raw
	case *php.Binary:
		l, rr := r.Eval(x.L, ctx), r.Eval(x.R, ctx)
		switch x.Op {
		case ".":
			ls, ok1 := scalarString(l)
			rs, ok2 := scalarString(rr)
			if ok1 && ok2 {
				return ls + rs
			}
		case "|", "+", "*", "-", "&":
			li, ok1 := l.(int64)
			ri, ok2 := rr.(int64)
			if ok1 && ok2 {
				switch x.Op {
				case "|":
					return li | ri
				case "+":
					return li + ri
				case "*":
					return li * ri
				case "-":
					return li - ri
				case "&":
					return li & ri
				}
			}
			if la, ok := l.(*Array); ok && x.Op == "+" {
				if ra, ok := rr.(*Array); ok {
					out := &Array{}
					for i, k := range la.Keys {
						out.Set(k, la.Vals[i])
					}
					for i, k := range ra.Keys {
						if _, has := out.Get(KeyString(k)); !has {
							out.Set(k, ra.Vals[i])
						}
					}
					return out
				}
			}
		}
		return raw
	case *php.Unary:
		if x.Op == "-" {
			switch v := r.Eval(x.X, ctx).(type) {
			case int64:
				return -v
			case float64:
				return -v
			}
		}
		if x.Op == "!" {
			if b, ok := r.Eval(x.X, ctx).(bool); ok {
				return !b
			}
		}
		return raw
	case *php.Cast:
		v := r.Eval(x.X, ctx)
		if x.Type == "array" {
			if a, ok := v.(*Array); ok {
				return a
			}
			if _, isExpr := v.(Expr); !isExpr {
				a := &Array{}
				a.Set(nil, v)
				return a
			}
		}
		if x.Type == "int" {
			if s, ok := v.(string); ok {
				n, _ := strconv.ParseInt(s, 10, 64)
				return n
			}
		}
		return raw
	case *php.Call:
		// sprintf of literals is common in config
		if x.Func == "sprintf" && len(x.Args) > 0 {
			args := make([]any, 0, len(x.Args)-1)
			f, ok := r.Eval(x.Args[0].Val, ctx).(string)
			for _, a := range x.Args[1:] {
				v := r.Eval(a.Val, ctx)
				if _, isExpr := v.(Expr); isExpr {
					ok = false
				}
				args = append(args, v)
			}
			if ok {
				return fmt.Sprintf(strings.ReplaceAll(f, "%s", "%v"), args...)
			}
		}
		return raw
	}
	return raw
}

func (r *Repo) ctxClass(cls string, ctx Ctx) string {
	switch strings.ToLower(cls) {
	case "self", "static":
		if ctx.Class != nil {
			return ctx.Class.FQCN
		}
	case "parent":
		if ctx.Class != nil {
			return ctx.Class.Parent()
		}
	}
	return cls
}

func scalarString(v Value) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case int64:
		return strconv.FormatInt(x, 10), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case bool:
		if x {
			return "1", true
		}
		return "", true
	case nil:
		return "", true
	}
	return "", false
}

// Str returns v as a string when it is a scalar string.
func Str(v Value) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

// StrOr returns v as a string, or the PHP source of an unknown expression.
func StrOr(v Value) string {
	switch x := v.(type) {
	case string:
		return x
	case Expr:
		return x.Src
	case nil:
		return ""
	}
	s, ok := scalarString(v)
	if ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Strings returns a list of strings from a string or an array of strings.
func Strings(v Value) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case *Array:
		var out []string
		for _, e := range x.Vals {
			out = append(out, StrOr(e))
		}
		return out
	case Expr:
		return []string{x.Src}
	}
	return nil
}

// ArgVal evaluates a named or positional argument.
func (r *Repo) ArgVal(args []php.Arg, name string, pos int, ctx Ctx) (Value, bool) {
	e := php.FindArg(args, name, pos)
	if e == nil {
		return nil, false
	}
	return r.Eval(e, ctx), true
}
