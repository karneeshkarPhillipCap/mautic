package app

import (
	"fmt"
	"slices"
	"strings"

	"mauticgo/internal/platform/module"
)

// Sort orders mods so that each module comes after the modules it depends
// on. Modules with no order between them keep their list order, so the
// result is the same on each run. Sort fails on an invalid or duplicate
// name, a dependency that is not in mods, and a dependency cycle.
func Sort(mods []module.Module) ([]module.Module, error) {
	byName := make(map[string]module.Module, len(mods))
	pos := make(map[string]int, len(mods))
	for i, m := range mods {
		n := m.Name()
		if err := module.ValidateName(n); err != nil {
			return nil, err
		}
		if _, dup := byName[n]; dup {
			return nil, fmt.Errorf("module %q is in the module list two times", n)
		}
		byName[n], pos[n] = m, i
	}
	for _, m := range mods {
		seen := map[string]bool{}
		for _, d := range m.DependsOn() {
			if d == m.Name() {
				return nil, fmt.Errorf("module %q depends on itself", d)
			}
			if seen[d] {
				return nil, fmt.Errorf("module %q lists dependency %q two times", m.Name(), d)
			}
			seen[d] = true
			if _, ok := byName[d]; !ok {
				return nil, fmt.Errorf("module %q depends on %q, which is not in the module list (internal/app/modules.go)", m.Name(), d)
			}
		}
	}

	// Depth-first search in list order. Each node is white (not seen),
	// grey (on the current path) or black (done).
	const (
		white = iota
		grey
		black
	)
	color := make(map[string]int, len(mods))
	out := make([]module.Module, 0, len(mods))
	var path []string
	var visit func(n string) error
	visit = func(n string) error {
		switch color[n] {
		case black:
			return nil
		case grey:
			i := slices.Index(path, n)
			cycle := append(slices.Clone(path[i:]), n)
			return fmt.Errorf("module dependency cycle: %s (break it with an interface in the lower module or with typed events, see port/docs/architecture.md rule 4)", strings.Join(cycle, " -> "))
		}
		color[n] = grey
		path = append(path, n)
		deps := slices.Clone(byName[n].DependsOn())
		slices.SortFunc(deps, func(a, b string) int { return pos[a] - pos[b] })
		for _, d := range deps {
			if err := visit(d); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		color[n] = black
		out = append(out, byName[n])
		return nil
	}
	for _, m := range mods {
		if err := visit(m.Name()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Enabled removes the modules in disabled from sorted (a Sort result). A
// module can be disabled only when no enabled module depends on it
// (architecture rule 7). A name in disabled that is not a module is an
// error, so a typing error in the config does not pass without notice.
func Enabled(sorted []module.Module, disabled []string) ([]module.Module, error) {
	known := map[string]bool{}
	for _, m := range sorted {
		known[m.Name()] = true
	}
	off := map[string]bool{}
	for _, d := range disabled {
		if !known[d] {
			return nil, fmt.Errorf("config %s: %q is not a module", DisabledModulesKey, d)
		}
		off[d] = true
	}
	var out []module.Module
	var errs []string
	for _, m := range sorted {
		if off[m.Name()] {
			continue
		}
		for _, d := range m.DependsOn() {
			if off[d] {
				errs = append(errs, fmt.Sprintf("module %q cannot be disabled: enabled module %q depends on it", d, m.Name()))
			}
		}
		out = append(out, m)
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("config %s: %s", DisabledModulesKey, strings.Join(errs, "; "))
	}
	return out, nil
}
