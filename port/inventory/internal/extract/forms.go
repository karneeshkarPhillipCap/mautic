package extract

import (
	"sort"
	"strings"

	"mauticinventory/internal/php"
	"mauticinventory/internal/repo"
)

type FormField struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Options any    `json:"options,omitempty"`
	// Receiver is the variable the field is added on: builder, form (inside an event listener), or another builder.
	Receiver   string `json:"receiver"`
	Method     string `json:"method"`
	InListener bool   `json:"in_listener,omitempty"`
	Line       int    `json:"line"`
}

type FormListener struct {
	Event    string `json:"event"`
	Handler  string `json:"handler"` // closure, Class::method, or a subscriber class
	Priority any    `json:"priority,omitempty"`
	Line     int    `json:"line"`
}

type FormType struct {
	Class        string         `json:"class"`
	Parent       string         `json:"parent_type,omitempty"`
	Extends      string         `json:"extends,omitempty"`
	BlockPrefix  string         `json:"block_prefix"`
	DataClass    any            `json:"data_class,omitempty"`
	Defaults     any            `json:"default_options,omitempty"`
	Required     any            `json:"required_options,omitempty"`
	Fields       []FormField    `json:"fields"`
	Listeners    []FormListener `json:"listeners,omitempty"`
	Subscribers  []string       `json:"subscribers,omitempty"`
	Transformers []string       `json:"transformers,omitempty"`
	Extension    bool           `json:"type_extension,omitempty"`
	ExtendedType []string       `json:"extended_types,omitempty"`
	Abstract     bool           `json:"abstract,omitempty"`
	Bundle       string         `json:"bundle"`
	Source       Source         `json:"source"`
}

const (
	abstractType          = "Symfony\\Component\\Form\\AbstractType"
	abstractTypeExtension = "Symfony\\Component\\Form\\AbstractTypeExtension"
	formTypeInterface     = "Symfony\\Component\\Form\\FormTypeInterface"
)

// symfonyBlockPrefix copies StringUtil::fqcnToBlockPrefix: short name without "Type", in snake case.
func symfonyBlockPrefix(fqcn string) string {
	n := shortName(fqcn)
	n = strings.TrimSuffix(n, "Type")
	var b strings.Builder
	for i, ch := range n {
		if ch >= 'A' && ch <= 'Z' {
			if i > 0 {
				prev := n[i-1]
				nextLower := i+1 < len(n) && n[i+1] >= 'a' && n[i+1] <= 'z'
				if prev >= 'a' && prev <= 'z' || prev >= '0' && prev <= '9' || (prev >= 'A' && prev <= 'Z' && nextLower) {
					b.WriteByte('_')
				}
			}
			b.WriteRune(ch + 32)
		} else {
			b.WriteRune(ch)
		}
	}
	return b.String()
}

