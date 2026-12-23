package imap

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	mimepkg "github.com/mikuta0407/m-mail/internal/mime"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// Address is an email address with optional display name.
type Address struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// MessageHeader is a message summary for list views.
type MessageHeader struct {
	UID     uint32    `json:"uid"`
	Subject string    `json:"subject"`
	From    []Address `json:"from"`
	To      []Address `json:"to"`
	Date    time.Time `json:"date"`
	Flags   []string  `json:"flags"`
	Size    int64     `json:"size"`
	Seen    bool      `json:"seen"`
	// MessageID is the Message-ID without angle brackets ("" if absent).
	MessageID string `json:"-"`
}

var (
	// ErrUIDValidityChanged means the mailbox's UIDVALIDITY differs from the
	// one the caller's UIDs came from: they may now name other messages.
	ErrUIDValidityChanged = errors.New("imap: mailbox UIDVALIDITY changed")
	// ErrMessageNotFound means no message has the requested UID.
	ErrMessageNotFound = errors.New("imap: message not found")
	// ErrMessageTooLarge means the message exceeds MaxMessageSize.
	ErrMessageTooLarge = errors.New("imap: message too large")
)

// MaxMessageSize bounds the size of a message FetchRaw loads into memory
// (parsing roughly doubles it). Set from config at startup.
var MaxMessageSize int64 = 50 << 20

// selectMailbox selects name and, if wantUIDValidity is non-zero, checks
// that the mailbox still has that UIDVALIDITY.
func selectMailbox(c *imapclient.Client, name string, readOnly bool, wantUIDValidity uint32) (*imap.SelectData, error) {
	var opts *imap.SelectOptions
	if readOnly {
		opts = &imap.SelectOptions{ReadOnly: true}
	}
	data, err := c.Select(name, opts).Wait()
	if err != nil {
		return nil, fmt.Errorf("select %s: %w", name, err)
	}
	if wantUIDValidity != 0 && data.UIDValidity != wantUIDValidity {
		return nil, ErrUIDValidityChanged
	}
	return data, nil
}

// singleUID returns the set {uid}. uid must be non-zero: go-imap encodes 0
// as "*", i.e. the last message of the mailbox.
func singleUID(uid uint32) (imap.UIDSet, error) {
	if uid == 0 {
		return nil, ErrMessageNotFound
	}
	var set imap.UIDSet
	set.AddNum(imap.UID(uid))
	return set, nil
}

// IsMailboxGone reports whether err means that the mailbox does not exist
// (any more) on the server, i.e. the cached mailbox list is stale.
func IsMailboxGone(err error) bool {
	return isMailboxGone(err)
}

// Selectable reports whether a mailbox can hold messages (it has neither
// \Noselect nor \NonExistent).
func Selectable(mb db.Mailbox) bool {
	return selectable(mb)
}

// pageBounds returns the [start, end) slice bounds of 1-based page of
// pageSize items out of total, or ok=false if the page is past the end. It
// never overflows, whatever page is.
func pageBounds(page, pageSize, total int) (int, int, bool) {
	if page < 1 || pageSize < 1 || total <= 0 {
		return 0, 0, false
	}
	if page-1 >= (total+pageSize-1)/pageSize {
		return 0, 0, false
	}
	start := (page - 1) * pageSize
	return start, min(start+pageSize, total), true
}

// listCriteria selects the messages list views show: messages flagged
// \Deleted are on their way out (another client, or a delete on a server
// without UIDPLUS) and are hidden, from the page and from the total alike.
func listCriteria() *imap.SearchCriteria {
	return &imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagDeleted}}
}

