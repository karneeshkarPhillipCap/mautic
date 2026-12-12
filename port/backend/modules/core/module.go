// Package core is the Go side of CoreBundle. Now it gives the health check
// at /_go/health and the `version` command.
package core

import (
	"mauticgo/internal/platform/module"
	"mauticgo/modules/core/internal/cli"
	corehttp "mauticgo/modules/core/internal/http"
	"mauticgo/modules/core/internal/service"
)

// Module is the core module.
type Module struct{}

// New returns the core module.
func New() *Module { return &Module{} }

// Name implements module.Module.
func (*Module) Name() string { return Name }

// DependsOn implements module.Module. Core depends on no module.
func (*Module) DependsOn() []string { return nil }

// Register implements module.Module.
func (*Module) Register(r *module.Registry) error {
	d := r.Deps()
	svc := service.New(d.DB, d.Build)
	if err := r.Route(RoutePrefix, corehttp.Routes(svc)); err != nil {
		return err
	}
	return r.Command(cli.Version(svc))
}
