package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type Mailbox struct {
	ID          string     `json:"id"`
	AccountID   string     `json:"account_id"`
	Name        string     `json:"name"`
	Delimiter   string     `json:"delimiter"`
	Attributes  []string   `json:"attributes"`
	UIDValidity int64      `json:"uid_validity"`
	LastUID     int64      `json:"last_uid"`
	LastSyncAt  *time.Time `json:"last_sync_at,omitempty"`
	UnreadCount int        `json:"unread_count"`
}

// MailboxUpsertParams holds the data needed to upsert a mailbox.
// Defined here (not in the imap package) to avoid circular imports.
type MailboxUpsertParams struct {
	Name       string
	Delimiter  string
	Attributes []string
}

// UpsertMailbox inserts or updates a mailbox record (keyed on account_id + name).
func (db *DB) UpsertMailbox(ctx context.Context, accountID string, info MailboxUpsertParams) (Mailbox, error) {
	attrsJSON, err := json.Marshal(info.Attributes)
	if err != nil {
		return Mailbox{}, fmt.Errorf("marshal attributes: %w", err)
	}

	row := db.QueryRowContext(ctx, `
		INSERT INTO mailboxes (account_id, name, delimiter, attributes)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(account_id, name) DO UPDATE SET
		  delimiter  = excluded.delimiter,
		  attributes = excluded.attributes
		RETURNING id, account_id, name, delimiter, attributes,
		          uid_validity, last_uid, last_sync_at, unread_count`,
		accountID, info.Name, info.Delimiter, string(attrsJSON),
	)
	return scanMailbox(row)
}

// UpdateUIDValidity updates the uid_validity field for a mailbox.
func (db *DB) UpdateUIDValidity(ctx context.Context, mailboxID string, uidValidity int64) error {
	_, err := db.ExecContext(ctx,
		`UPDATE mailboxes SET uid_validity = ? WHERE id = ?`,
		uidValidity, mailboxID,
	)
	return err
}

// ResetMailboxUIDs records a new UIDVALIDITY together with the last UID the
// filter pass has handled: UIDs cached under the old UIDVALIDITY are void.
func (db *DB) ResetMailboxUIDs(ctx context.Context, mailboxID string, uidValidity, lastUID int64) error {
	_, err := db.ExecContext(ctx,
		`UPDATE mailboxes SET uid_validity = ?, last_uid = ? WHERE id = ?`,
		uidValidity, lastUID, mailboxID,
	)
	return err
}

