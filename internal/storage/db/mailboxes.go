package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Mailbox struct {
	ID          string   `json:"id"`
	AccountID   string   `json:"account_id"`
	Name        string   `json:"name"`
	Delimiter   string   `json:"delimiter"`
	Attributes  []string `json:"attributes"`
	UIDValidity int64    `json:"uid_validity"`
	LastUID     int64    `json:"last_uid"`
	// LastUIDSet reports whether LastUID is a filter pass position at all;
	// LastUID 0 with LastUIDSet means "baselined on an empty mailbox".
	LastUIDSet  bool       `json:"-"`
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
		          uid_validity, last_uid, last_uid_set, last_sync_at, unread_count`,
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
		`UPDATE mailboxes SET uid_validity = ?, last_uid = ?, last_uid_set = 1 WHERE id = ?`,
		uidValidity, lastUID, mailboxID,
	)
	return err
}

// RecordUIDValidity stores the UIDVALIDITY the mailbox list sync read for
// a mailbox whose stored one is oldUIDValidity (compare-and-swap: nothing
// happens if another writer changed it meanwhile). An unknown (0) old
// value is simply filled in; the filter pass position is left alone, it
// refers to the current UIDs. A different known value means the folder
// was recreated: a set position then restarts at endUID, the current end
// of the mailbox (endUID < 0: unknown, the position is cleared and the
// next filter pass baselines it). reset reports that case.
func (db *DB) RecordUIDValidity(ctx context.Context, mailboxID string, oldUIDValidity, uidValidity, endUID int64) (reset bool, err error) {
	if oldUIDValidity == 0 {
		_, err := db.ExecContext(ctx,
			`UPDATE mailboxes SET uid_validity = ? WHERE id = ? AND uid_validity = 0`,
			uidValidity, mailboxID,
		)
		return false, err
	}
	res, err := db.ExecContext(ctx, `
		UPDATE mailboxes
		SET uid_validity = ?,
		    last_uid = CASE WHEN last_uid_set = 1 AND ? >= 0 THEN ? ELSE last_uid END,
		    last_uid_set = CASE WHEN ? < 0 THEN 0 ELSE last_uid_set END
		WHERE id = ? AND uid_validity = ?`,
		uidValidity, endUID, endUID, endUID, mailboxID, oldUIDValidity,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ListMailboxes returns all mailboxes for the given account.
func (db *DB) ListMailboxes(ctx context.Context, accountID string) ([]Mailbox, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT id, account_id, name, delimiter, attributes,
		       uid_validity, last_uid, last_uid_set, last_sync_at, unread_count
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
		       uid_validity, last_uid, last_uid_set, last_sync_at, unread_count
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
		       uid_validity, last_uid, last_uid_set, last_sync_at, unread_count
		FROM mailboxes WHERE id = ?`,
		mailboxID,
	)
	m, err := scanMailbox(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Mailbox{}, ErrNotFound
	}
	return m, err
}

// unselectableSQL is true for a mailbox row m whose attributes say it
// cannot be selected (\Noselect, \NonExistent).
const unselectableSQL = `EXISTS (SELECT 1 FROM json_each(m.attributes) WHERE lower(value) IN ('\noselect', '\nonexistent'))`

// Selectable reports whether the mailbox can be selected (opened, watched,
// moved into): it is neither \Noselect nor \NonExistent.
func (m Mailbox) Selectable() bool {
	for _, attr := range m.Attributes {
		if strings.EqualFold(attr, `\Noselect`) || strings.EqualFold(attr, `\NonExistent`) {
			return false
		}
	}
	return true
}

// ListNotifyMailboxes returns the selectable mailboxes with
// notify_enabled=true for an account, by name, up to maxCount (<= 0: all).
// Only prefs of the account's owner count.
func (db *DB) ListNotifyMailboxes(ctx context.Context, accountID string, maxCount int) ([]Mailbox, error) {
	if maxCount <= 0 {
		maxCount = -1 // SQLite: no limit
	}
	rows, err := db.QueryContext(ctx, `
		SELECT m.id, m.account_id, m.name, m.delimiter, m.attributes,
		       m.uid_validity, m.last_uid, m.last_uid_set, m.last_sync_at, m.unread_count
		FROM mailboxes m
		JOIN accounts a ON a.id = m.account_id
		JOIN mailbox_notification_prefs p ON p.mailbox_id = m.id AND p.user_id = a.user_id
		WHERE m.account_id = ? AND p.notify_enabled = 1 AND NOT `+unselectableSQL+`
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

// CountNotifyMailboxes counts the account's selectable mailboxes with
// notify_enabled=true (owner's prefs only), not counting excludeMailboxID.
func (db *DB) CountNotifyMailboxes(ctx context.Context, accountID, excludeMailboxID string) (int, error) {
	var n int
	err := db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM mailboxes m
		JOIN accounts a ON a.id = m.account_id
		JOIN mailbox_notification_prefs p ON p.mailbox_id = m.id AND p.user_id = a.user_id
		WHERE m.account_id = ? AND p.notify_enabled = 1 AND m.id != ? AND NOT `+unselectableSQL,
		accountID, excludeMailboxID,
	).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count notify mailboxes: %w", err)
	}
	return n, nil
}

