package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type User struct {
	ID           string
	Email        string
	PasswordHash string
	IsAdmin      bool
	// SessionGeneration is stored in the session cookie at login; sessions
	// carrying another value are rejected (see IncrementSessionGeneration).
	SessionGeneration int64
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

const userColumns = `id, email, password_hash, is_admin, session_generation, created_at, updated_at`

// NormalizeEmail returns the canonical (trimmed, lowercase) form of an email
// address. Emails are stored in this form and compared case-insensitively.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// CreateUser inserts a user. The very first user of the instance becomes admin.
func (db *DB) CreateUser(ctx context.Context, email, passwordHash string) (User, error) {
	row := db.QueryRowContext(ctx,
		`INSERT INTO users (email, password_hash, is_admin)
		 VALUES (?, ?, NOT EXISTS (SELECT 1 FROM users))
		 RETURNING `+userColumns,
		NormalizeEmail(email), passwordHash,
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
		NormalizeEmail(email), passwordHash,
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

// GetUserByEmail looks up a user case-insensitively. Should legacy rows
// differ only in case (see migration 00009), the one spelled exactly as
// given wins, so email must be passed as typed (trimmed), not normalized.
func (db *DB) GetUserByEmail(ctx context.Context, email string) (User, error) {
	email = strings.TrimSpace(email)
	row := db.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE email = ? COLLATE NOCASE
		 ORDER BY email = ? DESC, email = ? DESC LIMIT 1`,
		email, email, NormalizeEmail(email),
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

// GetSessionGeneration returns the user's current session generation.
func (db *DB) GetSessionGeneration(ctx context.Context, userID string) (int64, error) {
	var gen int64
	err := db.QueryRowContext(ctx,
		`SELECT session_generation FROM users WHERE id = ?`, userID,
	).Scan(&gen)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("get session generation: %w", err)
	}
	return gen, nil
}

// IncrementSessionGeneration revokes every session issued to the user so far
// (logout from all devices).
func (db *DB) IncrementSessionGeneration(ctx context.Context, userID string) error {
	res, err := db.ExecContext(ctx,
		`UPDATE users SET session_generation = session_generation + 1,
		   updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
		 WHERE id = ?`, userID,
	)
	if err != nil {
		return fmt.Errorf("increment session generation: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanUser(row *sql.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.IsAdmin, &u.SessionGeneration, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return User{}, fmt.Errorf("scan user: %w", err)
	}
	return u, nil
}