// ListMailboxes returns all mailboxes for the given account.
func (db *DB) ListMailboxes(ctx context.Context, accountID string) ([]Mailbox, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT id, account_id, name, delimiter, attributes,
		       uid_validity, last_uid, last_sync_at, unread_count
		FROM mailboxes WHERE account_id = ? ORDER BY name ASC`,
		accountID,
	)
	if err != nil {
		return nil, fmt.Errorf("list mailboxes: %w", err)
	}
	defer rows.Close()

	var result []Mailbox
	for rows.Next() {
		m, err := scanMailboxRow(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	if result == nil {
		result = []Mailbox{}
	}
	return result, rows.Err()
}

// GetMailboxByName returns a mailbox by account and name.
func (db *DB) GetMailboxByName(ctx context.Context, accountID, name string) (Mailbox, error) {
	row := db.QueryRowContext(ctx, `
		SELECT id, account_id, name, delimiter, attributes,
		       uid_validity, last_uid, last_sync_at, unread_count
		FROM mailboxes WHERE account_id = ? AND name = ?`,
		accountID, name,
	)
	m, err := scanMailbox(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Mailbox{}, ErrNotFound
	}
	return m, err
}

// GetMailboxByID returns a mailbox by its ID.
func (db *DB) GetMailboxByID(ctx context.Context, mailboxID string) (Mailbox, error) {
	row := db.QueryRowContext(ctx, `
		SELECT id, account_id, name, delimiter, attributes,
		       uid_validity, last_uid, last_sync_at, unread_count
		FROM mailboxes WHERE id = ?`,
		mailboxID,
	)
	m, err := scanMailbox(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Mailbox{}, ErrNotFound
	}
	return m, err
}

// ListNotifyMailboxes returns mailboxes with notify_enabled=true for an account,
// up to maxCount (for IDLE connection limit). Only prefs of the account's
// owner count.
func (db *DB) ListNotifyMailboxes(ctx context.Context, accountID string, maxCount int) ([]Mailbox, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT m.id, m.account_id, m.name, m.delimiter, m.attributes,
		       m.uid_validity, m.last_uid, m.last_sync_at, m.unread_count
		FROM mailboxes m
		JOIN accounts a ON a.id = m.account_id
		JOIN mailbox_notification_prefs p ON p.mailbox_id = m.id AND p.user_id = a.user_id
		WHERE m.account_id = ? AND p.notify_enabled = 1
		ORDER BY m.name ASC
		LIMIT ?`,
		accountID, maxCount,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []Mailbox
	for rows.Next() {
		m, err := scanMailboxRow(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

// GetMailboxByAttribute finds the first mailbox for an account whose attributes
// contain attr (e.g. `\Sent`). Falls back to searching by name if not found.
func (db *DB) GetMailboxByAttribute(ctx context.Context, accountID, attr string) (Mailbox, error) {
	// SQLite JSON_EACH to find attribute in JSON array
	rows, err := db.QueryContext(ctx, `
		SELECT id, account_id, name, delimiter, attributes, uid_validity, last_uid, last_sync_at, unread_count
		FROM mailboxes
		WHERE account_id = ?
		  AND EXISTS (
		      SELECT 1 FROM json_each(attributes)
		      WHERE lower(value) = lower(?)
		  )
		LIMIT 1`,
		accountID, attr,
	)
	if err != nil {
		return Mailbox{}, fmt.Errorf("get mailbox by attr: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		m, err := scanMailboxRow(rows)
		if err != nil {
			return Mailbox{}, err
		}
		return m, nil
	}
	return Mailbox{}, ErrNotFound
}

func scanMailbox(row *sql.Row) (Mailbox, error) {
	var m Mailbox
	var attrsJSON string
	var lastSyncAt sql.NullTime
	err := row.Scan(
		&m.ID, &m.AccountID, &m.Name, &m.Delimiter, &attrsJSON,
		&m.UIDValidity, &m.LastUID, &lastSyncAt, &m.UnreadCount,
	)
	if err != nil {
		return Mailbox{}, fmt.Errorf("scan mailbox: %w", err)
	}
	if lastSyncAt.Valid {
		m.LastSyncAt = &lastSyncAt.Time
	}
	if err := json.Unmarshal([]byte(attrsJSON), &m.Attributes); err != nil || m.Attributes == nil {
		m.Attributes = []string{}
	}
	return m, nil
}

func scanMailboxRow(rows *sql.Rows) (Mailbox, error) {
	var m Mailbox
	var attrsJSON string
	var lastSyncAt sql.NullTime
	err := rows.Scan(
		&m.ID, &m.AccountID, &m.Name, &m.Delimiter, &attrsJSON,
		&m.UIDValidity, &m.LastUID, &lastSyncAt, &m.UnreadCount,
	)
	if err != nil {
		return Mailbox{}, fmt.Errorf("scan mailbox row: %w", err)
	}
	if lastSyncAt.Valid {
		m.LastSyncAt = &lastSyncAt.Time
	}
	if err := json.Unmarshal([]byte(attrsJSON), &m.Attributes); err != nil || m.Attributes == nil {
		m.Attributes = []string{}
	}
	return m, nil
}

// UpdateUnreadCount stores the latest unseen count in the DB so the sidebar
// can display unread badges without issuing a live IMAP STATUS command.
func (db *DB) UpdateUnreadCount(ctx context.Context, mailboxID string, count int) error {
	_, err := db.ExecContext(ctx,
		`UPDATE mailboxes SET unread_count = ? WHERE id = ?`,
		count, mailboxID,
	)
	return err
}
