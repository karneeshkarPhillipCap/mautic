package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"mauticgo/internal/platform/httpx"
	platlog "mauticgo/internal/platform/log"
	"mauticgo/internal/platform/module"
)

// DefaultAddr is the listen address of `serve`. The proxy (port/proxy)
// sends the moved route groups here.
const DefaultAddr = "127.0.0.1:18600"

// globalFlags are the flags of the root command. Main reads them before
// the app is built, because the module commands come from the app.
type globalFlags struct {
	root, logFormat, logLevel string
}

func (g *globalFlags) bind(cmd *cobra.Command) {
	f := cmd.PersistentFlags()
	f.StringVar(&g.root, "root", g.root, "Mautic install dir (the dir that holds app/); default: $MAUTIC_ROOT, else the first parent of the working dir with app/AppKernel.php")
	f.StringVar(&g.logFormat, "log-format", g.logFormat, "log format: text or json")
	f.StringVar(&g.logLevel, "log-level", g.logLevel, "log level: debug, info, warn or error")
}

// Main runs the binary with args (without the program name) and returns the
// exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	if err := run(args, stdout, stderr); err != nil {
		_, _ = fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	return 0
}

func run(args []string, stdout, stderr io.Writer) error {
	g := globalFlags{logFormat: "text", logLevel: "info"}
	if err := scanGlobalFlags(args, &g); err != nil {
		return err
	}
	logger, err := platlog.New(stderr, platlog.Options{Format: g.logFormat, Level: g.logLevel})
	if err != nil {
		return err
	}
	root, err := findRoot(g.root)
	if err != nil {
		return err
	}
	a, err := New(Options{Root: root, Logger: logger})
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()

	cmd := a.RootCommand(&g)
	cmd.SetArgs(args)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	if err := notPorted(cmd, args); err != nil {
		return err
	}
	return cmd.Execute()
}

// RootCommand builds the cobra tree: `serve` plus the commands of the
// enabled modules.
func (a *App) RootCommand(g *globalFlags) *cobra.Command {
	if g == nil {
		g = &globalFlags{logFormat: "text", logLevel: "info"}
	}
	root := &cobra.Command{
		Use:           "mautic",
		Short:         "Mautic Go backend",
		Long:          "Mautic Go backend. It serves the route groups that moved from PHP, and runs the console commands that moved from bin/console, with the same names.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	g.bind(root)
	root.AddCommand(a.serveCommand())
	for _, c := range a.Registry.Commands() {
		root.AddCommand(c.Item)
	}
	return root
}

func (a *App) serveCommand() *cobra.Command {
	addr := DefaultAddr
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve HTTP for the route groups that moved to Go",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return a.Serve(ctx, addr)
		},
	}
	cmd.Flags().StringVar(&addr, "addr", addr, "listen address")
	return cmd
}

// Serve starts the modules, watches the config files, and serves HTTP on
// addr until ctx ends. Then it stops the modules.
func (a *App) Serve(ctx context.Context, addr string) error {
	if err := a.Start(ctx); err != nil {
		return err
	}
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go a.Config.Watch(watchCtx, 0)

	a.Log.Info("serve", "addr", addr, "modules", len(a.Modules), "routes", len(a.Registry.Routes()))
	serveErr := httpx.Serve(ctx, addr, a.Handler(), a.Log)

	stopCtx, done := context.WithTimeout(context.Background(), 30*time.Second)
	defer done()
	return errors.Join(serveErr, a.Stop(stopCtx))
}

// notPorted gives a clear error for a PHP command that no Go module has
// ported yet, in place of cobra's "unknown command".
func notPorted(root *cobra.Command, args []string) error {
	name := firstArg(args)
	if name == "" {
		return nil
	}
	if c, _, err := root.Find([]string{name}); err == nil && c != root {
		return nil
	}
	if php, ok := module.LookupPHPCommand(name); ok {
		return fmt.Errorf("%q (%s) is not ported to Go yet; run it with PHP: bin/console %s", name, php.Bundle, name)
	}
	return nil
}

// firstArg gives the first argument that is not a global flag or its value.
func firstArg(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		case isGlobalFlag(a) && !strings.Contains(a, "="):
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return a
		}
	}
	return ""
}

func isGlobalFlag(a string) bool {
	name, _, _ := strings.Cut(strings.TrimPrefix(a, "--"), "=")
	return strings.HasPrefix(a, "--") && (name == "root" || name == "log-format" || name == "log-level")
}

// scanGlobalFlags reads --root, --log-format and --log-level from args
// before cobra parses them. Cobra parses them again, with the same result.
func scanGlobalFlags(args []string, g *globalFlags) error {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return nil
		}
		if !isGlobalFlag(a) {
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		if !hasVal {
			if i+1 >= len(args) {
				return fmt.Errorf("flag --%s needs a value", name)
			}
			i++
			val = args[i]
		}
		switch name {
		case "root":
			g.root = val
		case "log-format":
			g.logFormat = val
		case "log-level":
			g.logLevel = val
		}
	}
	return nil
}

// findRoot gives the Mautic install dir: the flag, else $MAUTIC_ROOT, else
// the first parent of the working dir that has app/AppKernel.php.
func findRoot(flag string) (string, error) {
	if flag == "" {
		flag = os.Getenv("MAUTIC_ROOT")
	}
	if flag != "" {
		if !isMauticRoot(flag) {
			return "", fmt.Errorf("%s is not a Mautic install dir (no app/AppKernel.php)", flag)
		}
		return filepath.Abs(flag)
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for dir := wd; ; dir = filepath.Dir(dir) {
		if isMauticRoot(dir) {
			return dir, nil
		}
		if filepath.Dir(dir) == dir {
			return "", fmt.Errorf("no Mautic install dir found above %s; use --root or MAUTIC_ROOT", wd)
		}
	}
}

func isMauticRoot(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "app", "AppKernel.php"))
	return err == nil && st.Mode().IsRegular()
}
