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

// ComposerDep is one Composer package that the app declares or uses.
type ComposerDep struct {
	Package string `json:"package"`
	// Constraint is the version constraint from the manifest that declares the package ("" when not declared).
	Constraint string   `json:"constraint,omitempty"`
	Locked     string   `json:"locked_version,omitempty"`
	Type       string   `json:"type,omitempty"`
	Dev        bool     `json:"dev,omitempty"`
	DeclaredIn []string `json:"declared_in"`
	// Direct is false for a package that comes in through another package but that app code uses by name.
	Direct     bool     `json:"direct"`
	Namespaces []string `json:"namespaces,omitempty"`
	// UsedBy maps a bundle (or app area) to the number of non-test files that use the package.
	UsedBy     map[string]int `json:"used_by"`
	Files      int            `json:"files"`
	TestFiles  int            `json:"test_files"`
	Classes    []string       `json:"classes_used,omitempty"`
	PathRefs   []string       `json:"path_refs,omitempty"`
	RequiredBy []string       `json:"required_by,omitempty"`
	// GoReplacement is left empty on purpose: the port team fills it.
	GoReplacement string `json:"go_replacement"`
}

type lockPkg struct {
	Name     string            `json:"name"`
	Version  string            `json:"version"`
	Type     string            `json:"type"`
	Require  map[string]string `json:"require"`
	Autoload struct {
		PSR4     map[string]any `json:"psr-4"`
		PSR0     map[string]any `json:"psr-0"`
		Classmap []string       `json:"classmap"`
		Files    []string       `json:"files"`
	} `json:"autoload"`
	dev bool
}

// extUse maps a PHP extension to the function or class names that need it.
var extUse = map[string]*regexp.Regexp{
	"ext-imap":     regexp.MustCompile(`^imap_\w+$`),
	"ext-zip":      regexp.MustCompile(`^Zip(Archive|Stream)$`),
	"ext-iconv":    regexp.MustCompile(`^iconv(_\w+)?$`),
	"ext-zlib":     regexp.MustCompile(`^(gz(encode|decode|compress|uncompress|inflate|deflate|open|file)|zlib_\w+)$`),
	"ext-pdo":      regexp.MustCompile(`^PDO(Exception|Statement)?$`),
	"ext-mbstring": regexp.MustCompile(`^mb_\w+$`),
	"ext-curl":     regexp.MustCompile(`^curl_\w+$`),
	"ext-gd":       regexp.MustCompile(`^image(create\w*|png|jpeg|gif|webp|destroy|copy\w*|sx|sy)$`),
	"ext-intl":     regexp.MustCompile(`^(Collator|NumberFormatter|IntlDateFormatter|Normalizer|Locale)$`),
	"ext-openssl":  regexp.MustCompile(`^openssl_\w+$`),
}

// configKeys maps a framework config key to the package that it needs.
// These packages have no class use: the framework reads the config key.
var configKeys = map[string]string{
	"asset_mapper": "symfony/asset-mapper",
	"rate_limiter": "symfony/rate-limiter",
	"monolog":      "symfony/monolog-bundle",
}

var (
	fqcnStringRe = regexp.MustCompile(`^\\?[A-Za-z_][A-Za-z0-9_]*(\\[A-Za-z_][A-Za-z0-9_]*)+$`)
	vendorPathRe = regexp.MustCompile(`vendor/([a-z0-9_.\-]+/[a-z0-9_.\-]+)`)
	classmapRe   = regexp.MustCompile(`'((?:[^'\\]|\\.)+)' => \$vendorDir \. '/([^/]+/[^/]+)/([^']*)'`)
)

// unitOf names the bundle of a path, or the app area (app/config, app/migrations, ...).
func unitOf(r *repo.Repo, p string) string {
	if b := r.BundleOfPath(p); b != nil {
		return b.Name
	}
	if rest, ok := strings.CutPrefix(p, "app/"); ok {
		if i := strings.Index(rest, "/"); i > 0 {
			return "app/" + rest[:i]
		}
		return "app"
	}
	return "(" + strings.SplitN(p, "/", 2)[0] + ")"
}

