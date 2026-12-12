// Package module defines the contract between the app and each module.
//
// A module plugs into the app only through the Registry that it gets in
// Register. The package has no global state and no init() registration.
package module

import (
	"context"
	"fmt"
	"regexp"
)

// Module is one unit of the modular monolith. Each Mautic bundle becomes one module.
type Module interface {
	// Name is the unique module name, for example "core" or "lead".
	// It is also the directory name under modules/ or plugins/.
	Name() string
	// DependsOn gives the modules whose public API (api.go) this module uses.
	DependsOn() []string
	// Register adds routes, commands, subscribers and other parts to the registry.
	Register(r *Registry) error
}

// Starter is optional. The app calls Start after all modules are registered,
// in dependency order.
type Starter interface {
	Start(ctx context.Context) error
}

// Stopper is optional. The app calls Stop in reverse dependency order.
type Stopper interface {
	Stop(ctx context.Context) error
}

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ValidateName returns an error if name cannot be a module name.
func ValidateName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("module name %q must match %s", name, namePattern)
	}
	return nil
}
