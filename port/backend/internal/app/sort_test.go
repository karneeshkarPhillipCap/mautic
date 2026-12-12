package app

import (
	"strings"
	"testing"

	"mauticgo/internal/platform/module"
)

type fake struct {
	name string
	deps []string
}

func (f fake) Name() string                    { return f.name }
func (f fake) DependsOn() []string             { return f.deps }
func (f fake) Register(*module.Registry) error { return nil }

func mods(spec ...string) []module.Module {
	var out []module.Module
	for _, s := range spec {
		name, deps, _ := strings.Cut(s, ":")
		f := fake{name: name}
		if deps != "" {
			f.deps = strings.Split(deps, ",")
		}
		out = append(out, f)
	}
	return out
}

func names(ms []module.Module) string {
	var n []string
	for _, m := range ms {
		n = append(n, m.Name())
	}
	return strings.Join(n, " ")
}

func TestSort(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"a", "a"},
		{"a b c", "a b c"},
		{"email:lead,core lead:core core", "core lead email"},
		{"c:b b:a a", "a b c"},
		{"z y:z x", "z y x"},
		// Diamond: d needs b and c, both need a. Ties keep list order.
		{"d:c,b b:a c:a a", "a b c d"},
		{"campaign:email,lead lead:core email:lead core form:core", "core lead email campaign form"},
	}
	for _, c := range cases {
		in := mods(strings.Fields(c.in)...)
		got, err := Sort(in)
		if err != nil {
			t.Errorf("Sort(%q): %v", c.in, err)
			continue
		}
		if names(got) != c.want {
			t.Errorf("Sort(%q) = %q, want %q", c.in, names(got), c.want)
		}
		// Each module comes after all its dependencies.
		pos := map[string]int{}
		for i, m := range got {
			pos[m.Name()] = i
		}
		for _, m := range got {
			for _, d := range m.DependsOn() {
				if pos[d] > pos[m.Name()] {
					t.Errorf("Sort(%q): %s before its dependency %s", c.in, m.Name(), d)
				}
			}
		}
	}
}

func TestSortErrors(t *testing.T) {
	cases := []struct{ in, want string }{
		{"a:b", `module "a" depends on "b", which is not in the module list`},
		{"a b a", `module "a" is in the module list two times`},
		{"a:a", `module "a" depends on itself`},
		{"a:b,b b", `module "a" lists dependency "b" two times`},
		{"Bad", `module name "Bad" must match`},
		{"a:b b:a", "module dependency cycle: a -> b -> a"},
		{"x a:b b:c c:a", "module dependency cycle: a -> b -> c -> a"},
		{"lead:email email:lead core", "module dependency cycle: lead -> email -> lead (break it with an interface"},
		{"top:a a:b b:c c:b", "module dependency cycle: b -> c -> b"},
	}
	for _, c := range cases {
		_, err := Sort(mods(strings.Fields(c.in)...))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Sort(%q) error = %v, want it to contain %q", c.in, err, c.want)
		}
	}
}

func TestEnabled(t *testing.T) {
	sorted, err := Sort(mods("core", "lead:core", "email:lead", "webhook:core"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Enabled(sorted, []string{"webhook"})
	if err != nil || names(got) != "core lead email" {
		t.Errorf("disable a leaf: %q, %v", names(got), err)
	}
	got, err = Enabled(sorted, []string{"email", "lead"})
	if err != nil || names(got) != "core webhook" {
		t.Errorf("disable a chain: %q, %v", names(got), err)
	}
	if _, err := Enabled(sorted, []string{"lead"}); err == nil || !strings.Contains(err.Error(), `module "lead" cannot be disabled: enabled module "email" depends on it`) {
		t.Errorf("disable a needed module: %v", err)
	}
	if _, err := Enabled(sorted, []string{"leads"}); err == nil || !strings.Contains(err.Error(), `"leads" is not a module`) {
		t.Errorf("unknown name: %v", err)
	}
}
