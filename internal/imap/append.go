package imap

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"slices"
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
// with UID EXPUNGE. Without UIDPLUS nothing is changed and ErrNoSafeExpunge
// is returned: a plain EXPUNGE would also expunge messages other clients
// flagged \Deleted without meaning to remove them yet, and flagging alone
// would leave a hidden \Deleted copy behind on every call (e.g. each draft
// autosave).
// uidValidity, if non-zero, must match the mailbox's.
func DeleteMessage(ctx context.Context, client *Client, mailboxName string, uid, uidValidity uint32) error {
	uidSet, err := singleUID(uid)
	if err != nil {
		return err
	}
	return client.Do(ctx, func(c *imapclient.Client) error {
		if !c.Caps().Has(imap.CapUIDPlus) {
			return ErrNoSafeExpunge
		}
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
		if err := c.UIDExpunge(uidSet).Close(); err != nil {
			return fmt.Errorf("uid expunge: %w", err)
		}
		return nil
	})
}

// ErrSpecialMailboxNotFound means the account has no mailbox for a
// special use such as \Sent or \Drafts.
var ErrSpecialMailboxNotFound = errors.New("imap: special-use mailbox not found")

// Mailbox roles reported to clients by MailboxRoles.
const (
	RoleInbox   = "inbox"
	RoleDrafts  = "drafts"
	RoleSent    = "sent"
	RoleTrash   = "trash"
	RoleJunk    = "junk"
	RoleArchive = "archive"
)

// specialUses lists the special-use mailboxes (RFC 6154) with the names
// commonly used for them by servers without SPECIAL-USE, compared
// case-insensitively, in order of preference. The order of the entries
// decides the role of a mailbox that carries several attributes.
var specialUses = []struct {
	role, attr string
	names      []string
}{
	{RoleDrafts, `\Drafts`, []string{"Drafts", "Draft"}},
	{RoleSent, `\Sent`, []string{"Sent", "Sent Items", "Sent Messages", "Sent Mail"}},
	{RoleTrash, `\Trash`, []string{"Trash", "Deleted Items", "Deleted Messages", "Bin"}},
	{RoleJunk, `\Junk`, []string{"Junk", "Spam", "Junk E-mail", "Junk Email"}},
	{RoleArchive, `\Archive`, []string{"Archive", "Archives"}},
}

// FindSpecialMailbox returns the name of the account's mailbox for the given
// special-use attribute (e.g. `\Sent`, `\Drafts`, `\Trash`) from the synced
// mailbox list, as chosen by findSpecial.
func FindSpecialMailbox(ctx context.Context, database *db.DB, accountID, attribute string) (string, error) {
	mailboxes, err := database.ListMailboxes(ctx, accountID)
	if err != nil {
		return "", err
	}
	if mb, ok := findSpecial(mailboxes, attribute); ok {
		return mb.Name, nil
	}
	return "", ErrSpecialMailboxNotFound
}

// MailboxRoles maps mailbox IDs to their role (RoleInbox, RoleDrafts, ...)
// using the same resolution as FindSpecialMailbox, so clients show as e.g.
// Drafts exactly the mailbox the server-side code saves drafts to. Each
// role goes to at most one mailbox; mailboxes without a role are absent.
func MailboxRoles(mailboxes []db.Mailbox) map[string]string {
	roles := make(map[string]string)
	for _, mb := range sortedByName(mailboxes) {
		if strings.EqualFold(mb.Name, "INBOX") {
			roles[mb.ID] = RoleInbox
			break
		}
	}
	for _, use := range specialUses {
		if mb, ok := findSpecial(mailboxes, use.attr); ok {
			if _, taken := roles[mb.ID]; !taken {
				roles[mb.ID] = use.role
			}
		}
	}
	return roles
}

// findSpecial picks the mailbox for a special-use attribute: one carrying
// the attribute (an exact-case match first, then by name), else one with a
// well-known name, also below a personal namespace prefix such as "INBOX."
// ("INBOX.Sent"). Mailboxes that cannot be selected are never chosen.
func findSpecial(mailboxes []db.Mailbox, attribute string) (db.Mailbox, bool) {
	candidates := slices.DeleteFunc(sortedByName(mailboxes), func(mb db.Mailbox) bool { return !selectable(mb) })
	var foldMatch *db.Mailbox
	for i, mb := range candidates {
		for _, a := range mb.Attributes {
			if a == attribute {
				return mb, true
			}
			if foldMatch == nil && strings.EqualFold(a, attribute) {
				foldMatch = &candidates[i]
			}
		}
	}
	if foldMatch != nil {
		return *foldMatch, true
	}

	var names []string
	for _, use := range specialUses {
		if strings.EqualFold(use.attr, attribute) {
			names = use.names
		}
	}
	for _, want := range names {
		for _, mb := range candidates {
			if strings.EqualFold(mb.Name, want) {
				return mb, true
			}
		}
		for _, mb := range candidates {
			if mb.Delimiter == "" {
				continue
			}
			parts := strings.Split(mb.Name, mb.Delimiter)
			if len(parts) == 2 && strings.EqualFold(parts[0], "INBOX") && strings.EqualFold(parts[1], want) {
				return mb, true
			}
		}
	}
	return db.Mailbox{}, false
}

// selectable reports whether a mailbox can hold messages.
func selectable(mb db.Mailbox) bool {
	for _, a := range mb.Attributes {
		if strings.EqualFold(a, string(imap.MailboxAttrNoSelect)) || strings.EqualFold(a, string(imap.MailboxAttrNonExistent)) {
			return false
		}
	}
	return true
}

func sortedByName(mailboxes []db.Mailbox) []db.Mailbox {
	sorted := slices.Clone(mailboxes)
	slices.SortStableFunc(sorted, func(a, b db.Mailbox) int { return strings.Compare(a.Name, b.Name) })
	return sorted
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
