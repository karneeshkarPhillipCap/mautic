package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"
)

// ArchPackage is the part of `go list -json` output that CheckArch reads.
type ArchPackage struct {
	ImportPath string
	Imports    []string
	Standard   bool
	Module     *struct{ Path string }
}

// ListPackages runs `go list -deps -json patterns...` in dir and gives the
// packages. env adds to the go command environment (for example GOFLAGS).
func ListPackages(dir string, env []string, patterns ...string) ([]ArchPackage, error) {
	args := append([]string{"list", "-deps", "-json=ImportPath,Imports,Standard,Module"}, patterns...)
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list in %s: %w: %s", dir, err, stderr.String())
	}
	var pkgs []ArchPackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p ArchPackage
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

// CheckArch checks rules 1 and 2 of port/docs/architecture.md for the
// packages of module modPath:
//
//  1. internal/platform never imports modules/ or plugins/.
//  2. A module (modules/<m> or plugins/<m>, with its subpackages) imports
//     only the standard library, third-party packages, internal/platform,
//     internal/phpcompat, its own packages, and the root package of a
//     module in its DependsOn list.
//
// deps maps a module dir key ("modules/core", "plugins/x") to its
// DependsOn names. The names resolve to "modules/<name>", else
// "plugins/<name>". It gives one line per broken import, sorted.
//
// Rule 3 (internal/ is private) is enforced by the Go compiler. Rule 5
// (each module owns its tables) is not checked yet.
// TODO(rule 5): add a static SQL table-owner check. Each module declares
// its tables (for example in api.go); scan store/ code for goqu.T/From and
// raw SQL table names, map them through db.Table, and fail on a table that
// another module owns.
func CheckArch(modPath string, pkgs []ArchPackage, deps map[string][]string) []string {
	platform := modPath + "/internal/platform"
	phpcompat := modPath + "/internal/phpcompat"
	known := map[string]bool{}
	for k := range deps {
		known[k] = true
	}
	resolve := func(name string) string {
		if known["modules/"+name] {
			return "modules/" + name
		}
		return "plugins/" + name
	}

	var errs []string
	for _, p := range pkgs {
		if p.Standard || p.Module == nil || p.Module.Path != modPath {
			continue
		}
		rel := strings.TrimPrefix(p.ImportPath, modPath+"/")
		for _, imp := range p.Imports {
			if imp == "C" || !strings.HasPrefix(imp, modPath+"/") {
				continue // standard library, cgo or third party
			}
			impRel := strings.TrimPrefix(imp, modPath+"/")
			switch {
			case under(rel, "internal/platform"):
				if under(impRel, "modules") || under(impRel, "plugins") {
					errs = append(errs, fmt.Sprintf("rule 1: %s imports %s: internal/platform must not import modules or plugins (move the shared part into internal/platform, or invert the dependency)", p.ImportPath, imp))
				}
			case under(rel, "modules") || under(rel, "plugins"):
				own := moduleKey(rel)
				if own == "" {
					continue
				}
				if under(imp, platform) || under(imp, phpcompat) || under(impRel, own) {
					continue
				}
				other := moduleKey(impRel)
				if other == "" {
					errs = append(errs, fmt.Sprintf("rule 2: %s imports %s: a module may import only internal/platform, internal/phpcompat and the api root of a module in DependsOn", p.ImportPath, imp))
					continue
				}
				if impRel != other {
					errs = append(errs, fmt.Sprintf("rule 2: %s imports %s: use the root package (api.go) of %s, not its subpackages", p.ImportPath, imp, other))
					continue
				}
				allowed := false
				for _, d := range deps[own] {
					if resolve(d) == other {
						allowed = true
					}
				}
				if !allowed {
					errs = append(errs, fmt.Sprintf("rule 2: %s imports %s, but %s does not list %q in DependsOn()", p.ImportPath, imp, own, strings.TrimPrefix(strings.TrimPrefix(other, "modules/"), "plugins/")))
				}
			}
		}
	}
	sort.Strings(errs)
	return errs
}

// moduleKey gives "modules/<m>" or "plugins/<m>" for a path inside a
// module, else "".
func moduleKey(rel string) string {
	parts := strings.SplitN(rel, "/", 3)
	if len(parts) < 2 || (parts[0] != "modules" && parts[0] != "plugins") {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

func under(path, dir string) bool { return path == dir || strings.HasPrefix(path, dir+"/") }
