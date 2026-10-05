package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type NotificationPref struct {
	AccountID string `json:"account_id"`
	// AccountName is the account's display_name, else its email address,
	// else its login name.
	AccountName    string `json:"account_name"`
	MailboxID      string `json:"mailbox_id"`
	MailboxName    string `json:"mailbox_name"`
	NotifyEnabled  bool   `json:"notify_enabled"`
	DesktopEnabled bool   `json:"desktop_enabled"`
}

// notificationPrefColumns is the column list read by scanNotificationPref.
const notificationPrefColumns = `a.id,
		       COALESCE(NULLIF(a.display_name, ''), NULLIF(a.email_address, ''), a.username),
		       m.id, m.name,
		       COALESCE(p.notify_enabled, 0),
		       COALESCE(p.desktop_enabled, 0)`

// GetNotificationPrefs returns all notification prefs for the user (includes all mailboxes;
// ones without a pref row are returned with notify_enabled=false, desktop_enabled=false),
// ordered by account (oldest first), then mailbox name.
func (db *DB) GetNotificationPrefs(ctx context.Context, userID string) ([]NotificationPref, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT `+notificationPrefColumns+`
		FROM mailboxes m
		JOIN accounts a ON a.id = m.account_id
		LEFT JOIN mailbox_notification_prefs p ON p.mailbox_id = m.id AND p.user_id = ?
		WHERE a.user_id = ?
		ORDER BY a.created_at ASC, a.id ASC, m.name ASC`,
		userID, userID,
	)
	if err != nil {
		return nil, fmt.Errorf("get notification prefs: %w", err)
	}
	defer rows.Close()

	var prefs []NotificationPref
	for rows.Next() {
		p, err := scanNotificationPref(rows)
		if err != nil {
			return nil, fmt.Errorf("scan notification pref: %w", err)
		}
		prefs = append(prefs, p)
	}
	if prefs == nil {
		prefs = []NotificationPref{}
	}
	return prefs, rows.Err()
}

// UpsertNotificationPref inserts or updates the notification preference for a mailbox.
// Returns whether notify_enabled changed from old value (for IDLE management).
func (db *DB) UpsertNotificationPref(ctx context.Context, userID, mailboxID string, notifyEnabled, desktopEnabled bool) error {
	_, err := db.ExecContext(ctx, `
		INSERT INTO mailbox_notification_prefs (user_id, mailbox_id, notify_enabled, desktop_enabled)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(user_id, mailbox_id) DO UPDATE SET
		  notify_enabled  = excluded.notify_enabled,
		  desktop_enabled = excluded.desktop_enabled,
		  updated_at      = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')`,
		userID, mailboxID, notifyEnabled, desktopEnabled,
	)
	return err
}

// GetNotificationPref returns the pref for a single mailbox (or zero-value if not set).
// Returns ErrNotFound if the mailbox does not exist or does not belong to the user.
func (db *DB) GetNotificationPref(ctx context.Context, userID, mailboxID string) (NotificationPref, error) {
	row := db.QueryRowContext(ctx, `
		SELECT `+notificationPrefColumns+`
		FROM mailboxes m
		JOIN accounts a ON a.id = m.account_id
		LEFT JOIN mailbox_notification_prefs p ON p.mailbox_id = m.id AND p.user_id = ?
		WHERE m.id = ? AND a.user_id = ?`,
		userID, mailboxID, userID,
	)
	p, err := scanNotificationPref(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return NotificationPref{}, ErrNotFound
		}
		return NotificationPref{}, fmt.Errorf("scan notification pref: %w", err)
	}
	return p, nil
}

func scanNotificationPref(sc interface{ Scan(dest ...any) error }) (NotificationPref, error) {
	var p NotificationPref
	var notifyInt, desktopInt int
	if err := sc.Scan(&p.AccountID, &p.AccountName, &p.MailboxID, &p.MailboxName, &notifyInt, &desktopInt); err != nil {
		return NotificationPref{}, err
	}
	p.NotifyEnabled = notifyInt != 0
	p.DesktopEnabled = desktopInt != 0
	return p, nil
}