// fileRefs returns the FQCNs and function names that a PHP file names: use imports,
// qualified or aliased identifiers, and strings that look like a FQCN.
func fileRefs(f *php.File) map[string]bool {
	out := map[string]bool{}
	for _, u := range f.UseList {
		out[u] = true
	}
	for _, u := range f.FuncUses {
		out[u] = true
	}
	p := php.NewParser(f, nil)
	toks := f.Toks
	for i, t := range toks {
		switch t.Kind {
		case php.Ident:
			if i > 0 && toks[i-1].Is(php.Ident, "namespace") {
				continue
			}
			if i > 0 && (toks[i-1].Is(php.Punct, "->") || toks[i-1].Is(php.Punct, "?->") || toks[i-1].Is(php.Punct, "::")) {
				continue
			}
			name := t.Text
			if strings.Contains(name, "\\") {
				out[p.ResolveClass(name)] = true
				continue
			}
			if full, ok := f.Uses[strings.ToLower(name)]; ok {
				out[full] = true
				continue
			}
			// a global name: keep it for the psr-0 global classes and the extension checks
			if f.Namespace == "" || i+1 < len(toks) && toks[i+1].Is(php.Punct, "(") {
				out[name] = true
			}
		case php.String:
			if fqcnStringRe.MatchString(t.Text) {
				out[strings.TrimPrefix(strings.ReplaceAll(t.Text, `\\`, `\`), `\`)] = true
			}
		}
	}
	return out
}

func Composer(r *repo.Repo) *Result {
	res := &Result{Kind: "composer"}
	read := func(rel string) []byte {
		b, _ := os.ReadFile(filepath.Join(r.Root, rel))
		return b
	}
	// manifests
	manifests := []string{"composer.json", "app/composer.json"}
	if m, _ := filepath.Glob(filepath.Join(r.Root, "plugins", "*", "composer.json")); m != nil {
		for _, p := range m {
			rel, _ := filepath.Rel(r.Root, p)
			manifests = append(manifests, filepath.ToSlash(rel))
		}
	}
	deps := map[string]*ComposerDep{}
	get := func(name string) *ComposerDep {
		d := deps[name]
		if d == nil {
			d = &ComposerDep{Package: name, UsedBy: map[string]int{}, DeclaredIn: []string{}}
			deps[name] = d
		}
		return d
	}
	for _, mf := range manifests {
		var m struct {
			Name       string            `json:"name"`
			Require    map[string]string `json:"require"`
			RequireDev map[string]string `json:"require-dev"`
		}
		if err := json.Unmarshal(read(mf), &m); err != nil {
			res.Gaps = append(res.Gaps, Gap{"composer", Source{File: mf}, "not readable: " + err.Error()})
			continue
		}
		for _, dev := range []bool{false, true} {
			src := m.Require
			if dev {
				src = m.RequireDev
			}
			for _, k := range sortedKeys(src) {
				if k == "mautic/core-lib" {
					continue // the path repository app/, itself
				}
				d := get(k)
				d.Direct = true
				d.DeclaredIn = append(d.DeclaredIn, mf)
				if d.Constraint == "" || mf == "app/composer.json" {
					d.Constraint = src[k]
					d.Dev = dev
				}
			}
		}
	}
	// lock: namespaces, versions, reverse requirements
	var lock struct {
		Packages    []lockPkg `json:"packages"`
		PackagesDev []lockPkg `json:"packages-dev"`
	}
	if err := json.Unmarshal(read("composer.lock"), &lock); err != nil {
		res.Gaps = append(res.Gaps, Gap{"composer", Source{File: "composer.lock"}, "not readable, namespaces unknown: " + err.Error()})
	}
	for i := range lock.PackagesDev {
		lock.PackagesDev[i].dev = true
	}
	all := append(lock.Packages, lock.PackagesDev...)
	type prefix struct{ ns, pkg string }
	var prefixes []prefix
	locked := map[string]lockPkg{}
	reqBy := map[string][]string{}
	for _, p := range all {
		locked[p.Name] = p
		for ns := range p.Autoload.PSR4 {
			if !strings.Contains(ns, "\\Tests\\") {
				prefixes = append(prefixes, prefix{ns, p.Name})
			}
		}
		for ns := range p.Autoload.PSR0 {
			if !strings.Contains(ns, "\\Tests\\") {
				prefixes = append(prefixes, prefix{ns, p.Name})
			}
		}
		for q := range p.Require {
			reqBy[q] = append(reqBy[q], p.Name)
		}
	}
	sort.Slice(prefixes, func(i, j int) bool { return len(prefixes[i].ns) > len(prefixes[j].ns) })
	// The generated class map (vendor/composer/autoload_classmap.php) names the file of each class,
	// so it settles prefixes that two packages share (Illuminate\Support\ is in 3 packages)
	// and the classmap-only packages. Without vendor/ the psr-4/psr-0 prefixes are the fallback.
	classmap := map[string]string{}
	if b := read("vendor/composer/autoload_classmap.php"); b != nil {
		for _, m := range classmapRe.FindAllStringSubmatch(string(b), -1) {
			// polyfill stubs declare PHP built-in classes (Attribute, Stringable, ...): the built-in wins
			if _, ok := locked[m[2]]; ok && !strings.Contains(m[3], "stubs/") {
				classmap[strings.ReplaceAll(m[1], `\\`, `\`)] = m[2]
			}
		}
	} else {
		res.Gaps = append(res.Gaps, Gap{"composer", Source{File: "vendor/composer/autoload_classmap.php"}, "vendor/ is missing: classes of classmap-only packages (for example ip2location, jumbojett/openid-connect-php, studio-42/elfinder) are not matched, and a prefix that two packages share goes to one of them"})
	}
	pkgOf := func(name string) string {
		if p, ok := classmap[name]; ok {
			return p
		}
		for _, p := range prefixes {
			if !strings.HasPrefix(name, p.ns) {
				continue
			}
			// a psr-0 prefix without a trailing separator must end at a separator
			if !strings.HasSuffix(p.ns, "\\") && len(name) > len(p.ns) && name[len(p.ns)] != '_' && name[len(p.ns)] != '\\' {
				continue
			}
			return p.pkg
		}
		return ""
	}
	// app code references
	classes := map[string]map[string]bool{}
	files := map[string]map[string]bool{}
	tests := map[string]int{}
	for _, path := range r.Paths {
		f := r.Files[path]
		seen := map[string]bool{}
		for i, t := range f.Toks {
			if t.Kind != php.String {
				continue
			}
			// a package named by its Composer name, for example InstalledVersions::getInstallPath('dicebear/styles')
			if _, ok := locked[t.Text]; ok && t.Text != "mautic/core-lib" {
				seen[t.Text] = true
			}
			// a container extension key in app/config or a bundle Config file
			if pkg, ok := configKeys[t.Text]; ok && (strings.HasPrefix(path, "app/config/") || strings.Contains(path, "/Config/")) && i+1 < len(f.Toks) && f.Toks[i+1].Is(php.Punct, "=>") {
				seen[pkg] = true
			}
		}
		for ref := range fileRefs(f) {
			if r.Class(ref) != nil {
				continue // a class of the app itself
			}
			pkg := pkgOf(ref)
			if pkg == "mautic/core-lib" {
				continue
			}
			if pkg == "" {
				for ext, re := range extUse {
					if re.MatchString(ref) {
						pkg = ext
					}
				}
			}
			if pkg == "" {
				continue
			}
			if !strings.HasPrefix(pkg, "ext-") {
				if classes[pkg] == nil {
					classes[pkg] = map[string]bool{}
				}
				if !repo.IsTest(path) {
					classes[pkg][ref] = true
				}
			}
			seen[pkg] = true
		}
		for pkg := range seen {
			if repo.IsTest(path) {
				tests[pkg]++
				continue
			}
			if files[pkg] == nil {
				files[pkg] = map[string]bool{}
			}
			files[pkg][path] = true
		}
	}
	// vendor/ path references in non-PHP sources (Twig, JS, SCSS, YAML) and PHP strings
	pathRefs := map[string]map[string]bool{}
	for _, top := range []string{"app", "plugins", "themes"} {
		filepath.WalkDir(filepath.Join(r.Root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if n := d.Name(); n == "node_modules" || n == "vendor" || n == "Tests" || n == "dist" || n == "cache" {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(p)
			if ext != ".php" && ext != ".twig" && ext != ".js" && ext != ".scss" && ext != ".yaml" && ext != ".yml" && ext != ".css" {
				return nil
			}
			if strings.HasSuffix(p, ".min.js") {
				return nil
			}
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(r.Root, p)
			rel = filepath.ToSlash(rel)
			for _, m := range vendorPathRe.FindAllStringSubmatch(string(b), -1) {
				if _, ok := locked[m[1]]; !ok {
					continue
				}
				if pathRefs[m[1]] == nil {
					pathRefs[m[1]] = map[string]bool{}
				}
				pathRefs[m[1]][rel] = true
			}
			return nil
		})
	}
	for pkg := range files {
		get(pkg)
	}
	for pkg := range pathRefs {
		get(pkg)
	}
	for pkg := range tests {
		if deps[pkg] == nil && locked[pkg].Name != "" {
			get(pkg)
		}
	}
	var items []ComposerDep
	for _, name := range sortedKeys(deps) {
		d := deps[name]
		if p, ok := locked[name]; ok {
			d.Locked, d.Type = p.Version, p.Type
			if !d.Direct {
				d.Dev = p.dev
			}
			for ns := range p.Autoload.PSR4 {
				d.Namespaces = append(d.Namespaces, ns)
			}
			for ns := range p.Autoload.PSR0 {
				d.Namespaces = append(d.Namespaces, ns)
			}
			sort.Strings(d.Namespaces)
		} else if name == "php" || strings.HasPrefix(name, "ext-") {
			d.Type = "platform"
		}
		for f := range files[name] {
			d.UsedBy[unitOf(r, f)]++
		}
		for f := range pathRefs[name] {
			d.PathRefs = append(d.PathRefs, f)
			if !files[name][f] {
				d.UsedBy[unitOf(r, f)]++
			}
		}
		sort.Strings(d.PathRefs)
		d.Files = len(files[name])
		d.TestFiles = tests[name]
		d.Classes = sortedKeys(classes[name])
		d.RequiredBy = reqBy[name]
		sort.Strings(d.RequiredBy)
		items = append(items, *d)
	}
	// summaries
	var unusedDirect, undeclared, testOnly []string
	for _, d := range items {
		used := len(d.UsedBy) > 0
		switch {
		case d.Direct && !used && d.TestFiles == 0 && d.Type != "platform" && d.Package != "php":
			unusedDirect = append(unusedDirect, d.Package)
		case !d.Direct && used:
			undeclared = append(undeclared, d.Package)
		}
		if d.Direct && !used && d.TestFiles > 0 && !d.Dev {
			testOnly = append(testOnly, d.Package)
		}
	}
	perBundle := map[string]int{}
	for _, d := range items {
		for u := range d.UsedBy {
			perBundle[u]++
		}
	}
	direct := 0
	for _, d := range items {
		if d.Direct {
			direct++
		}
	}
	res.Items = items
	res.Count = len(items)
	res.PerBundle = perBundle
	res.Gaps = append(res.Gaps,
		Gap{"composer", Source{File: "composer.lock"}, "a class is matched to a package by the vendor class map when vendor/ exists, else by the longest psr-4/psr-0 prefix in composer.lock; the class map comes from the vendor/ in the working tree, which can differ from composer.lock"},
		Gap{"composer", Source{File: "app"}, "use is found from use imports, qualified names, aliased names and FQCN-like strings; a class named only in a dynamic string (for example 'Symfony\\\\...'.$x) or by a container service id is not counted"},
		Gap{"composer", Source{File: "app"}, "Twig filters and functions that come from a package (for example twig/string-extra) and YAML service definitions are not linked to the package"},
		Gap{"composer", Source{File: "composer.json"}, "Composer plugins (composer/installers, cweagans/composer-patches) and metapackages have no code use by design"},
		Gap{"composer", Source{File: "app/config/config.php"}, "framework config keys that need a package are matched with a hand-made list (configKeys in composer.go); other packages that the framework loads on its own (symfony/expression-language, symfony/css-selector, symfony/doctrine-messenger by DSN, php-http/guzzle7-adapter, barryvdh/elfinder-flysystem-driver) show no use"},
		Gap{"composer", Source{File: "app/composer.json"}, "ext-* use is matched with a hand-made list of functions and classes (extUse in composer.go)"},
	)
	res.Extra = map[string]any{
		"direct_total":           direct,
		"locked_total":           len(lock.Packages),
		"locked_dev_total":       len(lock.PackagesDev),
		"direct_without_use":     unusedDirect,
		"used_but_not_declared":  undeclared,
		"prod_dep_used_in_tests": testOnly,
		"manifests":              manifests,
	}
	return res
}
