package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SettingRegistrationEnabled controls whether new users may self-register
// (once the first user exists). Values: "true" / "false".
const SettingRegistrationEnabled = "registration_enabled"

// GetAppSetting returns the value for key, or ErrNotFound if unset.
func (db *DB) GetAppSetting(ctx context.Context, key string) (string, error) {
	var v string
	err := db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("get app setting: %w", err)
	}
	return v, nil
}

func (db *DB) SetAppSetting(ctx context.Context, key, value string) error {
	_, err := db.ExecContext(ctx, `
		INSERT INTO app_settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value,
		  updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')`,
		key, value,
	)
	if err != nil {
		return fmt.Errorf("set app setting: %w", err)
	}
	return nil
}
