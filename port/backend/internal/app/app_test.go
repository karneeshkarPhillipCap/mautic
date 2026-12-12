package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/spf13/cobra"

	"mauticgo/internal/platform/module"
)

// testRoot makes a minimal Mautic root. local is the body of the local.php
// $parameters array.
func testRoot(t *testing.T, local string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"composer.json":                  `{"extra": {"public-dir": "."}}`,
		"app/composer.json":              `{}`,
		"app/release_metadata.json":      `{"version": "7.2.2"}`,
		"app/plugins/.keep":              "",
		"plugins/FooBundle/Config/.keep": "",
		".env":                           "APP_ENV=prod\nAPP_DEBUG=0\n",
		"app/bundles/CoreBundle/Config/config.php": `<?php
return ['parameters' => [
    'db_driver' => 'pdo_mysql', 'db_host' => '127.0.0.1', 'db_port' => 3306,
    'db_name' => '', 'db_user' => '', 'db_password' => '', 'db_table_prefix' => '',
    'db_host_ro' => null, 'site_url' => '', 'secret_key' => 'temp',
    'cache_path' => '%kernel.project_dir%/var/cache', 'log_path' => '%kernel.project_dir%/var/logs',
    'tmp_path' => '%kernel.project_dir%/var/tmp', 'image_path' => 'media/images',
    'trusted_hosts' => [], 'trusted_proxies' => [], 'cors_restrict_domains' => true,
    'cors_valid_domains' => [], 'headers_sts' => false,
]];`,
		"config/local.php": "<?php\n$parameters = [\n" + local + "\n];\n",
	}
	for k, v := range files {
		f := filepath.Join(root, k)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// testMod is a module with hooks for the wiring tests.
type testMod struct {
	name  string
	deps  []string
	reg   func(r *module.Registry) error
	trace *[]string
	fail  string // "start" or "stop" makes that step fail
}

func (m *testMod) Name() string        { return m.name }
func (m *testMod) DependsOn() []string { return m.deps }
func (m *testMod) Register(r *module.Registry) error {
	*m.trace = append(*m.trace, "register "+m.name+" as "+r.Module())
	if m.reg != nil {
		return m.reg(r)
	}
	return nil
}
func (m *testMod) Start(context.Context) error {
	*m.trace = append(*m.trace, "start "+m.name)
	if m.fail == "start" {
		return errors.New("boom")
	}
	return nil
}
func (m *testMod) Stop(context.Context) error {
	*m.trace = append(*m.trace, "stop "+m.name)
	if m.fail == "stop" {
		return errors.New("boom")
	}
	return nil
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newApp(t *testing.T, local string, mods ...module.Module) (*App, error) {
	t.Helper()
	a, err := New(Options{Root: testRoot(t, local), Environ: []string{}, Logger: quiet(), Modules: mods})
	if a != nil {
		t.Cleanup(func() { _ = a.Close() })
	}
	return a, err
}

func TestWiringOrder(t *testing.T) {
	var trace []string
	email := &testMod{name: "email", deps: []string{"lead"}, trace: &trace}
	lead := &testMod{name: "lead", deps: []string{"core"}, trace: &trace}
	core := &testMod{name: "core", trace: &trace}
	a, err := newApp(t, "", email, lead, core)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := a.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"register core as core", "register lead as lead", "register email as email",
		"start core", "start lead", "start email",
		"stop email", "stop lead", "stop core",
	}
	if !slices.Equal(trace, want) {
		t.Errorf("trace:\n%s", strings.Join(trace, "\n"))
	}
	if a.Build.MauticVersion != "7.2.2" {
		t.Errorf("build %+v", a.Build)
	}
}

func TestStartFailureStopsStarted(t *testing.T) {
	var trace []string
	a, err := newApp(t, "",
		&testMod{name: "a", trace: &trace},
		&testMod{name: "b", trace: &trace, fail: "start"},
		&testMod{name: "c", trace: &trace})
	if err != nil {
		t.Fatal(err)
	}
	err = a.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), `module "b": start: boom`) {
		t.Errorf("start error %v", err)
	}
	if !slices.Equal(trace[3:], []string{"start a", "start b", "stop a"}) {
		t.Errorf("trace %v", trace)
	}
}

