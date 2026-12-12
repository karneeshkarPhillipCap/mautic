// Command mautic is the Mautic Go backend. All logic is in internal/app.
package main

import (
	"os"

	"mauticgo/internal/app"
)

func main() {
	os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
}
