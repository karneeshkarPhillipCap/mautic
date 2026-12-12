package module

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-chi/chi/v5"
	"github.com/spf13/cobra"

	"mauticgo/internal/platform/events"
)

func newReg() *Registry { return NewRegistry(Deps{Bus: events.New()}) }

func noRoutes(chi.Router) {}

func wantErr(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Errorf("error %v, want it to contain %q", err, part)
	}
}

func TestRoutePrefixes(t *testing.T) {
	r := newReg()
	a, b := r.Scope("a"), r.Scope("b")
	if err := a.Route("/api/contacts", noRoutes); err != nil {
		t.Fatal(err)
	}
	if err := b.Route("/api/contactsx", noRoutes); err != nil {
		t.Errorf("a prefix that only shares characters is not an overlap: %v", err)
	}
	wantErr(t, b.Route("/api/contacts", noRoutes), `overlaps /api/contacts of module "a"`)
	wantErr(t, b.Route("/api/contacts/new", noRoutes), "overlaps")
	wantErr(t, b.Route("/api", noRoutes), "overlaps")
	for _, bad := range []string{"", "api", "/api/", "/s/{id}", "/x*"} {
		wantErr(t, b.Route(bad, noRoutes), "must start with /")
	}
	wantErr(t, b.Route("/y", nil), "no build function")
	got := r.Routes()
	if len(got) != 2 || got[0].Owner != "a" || got[1].Prefix != "/api/contactsx" {
		t.Errorf("routes %+v", got)
	}
}

func TestCommands(t *testing.T) {
	r := newReg()
	a, b := r.Scope("a"), r.Scope("b")
	if err := a.Command(&cobra.Command{Use: "mautic:x [flags]", Aliases: []string{"mautic:y"}}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, b.Command(&cobra.Command{Use: "mautic:x"}), `command name "mautic:x" is already used by module "a"`)
	wantErr(t, b.Command(&cobra.Command{Use: "z", Aliases: []string{"mautic:y"}}), `"mautic:y" is already used`)
	wantErr(t, b.Command(nil), "nil command")
	if err := b.Command(&cobra.Command{Use: "z"}); err != nil {
		t.Errorf("a failed add must not keep names: %v", err)
	}
	if c := r.Commands(); len(c) != 2 || c[0].Owner != "a" || c[1].Item.Name() != "z" {
		t.Errorf("commands %+v", c)
	}
}

func TestOtherItems(t *testing.T) {
	r := newReg()
	a, b := r.Scope("a"), r.Scope("b")
	p := Permission{"lead", "leads", "viewown"}
	if p.String() != "lead:leads:viewown" {
		t.Error(p.String())
	}
	if err := a.Permission(p); err != nil {
		t.Fatal(err)
	}
	wantErr(t, b.Permission(p), `already added by module "a"`)
	wantErr(t, b.Permission(Permission{Bundle: "x"}), "needs bundle, level and name")

	if err := a.Menu(MenuItem{Menu: "main", ID: "contacts"}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, b.Menu(MenuItem{Menu: "main", ID: "contacts"}), "already added")
	if err := b.Menu(MenuItem{Menu: "admin", ID: "contacts"}); err != nil {
		t.Errorf("same id in another menu: %v", err)
	}

	if err := a.ConfigDefault("go_x", 1); err != nil {
		t.Fatal(err)
	}
	wantErr(t, b.ConfigDefault("go_x", 2), "already added")
	wantErr(t, b.ConfigDefault("", 2), "empty config default key")

	if err := a.Translations(fstest.MapFS{"messages.en_US.ini": {}}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, a.Translations(nil), "nil translations")

	h := func(context.Context, []byte) error { return nil }
	if err := a.QueueHandler("email", h); err != nil {
		t.Fatal(err)
	}
	wantErr(t, b.QueueHandler("email", h), "already has a handler")
	wantErr(t, b.QueueHandler("hit", nil), "nil handler")

	run := func(context.Context) error { return nil }
	if err := a.Cron(CronJob{Name: "segments", Schedule: "*/5 * * * *", Run: run}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, b.Cron(CronJob{Name: "segments", Run: run}), "already added")
	wantErr(t, b.Cron(CronJob{Name: "x"}), "needs a name and a Run")

	if len(r.Permissions()) != 1 || len(r.MenuItems()) != 2 || len(r.ConfigDefaults()) != 1 ||
		len(r.TranslationFiles()) != 1 || len(r.Queues()) != 1 || len(r.CronJobs()) != 1 {
		t.Error("wrong item counts")
	}
	if r.ConfigDefaults()[0].Owner != "a" || r.Queues()[0].Item.Name != "email" {
		t.Error("wrong owner or item")
	}
}

