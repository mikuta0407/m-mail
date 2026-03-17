package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type OutboxItem struct {
	ID          string    `json:"id"`
	AccountID   string    `json:"account_id"`
	Status      string    `json:"status"` // pending | sending | sent | failed
	MimeRaw     []byte    `json:"-"`
	ToAddrs     []string  `json:"to_addrs"`
	Subject     string    `json:"subject"`
	Error       string    `json:"error,omitempty"`
	Retries     int       `json:"retries"`
	NextRetryAt time.Time `json:"next_retry_at"`
	CreatedAt   time.Time `json:"created_at"`
}

func (db *DB) CreateOutboxItem(ctx context.Context, accountID string, mimeRaw []byte, toAddrs []string, subject string) (OutboxItem, error) {
	toJSON, err := json.Marshal(toAddrs)
	if err != nil {
		return OutboxItem{}, fmt.Errorf("marshal to_addrs: %w", err)
	}
	row := db.QueryRowContext(ctx, `
		INSERT INTO outbox (account_id, mime_raw, to_addrs, subject)
		VALUES (?, ?, ?, ?)
		RETURNING id, account_id, status, mime_raw, to_addrs, subject, error, retries, next_retry_at, created_at`,
		accountID, mimeRaw, string(toJSON), subject,
	)
	return scanOutboxItem(row)
}

func (db *DB) GetOutboxItem(ctx context.Context, userID, id string) (OutboxItem, error) {
	row := db.QueryRowContext(ctx, `
		SELECT o.id, o.account_id, o.status, o.mime_raw, o.to_addrs, o.subject, o.error, o.retries, o.next_retry_at, o.created_at
		FROM outbox o
		JOIN accounts a ON a.id = o.account_id
		WHERE o.id = ? AND a.user_id = ?`,
		id, userID,
	)
	item, err := scanOutboxItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return OutboxItem{}, ErrNotFound
	}
	return item, err
}

// GetPendingOutboxItems returns up to 10 items ready to send.
func (db *DB) GetPendingOutboxItems(ctx context.Context) ([]OutboxItem, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT id, account_id, status, mime_raw, to_addrs, subject, error, retries, next_retry_at, created_at
		FROM outbox
		WHERE status = 'pending' AND next_retry_at <= strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		ORDER BY created_at ASC
		LIMIT 10`,
	)
	if err != nil {
		return nil, fmt.Errorf("get pending: %w", err)
	}
	defer rows.Close()

	var items []OutboxItem
	for rows.Next() {
		item, err := scanOutboxItemRow(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (db *DB) MarkOutboxSending(ctx context.Context, id string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='sending', updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=? AND status='pending'`,
		id,
	)
	return err
}

func (db *DB) MarkOutboxSent(ctx context.Context, id string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='sent', updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		id,
	)
	return err
}

func (db *DB) MarkOutboxFailed(ctx context.Context, id, errMsg string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='failed', error=?, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		errMsg, id,
	)
	return err
}

func (db *DB) ScheduleOutboxRetry(ctx context.Context, id string, retries int, nextRetry time.Time) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='pending', retries=?, next_retry_at=?, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		retries, nextRetry.UTC().Format("2006-01-02T15:04:05Z"), id,
	)
	return err
}

func scanOutboxItem(row *sql.Row) (OutboxItem, error) {
	var item OutboxItem
	var errMsg sql.NullString
	var toJSON string
	err := row.Scan(
		&item.ID, &item.AccountID, &item.Status, &item.MimeRaw, &toJSON,
		&item.Subject, &errMsg, &item.Retries, &item.NextRetryAt, &item.CreatedAt,
	)
	if err != nil {
		return OutboxItem{}, fmt.Errorf("scan outbox: %w", err)
	}
	if errMsg.Valid {
		item.Error = errMsg.String
	}
	if err := json.Unmarshal([]byte(toJSON), &item.ToAddrs); err != nil {
		item.ToAddrs = []string{}
	}
	return item, nil
}

func scanOutboxItemRow(rows *sql.Rows) (OutboxItem, error) {
	var item OutboxItem
	var errMsg sql.NullString
	var toJSON string
	err := rows.Scan(
		&item.ID, &item.AccountID, &item.Status, &item.MimeRaw, &toJSON,
		&item.Subject, &errMsg, &item.Retries, &item.NextRetryAt, &item.CreatedAt,
	)
	if err != nil {
		return OutboxItem{}, fmt.Errorf("scan outbox row: %w", err)
	}
	if errMsg.Valid {
		item.Error = errMsg.String
	}
	if err := json.Unmarshal([]byte(toJSON), &item.ToAddrs); err != nil {
		item.ToAddrs = []string{}
	}
	return item, nil
}
