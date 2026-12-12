package extract

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"mauticinventory/internal/repo"
)

// TranslationFile is one INI catalogue file: {dir}/Translations/{locale}/{domain}.ini.
type TranslationFile struct {
	Path   string `json:"path"`
	Bundle string `json:"bundle"`
	Locale string `json:"locale"`
	Domain string `json:"domain"`
	Keys   int    `json:"keys"`
	// DupKeys lists keys set twice in the same file (parse_ini_string keeps the last one).
	DupKeys []string `json:"duplicate_keys,omitempty"`
	// Placeholders counts the values with %name% parameters.
	Placeholders int `json:"values_with_placeholders"`
	// Plurals counts the values in the Symfony plural form (a|b or {0} ...).
	Plurals int `json:"plural_values"`
	// BadLines lists lines that are not a key, a comment or a blank line.
	BadLines []int `json:"bad_lines,omitempty"`
}

var (
	iniKeyRe       = regexp.MustCompile(`^\s*([A-Za-z0-9_.\-]+)\s*=\s*(.*)$`)
	placeholderRe  = regexp.MustCompile(`%[A-Za-z0-9_.\-]+%`)
	pluralRe       = regexp.MustCompile(`^\s*(\{\d+\}|\[\d+,\s*(\d+|Inf)\]|\]\d+,\s*(\d+|Inf)\[)|[^|]\|[^|]`)
	langPackDirRe  = regexp.MustCompile(`^[a-z]{2,3}(_[A-Z][A-Za-z]{1,3})?$`)
	translationsRe = regexp.MustCompile(`(^|/)(Translations|translations)/([^/]+)/([^/]+)\.ini$`)
)

// parseINI reads an INI file the way Mautic uses it: key = "value" or key = 'value', one per line,
// where a quoted value may span lines.
func parseINI(src string) (keys map[string]string, order []string, dups []string, bad []int) {
	keys = map[string]string{}
	lines := strings.Split(src, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		t := strings.TrimSpace(line)
		if t == "" || t[0] == ';' || t[0] == '#' || t[0] == '[' && strings.HasSuffix(t, "]") {
			continue
		}
		m := iniKeyRe.FindStringSubmatch(line)
		if m == nil {
			bad = append(bad, i+1)
			continue
		}
		val := strings.TrimSpace(m[2])
		if q := firstByte(val); q == '"' || q == '\'' {
			// collect until the closing quote (not escaped)
			for !closedQuote(val, q) && i+1 < len(lines) {
				i++
				val += "\n" + strings.TrimRight(lines[i], "\r")
			}
			val = strings.TrimSpace(val)
			val = strings.TrimSuffix(val, ";")
			if len(val) >= 2 {
				val = val[1 : len(val)-1]
			}
		}
		if _, ok := keys[m[1]]; ok {
			dups = append(dups, m[1])
		} else {
			order = append(order, m[1])
		}
		keys[m[1]] = val
	}
	return
}

func firstByte(s string) byte {
	if s == "" {
		return 0
	}
	return s[0]
}

func closedQuote(v string, q byte) bool {
	v = strings.TrimSuffix(strings.TrimSpace(v), ";")
	if len(v) < 2 || v[len(v)-1] != q {
		return false
	}
	// count the backslashes before the last quote
	n := 0
	for j := len(v) - 2; j >= 0 && v[j] == '\\'; j-- {
		n++
	}
	return n%2 == 0
}