func TestSubscribeOwnerAndOrder(t *testing.T) {
	r := newReg()
	var got []string
	add := func(mod string, prio int) {
		if err := Subscribe(r.Scope(mod), prio, func(context.Context, string) error { got = append(got, mod); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	add("core", 0)
	add("lead", 10)
	add("email", 0)
	if err := events.Dispatch(context.Background(), r.Deps().Bus, "e"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"lead", "core", "email"}) {
		t.Errorf("order %v", got)
	}
	if s := events.Subscribers[string](r.Deps().Bus); s[0].Owner != "lead" {
		t.Errorf("owner %q", s[0].Owner)
	}
}

func TestFreezeAndScope(t *testing.T) {
	r := newReg()
	wantErr(t, r.Route("/x", noRoutes), "through a module Scope")
	a := r.Scope("a")
	if a.Module() != "a" || r.Module() != "" {
		t.Error("Module()")
	}
	r.Freeze()
	wantErr(t, a.Route("/x", noRoutes), `module "a": registry is frozen`)
	wantErr(t, a.Command(&cobra.Command{Use: "x"}), "frozen")
	wantErr(t, Subscribe(a, 0, func(context.Context, int) error { return nil }), "frozen")
	wantErr(t, a.Cron(CronJob{Name: "x", Run: func(context.Context) error { return nil }}), "frozen")
}

// TestPHPCommandsMatchInventory fails when phpcommands_gen.go is older than
// port/inventory/commands.json. Fix: go generate ./internal/platform/module.
func TestPHPCommandsMatchInventory(t *testing.T) {
	b, err := os.ReadFile("../../../../inventory/commands.json")
	if err != nil {
		t.Fatal(err)
	}
	var inv struct {
		Items []struct {
			Name     string   `json:"name"`
			Aliases  []string `json:"aliases"`
			Bundle   string   `json:"bundle"`
			TestOnly bool     `json:"test_only"`
		} `json:"items"`
	}
	if err := json.Unmarshal(b, &inv); err != nil {
		t.Fatal(err)
	}
	want := map[string]PHPCommand{}
	for _, it := range inv.Items {
		if !it.TestOnly {
			want[it.Name] = PHPCommand{Name: it.Name, Aliases: it.Aliases, Bundle: it.Bundle}
		}
	}
	got := PHPCommands()
	if len(got) != len(want) || len(got) != 61 {
		t.Fatalf("%d generated commands, %d in the inventory (want 61)", len(got), len(want))
	}
	for i, c := range got {
		w, ok := want[c.Name]
		if !ok || w.Bundle != c.Bundle || !slices.Equal(w.Aliases, c.Aliases) {
			t.Errorf("%s: generated %+v, inventory %+v", c.Name, c, w)
		}
		if i > 0 && got[i-1].Name >= c.Name {
			t.Errorf("not sorted at %s", c.Name)
		}
	}
}

func TestCheckPHPName(t *testing.T) {
	ok := []struct {
		name    string
		aliases []string
	}{
		{"mautic:anonymize:ip", nil},
		{"mautic:segments:update", []string{"mautic:segments:rebuild"}},
		{"mautic:campaigns:rebuild", []string{"mautic:campaigns:update"}},
		{"mautic:messages:send", []string{"mautic:campaigns:messagequeue", "mautic:campaigns:messages"}},
		{"version", nil},
		{"serve-worker", []string{"sw"}},
	}
	for _, c := range ok {
		if err := CheckPHPName(c.name, c.aliases); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	wantErr(t, CheckPHPName("mautic:nope", nil), "not a PHP command")
	wantErr(t, CheckPHPName("mautic:campaigns:update", nil), `alias of PHP command "mautic:campaigns:rebuild"`)
	wantErr(t, CheckPHPName("mautic:campaigns:rebuild", nil), "must be the PHP aliases")
	wantErr(t, CheckPHPName("mautic:messages:send", []string{"mautic:campaigns:messages", "mautic:campaigns:messagequeue"}), "must be the PHP aliases")
	wantErr(t, CheckPHPName("rebuild", []string{"mautic:campaigns:rebuild"}), "is a PHP command name")
	if c, ok := LookupPHPCommand("mautic:emails:fetch"); !ok || c.Name != "mautic:email:fetch" {
		t.Errorf("lookup alias: %+v %v", c, ok)
	}
}
