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
	"sync"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// AppendMessage appends a raw RFC822 message to the named mailbox and
// returns the UID and UIDVALIDITY the server assigned. Without UIDPLUS the
// UID is looked up by the message's Message-ID (see FindByMessageID),
// retried briefly in case the server indexes new messages with a delay; if
// it still cannot be found, uid is 0 (the message was stored all the same).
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
	for i, wait := range appendLookupBackoff {
		if i > 0 {
			select {
			case <-ctx.Done():
				return 0, 0, nil
			case <-time.After(wait):
			}
		}
		uids, v, lookupErr := FindByMessageID(ctx, client, mailboxName, messageID)
		if lookupErr != nil {
			slog.Warn("imap: could not look up UID of appended message", "mailbox", mailboxName, "error", lookupErr)
			continue
		}
		// The newest match is the copy just appended.
		for _, u := range uids {
			uid = max(uid, u)
		}
		if uid != 0 {
			return uid, v, nil
		}
	}
	slog.Warn("imap: appended message not found by Message-ID", "mailbox", mailboxName)
	return 0, 0, nil
}

// appendLookupBackoff are the waits before each lookup of an appended
// message's UID (the first one is immediate). A variable so tests can
// shorten it.
var appendLookupBackoff = []time.Duration{0, 300 * time.Millisecond, time.Second}

// findRecentWindow is how many of the newest messages FindByMessageID reads
// the Message-ID of when SEARCH finds nothing.
const findRecentWindow = 20

// FindByMessageID returns the UIDs (and the mailbox's UIDVALIDITY) of the
// messages in mailboxName whose Message-ID is messageID (with or without
// angle brackets), skipping messages flagged \Deleted. It uses UID SEARCH
// HEADER and, if that finds nothing (some servers index new messages late),
// reads the Message-ID of the newest messages.
func FindByMessageID(ctx context.Context, client *Client, mailboxName, messageID string) (uids []uint32, uidValidity uint32, err error) {
	want := normalizeMsgID(messageID)
	if want == "" {
		return nil, 0, nil
	}
	err = client.Do(ctx, func(c *imapclient.Client) error {
		uids = nil
		selectData, err := selectMailbox(c, mailboxName, true, 0)
		if err != nil {
			return err
		}
		uidValidity = selectData.UIDValidity
		data, err := c.UIDSearch(&imap.SearchCriteria{
			Header:  []imap.SearchCriteriaHeaderField{{Key: "Message-Id", Value: want}},
			NotFlag: []imap.Flag{imap.FlagDeleted},
		}, nil).Wait()
		if err != nil {
			return fmt.Errorf("search message-id: %w", err)
		}
		for _, u := range data.AllUIDs() {
			uids = append(uids, uint32(u))
		}
		if len(uids) > 0 || selectData.NumMessages == 0 {
			return nil
		}

		var seqs imap.SeqSet
		seqs.AddRange(uint32(max(1, int64(selectData.NumMessages)-findRecentWindow+1)), selectData.NumMessages)
		section := &imap.FetchItemBodySection{
			Specifier: imap.PartSpecifierHeader, HeaderFields: []string{"Message-Id"}, Peek: true,
		}
		msgs, err := c.Fetch(seqs, &imap.FetchOptions{
			UID: true, Flags: true, BodySection: []*imap.FetchItemBodySection{section},
		}).Collect()
		if err != nil {
			return fmt.Errorf("fetch recent message-ids: %w", err)
		}
		for _, m := range msgs {
			if len(m.BodySection) == 0 || slices.Contains(m.Flags, imap.FlagDeleted) {
				continue
			}
			if normalizeMsgID(headerValue(m.BodySection[0].Bytes, "Message-Id")) == want {
				uids = append(uids, uint32(m.UID))
			}
		}
		return nil
	})
	return uids, uidValidity, err
}

// normalizeMsgID strips white space and angle brackets from a Message-ID.
func normalizeMsgID(id string) string {
	return strings.Trim(strings.TrimSpace(id), "<>")
}