// FetchHeaders retrieves a paginated list of message headers from a mailbox.
// sortField: "date" | "from" | "subject" (default "date")
// sortDir:   "asc"  | "desc"             (default "desc")
// page is 1-based. Returns the slice of headers, the total message count and
// the mailbox's UIDVALIDITY. Messages flagged \Deleted are left out.
func FetchHeaders(ctx context.Context, client *Client, mailboxName string, page, pageSize int, sortField, sortDir string) ([]MessageHeader, int, uint32, error) {
	if sortField == "" {
		sortField = "date"
	}
	if sortDir == "" {
		sortDir = "desc"
	}

	var headers []MessageHeader
	var total int
	var uidValidity uint32

	err := client.Do(ctx, func(c *imapclient.Client) error {
		headers = nil
		selectData, err := selectMailbox(c, mailboxName, true, 0)
		if err != nil {
			return err
		}
		uidValidity = selectData.UIDValidity

		sortedUIDs, err := client.sortedUIDsLocked(c, mailboxName, selectData.UIDValidity, listCriteria(), true, sortField, sortDir)
		if err != nil {
			return err
		}
		total = len(sortedUIDs)

		// Paginate the sorted UID list
		start, end, ok := pageBounds(page, pageSize, total)
		if !ok {
			return nil
		}
		headers, err = fetchHeaderPage(c, sortedUIDs[start:end])
		return err
	})

	if headers == nil {
		headers = []MessageHeader{}
	}
	return headers, total, uidValidity, err
}

// fetchHeaderPage fetches list data for uids and returns it in that order.
// Messages expunged meanwhile are left out.
func fetchHeaderPage(c *imapclient.Client, uids []imap.UID) ([]MessageHeader, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	var uidSet imap.UIDSet
	for _, uid := range uids {
		uidSet.AddNum(uid)
	}
	msgs, err := c.Fetch(uidSet, &imap.FetchOptions{
		UID:          true,
		Flags:        true,
		Envelope:     true,
		InternalDate: true,
		RFC822Size:   true,
	}).Collect()
	if err != nil {
		return nil, fmt.Errorf("uid fetch: %w", err)
	}

	byUID := make(map[imap.UID]*imapclient.FetchMessageBuffer, len(msgs))
	for _, m := range msgs {
		byUID[m.UID] = m
	}

	headers := make([]MessageHeader, 0, len(uids))
	for _, uid := range uids {
		m, ok := byUID[uid]
		if !ok {
			continue
		}
		h := MessageHeader{
			UID:  uint32(m.UID),
			Size: m.RFC822Size,
			Date: m.InternalDate,
		}
		if m.Envelope != nil {
			h.Subject = decodeHeader(m.Envelope.Subject)
			h.MessageID = m.Envelope.MessageID
			if !m.Envelope.Date.IsZero() {
				h.Date = m.Envelope.Date
			}
			h.From = convertIMAPAddresses(m.Envelope.From)
			h.To = convertIMAPAddresses(m.Envelope.To)
		}
		for _, f := range m.Flags {
			h.Flags = append(h.Flags, string(f))
			if f == imap.FlagSeen {
				h.Seen = true
			}
		}
		if h.Flags == nil {
			h.Flags = []string{}
		}
		if h.From == nil {
			h.From = []Address{}
		}
		if h.To == nil {
			h.To = []Address{}
		}
		headers = append(headers, h)
	}
	return headers, nil
}

// FetchUnseenCount returns the number of unseen messages in the mailbox.
func FetchUnseenCount(ctx context.Context, client *Client, mailboxName string) (int, error) {
	var count int
	err := client.Do(ctx, func(c *imapclient.Client) error {
		var err error
		count, err = unseenCount(c, mailboxName)
		return err
	})
	return count, err
}

// unseenCount counts unseen messages with STATUS, or with SEARCH if the
// mailbox is the selected one: RFC 3501 6.3.10 says STATUS SHOULD NOT be
// used on the selected mailbox, and some servers answer it with stale
// counts.
//
// The SEARCH leaves out messages flagged \Deleted, as list views do. STATUS
// UNSEEN cannot: it also counts unseen \Deleted messages. That is accepted
// rather than selecting every mailbox to SEARCH it (refresh-unread covers
// all mailboxes, and selecting would also disturb the IDLE / op
// connection's selected mailbox); \Deleted messages normally only exist
// briefly (between a STORE and an EXPUNGE, or from clients that don't
// expunge), and the count is corrected as soon as the mailbox is opened,
// since listing it re-reads the count while it is selected.
func unseenCount(c *imapclient.Client, mailboxName string) (int, error) {
	if sel := c.Mailbox(); sel != nil && sel.Name == mailboxName {
		data, err := c.UIDSearch(&imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagSeen, imap.FlagDeleted}}, nil).Wait()
		if err != nil {
			return 0, fmt.Errorf("search unseen: %w", err)
		}
		return len(data.AllUIDs()), nil
	}
	data, err := c.Status(mailboxName, &imap.StatusOptions{NumUnseen: true}).Wait()
	if err != nil {
		return 0, fmt.Errorf("status: %w", err)
	}
	if data.NumUnseen == nil {
		return 0, nil
	}
	return int(*data.NumUnseen), nil
}

