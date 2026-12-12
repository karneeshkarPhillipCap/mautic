package module

import (
	"fmt"
	"slices"
)

//go:generate go run ../../../tools/gencommands ../../../../inventory/commands.json phpcommands_gen.go

// PHPCommand is one console command of the PHP app (bin/console). A Go port
// of it must use the same name and aliases, so cron lines and scripts work
// with both binaries.
type PHPCommand struct {
	Name        string
	Aliases     []string
	Bundle      string // the PHP bundle, for example "LeadBundle"
	Description string
}

// PHPCommands gives the Mautic console commands that Go may port, sorted by
// name. The list comes from port/inventory/commands.json (vendor commands,
// such as doctrine:* and messenger:*, are not in it).
func PHPCommands() []PHPCommand { return phpCommandList() }

// LookupPHPCommand finds a PHP command by name or alias.
func LookupPHPCommand(name string) (PHPCommand, bool) {
	for _, c := range phpCommandList() {
		if c.Name == name || slices.Contains(c.Aliases, name) {
			return c, true
		}
	}
	return PHPCommand{}, false
}

// CheckPHPName checks a Go command that has a PHP name (one with a ":"). The
// name must be a PHP command name, not an alias, and the Go aliases must be
// the PHP aliases, in the same order. Go-only commands (no ":") pass.
func CheckPHPName(name string, aliases []string) error {
	if !containsColon(name) {
		for _, a := range aliases {
			if _, ok := LookupPHPCommand(a); ok {
				return fmt.Errorf("command %q: alias %q is a PHP command name; port the PHP command under its own name", name, a)
			}
		}
		return nil
	}
	c, ok := LookupPHPCommand(name)
	if !ok {
		return fmt.Errorf("command %q has a PHP-style name but is not a PHP command (see port/inventory/commands.json); use a name without ':' for a Go-only command", name)
	}
	if c.Name != name {
		return fmt.Errorf("command %q is an alias of PHP command %q; register the PHP name and give the aliases", name, c.Name)
	}
	if !slices.Equal(aliases, c.Aliases) {
		return fmt.Errorf("command %q: aliases %q must be the PHP aliases %q", name, aliases, c.Aliases)
	}
	return nil
}

func containsColon(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == ':' {
			return true
		}
	}
	return false
}
