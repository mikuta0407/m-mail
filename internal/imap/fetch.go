package imap

import (
	"context"
	"fmt"
	"mime"
	"strconv"
	"strings"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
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

// FetchHeaders retrieves a paginated list of message headers from a mailbox,
// sorted newest-first (descending UID). page is 1-based.
// Returns the slice of headers and the total message count.
func FetchHeaders(ctx context.Context, client *Client, mailboxName string, page, pageSize int) ([]MessageHeader, int, error) {
	var headers []MessageHeader
	var total int

	err := client.Do(ctx, func(c *imapclient.Client) error {
		if _, err := c.Select(mailboxName, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
			return fmt.Errorf("select %s: %w", mailboxName, err)
		}

		searchData, err := c.UIDSearch(&imap.SearchCriteria{}, nil).Wait()
		if err != nil {
			return fmt.Errorf("uid search: %w", err)
		}

		allUIDs := searchData.AllUIDs()
		total = len(allUIDs)
		if total == 0 {
			return nil
		}

		// allUIDs is ascending; paginate from the tail for newest-first
		start := (page - 1) * pageSize
		if start >= total {
			return nil
		}
		end := start + pageSize
		if end > total {
			end = total
		}

		pageUIDs := make([]imap.UID, 0, end-start)
		for i := total - 1 - start; i >= total-end && i >= 0; i-- {
			pageUIDs = append(pageUIDs, allUIDs[i])
		}
		if len(pageUIDs) == 0 {
			return nil
		}

		var uidSet imap.UIDSet
		for _, uid := range pageUIDs {
			uidSet.AddNum(uid)
		}

		// Passing a UIDSet to Fetch makes it issue a UID FETCH command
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
	return headers, total, err
}

// FetchRaw fetches the full raw RFC822 bytes for a single message by UID.
// Also returns the current flags for the message.
func FetchRaw(ctx context.Context, client *Client, mailboxName string, uid uint32) ([]byte, []string, error) {
	var raw []byte
	var flags []string

	err := client.Do(ctx, func(c *imapclient.Client) error {
		if _, err := c.Select(mailboxName, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
			return fmt.Errorf("select: %w", err)
		}

		var uidSet imap.UIDSet
		uidSet.AddNum(imap.UID(uid))

		msgs, err := c.Fetch(uidSet, &imap.FetchOptions{
			UID:   true,
			Flags: true,
			BodySection: []*imap.FetchItemBodySection{
				{Peek: true},
			},
		}).Collect()
		if err != nil {
			return fmt.Errorf("uid fetch raw: %w", err)
		}
		if len(msgs) == 0 {
			return fmt.Errorf("message not found")
		}
		m := msgs[0]
		for _, f := range m.Flags {
			flags = append(flags, string(f))
		}
		if len(m.BodySection) > 0 {
			raw = m.BodySection[0].Bytes
		}
		return nil
	})

	return raw, flags, err
}

// FetchPartRaw fetches the full raw RFC822 bytes for a single message by UID.
// Used by attachment/inline handlers which then extract the needed part locally.
func FetchPartRaw(ctx context.Context, client *Client, mailboxName string, uid uint32) ([]byte, error) {
	raw, _, err := FetchRaw(ctx, client, mailboxName, uid)
	return raw, err
}

// StoreFlags adds or removes flags on a message.
func StoreFlags(ctx context.Context, client *Client, mailboxName string, uid uint32, add, remove []imap.Flag) error {
	return client.Do(ctx, func(c *imapclient.Client) error {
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
				return fmt.Errorf("store add flags: %w", err)
			}
		}
		if len(remove) > 0 {
			if err := c.Store(uidSet, &imap.StoreFlags{
				Op:     imap.StoreFlagsDel,
				Silent: true,
				Flags:  remove,
			}, nil).Close(); err != nil {
				return fmt.Errorf("store del flags: %w", err)
			}
		}
		return nil
	})
}

// MoveMessage moves a message from srcMailbox to dstMailbox using IMAP MOVE
// (RFC 6851). Falls back to COPY + store \Deleted + EXPUNGE if unsupported.
func MoveMessage(ctx context.Context, client *Client, srcMailbox, dstMailbox string, uid uint32) error {
	return client.Do(ctx, func(c *imapclient.Client) error {
		if _, err := c.Select(srcMailbox, nil).Wait(); err != nil {
			return fmt.Errorf("select src: %w", err)
		}

		var uidSet imap.UIDSet
		uidSet.AddNum(imap.UID(uid))

		// Try UID MOVE first
		if _, err := c.Move(uidSet, dstMailbox).Wait(); err == nil {
			return nil
		}

		// Fallback: COPY + \Deleted + EXPUNGE
		if _, err := c.Copy(uidSet, dstMailbox).Wait(); err != nil {
			return fmt.Errorf("copy: %w", err)
		}
		if err := c.Store(uidSet, &imap.StoreFlags{
			Op:     imap.StoreFlagsAdd,
			Silent: true,
			Flags:  []imap.Flag{imap.FlagDeleted},
		}, nil).Close(); err != nil {
			return fmt.Errorf("mark deleted: %w", err)
		}
		if err := c.Expunge().Close(); err != nil {
			return fmt.Errorf("expunge: %w", err)
		}
		return nil
	})
}

// MarkAllRead marks all messages in a mailbox as \Seen.
func MarkAllRead(ctx context.Context, client *Client, mailboxName string) error {
	return client.Do(ctx, func(c *imapclient.Client) error {
		status, err := c.Select(mailboxName, nil).Wait()
		if err != nil {
			return fmt.Errorf("select: %w", err)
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
	dec := mime.WordDecoder{}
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