// RawMessage is a full message as fetched from the server.
type RawMessage struct {
	Raw         []byte
	Flags       []string
	UIDValidity uint32
	// InternalDate is the server's arrival date, which lists show (and
	// sort by) for messages without a usable Date header.
	InternalDate time.Time
}

// FetchRaw fetches the full raw RFC822 bytes, flags and INTERNALDATE of a
// single message.
// uidValidity, if non-zero, must match the mailbox's (ErrUIDValidityChanged
// otherwise). Messages larger than MaxMessageSize are refused with
// ErrMessageTooLarge before their body is transferred.
func FetchRaw(ctx context.Context, client *Client, mailboxName string, uid, uidValidity uint32) (RawMessage, error) {
	var msg RawMessage
	uidSet, err := singleUID(uid)
	if err != nil {
		return msg, err
	}

	err = client.Do(ctx, func(c *imapclient.Client) error {
		selectData, err := selectMailbox(c, mailboxName, true, uidValidity)
		if err != nil {
			return err
		}
		msg.UIDValidity = selectData.UIDValidity

		meta, err := c.Fetch(uidSet, &imap.FetchOptions{UID: true, Flags: true, RFC822Size: true, InternalDate: true}).Collect()
		if err != nil {
			return fmt.Errorf("uid fetch size: %w", err)
		}
		if len(meta) == 0 {
			return ErrMessageNotFound
		}
		if meta[0].RFC822Size > MaxMessageSize {
			return ErrMessageTooLarge
		}
		msg.InternalDate = meta[0].InternalDate
		msg.Flags = msg.Flags[:0]
		for _, f := range meta[0].Flags {
			msg.Flags = append(msg.Flags, string(f))
		}

		msgs, err := c.Fetch(uidSet, &imap.FetchOptions{
			UID:         true,
			BodySection: []*imap.FetchItemBodySection{{Peek: true}},
		}).Collect()
		if err != nil {
			return fmt.Errorf("uid fetch raw: %w", err)
		}
		if len(msgs) == 0 {
			return ErrMessageNotFound
		}
		if len(msgs[0].BodySection) > 0 {
			msg.Raw = msgs[0].BodySection[0].Bytes
		}
		return nil
	})
	return msg, err
}

// MoveMessage moves a message from srcMailbox to dstMailbox using IMAP MOVE
// (RFC 6851), or without MOVE, COPY + STORE \Deleted + expunge (see
// MoveMessages). A UID that is not (any more) in srcMailbox, or is flagged
// \Deleted, is ErrMessageNotFound.
//
// uidValidity, if non-zero, must match the source mailbox's.
func MoveMessage(ctx context.Context, client *Client, srcMailbox, dstMailbox string, uid, uidValidity uint32) error {
	uidSet, err := singleUID(uid)
	if err != nil {
		return err
	}
	return MoveMessages(ctx, client, srcMailbox, dstMailbox, uidSet, uidValidity)
}