func Translations(r *repo.Repo) *Result {
	res := &Result{Kind: "translations"}
	var files []TranslationFile
	type keyOwner struct{ bundle, file string }
	owners := map[string]map[string][]keyOwner{} // locale|domain -> key -> owners
	valuesEN := map[string]string{}
	for _, top := range []string{"app/bundles", "plugins", "themes", "translations"} {
		filepath.WalkDir(filepath.Join(r.Root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if n := d.Name(); n == "node_modules" || n == "Tests" || n == "vendor" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(r.Root, p)
			rel = filepath.ToSlash(rel)
			m := translationsRe.FindStringSubmatch(rel)
			if m == nil {
				return nil
			}
			b, _ := os.ReadFile(p)
			keys, order, dups, bad := parseINI(string(b))
			unit := bundleOf(r, rel)
			if strings.HasPrefix(rel, "themes/") {
				unit = "theme:" + strings.Split(rel, "/")[1]
			} else if strings.HasPrefix(rel, "translations/") {
				unit = "(translations)"
			}
			tf := TranslationFile{Path: rel, Bundle: unit, Locale: m[3], Domain: m[4], Keys: len(order), DupKeys: dups, BadLines: bad}
			for _, k := range order {
				v := keys[k]
				if placeholderRe.MatchString(v) {
					tf.Placeholders++
				}
				if pluralRe.MatchString(v) && !strings.Contains(v, "<") {
					tf.Plurals++
				}
				ld := tf.Locale + "|" + tf.Domain
				if owners[ld] == nil {
					owners[ld] = map[string][]keyOwner{}
				}
				owners[ld][k] = append(owners[ld][k], keyOwner{unit, rel})
				if tf.Locale == "en_US" {
					valuesEN[tf.Domain+"|"+k] = v
				}
			}
			if len(bad) > 0 {
				res.Gaps = append(res.Gaps, Gap{"translations", Source{File: rel, Line: bad[0]}, "line that is not key = value; parse_ini_string may reject the file"})
			}
			files = append(files, tf)
			return nil
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	// totals
	perBundle := map[string]int{}
	perLocale := map[string]int{}
	perDomain := map[string]int{}
	perBundleLocale := map[string]map[string]int{}
	total, totalEN := 0, 0
	for _, f := range files {
		total += f.Keys
		perLocale[f.Locale] += f.Keys
		perDomain[f.Domain] += f.Keys
		if f.Locale == "en_US" {
			perBundle[f.Bundle] += f.Keys
			totalEN += f.Keys
		}
		if perBundleLocale[f.Bundle] == nil {
			perBundleLocale[f.Bundle] = map[string]int{}
		}
		perBundleLocale[f.Bundle][f.Locale] += f.Keys
	}
	// keys set in more than one bundle for the same locale and domain (the bundle loaded last wins)
	type crossDup struct {
		Locale  string   `json:"locale"`
		Domain  string   `json:"domain"`
		Key     string   `json:"key"`
		Bundles []string `json:"bundles"`
	}
	var cross []crossDup
	for _, ld := range sortedKeys(owners) {
		for _, k := range sortedKeys(owners[ld]) {
			o := owners[ld][k]
			if len(o) < 2 {
				continue
			}
			var bs []string
			for _, x := range o {
				bs = append(bs, x.bundle)
			}
			parts := strings.SplitN(ld, "|", 2)
			cross = append(cross, crossDup{parts[0], parts[1], k, bs})
		}
	}
	// locale coverage: for a non-en_US file, the share of the en_US keys of the same bundle and domain it has
	enKeys := map[string]map[string]bool{}
	for ld, km := range owners {
		parts := strings.SplitN(ld, "|", 2)
		if parts[0] != "en_US" {
			continue
		}
		for k, o := range km {
			for _, x := range o {
				id := x.bundle + "|" + parts[1]
				if enKeys[id] == nil {
					enKeys[id] = map[string]bool{}
				}
				enKeys[id][k] = true
			}
		}
	}
	type coverage struct {
		File    string `json:"file"`
		Keys    int    `json:"keys"`
		EnUS    int    `json:"en_us_keys"`
		Missing int    `json:"missing_vs_en_us"`
		Extra   int    `json:"not_in_en_us"`
	}
	var cov []coverage
	for _, f := range files {
		if f.Locale == "en_US" {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(r.Root, f.Path))
		keys, _, _, _ := parseINI(string(b))
		en := enKeys[f.Bundle+"|"+f.Domain]
		c := coverage{File: f.Path, Keys: f.Keys, EnUS: len(en)}
		for k := range en {
			if _, ok := keys[k]; !ok {
				c.Missing++
			}
		}
		for k := range keys {
			if !en[k] {
				c.Extra++
			}
		}
		cov = append(cov, c)
	}
	// literal use of the en_US keys in code: a hint for dead keys
	used := map[string]bool{}
	scan := func(src string) {
		for _, m := range transLiteralRe.FindAllStringSubmatch(src, -1) {
			used[m[1]] = true
		}
	}
	for _, p := range r.Paths {
		if !repo.IsTest(p) {
			scan(r.Files[p].Src)
		}
	}
	for _, top := range []string{"app", "plugins", "themes"} {
		filepath.WalkDir(filepath.Join(r.Root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if n := d.Name(); n == "node_modules" || n == "Tests" || n == "vendor" || n == "dist" || n == "cache" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(p, ".twig") || strings.HasSuffix(p, ".js") && !strings.HasSuffix(p, ".min.js") {
				b, _ := os.ReadFile(p)
				scan(string(b))
			}
			return nil
		})
	}
	literalUnused := 0
	byPrefix := map[string]int{}
	for id := range valuesEN {
		k := strings.SplitN(id, "|", 2)[1]
		if !used[k] {
			literalUnused++
			parts := strings.Split(k, ".")
			if len(parts) > 2 {
				byPrefix[strings.Join(parts[:2], ".")]++
			}
		}
	}
	res.Items = files
	res.Count = len(files)
	res.PerBundle = perBundle
	res.Gaps = append(res.Gaps,
		Gap{"translations", Source{File: "app/bundles/CoreBundle/Loader/TranslationLoader.php"}, "the run-time order is: bundle Translations, the current theme translations, the translations/ dir (language packs), then translations/overrides; only the files in the repo are counted, language packs that are installed at run time are not"},
		Gap{"translations", Source{File: "app/bundles"}, "keys without literal use is a hint only: many keys are built at run time (for example 'mautic.lead.field.'.$type), so it is not a dead-key list"},
		Gap{"translations", Source{File: "app/bundles"}, "the INI parser is a small reimplementation of parse_ini_string for the key = \"value\" form; INI sections and the special values (true, null, constants) are not decoded"},
	)
	res.Extra = map[string]any{
		"keys_total":                  total,
		"keys_en_us":                  totalEN,
		"files_total":                 len(files),
		"per_locale_keys":             perLocale,
		"per_domain_keys":             perDomain,
		"per_bundle_locale_keys":      perBundleLocale,
		"cross_bundle_duplicate_keys": cross,
		"locale_coverage":             cov,
		"en_us_keys_without_literal_use": map[string]any{
			"count":            literalUnused,
			"by_key_prefix":    byPrefix,
			"note":             "keys not found as a literal string in PHP, Twig or JS; see gaps",
			"literal_keys_hit": len(used),
		},
	}
	return res
}

var transLiteralRe = regexp.MustCompile(`['"]([a-z][A-Za-z0-9_\-]*(?:\.[A-Za-z0-9_\-]+)+)['"]`)
