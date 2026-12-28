// Package migrations provides the embedded PostgreSQL schema and seed data.
package migrations

import (
	"context"
	"database/sql"
	"embed"

	"github.com/pressly/goose/v3"
)

// FS contains all versioned SQL migrations.
//
//go:embed *.sql
var FS embed.FS

// Up applies pending migrations without changing Goose's global configuration.
func Up(ctx context.Context, db *sql.DB) error {
	provider, err := goose.NewProvider(goose.DialectPostgres, db, FS)
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}
