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
// The UIDVALIDITY of every selectable folder is recorded, so that works
// for any folder, and a folder whose UIDVALIDITY changed (deleted and
// recreated under the same name) has its filter position reset.
// Enabled filters whose target is gone or cannot be selected are disabled.
// changed reports whether mailboxes were added, removed or renamed or
// changed attributes or delimiter, i.e. whether clients should refetch
// the list.
func SyncMailboxes(ctx context.Context, opClient *Client, accountID string, database *db.DB) (changed bool, err error) {
	result, err := syncMailboxes(ctx, opClient, accountID, database)
	return result.changed, err
}

// mailboxSyncResult is what syncMailboxes found.
type mailboxSyncResult struct {
	// changed: see SyncMailboxes.
	changed bool
	// reset lists the mailboxes whose UIDVALIDITY changed: every UID
	// cached for them is void.
	reset []db.Mailbox
}

func syncMailboxes(ctx context.Context, opClient *Client, accountID string, database *db.DB) (result mailboxSyncResult, err error) {
	mailboxes, err := ListMailboxes(ctx, opClient)
	if err != nil {
		return result, fmt.Errorf("list mailboxes: %w", err)
	}
	before, err := database.ListMailboxes(ctx, accountID)
	if err != nil {
		return result, err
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
		for oldName, newName := range detectRenames(before, mailboxes) {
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
			result.changed = true
		}
	}

	names := make([]string, 0, len(mailboxes))
	for _, info := range mailboxes {
		names = append(names, info.Name)
		old, existed := beforeByName[info.Name]
		attrs := storedAttributes(info.Attributes)
		if !existed || old.Delimiter != info.Delimiter || !sameAttributes(old.Attributes, attrs) {
			result.changed = true
		}
		params := db.MailboxUpsertParams{
			Name:       info.Name,
			Delimiter:  info.Delimiter,
			Attributes: attrs,
		}
		row, err := database.UpsertMailbox(ctx, accountID, params)
		if err != nil {
			slog.Warn("imap: failed to upsert mailbox",
				"account", accountID, "mailbox", info.Name, "error", err)
			continue
		}
		if info.UIDValidity == 0 || int64(info.UIDValidity) == row.UIDValidity {
			continue
		}
		// Record the UIDVALIDITY; a different known one means the folder
		// was recreated. The filter position is only touched then (it
		// refers to the old UIDs), so recording never moves a position.
		reset, err := database.RecordUIDValidity(ctx, row.ID, row.UIDValidity, int64(info.UIDValidity), int64(info.UIDNext)-1)
		if err != nil {
			slog.Warn("imap: failed to record UIDVALIDITY",
				"account", accountID, "mailbox", info.Name, "error", err)
			continue
		}
		if reset {
			slog.Warn("imap: UIDVALIDITY changed",
				"account", accountID, "mailbox", info.Name,
				"old", row.UIDValidity, "new", info.UIDValidity)
			row.UIDValidity = int64(info.UIDValidity)
			result.reset = append(result.reset, row)
		}
	}

	if !hasInbox {
		slog.Warn("imap: LIST returned no INBOX, not removing mailboxes", "account", accountID, "count", len(mailboxes))
	} else {
		removed, err := database.DeleteMailboxesExcept(ctx, accountID, names)
		if err != nil {
			return result, fmt.Errorf("delete stale mailboxes: %w", err)
		}
		for _, mb := range removed {
			slog.Info("imap: mailbox removed on server", "account", accountID, "mailbox", mb.Name)
			result.changed = true
		}
	}

	// A target that became \Noselect (or vanished) would fail every move,
	// retried and resynced forever.
	if n, err := database.DisableFiltersWithUnselectableTarget(ctx, accountID); err != nil {
		slog.Warn("imap: disable filters with unselectable target failed", "account", accountID, "error", err)
	} else if n > 0 {
		slog.Info("imap: disabled filters whose target cannot receive mail", "account", accountID, "count", n)
	}

	slog.Debug("imap: mailboxes synced", "account", accountID, "count", len(mailboxes), "changed", result.changed)
	return result, nil
}

// volatileAttribute reports whether a LIST attribute says nothing about
// the folder itself: \Marked / \Unmarked flip whenever mail arrives or is
// read (Dovecot sends them), so they are neither stored nor compared.
func volatileAttribute(attr string) bool {
	return strings.EqualFold(attr, `\Marked`) || strings.EqualFold(attr, `\Unmarked`)
}

// storedAttributes returns the attributes of a listed mailbox as stored:
// without the volatile ones, never nil.
func storedAttributes(attrs []string) []string {
	out := []string{}
	for _, attr := range attrs {
		if !volatileAttribute(attr) {
			out = append(out, attr)
		}
	}
	return out
}

// sameAttributes reports whether two attribute lists are equal for
// mailboxes.changed, compared case-insensitively and in any order. The
// volatile attributes are ignored, and so are \HasChildren /
// \HasNoChildren: they only change together with a child folder being
// added or removed, which is a change of its own.
func sameAttributes(a, b []string) bool {
	norm := func(attrs []string) []string {
		var out []string
		for _, attr := range attrs {
			if volatileAttribute(attr) || strings.EqualFold(attr, `\HasChildren`) || strings.EqualFold(attr, `\HasNoChildren`) {
				continue
			}
			out = append(out, strings.ToLower(attr))
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(norm(a), norm(b))
}

// detectRenames pairs mailbox rows the listing no longer has with newly
// listed folders of the same UIDVALIDITY and returns old name -> new name.
// Only unambiguous pairs count (one vanished row and one new folder per
// UIDVALIDITY value); everything else is treated as delete + create.
func detectRenames(before []db.Mailbox, listed []MailboxInfo) map[string]string {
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
	addedByValidity := map[uint32][]string{}
	for _, info := range listed {
		if beforeNames[info.Name] || !mailboxInfoSelectable(info) || info.UIDValidity == 0 {
			continue
		}
		addedByValidity[info.UIDValidity] = append(addedByValidity[info.UIDValidity], info.Name)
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
