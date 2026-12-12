package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// backendDir is port/backend (the module root).
func backendDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d, "go.mod")); err != nil {
		t.Fatalf("no go.mod in %s", d)
	}
	return d
}

// moduleDeps gives the DependsOn of each module in Modules(), keyed by the
// dir of its package ("modules/core").
func moduleDeps(t *testing.T) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, m := range Modules() {
		key := ""
		for _, base := range []string{"modules", "plugins"} {
			if st, err := os.Stat(filepath.Join(backendDir(t), base, m.Name())); err == nil && st.IsDir() {
				key = base + "/" + m.Name()
			}
		}
		if key == "" {
			t.Fatalf("module %q has no dir modules/%[1]s or plugins/%[1]s; the module name must be its dir name", m.Name())
		}
		out[key] = m.DependsOn()
	}
	return out
}

// TestArchitecture enforces rules 1 and 2 of port/docs/architecture.md on
// the real code.
func TestArchitecture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list")
	}
	dir := backendDir(t)
	pkgs, err := ListPackages(dir, nil, "./...")
	if err != nil {
		t.Fatal(err)
	}
	deps := moduleDeps(t)
	// Each module and plugin dir must be in Modules(), or its imports are
	// checked against an empty DependsOn and it is never wired.
	for _, base := range []string{"modules", "plugins"} {
		ents, _ := os.ReadDir(filepath.Join(dir, base))
		for _, e := range ents {
			if _, ok := deps[base+"/"+e.Name()]; e.IsDir() && !ok {
				t.Errorf("%s/%s is not in internal/app/modules.go Modules()", base, e.Name())
			}
		}
	}
	if errs := CheckArch("mauticgo", pkgs, deps); len(errs) > 0 {
		t.Errorf("architecture rules broken (see port/docs/architecture.md):\n  %s", strings.Join(errs, "\n  "))
	}
}

// TestArchitectureFixture proves that CheckArch finds each kind of broken
// rule, on a fixture module that breaks them on purpose.
func TestArchitectureFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list")
	}
	pkgs, err := ListPackages("testdata/archfixture", []string{"GOWORK=off", "GOFLAGS=-mod=mod"}, "./...")
	if err != nil {
		t.Fatal(err)
	}
	deps := map[string][]string{
		"modules/alpha": {"beta"},
		"modules/beta":  nil,
		"modules/gamma": nil,
		"plugins/delta": {"gamma"},
	}
	got := CheckArch("archfix", pkgs, deps)
	want := []string{
		`rule 1: archfix/internal/platform/kernel imports archfix/modules/gamma: internal/platform must not import modules or plugins (move the shared part into internal/platform, or invert the dependency)`,
		`rule 2: archfix/modules/alpha imports archfix/plugins/delta, but modules/alpha does not list "delta" in DependsOn()`,
		`rule 2: archfix/modules/alpha/internal/store imports archfix/modules/beta/sub: use the root package (api.go) of modules/beta, not its subpackages`,
		`rule 2: archfix/modules/alpha/internal/store imports archfix/modules/gamma, but modules/alpha does not list "gamma" in DependsOn()`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("CheckArch on the fixture:\ngot:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}

	// With the bad imports allowed, only rule 1 stays: platform can never
	// import a module, whatever DependsOn says.
	deps["modules/alpha"] = []string{"beta", "gamma", "delta"}
	got = CheckArch("archfix", pkgs, deps)
	if len(got) != 2 || !strings.HasPrefix(got[0], "rule 1:") || !strings.Contains(got[1], "beta/sub") {
		t.Errorf("with DependsOn fixed: %q", got)
	}
}
