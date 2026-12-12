package extract

import (
	"fmt"
	"sort"
	"strings"

	"mauticinventory/internal/php"
	"mauticinventory/internal/repo"
)

// PermLevel is one bitwise level of a permission name.
type PermLevel struct {
	Level string `json:"level"`
	Bit   int64  `json:"bit"`
}

// PermName is one "bundle:name" permission with its levels.
type PermName struct {
	Name   string      `json:"name"`
	Key    string      `json:"key"` // bundle:name, the prefix of every check string
	Levels []PermLevel `json:"levels"`
	// Via is how the constructor added it: standard, extended, manage, custom, or direct.
	Via  []string `json:"via"`
	Line int      `json:"line"`
}

type PermissionClass struct {
	Class  string     `json:"class"`
	Bundle string     `json:"bundle"` // the permission bundle name (getName)
	Names  []PermName `json:"permissions"`
	// FormCalls are the add*FormFields and $builder->add calls in buildForm, in order.
	FormCalls []string `json:"form_calls,omitempty"`
	// Overrides lists the AbstractPermissions methods the class changes; the Go port must copy that logic.
	Overrides  []string `json:"overrides,omitempty"`
	Virtual    bool     `json:"virtual,omitempty"` // implements VirtualPermissions
	Constants  any      `json:"constants,omitempty"`
	Unresolved []string `json:"unresolved,omitempty"`
	CodeBundle string   `json:"code_bundle"`
	Source     Source   `json:"source"`
}

const abstractPermissions = "Mautic\\CoreBundle\\Security\\Permissions\\AbstractPermissions"

// The level tables of AbstractPermissions (copied from the helper bodies, checked against them at run time).
var permTables = map[string][]PermLevel{
	"standard": {{"view", 4}, {"edit", 16}, {"create", 32}, {"delete", 128}, {"full", 1024}},
	"extended": {{"viewown", 2}, {"viewother", 4}, {"editown", 8}, {"editother", 16}, {"create", 32}, {"deleteown", 64}, {"deleteother", 128}, {"full", 1024}},
	"manage":   {{"manage", 1024}},
}

var permPublish = map[string][]PermLevel{
	"standard": {{"publish", 512}},
	"extended": {{"publishown", 256}, {"publishother", 512}},
}

// checkPermTables compares the hand-copied tables with the array literals in AbstractPermissions.
func checkPermTables(r *repo.Repo, res *Result) {
	base := r.Class(abstractPermissions)
	if base == nil {
		res.Gaps = append(res.Gaps, Gap{"permissions", Source{}, "AbstractPermissions not found; the level tables are not checked"})
		return
	}
	for kind, method := range map[string]string{"standard": "addStandardPermissions", "extended": "addExtendedPermissions", "manage": "addManagePermission"} {
		m := base.Method(method)
		if m == nil {
			res.Gaps = append(res.Gaps, Gap{"permissions", classSource(base), method + " not found"})
			continue
		}
		var got []string
		toks := base.File.Toks
		for i := m.BodyStart; i < m.BodyEnd-2; i++ {
			if toks[i].Kind == php.String && toks[i+1].Is(php.Punct, "=>") && toks[i+2].Kind == php.Number {
				got = append(got, toks[i].Text+"="+toks[i+2].Text)
			} else if toks[i].Kind == php.String && toks[i+1].Is(php.Punct, "]") && toks[i+2].Is(php.Punct, "=") && toks[i+3].Kind == php.Number {
				got = append(got, toks[i].Text+"="+toks[i+3].Text)
			}
		}
		var want []string
		for _, l := range append(append([]PermLevel{}, permTables[kind]...), permPublish[kind]...) {
			want = append(want, fmt.Sprintf("%s=%d", l.Level, l.Bit))
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			res.Gaps = append(res.Gaps, Gap{"permissions", Source{File: base.File.Path, Line: m.Line}, fmt.Sprintf("%s levels changed upstream: source has %v, extractor table has %v", method, got, want)})
		}
	}
}

