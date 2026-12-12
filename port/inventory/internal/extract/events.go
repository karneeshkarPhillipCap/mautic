package extract

import (
	"regexp"
	"sort"
	"strings"

	"mauticinventory/internal/php"
	"mauticinventory/internal/repo"
)

type Listener struct {
	Class    string `json:"class"`
	Method   string `json:"method"`
	Priority int64  `json:"priority"`
	// Via is how the listener is registered: as_event_listener, as_doctrine_listener, subscriber, jms_subscriber, config_tag.
	Via    string `json:"via"`
	Bundle string `json:"bundle"`
	Source Source `json:"source"`
}

type Dispatch struct {
	Class  string `json:"class"`
	Method string `json:"method"`
	Source Source `json:"source"`
}

type EventItem struct {
	Name string `json:"name"`
	// Kind: constant (declared in a *Events class), event_class (the event object class FQCN is the name),
	// vendor (Symfony, Doctrine, JMS, FOS, Oneup) or string (a literal name).
	Kind       string     `json:"kind"`
	Constant   string     `json:"constant,omitempty"`
	EventClass string     `json:"event_class,omitempty"` // from the "receives a X" doc comment, or the class itself
	Doc        string     `json:"doc,omitempty"`
	Dispatcher string     `json:"dispatcher,omitempty"` // symfony (default), doctrine or jms
	Listeners  []Listener `json:"listeners"`
	Dispatches []Dispatch `json:"dispatched_at"`
	Bundle     string     `json:"bundle"`
	Source     *Source    `json:"source,omitempty"`
}

var receivesRe = regexp.MustCompile(`(?i)receives?\s+an?\s+(?:instance\s+of\s+)?\\?([A-Z][\w\\]+)`)

func docBefore(f *php.File, line int, after int) string {
	best := ""
	for _, c := range f.Comments {
		if c.Doc && c.Line < line && c.Line > after {
			best = c.Text
		}
	}
	return best
}

func cleanDoc(s string) string {
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		l = strings.TrimPrefix(l, "/**")
		l = strings.TrimSuffix(l, "*/")
		l = strings.TrimSpace(strings.TrimPrefix(l, "*"))
		if l != "" && !strings.HasPrefix(l, "@") {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, " ")
}

// symfonyMethodName copies Symfony's default listener method: "on" + camelized event name.
func symfonyMethodName(ev string) string {
	ev = ev[strings.LastIndex(ev, "\\")+1:]
	var b strings.Builder
	b.WriteString("on")
	up := true
	for _, ch := range ev {
		isAlnum := ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9'
		if !isAlnum {
			up = true
			continue
		}
		if up && ch >= 'a' && ch <= 'z' {
			ch -= 32
		}
		up = false
		b.WriteRune(ch)
	}
	return b.String()
}

var configTagRe = regexp.MustCompile(`new Definition\(\s*([A-Za-z\\]+)::class[\s\S]*?addTag\(\s*'kernel\.event_listener',\s*\[\s*'event'\s*=>\s*'([^']+)'(?:\s*,\s*'method'\s*=>\s*'([^']+)')?`)

