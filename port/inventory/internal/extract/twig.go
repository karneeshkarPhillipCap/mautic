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

// TwigCallable is one custom Twig function, filter or test.
type TwigCallable struct {
	Kind     string   `json:"kind"` // function, filter, test
	Name     string   `json:"name"`
	Callable string   `json:"callable"` // Class::method, or "closure: <source>"
	Options  any      `json:"options,omitempty"`
	Via      string   `json:"via"` // getFunctions/getFilters/getTests, or the attribute name
	Class    string   `json:"class"`
	UsedIn   int      `json:"used_in_templates"`
	Dupes    []string `json:"also_declared_by,omitempty"`
	Bundle   string   `json:"bundle"`
	Source   Source   `json:"source"`
}

type TwigScript struct {
	Line  int    `json:"line"`
	Src   string `json:"src,omitempty"`
	Type  string `json:"type,omitempty"`
	Lines int    `json:"lines"`
}

type TwigTemplate struct {
	Path      string         `json:"path"`
	Name      string         `json:"name,omitempty"` // logical name, for example @MauticCore/Default/content.html.twig
	Area      string         `json:"area"`           // bundle, theme, override, other
	Extends   []string       `json:"extends,omitempty"`
	Includes  []string       `json:"includes,omitempty"`
	Embeds    []string       `json:"embeds,omitempty"`
	Uses      []string       `json:"uses,omitempty"`
	Imports   []string       `json:"imports,omitempty"`
	FormTheme []string       `json:"form_themes,omitempty"`
	Dynamic   []string       `json:"dynamic_refs,omitempty"` // template refs that are not plain strings
	Blocks    []string       `json:"blocks,omitempty"`
	Macros    []string       `json:"macros,omitempty"`
	Functions map[string]int `json:"custom_functions,omitempty"`
	Filters   map[string]int `json:"custom_filters,omitempty"`
	Tests     map[string]int `json:"custom_tests,omitempty"`
	Unknown   []string       `json:"unknown_callables,omitempty"`
	Content   []string       `json:"mautic_content,omitempty"` // {% set mauticContent = 'x' %}: selects the JS xOnLoad hook
	Scripts   []TwigScript   `json:"inline_scripts,omitempty"`
	Handlers  int            `json:"inline_event_handlers,omitempty"` // onclick="..." and similar
	Bundle    string         `json:"bundle"`
}

var twigBuiltinFunctions = setOf(
	// Twig core and extra
	"attribute", "block", "constant", "cycle", "date", "dump", "enum", "enum_cases", "include", "max", "min", "parent", "random", "range", "source", "template_from_string", "country_timezones", "html_classes", "html_cva",
	// Symfony TwigBridge
	"path", "url", "asset", "asset_version", "absolute_url", "relative_path", "csrf_token", "is_granted", "is_granted_for_user", "logout_path", "logout_url", "impersonation_exit_path", "impersonation_exit_url", "impersonation_path", "impersonation_url",
	"form", "form_widget", "form_errors", "form_label", "form_help", "form_row", "form_rest", "form_start", "form_end", "csrf_field",
	"field_name", "field_value", "field_label", "field_help", "field_errors", "field_choices", "field_id",
	"render", "render_esi", "render_hinclude", "render_ssi", "controller", "fragment_uri", "t", "importmap", "humanize", "workflow_can", "workflow_transitions", "workflow_has_marked_place", "workflow_marked_places", "workflow_metadata", "workflow_transition", "workflow_transition_blockers",
)

