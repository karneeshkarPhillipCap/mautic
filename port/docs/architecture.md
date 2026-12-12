# Go backend architecture: modular monolith

The Go backend is one binary that is built from independent modules.
Each Mautic bundle becomes one module.
Each plugin uses the same module API as a core module.

## Layout

```
port/backend/
  cmd/mautic/                 entry point only, no logic
  internal/app/               composition root: module list, dependency sort, wiring, arch tests
  internal/platform/          shared kernel, no domain logic
    config/ db/ httpx/ log/ events/ queue/ cache/ i18n/ security/ module/
  internal/phpcompat/         PHP data formats (serialize, cipher, clickthrough)
  modules/<name>/             one per Mautic bundle (category, contact, segment, email, campaign, ...)
    module.go                 Module constructor and declared dependencies
    api.go                    public contract: interfaces, DTOs, event types other modules can use
    internal/                 private to this module (Go compiler enforces this)
      domain/                 entities and business rules, no I/O
      store/                  SQL (goqu), prefix-aware
      service/                use cases
      http/                   handlers and routes
      cli/                    console commands
      listeners/              event subscribers
  plugins/<name>/             same shape as modules/<name>
```

## The module contract

Each module implements `platform/module.Module`:

- `Name() string`
- `DependsOn() []string`, which gives the modules whose public API this module uses.
- `Register(r *module.Registry) error`, which adds routes, commands, event subscribers, permissions, menu items, config defaults, translations, queue handlers, and cron jobs.
- `Start(ctx)` and `Stop(ctx)` for workers, which are optional.

The registry is the only way for a module to plug into the app.
No global state and no `init()` registration.

## Rules

1. `internal/platform` never imports `modules/` or `plugins/`.
2. A module imports only `internal/platform`, `internal/phpcompat`, and the root package (`api.go`) of a module that it lists in `DependsOn()`.
3. A module's `internal/` package is private to that module, and the Go compiler enforces this.
4. The PHP code has cycles (for example Lead and Email use each other). We break each cycle in one of two ways:
   - The lower module defines an interface that the higher module implements (dependency inversion).
   - The modules use typed events through `platform/events`.
5. Each module owns its own tables. Other modules read that data only through the owner's public API, never through SQL on another module's tables.
6. `internal/app/arch_test.go` enforces rules 1 and 2 with `go list -deps`. Rule 5 (SQL table ownership) has no automatic check yet. No CI workflow runs the Go tests yet.
7. A module can be turned off by config without a code change, when no enabled module depends on it.
