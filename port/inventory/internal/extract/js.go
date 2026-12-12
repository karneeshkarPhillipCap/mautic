package extract

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"mauticinventory/internal/php"
	"mauticinventory/internal/repo"
)

// JSFunction is one member of the global Mautic object.
type JSFunction struct {
	Name string `json:"name"`
	// Kind is function, onload_hook, onunload_hook or property (a non-function value).
	Kind  string `json:"kind"`
	Async bool   `json:"async,omitempty"`
	// Form is assign (Mautic.x = ...) or literal (a member of var Mautic = {...} in 1.core.js).
	Form   string `json:"form"`
	Params string `json:"params,omitempty"`
	// Refs counts Mautic.name and Mautic['name'] reads in bundle JS, Twig and PHP (outside the definition).
	Refs int `json:"refs"`
	// RedefinedIn lists later definitions of the same name (the last loaded one wins).
	RedefinedIn []Source `json:"redefined_in,omitempty"`
	Group       string   `json:"group"` // app, libraries, or other (not in the generated bundle files)
	Bundle      string   `json:"bundle"`
	Source      Source   `json:"source"`
}

type JSFile struct {
	Path      string `json:"path"`
	Bundle    string `json:"bundle"`
	Group     string `json:"group"`
	Lines     int    `json:"lines"`
	Functions int    `json:"mautic_members"`
	Note      string `json:"note,omitempty"`
}

type JSHook struct {
	Hook string `json:"hook"`
	// Content is the mauticContent value that selects the hook.
	Content string `json:"mautic_content"`
	// SetBy lists the places that set mauticContent to this value (PHP, Twig, JS).
	SetBy  []Source `json:"set_by"`
	Unload bool     `json:"unload,omitempty"`
	// Refs counts direct calls by name (for example campaignOnLoad calls campaignShareOnLoad).
	Refs   int    `json:"direct_refs"`
	Source Source `json:"source"`
}

type NpmDep struct {
	Package  string   `json:"package"`
	Version  string   `json:"version"`
	Dev      bool     `json:"dev,omitempty"`
	Manifest string   `json:"manifest"`
	Patched  string   `json:"patched_by,omitempty"`
	UsedBy   []string `json:"used_by"`
	// UsedIn counts the Mautic JS and Twig files that call the global API of the package.
	UsedIn int    `json:"api_used_in_files"`
	API    string `json:"api_markers,omitempty"`
}

// --- a small JS tokenizer: enough to find assignments and object members. ---

type jsTok struct {
	kind byte // i ident, p punct, s string, r regex, t template
	text string
	line int
}

func jsLex(src string) []jsTok {
	var out []jsTok
	line := 1
	i := 0
	n := len(src)
	regexOK := func() bool {
		if len(out) == 0 {
			return true
		}
		t := out[len(out)-1]
		if t.kind == 'p' {
			return !strings.Contains(")]}", t.text)
		}
		if t.kind == 'i' {
			switch t.text {
			case "return", "typeof", "case", "do", "else", "in", "of", "new", "delete", "void", "throw":
				return true
			}
		}
		return false
	}
	for i < n {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '/' && i+1 < n && src[i+1] == '/':
			for i < n && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && src[i+1] == '*':
			j := strings.Index(src[i+2:], "*/")
			if j < 0 {
				j = n - i - 2
			}
			line += strings.Count(src[i:i+2+j], "\n")
			i += j + 4
		case c == '\'' || c == '"' || c == '`':
			start, sl := i, line
			i++
			for i < n && src[i] != c {
				if src[i] == '\\' {
					i++
				} else if src[i] == '\n' {
					line++
				}
				i++
			}
			i++
			if i > n {
				i = n
			}
			k := byte('s')
			if c == '`' {
				k = 't'
			}
			out = append(out, jsTok{k, src[start+1 : max(start+1, i-1)], sl})
		case c == '/' && regexOK():
			start := i
			i++
			inClass := false
			for i < n && src[i] != '\n' {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == '[' {
					inClass = true
				} else if src[i] == ']' {
					inClass = false
				} else if src[i] == '/' && !inClass {
					break
				}
				i++
			}
			i++
			for i < n && (isJSIdent(src[i])) {
				i++
			}
			if i > n {
				i = n
			}
			out = append(out, jsTok{'r', src[start:i], line})
		case isJSIdent(c):
			start := i
			for i < n && isJSIdent(src[i]) {
				i++
			}
			out = append(out, jsTok{'i', src[start:i], line})
		default:
			// multi-char punctuators that matter: => == === != !==
			for _, op := range []string{"===", "!==", "==", "!=", "=>", "+=", "-=", "||", "&&", "?."} {
				if strings.HasPrefix(src[i:], op) {
					out = append(out, jsTok{'p', op, line})
					i += len(op)
					goto next
				}
			}
			out = append(out, jsTok{'p', string(c), line})
			i++
		next:
		}
	}
	return out
}

