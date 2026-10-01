package imap

import (
	"context"
	"errors"
	"fmt"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// AppendMessage appends a raw RFC822 message to the named mailbox.
// Returns the new UID assigned by the server (may be 0 if UIDPLUS not supported).
func AppendMessage(ctx context.Context, client *Client, mailboxName string, flags []imap.Flag, date time.Time, raw []byte) (uint32, error) {
	var uid uint32
	// DoOnce: retrying an APPEND after a dropped connection could store the
	// message twice.
	err := client.DoOnce(ctx, func(c *imapclient.Client) error {
		opts := &imap.AppendOptions{Flags: flags}
		if !date.IsZero() {
			opts.Time = date
		}
		cmd := c.Append(mailboxName, int64(len(raw)), opts)
		if _, err := cmd.Write(raw); err != nil {
			cmd.Close()
			return fmt.Errorf("write append: %w", err)
		}
		if err := cmd.Close(); err != nil {
			return fmt.Errorf("close append: %w", err)
		}
		data, err := cmd.Wait()
		if err != nil {
			return fmt.Errorf("append wait: %w", err)
		}
		uid = uint32(data.UID)
		return nil
	})
	return uid, err
}

// ErrNoSafeExpunge is returned when the server supports neither UIDPLUS nor
// MOVE, so a single message cannot be expunged without a plain EXPUNGE that
// would also remove every other \Deleted message in the mailbox.
var ErrNoSafeExpunge = errors.New("imap: server lacks UIDPLUS; refusing plain EXPUNGE")

// DeleteMessage marks a message as \Deleted and expunges only that message
// with UID EXPUNGE. Without UIDPLUS the message is left flagged \Deleted and
// ErrNoSafeExpunge is returned: a plain EXPUNGE would also expunge messages
// other clients flagged \Deleted without meaning to remove them yet.
func DeleteMessage(ctx context.Context, client *Client, mailboxName string, uid uint32) error {
	return client.Do(ctx, func(c *imapclient.Client) error {
		if _, err := c.Select(mailboxName, nil).Wait(); err != nil {
			return fmt.Errorf("select: %w", err)
		}
		var uidSet imap.UIDSet
		uidSet.AddNum(imap.UID(uid))

		if err := c.Store(uidSet, &imap.StoreFlags{
			Op:     imap.StoreFlagsAdd,
			Silent: true,
			Flags:  []imap.Flag{imap.FlagDeleted},
		}, nil).Close(); err != nil {
			return fmt.Errorf("store deleted: %w", err)
		}
		if !c.Caps().Has(imap.CapUIDPlus) {
			return ErrNoSafeExpunge
		}
		if err := c.UIDExpunge(uidSet).Close(); err != nil {
			return fmt.Errorf("uid expunge: %w", err)
		}
		return nil
	})
}

// FindSpecialMailbox finds the mailbox matching the given IMAP special-use attribute
// (e.g. `\Sent`, `\Drafts`) in the DB. Falls back to searching by the fallback name.
func FindSpecialMailbox(ctx context.Context, client *Client, database *db.DB, accountID, attribute, fallbackName string) (string, error) {
	// Look in DB first (already synced from LIST)
	mailbox, err := database.GetMailboxByAttribute(ctx, accountID, attribute)
	if err == nil {
		return mailbox.Name, nil
	}
	// Try by exact name as fallback
	mailbox, err = database.GetMailboxByName(ctx, accountID, fallbackName)
	if err == nil {
		return mailbox.Name, nil
	}
	return fallbackName, nil // last resort: use the fallback name and hope for the best
}

// StoreAndFetchFlags stores flag changes and returns the resulting flag set.
func StoreAndFetchFlags(ctx context.Context, client *Client, mailboxName string, uid uint32, add, remove []imap.Flag) ([]string, error) {
	var currentFlags []string
	err := client.Do(ctx, func(c *imapclient.Client) error {
		if _, err := c.Select(mailboxName, nil).Wait(); err != nil {
			return fmt.Errorf("select: %w", err)
		}
		var uidSet imap.UIDSet
		uidSet.AddNum(imap.UID(uid))

		if len(add) > 0 {
			if err := c.Store(uidSet, &imap.StoreFlags{
				Op:     imap.StoreFlagsAdd,
				Silent: true,
				Flags:  add,
			}, nil).Close(); err != nil {
				return fmt.Errorf("store add: %w", err)
			}
		}
		if len(remove) > 0 {
			if err := c.Store(uidSet, &imap.StoreFlags{
				Op:     imap.StoreFlagsDel,
				Silent: true,
				Flags:  remove,
			}, nil).Close(); err != nil {
				return fmt.Errorf("store del: %w", err)
			}
		}

		msgs, err := c.Fetch(uidSet, &imap.FetchOptions{UID: true, Flags: true}).Collect()
		if err != nil {
			return fmt.Errorf("fetch flags: %w", err)
		}
		if len(msgs) > 0 {
			for _, f := range msgs[0].Flags {
				currentFlags = append(currentFlags, string(f))
			}
		}
		return nil
	})
	if currentFlags == nil {
		currentFlags = []string{}
	}
	return currentFlags, err
}
