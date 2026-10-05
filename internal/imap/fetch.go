package imap

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"slices"
	"strconv"
	"strings"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"golang.org/x/net/html/charset"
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

// FetchHeaders retrieves a paginated list of message headers from a mailbox.
// sortField: "date" | "from" | "subject" (default "date")
// sortDir:   "asc"  | "desc"             (default "desc")
// page is 1-based. Returns the slice of headers, the total message count and
// the mailbox's UIDVALIDITY.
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
		selectData, err := selectMailbox(c, mailboxName, true, 0)
		if err != nil {
			return err
		}
		uidValidity = selectData.UIDValidity

		searchData, err := c.UIDSearch(&imap.SearchCriteria{}, nil).Wait()
		if err != nil {
			return fmt.Errorf("uid search: %w", err)
		}

		allUIDs := searchData.AllUIDs()
		total = len(allUIDs)
		if total == 0 {
			return nil
		}

		var sortedUIDs []imap.UID
		if sortField == "date" {
			// UID order ≈ arrival order, so no envelopes are needed.
			sortedUIDs = make([]imap.UID, len(allUIDs))
			copy(sortedUIDs, allUIDs)
			slices.Sort(sortedUIDs)
			if sortDir == "desc" {
				slices.Reverse(sortedUIDs) // newest first
			}
		} else {
			sortedUIDs, err = client.sortedUIDsLocked(c, mailboxName, selectData.UIDValidity, allUIDs, sortField, sortDir)
			if err != nil {
				return err
			}
			// SORT results only include messages present at the time; keep
			// total consistent with what we paginate over.
			total = len(sortedUIDs)
		}

		// Paginate the sorted UID list
		start := (page - 1) * pageSize
		if start >= total {
			return nil
		}
		end := start + pageSize
		if end > total {
			end = total
		}
		pageUIDs := sortedUIDs[start:end]

		var uidSet imap.UIDSet
		for _, uid := range pageUIDs {
			uidSet.AddNum(uid)
		}

		// Fetch full data for the page
		msgs, err := c.Fetch(uidSet, &imap.FetchOptions{
			UID:        true,
			Flags:      true,
			Envelope:   true,
			RFC822Size: true,
		}).Collect()
		if err != nil {
			return fmt.Errorf("uid fetch: %w", err)
		}

		byUID := make(map[imap.UID]*imapclient.FetchMessageBuffer, len(msgs))
		for _, m := range msgs {
			byUID[m.UID] = m
		}

		for _, uid := range pageUIDs {
			m, ok := byUID[uid]
			if !ok {
				continue
			}
			h := MessageHeader{
				UID:  uint32(m.UID),
				Size: m.RFC822Size,
			}
			if m.Envelope != nil {
				h.Subject = decodeHeader(m.Envelope.Subject)
				h.Date = m.Envelope.Date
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
		return nil
	})

	if headers == nil {
		headers = []MessageHeader{}
	}
	return headers, total, uidValidity, err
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

// unseenCount counts unseen messages with STATUS, or with SEARCH UNSEEN if
// the mailbox is the selected one: RFC 3501 6.3.10 says STATUS SHOULD NOT
// be used on the selected mailbox, and some servers answer it with stale
// counts.
func unseenCount(c *imapclient.Client, mailboxName string) (int, error) {
	if sel := c.Mailbox(); sel != nil && sel.Name == mailboxName {
		data, err := c.UIDSearch(&imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagSeen}}, nil).Wait()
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
}

// FetchRaw fetches the full raw RFC822 bytes and flags of a single message.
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

		meta, err := c.Fetch(uidSet, &imap.FetchOptions{UID: true, Flags: true, RFC822Size: true}).Collect()
		if err != nil {
			return fmt.Errorf("uid fetch size: %w", err)
		}
		if len(meta) == 0 {
			return ErrMessageNotFound
		}
		if meta[0].RFC822Size > MaxMessageSize {
			return ErrMessageTooLarge
		}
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
// (RFC 6851). Without MOVE, go-imap falls back to COPY + STORE \Deleted +
// UID EXPUNGE by itself. Servers lacking both MOVE and UIDPLUS are refused:
// that fallback would issue a plain EXPUNGE, which also permanently removes
// every other message flagged \Deleted (e.g. by another client).
//
// uidValidity, if non-zero, must match the source mailbox's.
func MoveMessage(ctx context.Context, client *Client, srcMailbox, dstMailbox string, uid, uidValidity uint32) error {
	uidSet, err := singleUID(uid)
	if err != nil {
		return err
	}
	// DoOnce: the library's COPY fallback is not idempotent.
	return client.DoOnce(ctx, func(c *imapclient.Client) error {
		if caps := c.Caps(); !caps.Has(imap.CapMove) && !caps.Has(imap.CapUIDPlus) {
			return ErrNoSafeExpunge
		}
		if _, err := selectMailbox(c, srcMailbox, false, uidValidity); err != nil {
			return err
		}

		if _, err := c.Move(uidSet, dstMailbox).Wait(); err != nil {
			return fmt.Errorf("move: %w", err)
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
// on the server implementation; this normalises them to UTF-8.
func decodeHeader(s string) string {
	dec := mime.WordDecoder{CharsetReader: charset.NewReaderLabel}
	decoded, err := dec.DecodeHeader(s)
	if err != nil {
		return s
	}
	return decoded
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
