package database

import (
	"context"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"log/slog"

	"mcp-relay/api/migrations"
)

// Migrate applies the embedded initial schema and records it in a single-row
// _migrations table.
func Migrate(ctx context.Context, db *DB, log *slog.Logger) (int, error) {
	if log == nil {
		log = slog.Default()
	}
	_, err := db.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS "_migrations" (
			id bool primary key default true,
			last_migration int,
			constraint id_unique check ("id")
		);
		INSERT INTO "_migrations" ("id", "last_migration") VALUES (true, -1) on conflict do nothing;
	`, pgx.QueryExecModeSimpleProtocol)
	if err != nil {
		return -1, fmt.Errorf("create migrations table: %w", err)
	}

	var last int
	if err := db.QueryRow(ctx, `SELECT "last_migration" FROM "_migrations"`).Scan(&last); err != nil {
		return -1, fmt.Errorf("read last migration: %w", err)
	}

	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return -1, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)

	for idx, name := range names {
		if len(name) < 4 {
			return last, fmt.Errorf("misnumbered migration %s (expected %d)", name, idx)
		}
		n, convErr := strconv.Atoi(name[:4])
		if convErr != nil || n != idx {
			return last, fmt.Errorf("misnumbered migration %s (expected %d)", name, idx)
		}
	}

	for idx, name := range names {
		if idx <= last {
			continue
		}
		log.Info("running migration", "migration", name)
		contents, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			return last, err
		}
		err = db.Transaction(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(contents), pgx.QueryExecModeSimpleProtocol); err != nil {
				return fmt.Errorf("apply %s: %w", name, err)
			}
			if _, err := tx.Exec(ctx, `UPDATE "_migrations" SET "last_migration" = $1`, idx); err != nil {
				return fmt.Errorf("record %s: %w", name, err)
			}
			return nil
		})
		if err != nil {
			return last, err
		}
		log.Info("migration completed", "migration", name)
		last = idx
	}
	return last, nil
}

// ResetForTests drops the public schema and reapplies every migration.
func ResetForTests(ctx context.Context, db *DB, log *slog.Logger) error {
	if _, err := db.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		return err
	}
	_, err := Migrate(ctx, db, log)
	return err
}