// headerValue returns the value of a top-level header of raw ("" if absent).
func headerValue(raw []byte, key string) string {
	header, _ := textproto.NewReader(bufio.NewReader(bytes.NewReader(raw))).ReadMIMEHeader()
	return strings.TrimSpace(header.Get(key))
}

// FetchHeader returns the value of a top-level header of one message ("" if
// absent), read without fetching the whole message. uidValidity, if
// non-zero, must match the mailbox's.
func FetchHeader(ctx context.Context, client *Client, mailboxName string, uid, uidValidity uint32, key string) (string, error) {
	uidSet, err := singleUID(uid)
	if err != nil {
		return "", err
	}
	var value string
	err = client.Do(ctx, func(c *imapclient.Client) error {
		if _, err := selectMailbox(c, mailboxName, true, uidValidity); err != nil {
			return err
		}
		section := &imap.FetchItemBodySection{
			Specifier: imap.PartSpecifierHeader, HeaderFields: []string{key}, Peek: true,
		}
		msgs, err := c.Fetch(uidSet, &imap.FetchOptions{
			UID: true, BodySection: []*imap.FetchItemBodySection{section},
		}).Collect()
		if err != nil {
			return fmt.Errorf("fetch header: %w", err)
		}
		if len(msgs) == 0 {
			return ErrMessageNotFound
		}
		if len(msgs[0].BodySection) > 0 {
			value = headerValue(msgs[0].BodySection[0].Bytes, key)
		}
		return nil
	})
	return value, err
}

// ErrNoSafeExpunge reports that messages could not be removed without a
// plain EXPUNGE that would also remove every other \Deleted message in the
// mailbox (server without UIDPLUS). MoveMessages and DeleteMessage no
// longer return it: they leave such messages flagged \Deleted instead (see
// expungeOwnDeleted).
var ErrNoSafeExpunge = errors.New("imap: server lacks UIDPLUS; refusing plain EXPUNGE")

// DeleteMessage marks a message as \Deleted and expunges it.
//
// With UIDPLUS only that message is expunged (UID EXPUNGE). Without it, a
// plain EXPUNGE would also remove messages other clients flagged \Deleted
// without meaning to remove them yet, so it is only issued when every
// \Deleted message in the mailbox was flagged by DeleteMessage through this
// client; otherwise the message is left flagged \Deleted (message
// lists leave such messages out) and expunged by a later DeleteMessage, or
// by whichever client expunges the mailbox next. Between the check and the
// EXPUNGE another client could still flag a message; that window is a
// single round trip.
//
// uidValidity, if non-zero, must match the mailbox's.
func DeleteMessage(ctx context.Context, client *Client, mailboxName string, uid, uidValidity uint32) error {
	uidSet, err := singleUID(uid)
	if err != nil {
		return err
	}
	return client.Do(ctx, func(c *imapclient.Client) error {
		selectData, err := selectMailbox(c, mailboxName, false, uidValidity)
		if err != nil {
			return err
		}

		if err := c.Store(uidSet, &imap.StoreFlags{
			Op:     imap.StoreFlagsAdd,
			Silent: true,
			Flags:  []imap.Flag{imap.FlagDeleted},
		}, nil).Close(); err != nil {
			return fmt.Errorf("store deleted: %w", err)
		}
		if c.Caps().Has(imap.CapUIDPlus) {
			if err := c.UIDExpunge(uidSet).Close(); err != nil {
				return fmt.Errorf("uid expunge: %w", err)
			}
			return nil
		}
		return expungeOwnDeleted(c, client, mailboxName, selectData.UIDValidity, uid)
	})
}

// ownDeleted remembers, per connection and mailbox, the UIDs DeleteMessage
// flagged \Deleted but could not expunge yet (server without UIDPLUS).
var ownDeleted = struct {
	sync.Mutex
	m map[string]map[uint32]bool
}{m: make(map[string]map[uint32]bool)}

// maxOwnDeleted bounds the UIDs remembered per mailbox.
const maxOwnDeleted = 1000