// RenameMailbox gives a mailbox row a new name in place (the folder was
// renamed on the server), keeping its ID and with it the filters,
// notification settings and positions that refer to it.
func (db *DB) RenameMailbox(ctx context.Context, accountID, mailboxID, newName string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE mailboxes SET name = ? WHERE id = ? AND account_id = ?`,
		newName, mailboxID, accountID,
	)
	if err != nil {
		return fmt.Errorf("rename mailbox: %w", err)
	}
	return nil
}

// GetMailboxByAttribute finds the mailbox of an account whose attributes
// contain attr (e.g. `\Sent`), compared case-insensitively. If several do,
// an exact-case match wins, then the first by name, so the choice is stable.
func (db *DB) GetMailboxByAttribute(ctx context.Context, accountID, attr string) (Mailbox, error) {
	// SQLite JSON_EACH to find attribute in JSON array
	rows, err := db.QueryContext(ctx, `
		SELECT id, account_id, name, delimiter, attributes, uid_validity, last_uid, last_uid_set, last_sync_at, unread_count
		FROM mailboxes
		WHERE account_id = ?
		  AND EXISTS (
		      SELECT 1 FROM json_each(attributes)
		      WHERE lower(value) = lower(?)
		  )
		ORDER BY EXISTS (SELECT 1 FROM json_each(attributes) WHERE value = ?) DESC, name ASC
		LIMIT 1`,
		accountID, attr, attr,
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
		&m.UIDValidity, &m.LastUID, &m.LastUIDSet, &lastSyncAt, &m.UnreadCount,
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
		&m.UIDValidity, &m.LastUID, &m.LastUIDSet, &lastSyncAt, &m.UnreadCount,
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

// DeleteMailboxesExcept removes the account's mailboxes whose name is not in
// keep (they no longer exist on the server) and returns the removed rows.
// Notification prefs of a removed mailbox go with it (FK cascade). Filters
// targeting it are disabled and lose their target (ON DELETE SET NULL), so
// the user can pick a new one instead of recreating them. Filters using a
// removed mailbox as a source lose that condition; one left without any
// source mailbox is disabled too, while one with other sources left keeps
// running on those.
func (db *DB) DeleteMailboxesExcept(ctx context.Context, accountID string, keep []string) ([]Mailbox, error) {
	keepSet := make(map[string]bool, len(keep))
	for _, name := range keep {
		keepSet[name] = true
	}
	current, err := db.ListMailboxes(ctx, accountID)
	if err != nil {
		return nil, err
	}
	var removed []Mailbox
	for _, mb := range current {
		if !keepSet[mb.Name] {
			removed = append(removed, mb)
		}
	}
	if len(removed) == 0 {
		return nil, nil
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin mailbox delete: %w", err)
	}
	defer tx.Rollback()
	for _, mb := range removed {
		if _, err := tx.ExecContext(ctx, `
			UPDATE mail_filters
			SET enabled = 0, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
			WHERE account_id = ? AND target_mailbox_id = ?`,
			accountID, mb.ID,
		); err != nil {
			return nil, fmt.Errorf("disable filters targeting mailbox: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM mail_filter_conditions
			WHERE field = 'mailbox' AND value = ?
			  AND filter_id IN (SELECT id FROM mail_filters WHERE account_id = ?)`,
			mb.ID, accountID,
		); err != nil {
			return nil, fmt.Errorf("delete filter conditions of mailbox: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM mailboxes WHERE id = ? AND account_id = ?`, mb.ID, accountID,
		); err != nil {
			return nil, fmt.Errorf("delete mailbox: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE mail_filters
		SET enabled = 0, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
		WHERE account_id = ? AND enabled = 1
		  AND NOT EXISTS (
		      SELECT 1 FROM mail_filter_conditions c
		      WHERE c.filter_id = mail_filters.id AND c.field = 'mailbox'
		  )`,
		accountID,
	); err != nil {
		return nil, fmt.Errorf("disable sourceless filters: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit mailbox delete: %w", err)
	}
	return removed, nil
}