// MoveMessages is MoveMessage for a set of UIDs, moved with one command.
// UIDs that are not in srcMailbox (or are flagged \Deleted, i.e. hidden
// from lists) are left out; if none is left, the result is
// ErrMessageNotFound. MOVE and COPY themselves succeed silently for UIDs
// that don't exist.
//
// go-imap's own Move fallback pipelines COPY, STORE and EXPUNGE without
// waiting for COPY's result, so a failed COPY (e.g. the target was deleted,
// quota exceeded) would still expunge the messages: they would be lost. The
// fallback here only flags and expunges after COPY succeeded, and expunges
// exactly uids: with UID EXPUNGE (UIDPLUS), or without UIDPLUS as
// DeleteMessage does, with a plain EXPUNGE only if no other message is
// flagged \Deleted (otherwise the moved messages stay flagged \Deleted in
// srcMailbox, hidden from lists, until a later expunge).
func MoveMessages(ctx context.Context, client *Client, srcMailbox, dstMailbox string, uids imap.UIDSet, uidValidity uint32) error {
	if len(uids) == 0 {
		return nil
	}
	if uids.Dynamic() {
		// A range ending in "*" (UID 0) would also hit the newest message.
		return ErrMessageNotFound
	}
	// DoOnce: the COPY fallback is not idempotent.
	return client.DoOnce(ctx, func(c *imapclient.Client) error {
		caps := c.Caps()
		selectData, err := selectMailbox(c, srcMailbox, false, uidValidity)
		if err != nil {
			return err
		}
		existing, err := c.UIDSearch(&imap.SearchCriteria{
			UID:     []imap.UIDSet{uids},
			NotFlag: []imap.Flag{imap.FlagDeleted},
		}, nil).Wait()
		if err != nil {
			return fmt.Errorf("uid search: %w", err)
		}
		found := existing.AllUIDs()
		if len(found) == 0 {
			return ErrMessageNotFound
		}
		uids = imap.UIDSetNum(found...)

		if caps.Has(imap.CapMove) {
			if _, err := c.Move(uids, dstMailbox).Wait(); err != nil {
				return fmt.Errorf("move: %w", err)
			}
			return nil
		}
		if _, err := c.Copy(uids, dstMailbox).Wait(); err != nil {
			return fmt.Errorf("copy: %w", err)
		}
		if err := c.Store(uids, &imap.StoreFlags{
			Op:     imap.StoreFlagsAdd,
			Silent: true,
			Flags:  []imap.Flag{imap.FlagDeleted},
		}, nil).Close(); err != nil {
			return fmt.Errorf("store deleted after copy: %w", err)
		}
		if !caps.Has(imap.CapUIDPlus) {
			own := make([]uint32, len(found))
			for i, uid := range found {
				own[i] = uint32(uid)
			}
			return expungeOwnDeleted(c, client, srcMailbox, selectData.UIDValidity, own...)
		}
		if err := c.UIDExpunge(uids).Close(); err != nil {
			return fmt.Errorf("uid expunge after copy: %w", err)
		}
		return nil
	})
}

// MarkAllRead marks all messages in a mailbox as \Seen.
func MarkAllRead(ctx context.Context, client *Client, mailboxName string) error {
	return client.Do(ctx, func(c *imapclient.Client) error {
		status, err := selectMailbox(c, mailboxName, false, 0)
		if err != nil {
			return err
		}
		if status.NumMessages == 0 {
			return nil
		}
		var seqSet imap.SeqSet
		seqSet.AddRange(1, status.NumMessages)
		return c.Store(seqSet, &imap.StoreFlags{
			Op:     imap.StoreFlagsAdd,
			Silent: true,
			Flags:  []imap.Flag{imap.FlagSeen},
		}, nil).Close()
	})
}

// decodeHeader applies RFC 2047 word decoding to IMAP header strings.
// go-imap/v2 may return raw encoded-words (e.g. =?UTF-8?B?...?=) depending
// on the server implementation; this normalises them to UTF-8, with the
// same charset aliases and guessing (unknown charsets, raw 8-bit bytes)
// as message parsing.
func decodeHeader(s string) string {
	return mimepkg.DecodeHeader(s)
}

func convertIMAPAddresses(addrs []imap.Address) []Address {
	out := make([]Address, 0, len(addrs))
	for _, a := range addrs {
		addr := a.Mailbox
		if a.Host != "" {
			addr += "@" + a.Host
		}
		out = append(out, Address{Name: decodeHeader(a.Name), Address: addr})
	}
	return out
}

// ParsePartID parses a dot-separated part ID string (e.g. "1.2") into a slice of ints.
func ParsePartID(s string) ([]int, error) {
	parts := strings.Split(s, ".")
	nums := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("invalid part id: %q", s)
		}
		nums[i] = n
	}
	return nums, nil
}