func isJSIdent(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}

func (t jsTok) is(s string) bool { return (t.kind == 'p' || t.kind == 'i') && t.text == s }

// jsValueKind classifies the value that starts at toks[i].
func jsValueKind(toks []jsTok, i int) (kind string, async bool, params string) {
	if i < len(toks) && toks[i].is("async") {
		async = true
		i++
	}
	if i >= len(toks) {
		return "property", async, ""
	}
	if toks[i].is("function") {
		j := i + 1
		if j < len(toks) && toks[j].kind == 'i' {
			j++
		}
		return "function", async, jsParams(toks, j)
	}
	if toks[i].is("(") {
		// arrow function: ( ... ) =>
		d := 0
		for j := i; j < len(toks); j++ {
			if toks[j].is("(") {
				d++
			} else if toks[j].is(")") {
				d--
				if d == 0 {
					if j+1 < len(toks) && toks[j+1].is("=>") {
						return "function", async, jsParams(toks, i)
					}
					break
				}
			}
		}
	}
	if toks[i].kind == 'i' && i+1 < len(toks) && toks[i+1].is("=>") {
		return "function", async, toks[i].text
	}
	return "property", async, ""
}

func jsParams(toks []jsTok, i int) string {
	if i >= len(toks) || !toks[i].is("(") {
		return ""
	}
	var parts []string
	d := 0
	for j := i; j < len(toks); j++ {
		if toks[j].is("(") {
			d++
			if d == 1 {
				continue
			}
		} else if toks[j].is(")") {
			d--
			if d == 0 {
				break
			}
		}
		if toks[j].kind == 'i' && d == 1 && (j == i+1 || toks[j-1].is(",")) {
			parts = append(parts, toks[j].text)
		}
	}
	return strings.Join(parts, ", ")
}

// npmAPI lists, per package, the global API markers that show a use in Mautic code.
// The list is hand-made from the library docs; it is a hint for the port, not proof.
var npmAPI = map[string]string{
	"jquery":                      `mQuery\(|jQuery\(|mQuery\.`,
	"mousetrap":                   `Mousetrap\.`,
	"moment":                      `\bmoment\(`,
	"jquery-form":                 `\.ajaxForm\(|\.ajaxSubmit\(`,
	"jquery.caret":                `\.caret\(`,
	"jquery.cookie":               `\.cookie\(`,
	"jsplumb":                     `jsPlumb`,
	"typeahead.js":                `\.typeahead\(|Bloodhound`,
	"jquery-datetimepicker":       `\.datetimepicker\(`,
	"shufflejs":                   `\bShuffle\b`,
	"@claviska/jquery-minicolors": `\.minicolors\(`,
	"dropzone":                    `Dropzone`,
	"multiselect":                 `\.multiSelect\(`,
	"chart.js":                    `new Chart\(|\bChart\.`,
	"chosen-js":                   `\.chosen\(`,
	"at.js":                       `\.atwho\(`,
	"jvectormap-next":             `\.vectorMap\(`,
	"jquery.quicksearch":          `\.quicksearch\(`,
	"jquery-ui":                   `\.(sortable|draggable|droppable|selectable|resizable|slider)\(`,
	"ckeditor5":                   `ClassicEditor|ckeditor`,
	"vimeo-froogaloop2":           `Froogaloop|froogaloop`,
	"@carbon/pictograms":          `pictograms/`,
}

