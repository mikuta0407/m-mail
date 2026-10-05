package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"strings"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

type DB struct {
	*sql.DB
}

// New opens a SQLite database, runs migrations, and returns a DB instance.
// migrationsFS should be the embed.FS containing migration SQL files under "migrations/".
func New(path string, migrationsFS fs.FS) (*DB, error) {
	sqlDB, err := sql.Open("sqlite", dsnWithPragmas(path))
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// SQLite performs best with a single writer
	sqlDB.SetMaxOpenConns(1)

	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	if err := runMigrations(sqlDB, migrationsFS); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("migrations: %w", err)
	}

	return &DB{sqlDB}, nil
}

// dsnWithPragmas appends the PRAGMAs as _pragma DSN parameters, which
// modernc.org/sqlite applies to every new connection. foreign_keys and
// busy_timeout are per-connection settings: executed once after Open they
// would silently be lost whenever database/sql replaces the connection.
func dsnWithPragmas(path string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)"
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