func Events(r *repo.Repo) *Result {
	res := &Result{Kind: "events"}
	byName := map[string]*EventItem{}
	get := func(name string) *EventItem {
		if e, ok := byName[name]; ok {
			return e
		}
		e := &EventItem{Name: name}
		byName[name] = e
		return e
	}
	// 1. Constants of the *Events classes.
	for _, c := range prodClasses(r) {
		if !strings.HasSuffix(c.Name, "Events") || c.Kind != "class" && c.Kind != "interface" {
			continue
		}
		if r.IsSubclass(c, "Symfony\\Component\\Validator\\Constraint") || strings.Contains(c.File.Path, "/Event/") {
			continue
		}
		prev := 0
		for _, k := range c.Consts {
			v, ok := r.ClassConst(c.FQCN, k.Name)
			s, isStr := v.(string)
			if !ok || !isStr {
				continue
			}
			e := get(s)
			e.Kind = "constant"
			e.Constant = c.FQCN + "::" + k.Name
			e.Bundle = bundleOf(r, c.File.Path)
			e.Source = &Source{c.File.Path, k.Line}
			d := docBefore(c.File, k.Line, prev)
			prev = k.Line
			e.Doc = cleanDoc(d)
			if m := receivesRe.FindStringSubmatch(d); m != nil {
				e.EventClass = strings.TrimPrefix(m[1], "\\")
			}
		}
	}
	addL := func(ev string, l Listener) {
		get(ev).Listeners = append(get(ev).Listeners, l)
	}
	unresolved := 0
	// 2. Listener attributes and subscribers.
	for _, c := range prodClasses(r) {
		ctx := repo.Ctx{File: c.File, Class: c}
		b := bundleOf(r, c.File.Path)
		eventName := func(e php.Expr, firstParam *php.Param) (string, bool) {
			if e == nil {
				if firstParam == nil || firstParam.Type == "" {
					return "", false
				}
				return strings.TrimPrefix(firstParam.Type, "?"), true
			}
			s, ok := repo.Str(r.Eval(e, ctx))
			return s, ok
		}
		firstParam := func(m *php.Method) *php.Param {
			if m == nil || len(m.Params) == 0 {
				return nil
			}
			return &m.Params[0]
		}
		prio := func(args []php.Arg, pos int) int64 {
			v, _ := r.ArgVal(args, "priority", pos, ctx)
			n, _ := v.(int64)
			return n
		}
		handleAttr := func(a php.Attribute, m *php.Method, line int) {
			switch a.Name {
			case "Symfony\\Component\\EventDispatcher\\Attribute\\AsEventListener":
				method := ""
				if m != nil {
					method = m.Name
				} else if v, ok := r.ArgVal(a.Args, "method", 1, ctx); ok {
					method = repo.StrOr(v)
				}
				evExpr := php.FindArg(a.Args, "event", 0)
				if method == "" {
					// class-level without method: on+camelized event, else __invoke
					ev, _ := eventName(evExpr, nil)
					method = symfonyMethodName(ev)
					if c.Method(method) == nil {
						method = "__invoke"
					}
				}
				target := c.Method(method)
				ev, ok := eventName(evExpr, firstParam(target))
				if !ok {
					unresolved++
					res.Gaps = append(res.Gaps, Gap{"events", Source{c.File.Path, line}, "listener event name not resolved: " + a.Src})
					return
				}
				disp := ""
				if v, ok := r.ArgVal(a.Args, "dispatcher", 3, ctx); ok {
					disp = repo.StrOr(v)
				}
				l := Listener{c.FQCN, method, prio(a.Args, 2), "as_event_listener", b, Source{c.File.Path, line}}
				addL(ev, l)
				if disp != "" {
					get(ev).Dispatcher = disp
				}
			case "Doctrine\\Bundle\\DoctrineBundle\\Attribute\\AsDoctrineListener":
				ev, ok := eventName(php.FindArg(a.Args, "event", 0), nil)
				if !ok {
					unresolved++
					return
				}
				addL(ev, Listener{c.FQCN, ev, prio(a.Args, 1), "as_doctrine_listener", b, Source{c.File.Path, line}})
				get(ev).Dispatcher = "doctrine"
			}
		}
		for _, a := range c.Attrs {
			handleAttr(a, nil, a.Line)
		}
		for i := range c.Methods {
			m := &c.Methods[i]
			for _, a := range m.Attrs {
				handleAttr(a, m, a.Line)
			}
		}
		// getSubscribedEvents
		if m := c.Method("getSubscribedEvents"); m != nil && m.Static {
			p := php.NewParser(c.File, c)
			toks := c.File.Toks
			for i := m.BodyStart; i < m.BodyEnd; i++ {
				if !toks[i].Is(php.Ident, "return") {
					continue
				}
				e, _ := p.ParseExprAt(i + 1)
				al, ok := e.(*php.ArrayLit)
				if !ok {
					res.Gaps = append(res.Gaps, Gap{"events", Source{c.File.Path, toks[i].Line}, "getSubscribedEvents does not return a literal array"})
					break
				}
				for _, it := range al.Items {
					line := it.Val.Line()
					if it.Key == nil {
						// JMS style: ['event' => X, 'method' => y]
						if sub, ok := r.Eval(it.Val, ctx).(*repo.Array); ok {
							ev, _ := sub.Get("event")
							mv, _ := sub.Get("method")
							pv, _ := sub.Get("priority")
							pn, _ := pv.(int64)
							evs := repo.StrOr(ev)
							addL(evs, Listener{c.FQCN, repo.StrOr(mv), pn, "jms_subscriber", b, Source{c.File.Path, line}})
							get(evs).Dispatcher = "jms"
						}
						continue
					}
					ev, ok := repo.Str(r.Eval(it.Key, ctx))
					if !ok {
						unresolved++
						continue
					}
					switch v := r.Eval(it.Val, ctx).(type) {
					case string:
						addL(ev, Listener{c.FQCN, v, 0, "subscriber", b, Source{c.File.Path, line}})
					case *repo.Array:
						if len(v.Vals) > 0 {
							if _, nested := v.Vals[0].(*repo.Array); nested {
								for _, x := range v.Vals {
									xa, _ := x.(*repo.Array)
									if xa == nil || xa.Len() == 0 {
										continue
									}
									pn := int64(0)
									if xa.Len() > 1 {
										pn, _ = xa.Vals[1].(int64)
									}
									addL(ev, Listener{c.FQCN, repo.StrOr(xa.Vals[0]), pn, "subscriber", b, Source{c.File.Path, line}})
								}
								continue
							}
							pn := int64(0)
							if v.Len() > 1 {
								pn, _ = v.Vals[1].(int64)
							}
							addL(ev, Listener{c.FQCN, repo.StrOr(v.Vals[0]), pn, "subscriber", b, Source{c.File.Path, line}})
						}
					}
				}
				break
			}
		}
	}
	// 3. Listeners tagged in app/config/config.php.
	if f := r.Files["app/config/config.php"]; f != nil {
		for _, m := range configTagRe.FindAllStringSubmatchIndex(f.Src, -1) {
			cls := f.Src[m[2]:m[3]]
			if fq, ok := f.Uses[strings.ToLower(cls)]; ok {
				cls = fq
			}
			ev := f.Src[m[4]:m[5]]
			method := symfonyMethodName(ev)
			if m[6] >= 0 {
				method = f.Src[m[6]:m[7]]
			}
			line := strings.Count(f.Src[:m[0]], "\n") + 1
			addL(ev, Listener{cls, method, 0, "config_tag", "(app)", Source{f.Path, line}})
		}
	}
	// 4. Dispatch sites: $dispatcher->dispatch($event, NAME) or ->dispatch($event) (name = event class).
	dispatchUnresolved := 0
	for _, c := range prodClasses(r) {
		p := php.NewParser(c.File, c)
		ctx := repo.Ctx{File: c.File, Class: c}
		toks := c.File.Toks
		for mi := range c.Methods {
			m := &c.Methods[mi]
			for i := m.BodyStart; i < m.BodyEnd-1; i++ {
				if !toks[i].Is(php.Ident, "dispatch") || !toks[i+1].Is(php.Punct, "(") || !toks[i-1].Is(php.Punct, "->") {
					continue
				}
				recv := strings.ToLower(toks[i-2].Text)
				if strings.Contains(recv, "bus") {
					continue // Messenger
				}
				args, _, _ := p.ParseArgsAt(i + 1)
				if len(args) == 0 {
					continue
				}
				src := Source{c.File.Path, toks[i].Line}
				name := ""
				if len(args) > 1 {
					name, _ = repo.Str(r.Eval(args[1].Val, ctx))
				} else {
					name = exprClass(r, c, m, args[0].Val, ctx, i)
				}
				if name == "" {
					dispatchUnresolved++
					res.Gaps = append(res.Gaps, Gap{"events", src, "dispatch event name not resolved: " + strings.TrimSpace(args[len(args)-1].Val.Source())})
					continue
				}
				e := get(name)
				e.Dispatches = append(e.Dispatches, Dispatch{c.FQCN, m.Name, src})
			}
		}
	}
	// Fill kinds.
	var items []EventItem
	for _, e := range byName {
		if e.Kind == "" {
			switch {
			case r.Class(e.Name) != nil:
				e.Kind = "event_class"
				e.EventClass = r.Class(e.Name).FQCN
				e.Name = e.EventClass
				e.Bundle = bundleOf(r, r.Class(e.Name).File.Path)
				e.Source = &Source{r.Class(e.Name).File.Path, r.Class(e.Name).Line}
			case strings.Contains(e.Name, "\\"):
				e.Kind = "vendor"
				e.EventClass = e.Name
			case e.Dispatcher == "doctrine" || e.Dispatcher == "jms" || strings.HasPrefix(e.Name, "kernel.") ||
				strings.HasPrefix(e.Name, "console.") || strings.HasPrefix(e.Name, "security.") ||
				strings.HasPrefix(e.Name, "form.") || strings.HasPrefix(e.Name, "oneup_uploader.") ||
				strings.HasPrefix(e.Name, "fos_oauth_server."):
				e.Kind = "vendor"
			default:
				e.Kind = "string"
			}
		}
		if e.Bundle == "" {
			e.Bundle = "(vendor)"
			if e.Kind == "string" {
				e.Bundle = "(unknown)"
			}
		}
		sort.SliceStable(e.Listeners, func(i, j int) bool { return e.Listeners[i].Priority > e.Listeners[j].Priority })
		if e.Listeners == nil {
			e.Listeners = []Listener{}
		}
		if e.Dispatches == nil {
			e.Dispatches = []Dispatch{}
		}
		items = append(items, *e)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	res.Items = items
	res.Count = len(items)
	res.PerBundle = countBy(items, func(e EventItem) string { return e.Bundle })
	nl, nd := 0, 0
	var noListener, noDispatch []string
	kinds := map[string]int{}
	via := map[string]int{}
	for _, e := range items {
		kinds[e.Kind]++
		nl += len(e.Listeners)
		nd += len(e.Dispatches)
		for _, l := range e.Listeners {
			via[l.Via]++
		}
		if e.Kind == "constant" || e.Kind == "event_class" {
			if len(e.Listeners) == 0 {
				noListener = append(noListener, e.Name)
			}
			if len(e.Dispatches) == 0 {
				noDispatch = append(noDispatch, e.Name)
			}
		}
	}
	res.Extra = map[string]any{
		"per_kind": kinds, "listeners_total": nl, "listeners_per_via": via, "dispatch_sites_total": nd,
		"dispatch_sites_unresolved": dispatchUnresolved, "listeners_unresolved": unresolved,
		"mautic_events_without_listener":      noListener,
		"mautic_events_without_dispatch_site": noDispatch,
	}
	res.Gaps = append(res.Gaps, Gap{"events", Source{File: "app/bundles"}, "dispatch through helper wrappers (for example a method that takes the event name as a parameter) shows up as unresolved; vendor dispatchers (kernel, security, Doctrine, JMS) are not scanned"})
	return res
}

// exprClass returns the class of an event expression: new X(...), or a variable assigned from new X or typed as a parameter.
func exprClass(r *repo.Repo, c *php.Class, m *php.Method, e php.Expr, ctx repo.Ctx, at int) string {
	switch x := e.(type) {
	case *php.New:
		return x.Class
	case *php.Assign:
		return exprClass(r, c, m, x.Val, ctx, at)
	case *php.Var:
		for _, p := range m.Params {
			if p.Name == x.Name && p.Type != "" && !strings.ContainsAny(p.Type, "|&") {
				t := strings.TrimPrefix(p.Type, "?")
				if r.Class(t) != nil || strings.Contains(t, "\\") {
					return t
				}
			}
		}
		toks := c.File.Toks
		p := php.NewParser(c.File, c)
		found := ""
		for i := m.BodyStart; i < at; i++ {
			if toks[i].Kind == php.Variable && toks[i].Text == "$"+x.Name && toks[i+1].Is(php.Punct, "=") && toks[i+2].Is(php.Ident, "new") {
				if n, _ := p.ParseExprAt(i + 2); n != nil {
					if nn, ok := n.(*php.New); ok && nn.Class != "" {
						found = nn.Class
					}
				}
			}
		}
		return found
	}
	return ""
}
