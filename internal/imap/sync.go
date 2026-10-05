package imap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	imap "github.com/emersion/go-imap/v2"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// InitMailboxes fetches the IMAP folder list and syncs it into the DB.
// Called once per account at startup and when an account is added.
func InitMailboxes(ctx context.Context, opClient *Client, accountID string, database *db.DB) error {
	_, err := SyncMailboxes(ctx, opClient, accountID, database)
	return err
}

// SyncMailboxes fetches the IMAP folder list, upserts it into the DB and
// deletes the rows of mailboxes the server no longer lists (see
// db.DeleteMailboxesExcept for what happens to their filters). changed
// reports whether mailboxes were added or removed or changed attributes or
// delimiter, i.e. whether clients should refetch the list.
func SyncMailboxes(ctx context.Context, opClient *Client, accountID string, database *db.DB) (changed bool, err error) {
	mailboxes, err := ListMailboxes(ctx, opClient)
	if err != nil {
		return false, fmt.Errorf("list mailboxes: %w", err)
	}
	before, err := database.ListMailboxes(ctx, accountID)
	if err != nil {
		return false, err
	}
	beforeByName := make(map[string]db.Mailbox, len(before))
	for _, mb := range before {
		beforeByName[mb.Name] = mb
	}

	names := make([]string, 0, len(mailboxes))
	hasInbox := false
	for _, info := range mailboxes {
		names = append(names, info.Name)
		if strings.EqualFold(info.Name, "INBOX") {
			hasInbox = true
		}
		old, existed := beforeByName[info.Name]
		attrs := info.Attributes
		if attrs == nil {
			attrs = []string{}
		}
		if !existed || old.Delimiter != info.Delimiter || !slices.Equal(old.Attributes, attrs) {
			changed = true
		}
		params := db.MailboxUpsertParams{
			Name:       info.Name,
			Delimiter:  info.Delimiter,
			Attributes: attrs,
		}
		if _, err := database.UpsertMailbox(ctx, accountID, params); err != nil {
			slog.Warn("imap: failed to upsert mailbox",
				"account", accountID, "mailbox", info.Name, "error", err)
			continue
		}
	}

	// Every account has an INBOX: a listing without one is broken (or
	// truncated) and must not wipe the mailbox rows and their settings.
	if !hasInbox {
		slog.Warn("imap: LIST returned no INBOX, not removing mailboxes", "account", accountID, "count", len(mailboxes))
	} else {
		removed, err := database.DeleteMailboxesExcept(ctx, accountID, names)
		if err != nil {
			return changed, fmt.Errorf("delete stale mailboxes: %w", err)
		}
		for _, mb := range removed {
			slog.Info("imap: mailbox removed on server", "account", accountID, "mailbox", mb.Name)
			changed = true
		}
	}

	slog.Debug("imap: mailboxes synced", "account", accountID, "count", len(mailboxes), "changed", changed)
	return changed, nil
}

// isMailboxGone reports whether err is the server saying that a mailbox
// does not exist (SELECT of a deleted folder, MOVE/COPY to one).
func isMailboxGone(err error) bool {
	var imapErr *imap.Error
	if !errors.As(err, &imapErr) {
		return false
	}
	switch imapErr.Code {
	case imap.ResponseCodeNonExistent, imap.ResponseCodeTryCreate:
		return true
	}
	if imapErr.Type != imap.StatusResponseTypeNo {
		return false
	}
	// Servers without response codes: match the usual wordings.
	text := strings.ToLower(imapErr.Text)
	for _, s := range []string{"doesn't exist", "does not exist", "not exist", "no such mailbox", "unknown mailbox", "mailbox not found"} {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}
