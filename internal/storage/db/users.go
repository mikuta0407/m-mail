package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type User struct {
	ID           string
	Email        string
	PasswordHash string
	IsAdmin      bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const userColumns = `id, email, password_hash, is_admin, created_at, updated_at`

// CreateUser inserts a user. The very first user of the instance becomes admin.
func (db *DB) CreateUser(ctx context.Context, email, passwordHash string) (User, error) {
	row := db.QueryRowContext(ctx,
		`INSERT INTO users (email, password_hash, is_admin)
		 VALUES (?, ?, NOT EXISTS (SELECT 1 FROM users))
		 RETURNING `+userColumns,
		email, passwordHash,
	)
	return scanUser(row)
}

// RegisterUser creates a user via self-registration. When allowAdditional is
// false only the first (bootstrap) user may be created; the existence check
// and the insert run in one statement so concurrent requests can't both win.
func (db *DB) RegisterUser(ctx context.Context, email, passwordHash string, allowAdditional bool) (User, error) {
	if allowAdditional {
		return db.CreateUser(ctx, email, passwordHash)
	}
	row := db.QueryRowContext(ctx,
		`INSERT INTO users (email, password_hash, is_admin)
		 SELECT ?, ?, 1 WHERE NOT EXISTS (SELECT 1 FROM users)
		 RETURNING `+userColumns,
		email, passwordHash,
	)
	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrRegistrationClosed
	}
	return u, err
}

// HasUsers reports whether at least one user exists.
func (db *DB) HasUsers(ctx context.Context) (bool, error) {
	var exists bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users)`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("has users: %w", err)
	}
	return exists, nil
}

func (db *DB) GetUserByEmail(ctx context.Context, email string) (User, error) {
	row := db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE email = ?`,
		email,
	)
	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

func (db *DB) GetUserByID(ctx context.Context, id string) (User, error) {
	row := db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE id = ?`,
		id,
	)
	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

func scanUser(row *sql.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.IsAdmin, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return User{}, fmt.Errorf("scan user: %w", err)
	}
	return u, nil
}
