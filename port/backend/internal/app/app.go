// Package app is the composition root. It makes the kernel services, sorts
// the modules, calls Register on each enabled module, and builds the HTTP
// router and the console commands. cmd/mautic only calls Main.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"

	"github.com/go-chi/chi/v5"

	"mauticgo/internal/platform/config"
	"mauticgo/internal/platform/db"
	"mauticgo/internal/platform/events"
	"mauticgo/internal/platform/httpx"
	"mauticgo/internal/platform/module"
)

// DisabledModulesKey is the local.php parameter that lists the Go modules to
// turn off, for example 'go_disabled_modules' => ['webhook']. It is read at
// start; a change needs a restart.
const DisabledModulesKey = "go_disabled_modules"

// Options changes how New builds the app. The zero value is not valid:
// Root is required.
type Options struct {
	// Root is the Mautic install dir (the dir that holds app/).
	Root string
	// Environ is the process environment. Nil means os.Environ().
	Environ []string
	// Logger is the app logger. Nil gives a text logger on stderr.
	Logger *slog.Logger
	// Modules is the module list. Nil means Modules().
	Modules []module.Module
}

// App is a wired app: kernel services plus the enabled modules.
type App struct {
	Config   *config.Store
	DB       *db.DB
	Bus      *events.Bus
	Log      *slog.Logger
	Registry *module.Registry
	Build    module.BuildInfo
	// Modules are the enabled modules in dependency order.
	Modules []module.Module

	started []module.Module
}

// New builds the app. It does no network I/O: the DB pools connect on first
// use, so a command that does not query works without a database.
func New(opt Options) (*App, error) {
	if opt.Root == "" {
		return nil, errors.New("app: no Mautic root")
	}
	logger := opt.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	mods := opt.Modules
	if mods == nil {
		mods = Modules()
	}

	store, err := config.NewStore(opt.Root, config.LoadOptions{Environ: opt.Environ}, logger)
	if err != nil {
		return nil, err
	}
	cfg := store.Current()

	sorted, err := Sort(mods)
	if err != nil {
		return nil, err
	}
	disabled, err := disabledModules(cfg)
	if err != nil {
		return nil, err
	}
	enabled, err := Enabled(sorted, disabled)
	if err != nil {
		return nil, err
	}

	settings, err := db.SettingsFrom(cfg)
	if err != nil {
		return nil, err
	}
	database, err := db.Open(settings, db.Options{})
	if err != nil {
		return nil, err
	}
	store.OnChange(func(old, cur *config.Config) {
		s, err := db.SettingsFrom(cur)
		if err != nil || s != settings {
			logger.Warn("app: database settings changed in the config; restart to use them")
		}
	})

	a := &App{
		Config:  store,
		DB:      database,
		Bus:     events.New(),
		Log:     logger,
		Build:   buildInfo(cfg.Paths.AppRoot),
		Modules: enabled,
	}
	a.Registry = module.NewRegistry(module.Deps{
		Config: store,
		DB:     database,
		Bus:    a.Bus,
		Logger: logger,
		Build:  a.Build,
	})
	for _, m := range enabled {
		if err := m.Register(a.Registry.Scope(m.Name())); err != nil {
			_ = database.Close()
			return nil, fmt.Errorf("module %q: register: %w", m.Name(), err)
		}
	}
	a.Registry.Freeze()
	a.Bus.Freeze()
	if err := a.check(cfg); err != nil {
		_ = database.Close()
		return nil, err
	}
	return a, nil
}

// check applies the rules that the registry cannot check alone.
func (a *App) check(cfg *config.Config) error {
	var errs []error
	for _, c := range a.Registry.Commands() {
		if err := module.CheckPHPName(c.Item.Name(), c.Item.Aliases); err != nil {
			errs = append(errs, fmt.Errorf("module %q: %w", c.Owner, err))
		}
		if c.Item.Name() == "serve" {
			errs = append(errs, fmt.Errorf("module %q: command name \"serve\" belongs to the app", c.Owner))
		}
	}
	for _, d := range a.Registry.ConfigDefaults() {
		if cfg.HasDefault(d.Item.Key) {
			errs = append(errs, fmt.Errorf("module %q: config key %q is a PHP bundle parameter; a Go module cannot define its default", d.Owner, d.Item.Key))
		}
	}
	return errors.Join(errs...)
}

// Handler builds the HTTP handler: the platform middleware stack with the
// route group of each module mounted at its prefix.
func (a *App) Handler() http.Handler {
	return httpx.New(httpx.Options{Config: a.Config.Current, Logger: a.Log}, func(r chi.Router) {
		for _, g := range a.Registry.Routes() {
			r.Route(g.Prefix, g.Build)
		}
	})
}

// Start calls Start of each module that has one, in dependency order. If
// one fails, Start stops the modules that started, in reverse order.
func (a *App) Start(ctx context.Context) error {
	for _, m := range a.Modules {
		s, ok := m.(module.Starter)
		if !ok {
			continue
		}
		if err := s.Start(ctx); err != nil {
			stopErr := a.Stop(ctx)
			return errors.Join(fmt.Errorf("module %q: start: %w", m.Name(), err), stopErr)
		}
		a.started = append(a.started, m)
	}
	return nil
}

// Stop calls Stop of each started module, in reverse dependency order. It
// calls all of them, also when one fails.
func (a *App) Stop(ctx context.Context) error {
	var errs []error
	for _, m := range slices.Backward(a.started) {
		if s, ok := m.(module.Stopper); ok {
			if err := s.Stop(ctx); err != nil {
				errs = append(errs, fmt.Errorf("module %q: stop: %w", m.Name(), err))
			}
		}
	}
	a.started = nil
	return errors.Join(errs...)
}

// Close releases the DB pools.
func (a *App) Close() error { return a.DB.Close() }

func disabledModules(cfg *config.Config) ([]string, error) {
	v, ok, err := cfg.Lookup(DisabledModulesKey)
	if err != nil || !ok || v == nil {
		return nil, err
	}
	arr, isArr := v.(*config.Array)
	if !isArr {
		return nil, fmt.Errorf("config %s must be an array of module names, it is %s", DisabledModulesKey, config.TypeName(v))
	}
	var out []string
	var bad error
	arr.Each(func(_ config.Key, item config.Value) {
		s, ok := item.(string)
		if !ok {
			bad = fmt.Errorf("config %s: each item must be a module name string, found %s", DisabledModulesKey, config.TypeName(item))
		}
		out = append(out, s)
	})
	return out, bad
}

// buildInfo reads the Go VCS revision and the Mautic version of
// app/release_metadata.json. A missing file gives "unknown".
func buildInfo(appRoot string) module.BuildInfo {
	b := module.BuildInfo{GoVersion: "devel", MauticVersion: "unknown"}
	if bi, ok := debug.ReadBuildInfo(); ok {
		rev, dirty := "", false
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
		if len(rev) > 12 {
			rev = rev[:12]
		}
		if rev != "" {
			b.GoVersion = rev
			if dirty {
				b.GoVersion += "-dirty"
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(appRoot, "release_metadata.json")); err == nil {
		var meta struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(raw, &meta) == nil && meta.Version != "" {
			b.MauticVersion = meta.Version
		}
	}
	return b
}