var (
	jsImportRe     = regexp.MustCompile(`(?:\bfrom\s*|\bimport\s*|\brequire\(\s*)['"]([^'"./][^'"]*)['"]`)
	nodeModPathRe  = regexp.MustCompile(`(?:node_modules/|\{\$nodeModulesDir\}/)(@[\w.\-]+/[\w.\-]+|[\w.\-]+)`)
	mauticRefRe    = regexp.MustCompile(`Mautic(?:\.([A-Za-z_$][\w$]*)|\[\s*['"]([A-Za-z_$][\w$]*)['"]\s*\])`)
	mauticDynRe    = regexp.MustCompile(`Mautic\[\s*([A-Za-z_$][\w$.]*)\s*\+\s*['"](\w+)['"]\s*\]`)
	jsContentRe    = regexp.MustCompile(`mauticContent\s*[:=]\s*['"]([A-Za-z0-9_]+)['"]`)
	phpContentRe   = regexp.MustCompile(`['"]mauticContent['"]\s*=>\s*['"]([A-Za-z0-9_]+)['"]`)
	twigContentRe  = regexp.MustCompile(`set\s+mauticContent\s*=\s*['"]([A-Za-z0-9_]+)['"]`)
	twigContentRe2 = regexp.MustCompile(`mauticContent\s*[:=]\s*['"]([A-Za-z0-9_]+)['"]`)
)