var twigBuiltinFilters = setOf(
	"abs", "batch", "capitalize", "column", "convert_encoding", "date", "date_modify", "default", "e", "escape", "filter", "find", "first", "format", "join", "json_encode", "keys", "last", "length", "lower", "map", "merge", "nl2br", "number_format", "raw", "reduce", "replace", "reverse", "round", "slice", "sort", "spaceless", "split", "striptags", "title", "trim", "upper", "url_encode", "shuffle", "invoke", "plural", "singular",
	"country_name", "currency_name", "currency_symbol", "language_name", "locale_name", "timezone_name", "format_currency", "format_number", "format_date", "format_datetime", "format_time", "data_uri", "inline_css", "markdown_to_html", "html_to_markdown", "u", "slug", "inky_to_html",
	"purify", // exercise/htmlpurifier-bundle
	"trans", "yaml_encode", "yaml_dump", "abbr_class", "abbr_method", "file_excerpt", "file_link", "file_relative", "format_args", "format_args_as_text", "format_file", "format_file_from_text", "format_log_message", "humanize", "sanitize_html", "serialize", "emojify",
)

var twigBuiltinTests = setOf("constant", "defined", "divisible", "empty", "even", "iterable", "null", "none", "odd", "same", "sequence", "mapping", "true", "false", "rootform", "selectedchoice")

var twigKeywords = setOf("and", "or", "not", "in", "is", "if", "else", "elseif", "for", "matches", "starts", "ends", "with", "only", "as", "ignore", "missing", "true", "false", "null", "none", "b", "xor", "same", "divisible", "by", "defined", "empty", "iterable", "even", "odd", "constant", "import", "from", "set", "endset", "block", "endblock", "macro")

func setOf(s ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range s {
		m[x] = true
	}
	return m
}

func twigCallables(r *repo.Repo, res *Result) []TwigCallable {
	var out []TwigCallable
	kinds := map[string]string{"TwigFunction": "function", "TwigFilter": "filter", "TwigTest": "test"}
	attrKinds := map[string]string{"Twig\\Attribute\\AsTwigFunction": "function", "Twig\\Attribute\\AsTwigFilter": "filter", "Twig\\Attribute\\AsTwigTest": "test"}
	for _, c := range prodClasses(r) {
		ctx := repo.Ctx{File: c.File, Class: c}
		b := bundleOf(r, c.File.Path)
		for mi := range c.Methods {
			m := &c.Methods[mi]
			for _, a := range m.Attrs {
				k, ok := attrKinds[a.Name]
				if !ok {
					continue
				}
				name := m.Name
				if v, ok := r.ArgVal(a.Args, "name", 0, ctx); ok {
					name = repo.StrOr(v)
				}
				var opts any
				if len(a.Args) > 1 {
					o := &repo.Array{}
					for _, arg := range a.Args {
						if arg.Name != "" && arg.Name != "name" {
							o.Set(arg.Name, r.Eval(arg.Val, ctx))
						}
					}
					if o.Len() > 0 {
						opts = o
					}
				}
				out = append(out, TwigCallable{Kind: k, Name: name, Callable: c.FQCN + "::" + m.Name, Options: opts, Via: "#[" + shortName(a.Name) + "]", Class: c.FQCN, Bundle: b, Source: Source{c.File.Path, a.Line}})
			}
			if m.Name != "getFunctions" && m.Name != "getFilters" && m.Name != "getTests" {
				continue
			}
			p := php.NewParser(c.File, c)
			toks := c.File.Toks
			for i := m.BodyStart; i < m.BodyEnd-1; i++ {
				if !toks[i].Is(php.Ident, "new") {
					continue
				}
				e, end := p.ParseExprAt(i)
				n, ok := e.(*php.New)
				if !ok {
					continue
				}
				k, ok := kinds[shortName(n.Class)]
				if !ok {
					continue
				}
				i = end - 1
				name, ok := repo.Str(r.Eval(php.FindArg(n.Args, "name", 0), ctx))
				if !ok {
					res.Gaps = append(res.Gaps, Gap{"twig", Source{c.File.Path, n.Line()}, "Twig callable name is not a literal: " + n.Source()})
					continue
				}
				call := ""
				if ce := php.FindArg(n.Args, "callable", 1); ce != nil {
					call = describeCallable(r, c, ce, ctx)
				}
				var opts any
				if oe := php.FindArg(n.Args, "options", 2); oe != nil {
					opts = r.Eval(oe, ctx)
				}
				out = append(out, TwigCallable{Kind: k, Name: name, Callable: call, Options: opts, Via: m.Name, Class: c.FQCN, Bundle: b, Source: Source{c.File.Path, n.Line()}})
			}
		}
	}
	// Twig keeps the last registered callable of the same name.
	seen := map[string]int{}
	for i := range out {
		key := out[i].Kind + ":" + out[i].Name
		if j, ok := seen[key]; ok {
			out[j].Dupes = append(out[j].Dupes, out[i].Class)
			out[i].Dupes = append(out[i].Dupes, out[j].Class)
			res.Gaps = append(res.Gaps, Gap{"twig", out[i].Source, "Twig " + key + " is declared more than once; the registration order decides which one wins"})
		}
		seen[key] = i
	}
	return out
}