func Permissions(r *repo.Repo) *Result {
	res := &Result{Kind: "permissions"}
	checkPermTables(r, res)
	base := r.Class(abstractPermissions)
	baseMethods := map[string]bool{}
	if base != nil {
		for _, m := range base.Methods {
			baseMethods[strings.ToLower(m.Name)] = true
		}
	}
	var items []PermissionClass
	totalLevels := 0
	for _, c := range prodClasses(r) {
		if c.Kind != "class" || c.Abstract || !r.IsSubclass(c, abstractPermissions) {
			continue
		}
		ctx := repo.Ctx{File: c.File, Class: c}
		pc := PermissionClass{Class: c.FQCN, CodeBundle: bundleOf(r, c.File.Path), Source: classSource(c)}
		// getName
		name := ""
		for _, a := range append([]*php.Class{c}, r.Ancestors(c)...) {
			if m := a.Method("getName"); m != nil && m.BodyEnd > m.BodyStart {
				p := php.NewParser(a.File, a)
				for i := m.BodyStart; i < m.BodyEnd; i++ {
					if a.File.Toks[i].Is(php.Ident, "return") {
						e, _ := p.ParseExprAt(i + 1)
						name = repo.StrOr(r.Eval(e, repo.Ctx{File: a.File, Class: c}))
						break
					}
				}
				break
			}
		}
		pc.Bundle = name
		// argument evaluation that knows $this->getName()
		eval := func(e php.Expr) repo.Value {
			if call, ok := e.(*php.Call); ok && strings.EqualFold(call.Method, "getName") {
				if v, ok := call.Obj.(*php.Var); ok && v.Name == "this" {
					return name
				}
			}
			if a, ok := e.(*php.ArrayLit); ok {
				// arrays with $this->getName() items
				arr := &repo.Array{}
				for _, it := range a.Items {
					iv := r.Eval(it.Val, ctx)
					if call, ok := it.Val.(*php.Call); ok && strings.EqualFold(call.Method, "getName") {
						iv = name
					}
					var k repo.Value
					if it.Key != nil {
						k = r.Eval(it.Key, ctx)
					}
					arr.Set(k, iv)
				}
				return arr
			}
			return r.Eval(e, ctx)
		}
		perms := map[string]*PermName{}
		var order []string
		get := func(n string, line int) *PermName {
			if p, ok := perms[n]; ok {
				return p
			}
			p := &PermName{Name: n, Key: name + ":" + n, Line: line}
			perms[n] = p
			order = append(order, n)
			return p
		}
		setLevel := func(p *PermName, l string, bit int64) {
			for i := range p.Levels {
				if p.Levels[i].Level == l {
					p.Levels[i].Bit = bit
					return
				}
			}
			p.Levels = append(p.Levels, PermLevel{l, bit})
		}
		addVia := func(p *PermName, via string) {
			for _, v := range p.Via {
				if v == via {
					return
				}
			}
			p.Via = append(p.Via, via)
		}
		setArray := func(n string, v repo.Value, line int, via string) bool {
			a, ok := v.(*repo.Array)
			if !ok {
				return false
			}
			p := get(n, line)
			p.Levels = nil
			for i, k := range a.Keys {
				bit, ok := a.Vals[i].(int64)
				if !ok {
					pc.Unresolved = append(pc.Unresolved, fmt.Sprintf("line %d: level %s of %s", line, repo.KeyString(k), n))
					continue
				}
				setLevel(p, repo.KeyString(k), bit)
			}
			addVia(p, via)
			return true
		}
		// constructor of the class, or of the nearest ancestor below AbstractPermissions
		var ctor *php.Method
		ctorClass := c
		for _, a := range append([]*php.Class{c}, r.Ancestors(c)...) {
			if a.FQCN == abstractPermissions {
				break
			}
			if m := a.Method("__construct"); m != nil {
				ctor, ctorClass = m, a
				break
			}
		}
		if ctor != nil {
			toks := ctorClass.File.Toks
			p := php.NewParser(ctorClass.File, c)
			for i := ctor.BodyStart; i < ctor.BodyEnd; i++ {
				prev := toks[i-1]
				if !(toks[i].Is(php.Variable, "$this") && (prev.Is(php.Punct, ";") || prev.Is(php.Punct, "{") || prev.Is(php.Punct, "}"))) {
					continue
				}
				e, end := p.ParseExprAt(i)
				line := toks[i].Line
				handled := false
				switch x := e.(type) {
				case *php.Call:
					kind := map[string]string{"addstandardpermissions": "standard", "addextendedpermissions": "extended", "addmanagepermission": "manage"}[strings.ToLower(x.Method)]
					switch {
					case kind != "":
						namesE := php.FindArg(x.Args, "permissionNames", 0)
						pub := true
						if pe := php.FindArg(x.Args, "includePublish", 1); pe != nil {
							if b, ok := r.Eval(pe, ctx).(bool); ok {
								pub = b
							} else {
								pc.Unresolved = append(pc.Unresolved, fmt.Sprintf("line %d: includePublish %s", line, pe.Source()))
							}
						}
						names := repo.Strings(eval(namesE))
						for _, n := range names {
							pn := get(n, line)
							pn.Levels = nil
							for _, l := range permTables[kind] {
								setLevel(pn, l.Level, l.Bit)
							}
							if pub {
								for _, l := range permPublish[kind] {
									setLevel(pn, l.Level, l.Bit)
								}
							}
							addVia(pn, kind)
						}
						handled = len(names) > 0
					case strings.EqualFold(x.Method, "addCustomPermission"):
						n := repo.StrOr(eval(php.FindArg(x.Args, "level", 0)))
						handled = setArray(n, eval(php.FindArg(x.Args, "permissions", 1)), line, "custom")
					}
				case *php.Assign:
					if x.Op != "=" {
						break
					}
					// $this->permissions = [...]; $this->permissions['x'] = [...]; $this->permissions['x']['y'] = n;
					var keys []php.Expr
					t := x.Target
					for {
						if ix, ok := t.(*php.Index); ok {
							keys = append([]php.Expr{ix.Key}, keys...)
							t = ix.X
							continue
						}
						break
					}
					pr, ok := t.(*php.Prop)
					if !ok || pr.Name != "permissions" {
						break
					}
					switch len(keys) {
					case 0:
						if a, ok := eval(x.Val).(*repo.Array); ok {
							for _, n := range order {
								delete(perms, n)
							}
							order = nil
							handled = true
							for i, k := range a.Keys {
								handled = setArray(repo.KeyString(k), a.Vals[i], line, "direct") && handled
							}
						}
					case 1:
						if keys[0] != nil {
							handled = setArray(repo.StrOr(eval(keys[0])), eval(x.Val), line, "direct")
						}
					case 2:
						if keys[0] != nil && keys[1] != nil {
							if bit, ok := eval(x.Val).(int64); ok {
								pn := get(repo.StrOr(eval(keys[0])), line)
								setLevel(pn, repo.StrOr(eval(keys[1])), bit)
								addVia(pn, "direct")
								handled = true
							}
						}
					}
				}
				if !handled {
					pc.Unresolved = append(pc.Unresolved, fmt.Sprintf("line %d: %s", line, e.Source()))
				}
				if end > i {
					i = end - 1
				}
			}
		}
		for _, n := range order {
			pn := perms[n]
			totalLevels += len(pn.Levels)
			pc.Names = append(pc.Names, *pn)
		}
		// buildForm calls
		if m := c.Method("buildForm"); m != nil {
			toks := c.File.Toks
			p := php.NewParser(c.File, c)
			for i := m.BodyStart; i < m.BodyEnd-1; i++ {
				if toks[i].Kind != php.Ident || !toks[i-1].Is(php.Punct, "->") || !toks[i+1].Is(php.Punct, "(") {
					continue
				}
				low := strings.ToLower(toks[i].Text)
				if !(strings.HasSuffix(low, "formfields") || (low == "add" && toks[i-2].Is(php.Variable, "$builder"))) {
					continue
				}
				args, _, _ := p.ParseArgsAt(i + 1)
				var parts []string
				for ai, a := range args {
					if ai > 1 {
						break
					}
					v := eval(a.Val)
					parts = append(parts, repo.StrOr(v))
				}
				pc.FormCalls = append(pc.FormCalls, toks[i].Text+"("+strings.Join(parts, ", ")+")")
			}
		}
		for _, m := range c.Methods {
			low := strings.ToLower(m.Name)
			if baseMethods[low] && low != "getname" && low != "buildform" && low != "__construct" {
				pc.Overrides = append(pc.Overrides, m.Name)
			}
		}
		for _, i := range c.Implements {
			if strings.HasSuffix(i, "\\VirtualPermissions") {
				pc.Virtual = true
				pc.Overrides = append(pc.Overrides, "isVirtuallyGranted")
			}
		}
		if len(c.Consts) > 0 {
			consts := &repo.Array{}
			for _, k := range c.Consts {
				v, _ := r.ClassConst(c.FQCN, k.Name)
				consts.Set(k.Name, v)
			}
			pc.Constants = consts
		}
		if len(pc.Unresolved) > 0 {
			res.Gaps = append(res.Gaps, Gap{"permissions", pc.Source, fmt.Sprintf("%d constructor statements not interpreted", len(pc.Unresolved))})
		}
		items = append(items, pc)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Bundle < items[j].Bundle })
	// check strings: every bundle:name:level
	var checks []string
	for _, pc := range items {
		for _, n := range pc.Names {
			for _, l := range n.Levels {
				checks = append(checks, n.Key+":"+l.Level)
			}
		}
	}
	res.Items = items
	res.Count = len(items)
	res.PerBundle = countBy(items, func(p PermissionClass) string { return p.CodeBundle })
	res.Gaps = append(res.Gaps,
		Gap{"permissions", Source{File: "app/bundles/CoreBundle/Security/Permissions/CorePermissions.php"}, "CorePermissions adds run-time rules (admin bypass, the 'own' vs 'other' choice from the entity owner, categories view access in analyzePermissions); only the class names are listed in overrides, the logic is not modeled"},
		Gap{"permissions", Source{File: "app/bundles/UserBundle"}, "role permissions are stored as bitwise sums per bundle:name in the permissions table; the stored rows are data, not code, and are not listed"},
		Gap{"permissions", Source{File: "plugins"}, "integration plugins without a Permissions class are covered by plugin:plugins:manage; no extra names come from them"},
	)
	res.Extra = map[string]any{
		"permission_names_total":  countNames(items),
		"permission_levels_total": totalLevels,
		"check_strings":           checks,
	}
	return res
}

func countNames(items []PermissionClass) int {
	n := 0
	for _, p := range items {
		n += len(p.Names)
	}
	return n
}
