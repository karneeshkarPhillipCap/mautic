package module

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/spf13/cobra"

	"mauticgo/internal/platform/config"
	"mauticgo/internal/platform/db"
	"mauticgo/internal/platform/events"
)

// Deps are the shared kernel services. The app makes them before it calls
// Register, so a module can keep them in Register and use them later.
type Deps struct {
	// Config gives the current configuration. It changes when local.php
	// changes, so read Config.Current() for each use; do not keep the result.
	Config *config.Store
	// DB is the primary and optional replica pool. Open does no network I/O,
	// so a command that never queries does not need a running database.
	DB     *db.DB
	Bus    *events.Bus
	Logger *slog.Logger
	Build  BuildInfo
}

// BuildInfo describes the binary.
type BuildInfo struct {
	// GoVersion is the version of this Go binary (VCS revision or "devel").
	GoVersion string
	// MauticVersion is the "version" of app/release_metadata.json: the PHP
	// Mautic version whose behavior this binary copies.
	MauticVersion string
}

// Permission is one permission of a module, like a PHP AbstractPermissions
// entry "bundle:level:name", for example "lead:leads:viewown".
type Permission struct {
	Bundle string
	Level  string
	Name   string
}

func (p Permission) String() string { return p.Bundle + ":" + p.Level + ":" + p.Name }

// MenuItem is one entry of a Mautic menu.
type MenuItem struct {
	Menu     string // "main", "admin", "profile" or "extra"
	ID       string
	Label    string // translation key
	Route    string
	Parent   string
	Priority int
	Access   string // permission string, for example "lead:leads:viewown"
}

// QueueHandler handles one message of a named queue.
type QueueHandler func(ctx context.Context, payload []byte) error

// Queue is a named queue and its handler.
type Queue struct {
	Name    string
	Handler QueueHandler
}

// Default is the default value of one Go-only config key.
type Default struct {
	Key   string
	Value any
}

// CronJob is a job that the app runs on a schedule.
type CronJob struct {
	Name     string
	Schedule string // cron expression; the scheduler is not in the skeleton
	Run      func(ctx context.Context) error
}

// Owned is an item with the name of the module that added it.
type Owned[T any] struct {
	Owner string
	Item  T
}

// RouteGroup is a chi sub-router of one module, mounted at Prefix.
type RouteGroup struct {
	Owner  string
	Prefix string
	Build  func(r chi.Router)
}

// Registry collects everything that the modules give to the app. The app
// makes one Registry and gives each module a Scope of it. After all modules
// are registered, the app calls Freeze and reads the collected items.
type Registry struct {
	st     *state
	module string
}

type state struct {
	deps         Deps
	frozen       bool
	routes       []RouteGroup
	commands     []Owned[*cobra.Command]
	permissions  []Owned[Permission]
	menu         []Owned[MenuItem]
	defaults     []Owned[Default]
	translations []Owned[fs.FS]
	queues       []Owned[Queue]
	cron         []Owned[CronJob]
	names        map[string]string // command name or alias -> owner
}

// NewRegistry returns an empty registry.
func NewRegistry(deps Deps) *Registry {
	return &Registry{st: &state{
		deps:  deps,
		names: map[string]string{},
	}}
}

// Scope returns a view of the registry for one module. Each item that the
// view adds is recorded with the module name.
func (r *Registry) Scope(moduleName string) *Registry {
	return &Registry{st: r.st, module: moduleName}
}

// Module is the name of the module of this scope ("" for the root registry).
func (r *Registry) Module() string { return r.module }

// Deps gives the shared kernel services.
func (r *Registry) Deps() Deps { return r.st.deps }

// Freeze stops all changes. The app calls it after the last Register.
func (r *Registry) Freeze() { r.st.frozen = true }

func (r *Registry) check(what string) error {
	if r.st.frozen {
		return fmt.Errorf("module %q: registry is frozen, cannot add %s", r.module, what)
	}
	if r.module == "" {
		return fmt.Errorf("registry: add %s through a module Scope", what)
	}
	return nil
}

// Route adds a chi sub-router at prefix, for example "/api/contacts".
// Two modules cannot use the same prefix, and one prefix cannot be inside
// another one, because the proxy moves route groups one prefix at a time.
func (r *Registry) Route(prefix string, build func(chi.Router)) error {
	if err := r.check("route " + prefix); err != nil {
		return err
	}
	if !strings.HasPrefix(prefix, "/") || strings.HasSuffix(prefix, "/") || strings.ContainsAny(prefix, "{}*") {
		return fmt.Errorf("module %q: route prefix %q must start with /, must not end with /, and must have no pattern", r.module, prefix)
	}
	if build == nil {
		return fmt.Errorf("module %q: route %s has no build function", r.module, prefix)
	}
	for _, g := range r.st.routes {
		if g.Prefix == prefix || strings.HasPrefix(prefix, g.Prefix+"/") || strings.HasPrefix(g.Prefix, prefix+"/") {
			return fmt.Errorf("module %q: route prefix %s overlaps %s of module %q", r.module, prefix, g.Prefix, g.Owner)
		}
	}
	r.st.routes = append(r.st.routes, RouteGroup{Owner: r.module, Prefix: prefix, Build: build})
	return nil
}