// expungeOwnDeleted is the fallback of DeleteMessage and MoveMessages
// without UIDPLUS: uids have been flagged \Deleted; the mailbox is expunged
// if no other message is flagged \Deleted than those flagged by them.
func expungeOwnDeleted(c *imapclient.Client, client *Client, mailboxName string, uidValidity uint32, uids ...uint32) error {
	key := fmt.Sprintf("%p\x00%s\x00%d", client, mailboxName, uidValidity)
	ownDeleted.Lock()
	own := ownDeleted.m[key]
	if own == nil || len(own) >= maxOwnDeleted {
		own = make(map[uint32]bool)
		ownDeleted.m[key] = own
	}
	for _, uid := range uids {
		own[uid] = true
	}
	ownDeleted.Unlock()

	data, err := c.UIDSearch(&imap.SearchCriteria{Flag: []imap.Flag{imap.FlagDeleted}}, nil).Wait()
	if err != nil {
		return fmt.Errorf("search deleted: %w", err)
	}
	flagged := data.AllUIDs()

	ownDeleted.Lock()
	onlyOwn := true
	still := make(map[uint32]bool)
	for _, u := range flagged {
		if own[uint32(u)] {
			still[uint32(u)] = true
		} else {
			onlyOwn = false
		}
	}
	if onlyOwn {
		delete(ownDeleted.m, key)
	} else {
		// Forget UIDs that are gone (expunged by someone else).
		ownDeleted.m[key] = still
	}
	ownDeleted.Unlock()

	if !onlyOwn {
		slog.Info("imap: message flagged \\Deleted but not expunged (no UIDPLUS; other messages are flagged too)",
			"mailbox", mailboxName, "uids", uids)
		return nil
	}
	if err := c.Expunge().Close(); err != nil {
		return fmt.Errorf("expunge: %w", err)
	}
	return nil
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

// Located is a message found by its Message-ID.
type Located struct {
	UID         uint32
	UIDValidity uint32
	Flags       []string
}

// LocateMessageID finds the newest message of mailboxName with the
// Message-ID messageID, or returns ErrMessageNotFound. Unlike
// FindByMessageID it only searches, which keeps going through all mailboxes
// of an account cheap.
func LocateMessageID(ctx context.Context, client *Client, mailboxName, messageID string) (Located, error) {
	var loc Located
	want := normalizeMsgID(messageID)
	if want == "" {
		return loc, ErrMessageNotFound
	}
	err := client.Do(ctx, func(c *imapclient.Client) error {
		selectData, err := selectMailbox(c, mailboxName, true, 0)
		if err != nil {
			return err
		}
		if selectData.NumMessages == 0 {
			return ErrMessageNotFound
		}
		data, err := c.UIDSearch(&imap.SearchCriteria{
			Header:  []imap.SearchCriteriaHeaderField{{Key: "Message-Id", Value: want}},
			NotFlag: []imap.Flag{imap.FlagDeleted},
		}, nil).Wait()
		if err != nil {
			return fmt.Errorf("search message-id: %w", err)
		}
		uids := data.AllUIDs()
		if len(uids) == 0 {
			return ErrMessageNotFound
		}
		// SEARCH matches substrings: compare the whole ID.
		msgs, err := c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{
			UID: true, Flags: true,
			BodySection: []*imap.FetchItemBodySection{{
				Specifier: imap.PartSpecifierHeader, HeaderFields: []string{"Message-Id"}, Peek: true,
			}},
		}).Collect()
		if err != nil {
			return fmt.Errorf("fetch message-ids: %w", err)
		}
		loc = Located{}
		for _, m := range msgs {
			if uint32(m.UID) <= loc.UID || len(m.BodySection) == 0 ||
				normalizeMsgID(headerValue(m.BodySection[0].Bytes, "Message-Id")) != want {
				continue
			}
			loc = Located{UID: uint32(m.UID), UIDValidity: selectData.UIDValidity, Flags: []string{}}
			for _, f := range m.Flags {
				loc.Flags = append(loc.Flags, string(f))
			}
		}
		if loc.UID == 0 {
			return ErrMessageNotFound
		}
		return nil
	})
	return loc, err
}