func describeCallable(r *repo.Repo, c *php.Class, e php.Expr, ctx repo.Ctx) string {
	switch x := e.(type) {
	case *php.Call:
		if x.FirstClass {
			if v, ok := x.Obj.(*php.Var); ok && v.Name == "this" {
				return c.FQCN + "::" + x.Method
			}
			if x.Class != "" {
				return r.Eval(&php.ClassConst{Class: x.Class, Name: "class"}, ctx).(string) + "::" + x.Method
			}
			if x.Func != "" {
				return x.Func
			}
		}
	case *php.ArrayLit:
		if len(x.Items) == 2 {
			m, _ := repo.Str(r.Eval(x.Items[1].Val, ctx))
			if v, ok := x.Items[0].Val.(*php.Var); ok && v.Name == "this" {
				return c.FQCN + "::" + m
			}
			if cls, ok := repo.Str(r.Eval(x.Items[0].Val, ctx)); ok {
				return cls + "::" + m
			}
		}
	case *php.Lit:
		if s, ok := x.Val.(string); ok {
			return s
		}
	case *php.Closure:
		src := strings.Join(strings.Fields(x.Source()), " ")
		if len(src) > 160 {
			src = src[:160] + "..."
		}
		return "closure: " + src
	}
	return strings.Join(strings.Fields(e.Source()), " ")
}

var (
	twigTagRe     = regexp.MustCompile(`(?s)\{%-?~?\s*(.*?)\s*~?-?%\}`)
	twigExprRe    = regexp.MustCompile(`(?s)\{\{-?~?(.*?)~?-?\}\}`)
	twigCommentRe = regexp.MustCompile(`(?s)\{#.*?#\}`)
	scriptRe      = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`)
	attrRe        = regexp.MustCompile(`(?i)\b(src|type)\s*=\s*["']([^"']*)["']`)
	handlerRe     = regexp.MustCompile(`(?i)\son(click|change|submit|keyup|keydown|blur|focus|load|input|mouseover|mouseout)\s*=`)
	strLitRe      = regexp.MustCompile(`'((?:[^'\\]|\\.)*)'|"((?:[^"\\]|\\.)*)"`)
	mauticCntRe   = regexp.MustCompile(`^set\s+mauticContent\s*=\s*['"]([^'"]+)['"]`)
)

