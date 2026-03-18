package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type Signature struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	Name      string    `json:"name"`
	Body      string    `json:"body"`
	IsDefault bool      `json:"is_default"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (db *DB) ListSignatures(ctx context.Context, userID string) ([]Signature, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT id, user_id, name, body, is_default, created_at, updated_at
		 FROM signatures WHERE user_id = ? ORDER BY is_default DESC, name ASC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list signatures: %w", err)
	}
	defer rows.Close()

	var result []Signature
	for rows.Next() {
		var s Signature
		var isDefault int
		if err := rows.Scan(&s.ID, &s.UserID, &s.Name, &s.Body, &isDefault, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan signature: %w", err)
		}
		s.IsDefault = isDefault == 1
		result = append(result, s)
	}
	if result == nil {
		result = []Signature{}
	}
	return result, rows.Err()
}

func (db *DB) CreateSignature(ctx context.Context, userID, name, body string, isDefault bool) (Signature, error) {
	if isDefault {
		if _, err := db.ExecContext(ctx,
			`UPDATE signatures SET is_default = 0, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE user_id = ?`,
			userID,
		); err != nil {
			return Signature{}, fmt.Errorf("clear defaults: %w", err)
		}
	}

	row := db.QueryRowContext(ctx,
		`INSERT INTO signatures (user_id, name, body, is_default)
		 VALUES (?, ?, ?, ?)
		 RETURNING id, user_id, name, body, is_default, created_at, updated_at`,
		userID, name, body, boolToInt(isDefault),
	)
	return scanSignature(row)
}

func (db *DB) UpdateSignature(ctx context.Context, userID, id, name, body string, isDefault bool) (Signature, error) {
	if isDefault {
		if _, err := db.ExecContext(ctx,
			`UPDATE signatures SET is_default = 0, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE user_id = ? AND id != ?`,
			userID, id,
		); err != nil {
			return Signature{}, fmt.Errorf("clear defaults: %w", err)
		}
	}

	row := db.QueryRowContext(ctx,
		`UPDATE signatures SET name = ?, body = ?, is_default = ?,
		  updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
		 WHERE id = ? AND user_id = ?
		 RETURNING id, user_id, name, body, is_default, created_at, updated_at`,
		name, body, boolToInt(isDefault), id, userID,
	)
	s, err := scanSignature(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Signature{}, ErrNotFound
	}
	return s, err
}

func (db *DB) DeleteSignature(ctx context.Context, userID, id string) error {
	res, err := db.ExecContext(ctx,
		`DELETE FROM signatures WHERE id = ? AND user_id = ?`, id, userID,
	)
	if err != nil {
		return fmt.Errorf("delete signature: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanSignature(row *sql.Row) (Signature, error) {
	var s Signature
	var isDefault int
	err := row.Scan(&s.ID, &s.UserID, &s.Name, &s.Body, &isDefault, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return Signature{}, fmt.Errorf("scan signature: %w", err)
	}
	s.IsDefault = isDefault == 1
	return s, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