// Command adds a console command. A port of a PHP command uses the PHP name
// and aliases (for example "mautic:segments:update"); the app checks them
// against the PHP command list.
func (r *Registry) Command(cmd *cobra.Command) error {
	if cmd == nil {
		return fmt.Errorf("module %q: nil command", r.module)
	}
	if err := r.check("command " + cmd.Name()); err != nil {
		return err
	}
	for _, n := range append([]string{cmd.Name()}, cmd.Aliases...) {
		if owner, dup := r.st.names[n]; dup {
			return fmt.Errorf("module %q: command name %q is already used by module %q", r.module, n, owner)
		}
	}
	for _, n := range append([]string{cmd.Name()}, cmd.Aliases...) {
		r.st.names[n] = r.module
	}
	r.st.commands = append(r.st.commands, Owned[*cobra.Command]{r.module, cmd})
	return nil
}

// Subscribe adds a typed event subscriber. Higher priority runs first; equal
// priority runs in registration order (module dependency order).
func Subscribe[E any](r *Registry, priority int, fn func(ctx context.Context, event E) error) error {
	if err := r.check("event subscriber"); err != nil {
		return err
	}
	return events.Subscribe(r.st.deps.Bus, r.module, priority, fn)
}

// Permission adds a permission.
func (r *Registry) Permission(p Permission) error {
	if err := r.check("permission " + p.String()); err != nil {
		return err
	}
	if p.Bundle == "" || p.Level == "" || p.Name == "" {
		return fmt.Errorf("module %q: permission %q needs bundle, level and name", r.module, p)
	}
	for _, o := range r.st.permissions {
		if o.Item == p {
			return fmt.Errorf("module %q: permission %s is already added by module %q", r.module, p, o.Owner)
		}
	}
	r.st.permissions = append(r.st.permissions, Owned[Permission]{r.module, p})
	return nil
}

// Menu adds a menu item.
func (r *Registry) Menu(item MenuItem) error {
	if err := r.check("menu item " + item.ID); err != nil {
		return err
	}
	for _, o := range r.st.menu {
		if o.Item.Menu == item.Menu && o.Item.ID == item.ID {
			return fmt.Errorf("module %q: menu item %s/%s is already added by module %q", r.module, item.Menu, item.ID, o.Owner)
		}
	}
	r.st.menu = append(r.st.menu, Owned[MenuItem]{r.module, item})
	return nil
}

// ConfigDefault adds the default value of a Go-only config key. A key that
// a PHP bundle already defines belongs to PHP; the app rejects it.
func (r *Registry) ConfigDefault(key string, value any) error {
	if err := r.check("config default " + key); err != nil {
		return err
	}
	if key == "" {
		return fmt.Errorf("module %q: empty config default key", r.module)
	}
	for _, o := range r.st.defaults {
		if o.Item.Key == key {
			return fmt.Errorf("module %q: config default %q is already added by module %q", r.module, key, o.Owner)
		}
	}
	r.st.defaults = append(r.st.defaults, Owned[Default]{r.module, Default{key, value}})
	return nil
}

// Translations adds translation files (for example an embed.FS with
// <domain>.<locale>.ini files, as in the PHP Translations dirs).
func (r *Registry) Translations(files fs.FS) error {
	if err := r.check("translations"); err != nil {
		return err
	}
	if files == nil {
		return fmt.Errorf("module %q: nil translations", r.module)
	}
	r.st.translations = append(r.st.translations, Owned[fs.FS]{r.module, files})
	return nil
}

// QueueHandler adds the handler of a named queue. Each queue has one handler.
func (r *Registry) QueueHandler(queue string, h QueueHandler) error {
	if err := r.check("queue handler " + queue); err != nil {
		return err
	}
	if h == nil {
		return fmt.Errorf("module %q: nil handler for queue %q", r.module, queue)
	}
	for _, o := range r.st.queues {
		if o.Item.Name == queue {
			return fmt.Errorf("module %q: queue %q already has a handler from module %q", r.module, queue, o.Owner)
		}
	}
	r.st.queues = append(r.st.queues, Owned[Queue]{r.module, Queue{queue, h}})
	return nil
}

// Cron adds a cron job. Job names are unique.
func (r *Registry) Cron(job CronJob) error {
	if err := r.check("cron job " + job.Name); err != nil {
		return err
	}
	if job.Name == "" || job.Run == nil {
		return fmt.Errorf("module %q: cron job needs a name and a Run function", r.module)
	}
	for _, o := range r.st.cron {
		if o.Item.Name == job.Name {
			return fmt.Errorf("module %q: cron job %q is already added by module %q", r.module, job.Name, o.Owner)
		}
	}
	r.st.cron = append(r.st.cron, Owned[CronJob]{r.module, job})
	return nil
}

// The read methods give copies, in registration order.

func (r *Registry) Routes() []RouteGroup              { return slices.Clone(r.st.routes) }
func (r *Registry) Commands() []Owned[*cobra.Command] { return slices.Clone(r.st.commands) }
func (r *Registry) Permissions() []Owned[Permission]  { return slices.Clone(r.st.permissions) }
func (r *Registry) MenuItems() []Owned[MenuItem]      { return slices.Clone(r.st.menu) }
func (r *Registry) ConfigDefaults() []Owned[Default]  { return slices.Clone(r.st.defaults) }
func (r *Registry) TranslationFiles() []Owned[fs.FS]  { return slices.Clone(r.st.translations) }
func (r *Registry) Queues() []Owned[Queue]            { return slices.Clone(r.st.queues) }
func (r *Registry) CronJobs() []Owned[CronJob]        { return slices.Clone(r.st.cron) }