// twigScan walks Twig expression text and counts function calls, filters and tests.
func twigScan(s string, fn func(kind, name string) bool) {
	// blank out strings
	s = strLitRe.ReplaceAllStringFunc(s, func(m string) string { return strings.Repeat(" ", len(m)) })
	n := len(s)
	isW := func(c byte) bool {
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
	}
	prevSig := func(i int) (byte, int) {
		for i--; i >= 0; i-- {
			if s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
				return s[i], i
			}
		}
		return 0, -1
	}
	prevWord := func(i int) string {
		_, j := prevSig(i)
		if j < 0 || !isW(s[j]) {
			return ""
		}
		k := j
		for k >= 0 && isW(s[k]) {
			k--
		}
		return s[k+1 : j+1]
	}
	for i := 0; i < n; i++ {
		c := s[i]
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') || i > 0 && isW(s[i-1]) {
			continue
		}
		j := i
		for j < n && isW(s[j]) {
			j++
		}
		word := s[i:j]
		k := j
		for k < n && (s[k] == ' ' || s[k] == '\t' || s[k] == '\n') {
			k++
		}
		p, pi := prevSig(i)
		switch {
		case p == '|':
			fn("filter", word)
		case p == '.' || p == ':' && pi > 0 && s[pi-1] == '?':
			// attribute or method
		case !twigKeywords[word] && (prevWord(i) == "is" || prevWord(i) == "not" && pi >= 0 && prevWord(pi-2) == "is"):
			// Twig allows two-word test names, for example "is color light".
			e := k
			for e < n && isW(s[e]) {
				e++
			}
			if e > k && fn("test2", word+" "+s[k:e]) {
				j = e
			} else {
				fn("test", word)
			}
		case k < n && s[k] == '(' && !twigKeywords[word]:
			fn("function", word)
		}
		i = j - 1
	}
}

func twigLogical(r *repo.Repo, rel string) (name, area, bundle string) {
	parts := strings.Split(rel, "/")
	switch {
	case parts[0] == "app" && len(parts) > 5 && parts[3] == "Resources" && parts[4] == "views":
		// Symfony names the namespace after the bundle class without "Bundle": app bundles are MauticXBundle.
		return "@Mautic" + strings.TrimSuffix(parts[2], "Bundle") + "/" + strings.Join(parts[5:], "/"), "bundle", parts[2]
	case parts[0] == "plugins" && len(parts) > 4 && parts[2] == "Resources" && parts[3] == "views":
		return "@" + strings.TrimSuffix(parts[1], "Bundle") + "/" + strings.Join(parts[4:], "/"), "bundle", parts[1]
	case parts[0] == "themes":
		return "@themes/" + strings.Join(parts[1:], "/"), "theme", "(themes)"
	case parts[0] == "templates" && len(parts) > 2 && parts[1] == "bundles":
		return "@" + strings.TrimSuffix(parts[2], "Bundle") + "/" + strings.Join(parts[3:], "/"), "override", "(app)"
	}
	if b := r.BundleOfPath(rel); b != nil {
		return "", "other", b.Name
	}
	return "", "other", "(app)"
}