func Forms(r *repo.Repo) *Result {
	res := &Result{Kind: "forms"}
	var items []FormType
	fieldTypes := map[string]int{}
	evCount := map[string]int{}
	for _, c := range prodClasses(r) {
		if c.Kind != "class" {
			continue
		}
		isType := r.IsSubclass(c, abstractType)
		isExt := r.IsSubclass(c, abstractTypeExtension)
		if !isType && !isExt {
			for _, i := range c.Implements {
				if i == formTypeInterface {
					isType = true
				}
			}
		}
		if !isType && !isExt {
			continue
		}
		ctx := repo.Ctx{File: c.File, Class: c}
		ft := FormType{Class: c.FQCN, Extends: c.Parent(), Extension: isExt, Abstract: c.Abstract, Bundle: bundleOf(r, c.File.Path), Source: classSource(c)}
		ft.BlockPrefix = symfonyBlockPrefix(c.FQCN)
		returnOf := func(name string) (repo.Value, bool) {
			m := c.Method(name)
			if m == nil {
				return nil, false
			}
			p := php.NewParser(c.File, c)
			for i := m.BodyStart; i < m.BodyEnd; i++ {
				if c.File.Toks[i].Is(php.Ident, "return") {
					e, _ := p.ParseExprAt(i + 1)
					return r.Eval(e, ctx), true
				}
			}
			return nil, false
		}
		if v, ok := returnOf("getBlockPrefix"); ok {
			ft.BlockPrefix = repo.StrOr(v)
		}
		if v, ok := returnOf("getParent"); ok {
			ft.Parent = repo.StrOr(v)
		}
		if isExt {
			if v, ok := returnOf("getExtendedTypes"); ok {
				ft.ExtendedType = repo.Strings(v)
			}
		}
		// The class and the traits it uses (form traits add fields with $builder->add too).
		for _, owner := range append([]*php.Class{c}, r.TraitsDeep(c)...) {
			p := php.NewParser(owner.File, c)
			toks := owner.File.Toks
			via := ""
			if owner != c {
				via = shortName(owner.FQCN) + "::"
			}
			for mi := range owner.Methods {
				m := &owner.Methods[mi]
				if m.Static && m.Name != "getExtendedTypes" {
					continue
				}
				// closures inside the method: track the token ranges of addEventListener handlers
				var listenerRanges [][2]int
				for i := m.BodyStart; i < m.BodyEnd-1; i++ {
					t := toks[i]
					if t.Kind != php.Ident || !toks[i+1].Is(php.Punct, "(") || !toks[i-1].Is(php.Punct, "->") {
						continue
					}
					recv := ""
					if toks[i-2].Kind == php.Variable {
						recv = toks[i-2].Text[1:]
					} else if toks[i-2].Kind == php.Ident {
						recv = toks[i-2].Text
					} else if toks[i-2].Is(php.Punct, ")") {
						recv = "(expr)"
					}
					switch t.Text {
					case "add":
						args, _, _ := p.ParseArgsAt(i + 1)
						if len(args) == 0 {
							continue
						}
						first := args[0].Val
						optsE := php.FindArg(args, "options", 2)
						typeE := php.FindArg(args, "type", 1)
						if call := createCall(first); call != nil {
							first = php.FindArg(call.Args, "name", 0)
							typeE = php.FindArg(call.Args, "type", 1)
							optsE = php.FindArg(call.Args, "options", 2)
						}
						f := FormField{Receiver: recv, Method: via + m.Name, Line: t.Line}
						f.Name = repo.StrOr(r.Eval(first, ctx))
						f.Type = "(guessed)"
						if typeE != nil {
							v := r.Eval(typeE, ctx)
							if v == nil {
								f.Type = "(guessed)"
							} else {
								f.Type = repo.StrOr(v)
							}
						}
						if optsE != nil {
							f.Options = r.Eval(optsE, ctx)
						}
						for _, lr := range listenerRanges {
							if i > lr[0] && i < lr[1] {
								f.InListener = true
							}
						}
						fieldTypes[f.Type]++
						ft.Fields = append(ft.Fields, f)
					case "addEventListener":
						args, _, end := p.ParseArgsAt(i + 1)
						listenerRanges = append(listenerRanges, [2]int{i, end})
						if len(args) < 2 {
							continue
						}
						l := FormListener{Line: t.Line}
						l.Event = repo.StrOr(r.Eval(args[0].Val, ctx))
						l.Handler = describeCallable(r, c, args[1].Val, ctx)
						if strings.HasPrefix(l.Handler, "closure:") {
							l.Handler = "closure"
						}
						if len(args) > 2 {
							l.Priority = r.Eval(args[2].Val, ctx)
						}
						evCount[l.Event]++
						ft.Listeners = append(ft.Listeners, l)
					case "addEventSubscriber":
						args, _, _ := p.ParseArgsAt(i + 1)
						if len(args) == 0 {
							continue
						}
						s := strings.Join(strings.Fields(args[0].Val.Source()), " ")
						if n, ok := args[0].Val.(*php.New); ok && n.Class != "" {
							s = n.Class
						}
						ft.Subscribers = append(ft.Subscribers, s)
					case "addModelTransformer", "addViewTransformer":
						args, _, _ := p.ParseArgsAt(i + 1)
						if len(args) > 0 {
							s := strings.Join(strings.Fields(args[0].Val.Source()), " ")
							if n, ok := args[0].Val.(*php.New); ok && n.Class != "" {
								s = n.Class
							}
							ft.Transformers = append(ft.Transformers, t.Text[3:4]+":"+s)
						}
					case "setDefaults", "setRequired":
						if recv != "resolver" {
							continue
						}
						args, _, _ := p.ParseArgsAt(i + 1)
						if len(args) == 0 {
							continue
						}
						v := r.Eval(args[0].Val, ctx)
						if t.Text == "setRequired" {
							ft.Required = v
							continue
						}
						if a, ok := v.(*repo.Array); ok {
							if dc, ok := a.Get("data_class"); ok {
								ft.DataClass = dc
							}
							if ft.Defaults == nil {
								ft.Defaults = a
							} else if prev, ok := ft.Defaults.(*repo.Array); ok {
								for k, key := range a.Keys {
									prev.Set(key, a.Vals[k])
								}
							}
						}
					}
				}
			}
		}
		// Event subscribers give the events of the subscriber class.
		for _, s := range ft.Subscribers {
			if sc := r.Class(s); sc != nil {
				if m := sc.Method("getSubscribedEvents"); m != nil {
					sp := php.NewParser(sc.File, sc)
					for i := m.BodyStart; i < m.BodyEnd; i++ {
						if sc.File.Toks[i].Is(php.Ident, "return") {
							e, _ := sp.ParseExprAt(i + 1)
							if a, ok := r.Eval(e, repo.Ctx{File: sc.File, Class: sc}).(*repo.Array); ok {
								for k, key := range a.Keys {
									ft.Listeners = append(ft.Listeners, FormListener{Event: repo.KeyString(key), Handler: sc.FQCN + "::" + repo.StrOr(firstOf(a.Vals[k]))})
									evCount[repo.KeyString(key)]++
								}
							}
							break
						}
					}
				}
			}
		}
		if ft.Fields == nil {
			ft.Fields = []FormField{}
		}
		items = append(items, ft)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Class < items[j].Class })
	// Which form types are used by other form types.
	usedBy := map[string]int{}
	for _, it := range items {
		for _, f := range it.Fields {
			usedBy[f.Type]++
		}
	}
	res.Items = items
	res.Count = len(items)
	res.PerBundle = countBy(items, func(f FormType) string { return f.Bundle })
	nf := 0
	for _, it := range items {
		nf += len(it.Fields)
	}
	res.Extra = map[string]any{"fields_total": nf, "field_types": fieldTypes, "listener_events": evCount}
	res.Gaps = append(res.Gaps,
		Gap{"forms", Source{File: "app/bundles"}, "fields added in a loop or with a computed name show the name expression; fields that a helper class or a form event subscriber adds are not attributed to the form"},
		Gap{"forms", Source{File: "app/bundles"}, "$builder->add calls outside form types are not listed here: AbstractPermissions::buildForm (see permissions.json) and the integration appendToForm methods"},
		Gap{"forms", Source{File: "app/bundles"}, "options that hold run-time values (translator calls, closures, variables) are kept as expression text"},
	)
	return res
}

func firstOf(v repo.Value) repo.Value {
	if a, ok := v.(*repo.Array); ok && a.Len() > 0 {
		return firstOf(a.Vals[0])
	}
	return v
}

// createCall finds $builder->create(...) at the base of a method chain such as create(...)->addViewTransformer(...).
func createCall(e php.Expr) *php.Call {
	for {
		c, ok := e.(*php.Call)
		if !ok || c.Obj == nil {
			return nil
		}
		if c.Method == "create" {
			return c
		}
		e = c.Obj
	}
}
