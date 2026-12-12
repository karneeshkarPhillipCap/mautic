package extract

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"mauticinventory/internal/php"
	"mauticinventory/internal/repo"
)

type Parameter struct {
	Name    string `json:"name"`
	Default any    `json:"default"`
	// Type is the PHP type of the default; it picks the env processor in app/config/parameters.php.
	Type      string `json:"type"`
	Processor string `json:"env_processor"`
	EnvVar    string `json:"env_var"`
	Container string `json:"container_param"`
	// ConfigForm is the config UI form type that has a field with this name, if any.
	ConfigForm string `json:"config_form,omitempty"`
	// References counts string literals in non-test PHP and Twig that equal the name, "mautic.<name>", "%mautic.<name>%" or the env var MAUTIC_<NAME>
	// (Twig also counts form.<name>). Config forms, middlewares and service args all count.
	References int `json:"references"`
	// OverriddenBy lists the later bundles that set the same key (array_merge: the last one wins).
	OverriddenBy []string `json:"overridden_by,omitempty"`
	Effective    bool     `json:"effective"`
	Bundle       string   `json:"bundle"`
	Source       Source   `json:"source"`
}

func paramType(v any) (string, string) {
	switch v.(type) {
	case bool:
		return "bool", "bool:"
	case int64:
		return "int", "intNullable:"
	case float64:
		return "float", "float:"
	case *repo.Array:
		return "array", "json:"
	case nil:
		return "null", "nullable:"
	case string:
		return "string", "nullable:"
	case repo.Expr:
		return "expr", "(depends on the run-time value)"
	}
	return "other", "nullable:"
}

// configForms returns field name -> config form type, from the ConfigBuilderEvent::addForm calls.
func configForms(r *repo.Repo, forms []FormType) map[string]string {
	byClass := map[string]*FormType{}
	for i := range forms {
		byClass[forms[i].Class] = &forms[i]
	}
	out := map[string]string{}
	var walk func(ft *FormType, top string, depth int)
	walk = func(ft *FormType, top string, depth int) {
		if ft == nil || depth > 3 {
			return
		}
		for _, f := range ft.Fields {
			if _, ok := out[f.Name]; !ok {
				out[f.Name] = top
			}
			if sub := byClass[f.Type]; sub != nil && sub != ft {
				walk(sub, top, depth+1)
			}
		}
	}
	for _, c := range prodClasses(r) {
		for mi := range c.Methods {
			m := &c.Methods[mi]
			toks := c.File.Toks
			p := php.NewParser(c.File, c)
			for i := m.BodyStart; i < m.BodyEnd-1; i++ {
				if !toks[i].Is(php.Ident, "addForm") || !toks[i-1].Is(php.Punct, "->") {
					continue
				}
				args, _, _ := p.ParseArgsAt(i + 1)
				if len(args) == 0 {
					continue
				}
				a, ok := r.Eval(args[0].Val, repo.Ctx{File: c.File, Class: c}).(*repo.Array)
				if !ok {
					continue
				}
				if v, ok := a.Get("formType"); ok {
					if s, ok := repo.Str(v); ok {
						walk(byClass[s], s, 0)
					}
				}
			}
		}
	}
	return out
}

