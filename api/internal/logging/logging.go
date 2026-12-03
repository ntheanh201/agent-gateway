// Package logging provides the process-wide structured logger.
package logging

import (
	"log/slog"
	"os"
	"strings"
)

// New builds a slog logger at the requested level. Development mode uses a
// human friendly text handler; other modes emit JSON, matching pino's shape
// closely enough for operational parity.
func New(level string, development bool) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "fatal":
		lvl = slog.LevelError
	case "error":
		lvl = slog.LevelError
	case "warn":
		lvl = slog.LevelWarn
	case "debug":
		lvl = slog.LevelDebug
	case "trace":
		lvl = slog.LevelDebug - 4
	default:
		lvl = slog.LevelInfo
	}

	opts := &slog.HandlerOptions{Level: lvl}
	var h slog.Handler
	if development {
		h = slog.NewTextHandler(os.Stdout, opts)
	} else {
		h = slog.NewJSONHandler(os.Stdout, opts)
	}
	l := slog.New(h)
	slog.SetDefault(l)
	return l
}

// NewTest returns a logger that writes to stderr at warn level, useful in tests.
func NewTest() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
}
