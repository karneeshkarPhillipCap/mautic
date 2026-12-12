// Package extract holds one extractor per inventory kind.
package extract

import (
	"sort"
	"strings"

	"mauticinventory/internal/php"
	"mauticinventory/internal/repo"
)

// Source points at the place in the repo an item comes from.
type Source struct {
	File string `json:"file"`
	Line int    `json:"line,omitempty"`
}

// Gap is a known limit of an extractor, found while it ran.
type Gap struct {
	Kind   string `json:"kind"`
	Source Source `json:"source"`
	Note   string `json:"note"`
}

// Result is what one extractor returns.
type Result struct {
	Kind  string
	Items any
	Count int
	// PerBundle counts items per bundle name.
	PerBundle map[string]int
	Gaps      []Gap
	// Extra keeps more top-level sections for the JSON file.
	Extra map[string]any
}

// Extractor builds one kind of inventory.
type Extractor struct {
	Name string
	Desc string
	Run  func(r *repo.Repo) *Result
}

// All lists the extractors in output order.
func All() []Extractor {
	return []Extractor{
		{"routes", "HTTP routes: config routes, #[Route] attributes, API Platform operations", Routes},
		{"ajax", "AJAX actions reachable through /s/ajax?action=bundle:method", Ajax},
		{"commands", "Console commands with options and arguments", Commands},
		{"entities", "Doctrine entities with columns, associations and indexes", Entities},
		{"events", "Event name constants and their listeners", Events},
		{"twig", "Twig templates and custom Twig functions, filters and tests", Twig},
		{"forms", "Symfony form types, fields and form event listeners", Forms},
		{"permissions", "Permission classes with bitwise levels", Permissions},
		{"parameters", "Config parameters with defaults", Parameters},
		{"js", "Frontend Mautic.* functions, OnLoad hooks and npm dependencies", JS},
		{"composer", "Composer dependencies and the bundles that use them", Composer},
		{"translations", "Translation INI files and key counts", Translations},
	}
}

// classFile returns the source of a class.
func classSource(c *php.Class) Source { return Source{File: c.File.Path, Line: c.Line} }

func bundleOf(r *repo.Repo, path string) string {
	if b := r.BundleOfPath(path); b != nil {
		return b.Name
	}
	return "(app)"
}

func countBy[T any](items []T, key func(T) string) map[string]int {
	m := map[string]int{}
	for _, it := range items {
		m[key(it)]++
	}
	return m
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// hasAttr returns the first attribute with this FQCN or short name.
func findAttrs(attrs []php.Attribute, names ...string) []php.Attribute {
	var out []php.Attribute
	for _, a := range attrs {
		for _, n := range names {
			if a.Name == n || (!strings.Contains(n, "\\") && a.Short == n) {
				out = append(out, a)
				break
			}
		}
	}
	return out
}

// prodClasses returns the classes outside test code, sorted.
func prodClasses(r *repo.Repo) []*php.Class {
	var out []*php.Class
	for _, c := range r.SortedClasses() {
		if !repo.IsTest(c.File.Path) {
			out = append(out, c)
		}
	}
	return out
}

func shortName(fqcn string) string { return fqcn[strings.LastIndex(fqcn, "\\")+1:] }

// methodTokens returns the token slice of a method body.
func methodTokens(c *php.Class, m *php.Method) []php.Token {
	if m == nil || m.BodyEnd <= m.BodyStart {
		return nil
	}
	return c.File.Toks[m.BodyStart:m.BodyEnd]
}

// configFiles returns the parsed Config/config.php of each bundle that has a non-empty one.
func configFiles(r *repo.Repo) []struct {
	Bundle *repo.Bundle
	File   *php.File
	Value  *repo.Array
} {
	var out []struct {
		Bundle *repo.Bundle
		File   *php.File
		Value  *repo.Array
	}
	for _, b := range r.Bundles {
		f := r.Files[b.Dir+"/Config/config.php"]
		if f == nil || f.Return == nil {
			continue
		}
		v, _ := r.Eval(f.Return, repo.Ctx{File: f}).(*repo.Array)
		out = append(out, struct {
			Bundle *repo.Bundle
			File   *php.File
			Value  *repo.Array
		}{b, f, v})
	}
	return out
}

// arr returns a sub-array, or nil.
func arr(a *repo.Array, key string) *repo.Array {
	v, _ := a.Get(key)
	x, _ := v.(*repo.Array)
	return x
}

// findArrayItem returns the array literal item for a key path, to get its source line.
func findArrayItem(e php.Expr, path ...string) *php.ArrayItem {
	a, ok := e.(*php.ArrayLit)
	if !ok || len(path) == 0 {
		return nil
	}
	for i := range a.Items {
		it := &a.Items[i]
		if l, ok := it.Key.(*php.Lit); ok {
			if s, ok := l.Val.(string); ok && s == path[0] {
				if len(path) == 1 {
					return it
				}
				return findArrayItem(it.Val, path[1:]...)
			}
		}
	}
	return nil
}

func lineOf(e php.Expr, path ...string) int {
	if it := findArrayItem(e, path...); it != nil {
		if it.Key != nil {
			return it.Key.Line()
		}
		return it.Val.Line()
	}
	return 0
}
