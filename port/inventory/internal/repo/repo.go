// Package repo indexes the Mautic source tree: every PHP file, every class,
// the bundle each file belongs to, and a constant evaluator.
package repo

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"mauticinventory/internal/php"
)

// Bundle is one Symfony bundle of Mautic: a core bundle under app/bundles
// or a plugin under plugins.
type Bundle struct {
	Name      string // directory name, e.g. EmailBundle, MauticFocusBundle
	Dir       string // repo-relative directory
	Plugin    bool
	Namespace string // Mautic\EmailBundle or MauticPlugin\MauticFocusBundle
}

type Repo struct {
	Root    string
	Bundles []*Bundle
	byName  map[string]*Bundle
	Files   map[string]*php.File  // repo-relative path -> file
	Paths   []string              // sorted repo-relative paths of parsed PHP files
	Classes map[string]*php.Class // lower-case FQCN -> class
	// ParseErrors lists parse errors per file.
	ParseErrors map[string][]string
	constCache  map[string]Value
	constBusy   map[string]bool
}

// Load parses every PHP file under app/ (bundles, config, middlewares, migrations)
// and plugins/. Tests are parsed too but marked by IsTest.
func Load(root string) (*Repo, error) {
	r := &Repo{
		Root: root, byName: map[string]*Bundle{}, Files: map[string]*php.File{},
		Classes: map[string]*php.Class{}, ParseErrors: map[string][]string{},
		constCache: map[string]Value{}, constBusy: map[string]bool{},
	}
	for _, spec := range []struct {
		dir    string
		plugin bool
		ns     string
	}{{"app/bundles", false, "Mautic"}, {"plugins", true, "MauticPlugin"}} {
		entries, err := os.ReadDir(filepath.Join(root, spec.dir))
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if !e.IsDir() || !strings.HasSuffix(e.Name(), "Bundle") {
				continue
			}
			b := &Bundle{Name: e.Name(), Dir: spec.dir + "/" + e.Name(), Plugin: spec.plugin, Namespace: spec.ns + "\\" + e.Name()}
			r.Bundles = append(r.Bundles, b)
			r.byName[b.Name] = b
		}
	}
	var paths []string
	for _, d := range []string{"app", "plugins"} {
		err := filepath.WalkDir(filepath.Join(root, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				n := e.Name()
				if n == "node_modules" || n == "vendor" || n == "cache" || n == "logs" || n == "assets" && d == "app" && filepath.Dir(p) == filepath.Join(root, "app") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(p, ".php") {
				rel, _ := filepath.Rel(root, p)
				paths = append(paths, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(paths)
	r.Paths = paths
	files := make([]*php.File, len(paths))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for i, p := range paths {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, p string) {
			defer wg.Done()
			defer func() { <-sem }()
			f, err := php.ParseFile(filepath.Join(root, p))
			if err != nil {
				f = &php.File{Path: p, Errors: []string{err.Error()}}
			}
			f.Path = p
			files[i] = f
		}(i, p)
	}
	wg.Wait()
	for i, p := range paths {
		f := files[i]
		r.Files[p] = f
		if len(f.Errors) > 0 {
			r.ParseErrors[p] = f.Errors
		}
		for _, c := range f.Classes {
			if c.FQCN == "" {
				continue
			}
			key := strings.ToLower(c.FQCN)
			// Prefer non-test definitions when names clash.
			if old, ok := r.Classes[key]; ok && !IsTest(old.File.Path) && IsTest(p) {
				continue
			}
			r.Classes[key] = c
		}
	}
	return r, nil
}

// IsTest reports whether a repo-relative path is test code.
func IsTest(p string) bool {
	return strings.Contains(p, "/Tests/") || strings.Contains(p, "/Test/") || strings.HasSuffix(p, "Test.php")
}

// BundleOfPath returns the bundle that holds a repo-relative path, or nil.
func (r *Repo) BundleOfPath(p string) *Bundle {
	for _, b := range r.Bundles {
		if strings.HasPrefix(p, b.Dir+"/") {
			return b
		}
	}
	return nil
}

// BundleOfClass returns the bundle name that a FQCN belongs to, by namespace.
// It returns "" for classes outside Mautic bundles.
func (r *Repo) BundleOfClass(fqcn string) string {
	fqcn = strings.TrimPrefix(fqcn, "\\")
	parts := strings.Split(fqcn, "\\")
	if len(parts) < 2 {
		return ""
	}
	if parts[0] == "Mautic" || parts[0] == "MauticPlugin" {
		if b, ok := r.byName[parts[1]]; ok && b.Plugin == (parts[0] == "MauticPlugin") {
			return b.Name
		}
	}
	return ""
}

func (r *Repo) Bundle(name string) *Bundle { return r.byName[name] }

// Class returns the class for a FQCN, or nil.
func (r *Repo) Class(fqcn string) *php.Class {
	return r.Classes[strings.ToLower(strings.TrimPrefix(fqcn, "\\"))]
}

// Ancestors returns the class chain from c up through its parents that exist in the repo.
func (r *Repo) Ancestors(c *php.Class) []*php.Class {
	var out []*php.Class
	seen := map[string]bool{}
	for c != nil && !seen[c.FQCN] {
		seen[c.FQCN] = true
		out = append(out, c)
		c = r.Class(c.Parent())
	}
	return out
}

// ParentNames returns every parent FQCN of c, including those outside the repo.
func (r *Repo) ParentNames(c *php.Class) []string {
	var out []string
	seen := map[string]bool{}
	for c != nil {
		p := c.Parent()
		if p == "" || seen[p] {
			break
		}
		seen[p] = true
		out = append(out, p)
		c = r.Class(p)
	}
	return out
}

// IsSubclass reports whether c extends (directly or not) the named class.
func (r *Repo) IsSubclass(c *php.Class, fqcn string) bool {
	for _, p := range r.ParentNames(c) {
		if strings.EqualFold(p, fqcn) {
			return true
		}
	}
	return false
}

// TraitsDeep returns the traits used by c, including traits used by traits.
func (r *Repo) TraitsDeep(c *php.Class) []*php.Class {
	var out []*php.Class
	seen := map[string]bool{}
	var walk func(names []string)
	walk = func(names []string) {
		for _, n := range names {
			if seen[strings.ToLower(n)] {
				continue
			}
			seen[strings.ToLower(n)] = true
			if t := r.Class(n); t != nil {
				out = append(out, t)
				walk(t.Traits)
			}
		}
	}
	walk(c.Traits)
	return out
}

// SortedClasses returns all repo classes sorted by FQCN.
func (r *Repo) SortedClasses() []*php.Class {
	out := make([]*php.Class, 0, len(r.Classes))
	for _, c := range r.Classes {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FQCN < out[j].FQCN })
	return out
}

// Rel returns a path relative to the repo root.
func (r *Repo) Rel(p string) string {
	if rel, err := filepath.Rel(r.Root, p); err == nil {
		return filepath.ToSlash(rel)
	}
	return p
}

func (r *Repo) Errorf(format string, a ...any) string { return fmt.Sprintf(format, a...) }