func TestDisabledModules(t *testing.T) {
	var trace []string
	mods := func() []module.Module {
		trace = nil
		return []module.Module{
			&testMod{name: "core", trace: &trace},
			&testMod{name: "lead", deps: []string{"core"}, trace: &trace},
			&testMod{name: "webhook", deps: []string{"core"}, trace: &trace},
		}
	}
	a, err := newApp(t, `'go_disabled_modules' => ['webhook'],`, mods()...)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Modules) != 2 || slices.Contains(trace, "register webhook as webhook") {
		t.Errorf("webhook must not register: %v", trace)
	}
	_, err = newApp(t, `'go_disabled_modules' => ['core'],`, mods()...)
	if err == nil || !strings.Contains(err.Error(), `module "core" cannot be disabled`) {
		t.Errorf("disable core: %v", err)
	}
	_, err = newApp(t, `'go_disabled_modules' => 'webhook',`, mods()...)
	if err == nil || !strings.Contains(err.Error(), "must be an array") {
		t.Errorf("not an array: %v", err)
	}
	_, err = newApp(t, `'go_disabled_modules' => ['nope'],`, mods()...)
	if err == nil || !strings.Contains(err.Error(), `"nope" is not a module`) {
		t.Errorf("unknown: %v", err)
	}
}

func TestAppChecks(t *testing.T) {
	var trace []string
	withCmd := func(c *cobra.Command) module.Module {
		return &testMod{name: "x", trace: &trace, reg: func(r *module.Registry) error { return r.Command(c) }}
	}
	cases := []struct {
		mod  module.Module
		want string
	}{
		{withCmd(&cobra.Command{Use: "mautic:not:real"}), "not a PHP command"},
		{withCmd(&cobra.Command{Use: "mautic:campaigns:update"}), "alias of PHP command"},
		{withCmd(&cobra.Command{Use: "serve"}), `command name "serve" belongs to the app`},
		{&testMod{name: "x", trace: &trace, reg: func(r *module.Registry) error { return r.ConfigDefault("db_host", "x") }}, `config key "db_host" is a PHP bundle parameter`},
		{&testMod{name: "x", trace: &trace, reg: func(*module.Registry) error { return errors.New("bad") }}, `module "x": register: bad`},
	}
	for _, c := range cases {
		_, err := newApp(t, "", c.mod)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("error %v, want %q", err, c.want)
		}
	}
	if _, err := newApp(t, "", withCmd(&cobra.Command{Use: "mautic:segments:update", Aliases: []string{"mautic:segments:rebuild"}})); err != nil {
		t.Errorf("a PHP name: %v", err)
	}
}

func TestHandlerAndCommands(t *testing.T) {
	var trace []string
	m := &testMod{name: "x", trace: &trace, reg: func(r *module.Registry) error {
		if err := r.Route("/x", func(cr chi.Router) {
			cr.Get("/hi", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hi") })
		}); err != nil {
			return err
		}
		return r.Command(&cobra.Command{Use: "hello", RunE: func(c *cobra.Command, _ []string) error {
			_, err := io.WriteString(c.OutOrStdout(), "hello\n")
			return err
		}})
	}}
	a, err := newApp(t, "", m)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/x/hi", nil))
	if w.Code != 200 || w.Body.String() != "hi" || w.Header().Get("X-Mautic-Backend") != "go" {
		t.Errorf("GET /x/hi: %d %q %v", w.Code, w.Body, w.Header())
	}
	cmd := a.RootCommand(nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"hello"})
	if err := cmd.Execute(); err != nil || out.String() != "hello\n" {
		t.Errorf("hello: %q %v", out.String(), err)
	}
	if notPorted(cmd, []string{"mautic:segments:update"}) == nil {
		t.Error("a PHP command that is not ported must give an error")
	}
	if err := notPorted(cmd, []string{"hello"}); err != nil {
		t.Errorf("hello: %v", err)
	}
}

func TestRealModules(t *testing.T) {
	a, err := newApp(t, "", Modules()...)
	if err != nil {
		t.Fatal(err)
	}
	cmd := a.RootCommand(nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"version"})
	if err := cmd.Execute(); err != nil || !strings.HasSuffix(out.String(), "(Mautic 7.2.2)\n") {
		t.Errorf("version: %q %v", out.String(), err)
	}
}

func TestGlobalFlags(t *testing.T) {
	cases := []struct {
		args  []string
		first string
		root  string
	}{
		{[]string{"--root", "/m", "mautic:segments:update", "-b", "5"}, "mautic:segments:update", "/m"},
		{[]string{"--root=/m", "--log-level", "debug", "version"}, "version", "/m"},
		{[]string{"-v", "serve"}, "serve", ""},
		{[]string{"--", "x"}, "x", ""},
		{nil, "", ""},
	}
	for _, c := range cases {
		g := globalFlags{}
		if err := scanGlobalFlags(c.args, &g); err != nil {
			t.Fatal(err)
		}
		if got := firstArg(c.args); got != c.first || g.root != c.root {
			t.Errorf("%q: first %q root %q", c.args, got, g.root)
		}
	}
	if err := scanGlobalFlags([]string{"--root"}, &globalFlags{}); err == nil {
		t.Error("--root with no value must fail")
	}
}
