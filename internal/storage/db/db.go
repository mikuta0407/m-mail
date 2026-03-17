package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

type DB struct {
	*sql.DB
}

// New opens a SQLite database, runs migrations, and returns a DB instance.
// migrationsFS should be the embed.FS containing migration SQL files under "migrations/".
func New(path string, migrationsFS fs.FS) (*DB, error) {
	// WAL mode for better concurrent read performance; foreign keys on
	dsn := fmt.Sprintf("%s?_journal=WAL&_foreign_keys=on", path)
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// SQLite performs best with a single writer
	sqlDB.SetMaxOpenConns(1)

	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	if err := runMigrations(sqlDB, migrationsFS); err != nil {
		return nil, fmt.Errorf("migrations: %w", err)
	}

	return &DB{sqlDB}, nil
}

func runMigrations(sqlDB *sql.DB, migrationsFS fs.FS) error {
	goose.SetBaseFS(migrationsFS)
	goose.SetLogger(goose.NopLogger())

	if err := goose.SetDialect("sqlite3"); err != nil {
		return err
	}

	return goose.Up(sqlDB, "migrations")
}

// Ping checks the database connection.
func (db *DB) Ping(ctx context.Context) error {
	return db.PingContext(ctx)
}
