package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mauticgo/internal/app"
)

var wantFiles = []string{
	"api.go",
	"internal/cli/cli.go",
	"internal/domain/domain.go",
	"internal/http/http.go",
	"internal/listeners/listeners.go",
	"internal/service/service.go",
	"internal/store/store.go",
	"module.go",
}

func TestRenderLayout(t *testing.T) {
	out, err := Render("modules", "segment")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for p := range out {
		got = append(got, p)
	}
	slices.Sort(got)
	if !slices.Equal(got, wantFiles) {
		t.Errorf("files %v, want %v", got, wantFiles)
	}
	if !strings.Contains(string(out["module.go"]), `"mauticgo/modules/segment/internal/service"`) {
		t.Errorf("module.go:\n%s", out["module.go"])
	}
}

func TestRenderErrors(t *testing.T) {
	for _, c := range [][2]string{
		{"modules", "Segment"},
		{"modules", "1x"},
		{"modules", "a-b"},
		{"modules", "type"},
		{"modules", ""},
		{"bundles", "x"},
	} {
		if _, err := Render(c[0], c[1]); err == nil {
			t.Errorf("Render(%q, %q) must fail", c[0], c[1])
		}
	}
}

// TestGeneratedModuleBuilds copies the Go module to a temp dir, makes a
// module and a plugin there with Create, then builds and vets them and runs
// the architecture check on them. Nothing is written into the real tree.
func TestGeneratedModuleBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command")
	}
	backend, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := copyGoModule(backend, tmp); err != nil {
		t.Fatal(err)
	}
	deps := map[string][]string{"modules/core": nil}
	var patterns []string
	for _, kind := range []string{"modules", "plugins"} {
		name := "zztmpl" + kind[:1]
		if _, err := Create(tmp, kind, name); err != nil {
			t.Fatal(err)
		}
		if _, err := Create(tmp, kind, name); err == nil {
			t.Errorf("Create must not overwrite %s/%s", kind, name)
		}
		deps[kind+"/"+name] = []string{"core"}
		patterns = append(patterns, "./"+kind+"/"+name+"/...")
	}
	for _, args := range [][]string{
		append([]string{"build"}, patterns...),
		append([]string{"vet"}, patterns...),
	} {
		cmd := exec.Command("go", args...)
		cmd.Dir = tmp
		cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, b)
		}
	}
	pkgs, err := app.ListPackages(tmp, []string{"GOWORK=off", "GOFLAGS=-mod=mod"}, patterns...)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) == 0 {
		t.Fatal("no packages listed")
	}
	if errs := app.CheckArch(GoModule, pkgs, deps); len(errs) > 0 {
		t.Errorf("arch errors:\n%s", strings.Join(errs, "\n"))
	}
}

// copyGoModule copies go.mod, go.sum and the .go files and embedded
// files of the module at src to dst. It skips testdata trees of tests,
// bin/ and hidden dirs, but keeps the files that a go:embed needs.
func copyGoModule(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			if rel != "." && (strings.HasPrefix(d.Name(), ".") || rel == "bin" || rel == filepath.Join("internal", "app", "testdata")) {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
}