func Twig(r *repo.Repo) *Result {
	res := &Result{Kind: "twig"}
	calls := twigCallables(r, res)
	custom := map[string]map[string]int{"function": {}, "filter": {}, "test": {}}
	for i, c := range calls {
		custom[c.Kind][c.Name] = i
	}
	var tpls []TwigTemplate
	unknownAll := map[string]int{}
	nsCount := map[string]int{}
	for _, top := range []string{"app", "plugins", "themes", "templates"} {
		filepath.WalkDir(filepath.Join(r.Root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				switch d.Name() {
				case "node_modules", "vendor", "cache", "logs", ".parcel-cache":
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".twig") {
				return nil
			}
			rel, _ := filepath.Rel(r.Root, p)
			rel = filepath.ToSlash(rel)
			if repo.IsTest(rel) {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			t := scanTemplate(string(src), custom, unknownAll, nsCount)
			t.Path = rel
			t.Name, t.Area, t.Bundle = twigLogical(r, rel)
			for name := range t.Functions {
				calls[custom["function"][name]].UsedIn++
			}
			for name := range t.Filters {
				calls[custom["filter"][name]].UsedIn++
			}
			for name := range t.Tests {
				calls[custom["test"][name]].UsedIn++
			}
			tpls = append(tpls, t)
			return nil
		})
	}
	sort.Slice(tpls, func(i, j int) bool { return tpls[i].Path < tpls[j].Path })
	sort.SliceStable(calls, func(i, j int) bool {
		if calls[i].Kind != calls[j].Kind {
			return calls[i].Kind < calls[j].Kind
		}
		return calls[i].Name < calls[j].Name
	})
	// Unused custom callables.
	var unused []string
	for _, c := range calls {
		if c.UsedIn == 0 {
			unused = append(unused, c.Kind+":"+c.Name)
		}
	}
	scripts, withScripts, handlers := 0, 0, 0
	area := map[string]int{}
	for _, t := range tpls {
		scripts += len(t.Scripts)
		if len(t.Scripts) > 0 {
			withScripts++
		}
		handlers += t.Handlers
		area[t.Area]++
	}
	res.Items = tpls
	res.Count = len(tpls)
	res.PerBundle = countBy(tpls, func(t TwigTemplate) string { return t.Bundle })
	ck := map[string]int{}
	for _, c := range calls {
		ck[c.Kind]++
	}
	res.Extra = map[string]any{
		"extensions":                calls,
		"custom_callables_per_kind": ck,
		"custom_callables_unused":   unused,
		"unknown_callables":         unknownAll,
		"templates_per_area":        area,
		"namespaces_referenced":     nsCount,
		"inline_scripts_total":      scripts,
		"templates_with_scripts":    withScripts,
		"inline_event_handlers":     handlers,
	}
	res.Gaps = append(res.Gaps,
		Gap{"twig", Source{File: "app/bundles/CoreBundle/Twig"}, "templates are scanned with regular expressions, not a Twig parser; function, filter and test detection follows Twig syntax rules but may miss calls built at run time"},
		Gap{"twig", Source{File: "app/config/config_prod.php"}, "unknown_callables are names that are not Mautic callables and not in the built-in Twig/Symfony list of this extractor; check them by hand (macros called by bare name are excluded only when imported or defined in the same file)"},
	)
	return res
}

func scanTemplate(src string, custom map[string]map[string]int, unknownAll, nsCount map[string]int) TwigTemplate {
	t := TwigTemplate{Functions: map[string]int{}, Filters: map[string]int{}, Tests: map[string]int{}}
	clean := twigCommentRe.ReplaceAllStringFunc(src, func(m string) string { return strings.Repeat("\n", strings.Count(m, "\n")) })
	macros := map[string]bool{}
	strs := func(s string) []string {
		var out []string
		for _, m := range strLitRe.FindAllStringSubmatch(s, -1) {
			v := m[1] + m[2]
			out = append(out, v)
			if strings.HasPrefix(v, "@") {
				if i := strings.Index(v, "/"); i > 0 {
					nsCount[v[:i]]++
				}
			}
		}
		return out
	}
	addRefs := func(dst *[]string, body string) {
		ss := strs(body)
		if len(ss) == 0 {
			t.Dynamic = append(t.Dynamic, strings.TrimSpace(body))
			return
		}
		for _, s := range ss {
			if strings.Contains(s, ".twig") || strings.HasPrefix(s, "@") {
				*dst = append(*dst, s)
			}
		}
		if strings.Contains(body, "~") || strings.Contains(body, "?") {
			t.Dynamic = append(t.Dynamic, strings.TrimSpace(body))
		}
	}
	var exprs []string
	for _, m := range twigTagRe.FindAllStringSubmatch(clean, -1) {
		body := m[1]
		f := strings.Fields(body)
		if len(f) == 0 {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(body, f[0]))
		switch f[0] {
		case "extends":
			addRefs(&t.Extends, rest)
			continue
		case "include":
			addRefs(&t.Includes, cutKeyword(rest, " with ", " only", " ignore missing"))
			exprs = append(exprs, rest)
			continue
		case "embed":
			addRefs(&t.Embeds, cutKeyword(rest, " with ", " only", " ignore missing"))
			continue
		case "use":
			addRefs(&t.Uses, rest)
			continue
		case "import":
			addRefs(&t.Imports, cutKeyword(rest, " as "))
			continue
		case "from":
			addRefs(&t.Imports, cutKeyword(rest, " import "))
			if i := strings.Index(rest, " import "); i >= 0 {
				for _, n := range strings.Split(rest[i+8:], ",") {
					ff := strings.Fields(n)
					if len(ff) > 0 {
						macros[ff[len(ff)-1]] = true
					}
				}
			}
			continue
		case "form_theme":
			addRefs(&t.FormTheme, rest)
			continue
		case "block":
			if len(f) > 1 {
				t.Blocks = append(t.Blocks, f[1])
			}
			if len(f) > 2 {
				exprs = append(exprs, strings.Join(f[2:], " "))
			}
			continue
		case "macro":
			name := rest
			if i := strings.Index(name, "("); i >= 0 {
				name = name[:i]
			}
			t.Macros = append(t.Macros, strings.TrimSpace(name))
			macros[strings.TrimSpace(name)] = true
			continue
		case "apply", "filter":
			for _, fl := range strings.Split(rest, "|") {
				ff := strings.Fields(fl)
				if len(ff) > 0 {
					exprs = append(exprs, "x|"+fl)
				}
			}
			continue
		case "set":
			if mm := mauticCntRe.FindStringSubmatch(body); mm != nil {
				t.Content = append(t.Content, mm[1])
			}
		}
		exprs = append(exprs, rest)
	}
	for _, m := range twigExprRe.FindAllStringSubmatch(clean, -1) {
		exprs = append(exprs, m[1])
	}
	unknown := map[string]bool{}
	for _, e := range exprs {
		twigScan(e, func(kind, name string) bool {
			if kind == "test2" {
				if _, ok := custom["test"][name]; !ok {
					return false
				}
				kind = "test"
			}
			if _, ok := custom[kind][name]; ok {
				switch kind {
				case "function":
					t.Functions[name]++
				case "filter":
					t.Filters[name]++
				case "test":
					t.Tests[name]++
				}
				return true
			}
			builtin := kind == "function" && twigBuiltinFunctions[name] || kind == "filter" && twigBuiltinFilters[name] || kind == "test" && twigBuiltinTests[name]
			if builtin || kind == "function" && macros[name] {
				return true
			}
			key := kind + ":" + name
			if !unknown[key] {
				unknown[key] = true
				unknownAll[key]++
			}
			return true
		})
		// include('x') / source('x') function form
		for _, fnName := range []string{"include(", "source("} {
			idx := 0
			for {
				j := strings.Index(e[idx:], fnName)
				if j < 0 {
					break
				}
				j += idx
				idx = j + len(fnName)
				if j > 0 && (e[j-1] == '.' || e[j-1] == '_' || e[j-1] >= 'a' && e[j-1] <= 'z') {
					continue
				}
				end := matchParen(e, idx-1)
				arg := e[idx:end]
				if c := strings.Index(arg, ","); c >= 0 {
					arg = arg[:c]
				}
				addRefs(&t.Includes, arg)
			}
		}
	}
	for k := range unknown {
		t.Unknown = append(t.Unknown, k)
	}
	sort.Strings(t.Unknown)
	for _, m := range scriptRe.FindAllStringSubmatchIndex(clean, -1) {
		s := TwigScript{Line: strings.Count(clean[:m[0]], "\n") + 1, Lines: strings.Count(clean[m[4]:m[5]], "\n") + 1}
		for _, a := range attrRe.FindAllStringSubmatch(clean[m[2]:m[3]], -1) {
			if strings.EqualFold(a[1], "src") {
				s.Src = a[2]
				s.Lines = 0
			} else {
				s.Type = a[2]
			}
		}
		t.Scripts = append(t.Scripts, s)
	}
	t.Handlers = len(handlerRe.FindAllStringIndex(clean, -1))
	if len(t.Functions) == 0 {
		t.Functions = nil
	}
	if len(t.Filters) == 0 {
		t.Filters = nil
	}
	if len(t.Tests) == 0 {
		t.Tests = nil
	}
	return t
}

func cutKeyword(s string, kws ...string) string {
	for _, k := range kws {
		if i := strings.Index(s, k); i >= 0 {
			s = s[:i]
		}
	}
	return s
}

func matchParen(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(s)
}
