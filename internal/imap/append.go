package imap

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"strings"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// AppendMessage appends a raw RFC822 message to the named mailbox and
// returns the UID and UIDVALIDITY the server assigned. Without UIDPLUS the
// UID is looked up by the message's Message-ID; if that fails too, uid is 0.
func AppendMessage(ctx context.Context, client *Client, mailboxName string, flags []imap.Flag, date time.Time, raw []byte) (uid, uidValidity uint32, err error) {
	// DoOnce: retrying an APPEND after a dropped connection could store the
	// message twice.
	err = client.DoOnce(ctx, func(c *imapclient.Client) error {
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
		uid, uidValidity = uint32(data.UID), data.UIDValidity
		return nil
	})
	if err != nil || uid != 0 {
		return uid, uidValidity, err
	}

	messageID := headerValue(raw, "Message-Id")
	if messageID == "" {
		return 0, 0, nil
	}
	lookupErr := client.Do(ctx, func(c *imapclient.Client) error {
		selectData, err := selectMailbox(c, mailboxName, true, 0)
		if err != nil {
			return err
		}
		data, err := c.UIDSearch(&imap.SearchCriteria{
			Header: []imap.SearchCriteriaHeaderField{{Key: "Message-Id", Value: messageID}},
		}, nil).Wait()
		if err != nil {
			return fmt.Errorf("search appended message: %w", err)
		}
		// The newest match is the copy just appended.
		for _, u := range data.AllUIDs() {
			uid = max(uid, uint32(u))
		}
		uidValidity = selectData.UIDValidity
		return nil
	})
	if lookupErr != nil {
		slog.Warn("imap: could not find UID of appended message", "mailbox", mailboxName, "error", lookupErr)
		return 0, 0, nil
	}
	return uid, uidValidity, nil
}

// headerValue returns the value of a top-level header of raw ("" if absent).
func headerValue(raw []byte, key string) string {
	header, _ := textproto.NewReader(bufio.NewReader(bytes.NewReader(raw))).ReadMIMEHeader()
	return strings.TrimSpace(header.Get(key))
}

// ErrNoSafeExpunge is returned when the server supports neither UIDPLUS nor
// MOVE, so a single message cannot be expunged without a plain EXPUNGE that
// would also remove every other \Deleted message in the mailbox.
var ErrNoSafeExpunge = errors.New("imap: server lacks UIDPLUS; refusing plain EXPUNGE")

// DeleteMessage marks a message as \Deleted and expunges only that message
// with UID EXPUNGE. Without UIDPLUS the message is left flagged \Deleted and
// ErrNoSafeExpunge is returned: a plain EXPUNGE would also expunge messages
// other clients flagged \Deleted without meaning to remove them yet.
// uidValidity, if non-zero, must match the mailbox's.
func DeleteMessage(ctx context.Context, client *Client, mailboxName string, uid, uidValidity uint32) error {
	uidSet, err := singleUID(uid)
	if err != nil {
		return err
	}
	return client.Do(ctx, func(c *imapclient.Client) error {
		if _, err := selectMailbox(c, mailboxName, false, uidValidity); err != nil {
			return err
		}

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

// ErrSpecialMailboxNotFound means the account has no mailbox for a
// special use such as \Sent or \Drafts.
var ErrSpecialMailboxNotFound = errors.New("imap: special-use mailbox not found")

// specialMailboxNames are names commonly used for special-use mailboxes by
// servers without SPECIAL-USE (RFC 6154), compared case-insensitively.
var specialMailboxNames = map[string][]string{
	`\Sent`:   {"Sent", "Sent Items", "Sent Messages", "Sent Mail"},
	`\Drafts`: {"Drafts", "Draft"},
	`\Trash`:  {"Trash", "Deleted Items", "Deleted Messages", "Bin"},
}

// FindSpecialMailbox returns the name of the account's mailbox for the given
// special-use attribute (e.g. `\Sent`, `\Drafts`, `\Trash`) from the synced
// mailbox list: by attribute, else by a well-known name, also below a
// personal namespace prefix such as "INBOX." ("INBOX.Sent").
func FindSpecialMailbox(ctx context.Context, database *db.DB, accountID, attribute string) (string, error) {
	if mailbox, err := database.GetMailboxByAttribute(ctx, accountID, attribute); err == nil {
		return mailbox.Name, nil
	}
	mailboxes, err := database.ListMailboxes(ctx, accountID)
	if err != nil {
		return "", err
	}
	for _, want := range specialMailboxNames[attribute] {
		for _, mb := range mailboxes {
			if strings.EqualFold(mb.Name, want) {
				return mb.Name, nil
			}
		}
		for _, mb := range mailboxes {
			if mb.Delimiter == "" {
				continue
			}
			parts := strings.Split(mb.Name, mb.Delimiter)
			if len(parts) == 2 && strings.EqualFold(parts[0], "INBOX") && strings.EqualFold(parts[1], want) {
				return mb.Name, nil
			}
		}
	}
	return "", ErrSpecialMailboxNotFound
}

// StoreAndFetchFlags stores flag changes and returns the resulting flag set.
// uidValidity, if non-zero, must match the mailbox's.
func StoreAndFetchFlags(ctx context.Context, client *Client, mailboxName string, uid, uidValidity uint32, add, remove []imap.Flag) ([]string, error) {
	var currentFlags []string
	uidSet, err := singleUID(uid)
	if err != nil {
		return nil, err
	}
	err = client.Do(ctx, func(c *imapclient.Client) error {
		if _, err := selectMailbox(c, mailboxName, false, uidValidity); err != nil {
			return err
		}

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
		if len(msgs) == 0 {
			return ErrMessageNotFound
		}
		for _, f := range msgs[0].Flags {
			currentFlags = append(currentFlags, string(f))
		}
		return nil
	})
	if currentFlags == nil {
		currentFlags = []string{}
	}
	return currentFlags, err
}
