// Package log builds the slog logger of the app. It has no global state:
// the app makes one logger and gives it to each part that needs it.
package log

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// Options selects the output format and the minimum level.
type Options struct {
	// Format is "text" or "json". Empty means "text".
	Format string
	// Level is "debug", "info", "warn" or "error". Empty means "info".
	Level string
}

// New returns a logger that writes to w.
func New(w io.Writer, opt Options) (*slog.Logger, error) {
	var level slog.Level
	if opt.Level != "" {
		if err := level.UnmarshalText([]byte(opt.Level)); err != nil {
			return nil, fmt.Errorf("log: level %q: %w", opt.Level, err)
		}
	}
	ho := &slog.HandlerOptions{Level: level}
	switch strings.ToLower(opt.Format) {
	case "", "text":
		return slog.New(slog.NewTextHandler(w, ho)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(w, ho)), nil
	default:
		return nil, fmt.Errorf("log: format %q must be text or json", opt.Format)
	}
}

// Discard returns a logger that drops all records, for tests.
func Discard() *slog.Logger { return slog.New(slog.DiscardHandler) }
