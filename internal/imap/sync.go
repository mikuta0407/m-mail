package imap

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// InitMailboxes fetches the IMAP folder list and upserts them into the DB.
// Called once per account at startup and when an account is added.
func InitMailboxes(ctx context.Context, opClient *Client, accountID string, database *db.DB) error {
	mailboxes, err := ListMailboxes(ctx, opClient)
	if err != nil {
		return fmt.Errorf("list mailboxes: %w", err)
	}

	for _, info := range mailboxes {
		params := db.MailboxUpsertParams{
			Name:       info.Name,
			Delimiter:  info.Delimiter,
			Attributes: info.Attributes,
		}
		if _, err := database.UpsertMailbox(ctx, accountID, params); err != nil {
			slog.Warn("imap: failed to upsert mailbox",
				"account", accountID, "mailbox", info.Name, "error", err)
			continue
		}
	}

	slog.Info("imap: mailboxes synced", "account", accountID, "count", len(mailboxes))
	return nil
}