func Parameters(r *repo.Repo) *Result {
	res := &Result{Kind: "parameters"}
	var items []Parameter
	index := map[string][]int{}
	cfgs := configFiles(r)
	// ParameterLoader reads app/bundles/*/Config then plugins/*/Config with a Finder (file system order);
	// app/config/parameters.php merges in bundle metadata order. Both merge with array_merge.
	sort.SliceStable(cfgs, func(i, j int) bool { return cfgs[i].Bundle.Dir < cfgs[j].Bundle.Dir })
	for _, cf := range cfgs {
		if cf.Value == nil {
			res.Gaps = append(res.Gaps, Gap{"parameters", Source{File: cf.File.Path}, "config.php did not evaluate to an array"})
			continue
		}
		ps := arr(cf.Value, "parameters")
		if ps == nil {
			continue
		}
		for i, k := range ps.Keys {
			name := repo.KeyString(k)
			v := ps.Vals[i]
			t, proc := paramType(v)
			if name == "rememberme_lifetime" {
				proc = "int:"
			}
			p := Parameter{
				Name: name, Default: v, Type: t, Processor: proc,
				EnvVar:    "MAUTIC_" + strings.ToUpper(name),
				Container: "mautic." + name,
				Bundle:    cf.Bundle.Name,
				Source:    Source{File: cf.File.Path, Line: paramLine(r, cf.File, name)},
				Effective: true,
			}
			if _, ok := v.(repo.Expr); ok {
				res.Gaps = append(res.Gaps, Gap{"parameters", p.Source, "default of " + name + " is a run-time expression; kept as source text"})
			}
			for _, prev := range index[name] {
				items[prev].OverriddenBy = append(items[prev].OverriddenBy, cf.Bundle.Name)
				items[prev].Effective = false
			}
			index[name] = append(index[name], len(items))
			items = append(items, p)
		}
	}
	// references: string literals equal to the name, "mautic.<name>" or "%mautic.<name>%", outside tests.
	// Keys of a config.php array (the parameter definitions) do not count.
	uses := map[string]int{}
	for _, path := range r.Paths {
		if repo.IsTest(path) {
			continue
		}
		toks := r.Files[path].Toks
		isConfig := strings.HasSuffix(path, "/Config/config.php")
		for i, t := range toks {
			if t.Kind != php.String {
				continue
			}
			if isConfig && i+1 < len(toks) && toks[i+1].Is(php.Punct, "=>") {
				continue
			}
			if n := paramRefName(t.Text); n != "" {
				if _, ok := index[n]; ok {
					uses[n]++
				}
			}
		}
	}
	twigStr := regexp.MustCompile(`['"]([a-z0-9_.]+)['"]|\.([a-z0-9_]+)\b`)
	for _, top := range []string{"app", "plugins", "themes"} {
		filepath.WalkDir(filepath.Join(r.Root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".twig") || strings.Contains(p, "/Tests/") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			for _, m := range twigStr.FindAllStringSubmatch(string(b), -1) {
				n := paramRefName(m[1] + m[2])
				if _, ok := index[n]; ok {
					uses[n]++
				}
			}
			return nil
		})
	}
	forms := Forms(r).Items.([]FormType)
	cfgForm := configForms(r, forms)
	unused, noForm := []string{}, 0
	for i := range items {
		items[i].References = uses[items[i].Name]
		items[i].ConfigForm = cfgForm[items[i].Name]
		if items[i].References == 0 && items[i].Effective {
			unused = append(unused, items[i].Name)
		}
		if items[i].ConfigForm == "" && items[i].Effective {
			noForm++
		}
	}
	dups := map[string][]string{}
	for n, idx := range index {
		if len(idx) > 1 {
			for _, i := range idx {
				dups[n] = append(dups[n], items[i].Bundle)
			}
		}
	}
	res.Items = items
	res.Count = len(items)
	res.PerBundle = countBy(items, func(p Parameter) string { return p.Bundle })
	types := countBy(items, func(p Parameter) string { return p.Type })
	res.Gaps = append(res.Gaps,
		Gap{"parameters", Source{File: "app/config/config.php"}, "framework settings in app/config/*.php that read %env(MAUTIC_...)% directly (session name, mailer and messenger DSNs, DB server version, migrations table, elFinder paths) come from the Loader/EnvVars classes, not from bundle parameters; they are not listed"},
		Gap{"parameters", Source{File: "app/config/config.php"}, "container parameters set with setParameter in app/config (mautic.bundles, mautic.plugin.bundles, mautic.ip_lookup_services and others) are computed at build time and are not listed"},
		Gap{"parameters", Source{File: "app/bundles"}, "references are counted as exact string literals; names built at run time (for example 'mailer_'.$x) are not counted, so references=0 is a hint, not proof of dead config"},
		Gap{"parameters", Source{File: "config/local.php"}, "installation values in config/local.php override the defaults at run time; they are not part of the repo"},
	)
	res.Extra = map[string]any{
		"effective_total":        len(index),
		"duplicates":             dups,
		"types":                  types,
		"unreferenced_effective": unused,
		"without_config_form":    noForm,
	}
	return res
}

// paramLine finds the source line of a parameters key, also when the key is a class constant.
func paramLine(r *repo.Repo, f *php.File, name string) int {
	if l := lineOf(f.Return, "parameters", name); l > 0 {
		return l
	}
	it := findArrayItem(f.Return, "parameters")
	if it == nil {
		return 0
	}
	a, ok := it.Val.(*php.ArrayLit)
	if !ok {
		return 0
	}
	for _, x := range a.Items {
		if x.Key != nil && repo.KeyString(r.Eval(x.Key, repo.Ctx{File: f})) == name {
			return x.Key.Line()
		}
	}
	return 0
}

// paramRefName maps a literal to a parameter name: "x", "mautic.x", "%mautic.x%",
// "MAUTIC_X", "%env(proc:MAUTIC_X)%" and "proc:MAUTIC_X".
func paramRefName(lit string) string {
	n := strings.Trim(lit, "%")
	if strings.HasPrefix(n, "env(") && strings.HasSuffix(n, ")") {
		n = n[4 : len(n)-1]
	}
	if i := strings.LastIndex(n, ":"); i >= 0 && strings.Contains(n[i:], "MAUTIC_") {
		n = n[i+1:]
	}
	if strings.HasPrefix(n, "MAUTIC_") {
		return strings.ToLower(n[len("MAUTIC_"):])
	}
	return strings.TrimPrefix(n, "mautic.")
}