func npmName(spec string) string {
	parts := strings.Split(spec, "/")
	if strings.HasPrefix(spec, "@") && len(parts) > 1 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

func jsGroup(rel string) (string, string) {
	// bundle Assets/js/*.js -> app; Assets/js/libraries/*.js -> libraries; Assets/js/app/*.js -> app (AssetGenerationHelper::findAssets)
	i := strings.Index(rel, "/Assets/js/")
	if i < 0 {
		return "other", ""
	}
	rest := rel[i+len("/Assets/js/"):]
	switch {
	case !strings.Contains(rest, "/"):
		return "app", ""
	case strings.HasPrefix(rest, "libraries/") && strings.Count(rest, "/") == 1:
		return "libraries", ""
	case strings.HasPrefix(rest, "app/") && strings.Count(rest, "/") == 1:
		return "app", ""
	}
	return "other", "not in a directory that AssetGenerationHelper loads"
}

func JS(r *repo.Repo) *Result {
	res := &Result{Kind: "js"}
	type srcFile struct {
		rel, src string
	}
	var jsFiles, twigFiles, buildFiles []srcFile
	walk := func(top string, f func(rel string, d fs.DirEntry)) {
		filepath.WalkDir(filepath.Join(r.Root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if name == "node_modules" || name == "Tests" || name == "vendor" || name == "Demo" || name == ".parcel-cache" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(r.Root, p)
			f(filepath.ToSlash(rel), d)
			return nil
		})
	}
	read := func(rel string) string {
		b, _ := os.ReadFile(filepath.Join(r.Root, rel))
		return string(b)
	}
	for _, top := range []string{"app", "plugins", "themes"} {
		walk(top, func(rel string, d fs.DirEntry) {
			switch {
			case strings.HasSuffix(rel, ".twig"):
				twigFiles = append(twigFiles, srcFile{rel, read(rel)})
			case strings.Contains(rel, "/GrapesJsBuilderBundle/Assets/library/js/") && (strings.HasSuffix(rel, ".js") || strings.HasSuffix(rel, ".ts")):
				if !strings.Contains(rel, "/dist/") {
					buildFiles = append(buildFiles, srcFile{rel, read(rel)})
				}
			case strings.HasPrefix(rel, "app/assets/") && (strings.HasSuffix(rel, ".ts") || strings.HasSuffix(rel, ".js")):
				buildFiles = append(buildFiles, srcFile{rel, read(rel)})
				jsFiles = append(jsFiles, srcFile{rel, read(rel)})
			case strings.HasSuffix(rel, ".js") && (strings.Contains(rel, "/Assets/") || strings.HasPrefix(rel, "themes/")):
				jsFiles = append(jsFiles, srcFile{rel, read(rel)})
			}
		})
	}
	for _, f := range []string{"webpack.config.js"} {
		buildFiles = append(buildFiles, srcFile{f, read(f)})
	}

	var fns []JSFunction
	byName := map[string]int{}
	var files []JSFile
	var hooks []JSHook
	add := func(fn JSFunction) {
		if prev, ok := byName[fn.Name]; ok {
			fns[prev].RedefinedIn = append(fns[prev].RedefinedIn, fn.Source)
			return
		}
		byName[fn.Name] = len(fns)
		fns = append(fns, fn)
	}
	sort.Slice(jsFiles, func(i, j int) bool { return jsFiles[i].rel < jsFiles[j].rel })
	dynamicDispatch := []string{}
	for _, f := range jsFiles {
		group, note := jsGroup(f.rel)
		if strings.HasSuffix(f.rel, ".min.js") {
			note = "minified third-party file"
		}
		bundle := bundleOf(r, f.rel)
		if strings.HasPrefix(f.rel, "themes/") {
			bundle = "(themes)"
		}
		jf := JSFile{Path: f.rel, Bundle: bundle, Group: group, Lines: strings.Count(f.src, "\n") + 1, Note: note}
		if strings.HasSuffix(f.rel, ".min.js") {
			files = append(files, jf)
			continue
		}
		toks := jsLex(f.src)
		for i := 0; i+3 < len(toks); i++ {
			t := toks[i]
			// Mautic.name = value
			if t.is("Mautic") && toks[i+1].is(".") && toks[i+2].kind == 'i' && toks[i+3].is("=") && (i == 0 || !toks[i-1].is(".")) {
				kind, async, params := jsValueKind(toks, i+4)
				name := toks[i+2].text
				fn := JSFunction{Name: name, Kind: kind, Async: async, Form: "assign", Params: params, Group: group, Bundle: bundle, Source: Source{File: f.rel, Line: t.line}}
				if kind == "function" && strings.HasSuffix(name, "OnLoad") {
					fn.Kind = "onload_hook"
				} else if kind == "function" && strings.HasSuffix(name, "OnUnload") {
					fn.Kind = "onunload_hook"
				}
				add(fn)
				jf.Functions++
			}
			// var Mautic = { ... }
			if t.is("var") && toks[i+1].is("Mautic") && toks[i+2].is("=") && toks[i+3].is("{") {
				d := 0
				for j := i + 3; j < len(toks); j++ {
					switch {
					case toks[j].is("{") || toks[j].is("(") || toks[j].is("["):
						d++
					case toks[j].is("}") || toks[j].is(")") || toks[j].is("]"):
						d--
					}
					if d == 0 {
						break
					}
					if d == 1 && (toks[j].kind == 'i' || toks[j].kind == 's') && (toks[j-1].is("{") || toks[j-1].is(",")) && j+1 < len(toks) {
						name := toks[j].text
						var kind, params string
						var async bool
						switch {
						case toks[j+1].is(":"):
							kind, async, params = jsValueKind(toks, j+2)
						case toks[j+1].is("("):
							kind, params = "function", jsParams(toks, j+1)
						default:
							continue
						}
						add(JSFunction{Name: name, Kind: kind, Async: async, Form: "literal", Params: params, Group: group, Bundle: bundle, Source: Source{File: f.rel, Line: toks[j].line}})
						jf.Functions++
					}
				}
			}
		}
		for _, m := range mauticDynRe.FindAllStringSubmatch(f.src, -1) {
			d := f.rel + ": Mautic[" + m[1] + " + '" + m[2] + "']"
			if !slicesContains(dynamicDispatch, d) {
				dynamicDispatch = append(dynamicDispatch, d)
			}
		}
		files = append(files, jf)
	}
	// references
	refs := map[string]int{}
	countRefs := func(src string) {
		for _, m := range mauticRefRe.FindAllStringSubmatchIndex(src, -1) {
			name := ""
			if m[2] >= 0 {
				name = src[m[2]:m[3]]
			} else {
				name = src[m[4]:m[5]]
			}
			// skip the definition itself: Mautic.x = (but not ==)
			rest := strings.TrimLeft(src[m[1]:min(len(src), m[1]+4)], " \t")
			if strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "==") && !strings.HasPrefix(rest, "=>") {
				continue
			}
			refs[name]++
		}
	}
	for _, f := range jsFiles {
		if !strings.HasSuffix(f.rel, ".min.js") {
			countRefs(f.src)
		}
	}
	for _, f := range twigFiles {
		countRefs(f.src)
	}
	for _, p := range r.Paths {
		if !repo.IsTest(p) {
			countRefs(r.Files[p].Src)
		}
	}
	// mauticContent setters
	setters := map[string][]Source{}
	addSetter := func(re *regexp.Regexp, rel, src string) {
		for _, m := range re.FindAllStringSubmatchIndex(src, -1) {
			v := src[m[2]:m[3]]
			setters[v] = append(setters[v], Source{File: rel, Line: strings.Count(src[:m[0]], "\n") + 1})
		}
	}
	for _, p := range r.Paths {
		if !repo.IsTest(p) {
			addSetter(phpContentRe, p, r.Files[p].Src)
		}
	}
	for _, f := range twigFiles {
		addSetter(twigContentRe, f.rel, f.src)
		addSetter(twigContentRe2, f.rel, f.src)
	}
	for _, f := range jsFiles {
		addSetter(jsContentRe, f.rel, f.src)
	}
	// getJsLoadMethodPrefix(): a literal return, or getModelName() (the AbstractStandardFormController default).
	var literalReturn func(c *php.Class, name string) (string, int, bool)
	literalReturn = func(c *php.Class, name string) (string, int, bool) {
		for _, k := range append([]*php.Class{c}, r.Ancestors(c)...) {
			m := k.Method(name)
			if m == nil {
				continue
			}
			toks := methodTokens(k, m)
			for i, t := range toks {
				if !t.Is(php.Ident, "return") || i+1 >= len(toks) {
					continue
				}
				if toks[i+1].Kind == php.String {
					return toks[i+1].Text, t.Line, true
				}
				// return $this->getModelName();
				if i+3 < len(toks) && toks[i+1].Text == "$this" && toks[i+3].Kind == php.Ident {
					return literalReturn(c, toks[i+3].Text)
				}
			}
			return "", 0, false
		}
		return "", 0, false
	}
	for _, c := range prodClasses(r) {
		if c.Abstract {
			continue
		}
		if v, line, ok := literalReturn(c, "getJsLoadMethodPrefix"); ok {
			setters[v] = append(setters[v], Source{File: c.File.Path, Line: line})
		}
	}
	hookContent := map[string]bool{}
	for i := range fns {
		fns[i].Refs = refs[fns[i].Name]
		if fns[i].Kind == "onload_hook" || fns[i].Kind == "onunload_hook" {
			unload := fns[i].Kind == "onunload_hook"
			content := strings.TrimSuffix(strings.TrimSuffix(fns[i].Name, "OnLoad"), "OnUnload")
			hookContent[content] = true
			h := JSHook{Hook: fns[i].Name, Content: content, SetBy: setters[content], Unload: unload, Refs: fns[i].Refs, Source: fns[i].Source}
			if h.SetBy == nil {
				h.SetBy = []Source{}
			}
			hooks = append(hooks, h)
		}
	}
	var contentNoHook []string
	for v := range setters {
		if !hookContent[v] {
			contentNoHook = append(contentNoHook, v)
		}
	}
	sort.Strings(contentNoHook)
	var hooksNoSetter []string
	for _, h := range hooks {
		if len(h.SetBy) == 0 && h.Refs == 0 {
			hooksNoSetter = append(hooksNoSetter, h.Hook)
		}
	}
	var unreferenced []string
	for _, f := range fns {
		if f.Refs == 0 && f.Kind == "function" {
			unreferenced = append(unreferenced, f.Name)
		}
	}

	// npm dependencies
	deps := npmDeps(r, res)
	users := map[string][]string{}
	addUser := func(pkg, who string) {
		for _, u := range users[pkg] {
			if u == who {
				return
			}
		}
		users[pkg] = append(users[pkg], who)
	}
	if v, ok := r.ClassConst("Mautic\\CoreBundle\\Helper\\AssetGenerationHelper", "NODE_MODULES"); ok {
		for _, p := range repo.Strings(v) {
			if strings.HasPrefix(p, "../vendor/") {
				continue
			}
			addUser(npmName(p), "AssetGenerationHelper::NODE_MODULES (media/js/libraries.js)")
		}
	} else {
		res.Gaps = append(res.Gaps, Gap{"js", Source{File: "app/bundles/CoreBundle/Helper/AssetGenerationHelper.php"}, "NODE_MODULES constant not found"})
	}
	for _, p := range r.Paths {
		if repo.IsTest(p) {
			continue
		}
		for _, m := range nodeModPathRe.FindAllStringSubmatch(r.Files[p].Src, -1) {
			addUser(m[1], shortName(strings.TrimSuffix(p, ".php")))
		}
	}
	for _, f := range buildFiles {
		for _, m := range jsImportRe.FindAllStringSubmatch(f.src, -1) {
			addUser(npmName(m[1]), "import in "+f.rel)
		}
	}
	// tool users: a package named in the scripts or in the tool config files next to its manifest.
	for _, d := range deps {
		dir := filepath.Dir(d.Manifest)
		var m struct{ Scripts map[string]string }
		json.Unmarshal([]byte(read(d.Manifest)), &m)
		short := d.Package
		eslintOnly := false
		for _, pre := range []string{"eslint-config-", "eslint-plugin-"} {
			if strings.HasPrefix(short, pre) {
				short, eslintOnly = strings.TrimPrefix(short, pre), true
			}
		}
		word := regexp.MustCompile(`(^|[\s"'/])` + regexp.QuoteMeta(strings.TrimSuffix(short, "-cli")) + `($|[\s"'/])`)
		for _, k := range sortedKeys(m.Scripts) {
			if !eslintOnly && word.MatchString(m.Scripts[k]) {
				addUser(d.Package, d.Manifest+" script "+k)
			}
		}
		for _, cfg := range []string{".eslintrc", ".babelrc", ".parcelrc", ".prettierrc"} {
			if (!eslintOnly || cfg == ".eslintrc") && word.MatchString(read(filepath.Join(dir, cfg))) {
				addUser(d.Package, filepath.ToSlash(filepath.Join(dir, cfg)))
			}
		}
	}
	if cj := read("composer.json"); strings.Contains(cj, "patch-package") {
		addUser("patch-package", "composer.json scripts (npx patch-package)")
	}
	patches := map[string]string{}
	if ents, err := os.ReadDir(filepath.Join(r.Root, "patches")); err == nil {
		for _, e := range ents {
			n := e.Name()
			if i := strings.LastIndex(n, "+"); i > 0 && strings.HasSuffix(n, ".patch") {
				patches[strings.ReplaceAll(n[:i], "+", "/")] = "patches/" + n
			}
		}
	}
	apiSrc := []srcFile{}
	for _, f := range jsFiles {
		if g, _ := jsGroup(f.rel); g != "other" && !strings.Contains(f.rel, "/libraries/") {
			apiSrc = append(apiSrc, f)
		}
	}
	apiSrc = append(apiSrc, twigFiles...)
	for i := range deps {
		d := &deps[i]
		if strings.HasPrefix(d.Package, "@ckeditor/") {
			for _, f := range buildFiles {
				if strings.Contains(f.src, "'"+d.Package+"'") || strings.Contains(f.src, "\""+d.Package+"\"") {
					addUser(d.Package, "import in "+f.rel)
				}
			}
		}
		d.UsedBy = users[d.Package]
		if d.UsedBy == nil {
			d.UsedBy = []string{}
		}
		d.Patched = patches[d.Package]
		if pat, ok := npmAPI[d.Package]; ok && d.Manifest == "package.json" {
			re := regexp.MustCompile(pat)
			d.API = pat
			for _, f := range apiSrc {
				if re.MatchString(f.src) {
					d.UsedIn++
				}
			}
		}
	}
	var depsUnused []string
	for _, d := range deps {
		if len(d.UsedBy) == 0 {
			depsUnused = append(depsUnused, d.Manifest+": "+d.Package)
		}
	}

	res.Items = fns
	res.Count = len(fns)
	res.PerBundle = countBy(fns, func(f JSFunction) string { return f.Bundle })
	kinds := countBy(fns, func(f JSFunction) string { return f.Kind })
	groups := countBy(files, func(f JSFile) string { return f.Group })
	res.Gaps = append(res.Gaps,
		Gap{"js", Source{File: "app/bundles/CoreBundle/Assets/js"}, "the JS is scanned with a small tokenizer: members added by a loop, by mQuery.extend(Mautic, ...) or by Mautic[name] = ... are not listed"},
		Gap{"js", Source{File: "app/bundles/CoreBundle/Assets/js/1a.content.js"}, "hooks are called by name: Mautic[mauticContent + 'OnLoad']; a hook is matched to literal mauticContent values only, values computed at run time (for example $sessionVar.'Contacts') are not matched"},
		Gap{"js", Source{File: "plugins/GrapesJsBuilderBundle/Assets/library/js"}, "the GrapesJS builder is a separate parcel build (ES modules, no Mautic.* globals); its modules are not split into functions, only its npm imports are listed"},
		Gap{"js", Source{File: "app/bundles"}, "refs counts literal Mautic.name text; calls through variables or strings built at run time are not counted, so refs=0 is a hint, not proof of dead code"},
		Gap{"js", Source{File: "plugins/GrapesJsBuilderBundle/package.json"}, "used_by covers imports, scripts and tool config files only; packages loaded by a tool on its own (for example the buffer and process polyfills of parcel, the babel plugins) show no user"},
		Gap{"js", Source{File: "package.json"}, "api_used_in_files uses a hand-made list of global API markers per package (npmAPI in js.go)"},
	)
	sort.Slice(hooks, func(i, j int) bool { return hooks[i].Hook < hooks[j].Hook })
	res.Extra = map[string]any{
		"kinds":                        kinds,
		"files":                        files,
		"file_groups":                  groups,
		"hooks":                        hooks,
		"hooks_without_content_setter": hooksNoSetter,
		"content_without_hook":         contentNoHook,
		"dynamic_dispatch":             dynamicDispatch,
		"unreferenced_functions":       unreferenced,
		"npm_dependencies":             deps,
		"npm_without_user":             depsUnused,
	}
	return res
}

func npmDeps(r *repo.Repo, res *Result) []NpmDep {
	var out []NpmDep
	for _, manifest := range []string{"package.json", "plugins/GrapesJsBuilderBundle/package.json"} {
		b, err := os.ReadFile(filepath.Join(r.Root, manifest))
		if err != nil {
			res.Gaps = append(res.Gaps, Gap{"js", Source{File: manifest}, "not readable: " + err.Error()})
			continue
		}
		var m struct {
			Dependencies    map[string]string `json:"dependencies"`
			DevDependencies map[string]string `json:"devDependencies"`
		}
		if err := json.Unmarshal(b, &m); err != nil {
			res.Gaps = append(res.Gaps, Gap{"js", Source{File: manifest}, "bad JSON: " + err.Error()})
			continue
		}
		for _, dev := range []bool{false, true} {
			src := m.Dependencies
			if dev {
				src = m.DevDependencies
			}
			for _, k := range sortedKeys(src) {
				out = append(out, NpmDep{Package: k, Version: src[k], Dev: dev, Manifest: manifest})
			}
		}
	}
	return out
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
