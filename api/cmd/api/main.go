// Command api runs the MCP Relay Go API server.
package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"

	"mcp-relay/api/internal/app"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/logging"
	"mcp-relay/api/internal/otelx"
)

func main() {
	// Match `node --env-file-if-exists .env`.
	_ = godotenv.Load()

	cfg, err := config.Load()
	if err != nil {
		// Match the original's fail-fast output.
		os.Stderr.WriteString("❌ Invalid environment variables:\n" + err.Error() + "\n")
		os.Exit(1)
	}
	log := logging.New(cfg.LogLevel, cfg.IsDevelopment())

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	db, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	log.Info("running database migrations...")
	if _, err := database.Migrate(ctx, db, log); err != nil {
		log.Error("migration failed", "error", err)
		os.Exit(1)
	}
	if err := db.Ping(ctx); err != nil {
		log.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	log.Info("database connection established")

	flushTraces, err := otelx.Init(ctx, otelx.Options{
		Enabled: cfg.OTelEnabled, ServiceName: cfg.OTelServiceName, ServiceVersion: cfg.GitCommit, Log: log,
	})
	if err != nil {
		log.Warn("OpenTelemetry export is off", "error", err)
	}
	defer func() { // runs last: flush what the shutdown still recorded
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer flushCancel()
		if err := flushTraces(flushCtx); err != nil {
			log.Warn("failed to flush OpenTelemetry spans", "error", err)
		}
	}()

	a, err := app.New(ctx, cfg, db, log)
	if err != nil {
		log.Error("failed to build app", "error", err)
		os.Exit(1)
	}
	if a.Runner != nil {
		a.Runner.Start(ctx)
		defer a.Runner.Stop()
	}
	a.AIGW.Start(ctx)
	defer a.AIGW.Stop()
	a.Events.Start(ctx) // ends open streams when ctx ends
	defer a.Events.Stop()
	a.Grants.Start(ctx) // ends expired grants and tells their agents
	defer a.Grants.Stop()

	srv := &http.Server{
		Addr:              cfg.Host + ":" + itoa(cfg.Port),
		Handler:           a.Handler(),
		ReadHeaderTimeout: 30 * time.Second,
	}
	go func() {
		log.Info("server running", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", "error", err)
			cancel()
		}
	}()

	<-ctx.Done()
	log.Info("shutting down gracefully")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	_ = srv.Shutdown(shutdownCtx)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
