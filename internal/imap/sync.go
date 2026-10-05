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
// db.DeleteMailboxesExcept for what happens to their filters). A folder
// renamed on the server is recognised when a vanished row and a new folder
// have the same (non-zero) UIDVALIDITY, which servers keep on RENAME: the
// row is renamed in place, so its filters and notification settings stay.
// Enabled filters whose target is gone or cannot be selected are disabled.
// changed reports whether mailboxes were added, removed or renamed or
// changed attributes or delimiter, i.e. whether clients should refetch
// the list.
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

	hasInbox := false
	for _, info := range mailboxes {
		if strings.EqualFold(info.Name, "INBOX") {
			hasInbox = true
		}
	}
	// Every account has an INBOX: a listing without one is broken (or
	// truncated) and must not wipe the mailbox rows and their settings.
	if hasInbox {
		for oldName, newName := range detectRenames(ctx, opClient, before, mailboxes) {
			mb := beforeByName[oldName]
			if err := database.RenameMailbox(ctx, accountID, mb.ID, newName); err != nil {
				slog.Warn("imap: failed to rename mailbox row",
					"account", accountID, "from", oldName, "to", newName, "error", err)
				continue
			}
			slog.Info("imap: mailbox renamed on server", "account", accountID, "from", oldName, "to", newName)
			delete(beforeByName, oldName)
			mb.Name = newName
			beforeByName[newName] = mb
			changed = true
		}
	}

	names := make([]string, 0, len(mailboxes))
	for _, info := range mailboxes {
		names = append(names, info.Name)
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

	// A target that became \Noselect (or vanished) would fail every move,
	// retried and resynced forever.
	if n, err := database.DisableFiltersWithUnselectableTarget(ctx, accountID); err != nil {
		slog.Warn("imap: disable filters with unselectable target failed", "account", accountID, "error", err)
	} else if n > 0 {
		slog.Info("imap: disabled filters whose target cannot receive mail", "account", accountID, "count", n)
	}

	slog.Debug("imap: mailboxes synced", "account", accountID, "count", len(mailboxes), "changed", changed)
	return changed, nil
}

// detectRenames pairs mailbox rows the listing no longer has with newly
// listed folders of the same UIDVALIDITY and returns old name -> new name.
// Only unambiguous pairs count (one vanished row and one new folder per
// UIDVALIDITY value); everything else is treated as delete + create.
func detectRenames(ctx context.Context, opClient *Client, before []db.Mailbox, listed []MailboxInfo) map[string]string {
	listedNames := make(map[string]bool, len(listed))
	for _, info := range listed {
		listedNames[info.Name] = true
	}
	beforeNames := make(map[string]bool, len(before))
	goneByValidity := map[uint32][]db.Mailbox{}
	for _, mb := range before {
		beforeNames[mb.Name] = true
		if !listedNames[mb.Name] && mb.UIDValidity != 0 {
			goneByValidity[uint32(mb.UIDValidity)] = append(goneByValidity[uint32(mb.UIDValidity)], mb)
		}
	}
	if len(goneByValidity) == 0 {
		return nil
	}
	var added []string
	for _, info := range listed {
		if beforeNames[info.Name] || !(db.Mailbox{Attributes: info.Attributes}).Selectable() {
			continue
		}
		added = append(added, info.Name)
	}
	if len(added) == 0 {
		return nil
	}
	validities, err := statusUIDValidities(ctx, opClient, added)
	if err != nil {
		slog.Warn("imap: STATUS of new mailboxes failed, renames not detected", "error", err)
		return nil
	}
	addedByValidity := map[uint32][]string{}
	for name, v := range validities {
		if v != 0 {
			addedByValidity[v] = append(addedByValidity[v], name)
		}
	}
	renames := map[string]string{}
	for v, gone := range goneByValidity {
		if news := addedByValidity[v]; len(gone) == 1 && len(news) == 1 {
			renames[gone[0].Name] = news[0]
		}
	}
	return renames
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
