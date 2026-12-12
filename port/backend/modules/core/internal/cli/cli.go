// Package cli holds the console commands of the core module.
package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"mauticgo/modules/core/internal/service"
)

// Version gives the `version` command. It prints the Go build and the PHP
// Mautic version that the binary copies.
func Version(svc *service.Service) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the Go build and the Mautic version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			b := svc.Build()
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "mautic-go %s (Mautic %s)\n", b.GoVersion, b.MauticVersion)
			return err
		},
	}
}
