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

// FetchHeaders retrieves a paginated list of message headers from a mailbox.
// sortField: "date" | "from" | "subject" (default "date")
// sortDir:   "asc"  | "desc"             (default "desc")
// page is 1-based. Returns the slice of headers and the total message count.
func FetchHeaders(ctx context.Context, client *Client, mailboxName string, page, pageSize int, sortField, sortDir string) ([]MessageHeader, int, error) {
	if sortField == "" {
		sortField = "date"
	}
	if sortDir == "" {
		sortDir = "desc"
	}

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

		// For from/subject sorts, fetch all envelopes first to sort globally.
		// For date sort, UID order ≈ date order so we can skip this.
		var sortedUIDs []imap.UID
		if sortField == "date" {
			// UID ascending == date ascending (approximately)
			if sortDir == "desc" {
				// reverse: newest first
				sortedUIDs = make([]imap.UID, len(allUIDs))
				for i, uid := range allUIDs {
					sortedUIDs[len(allUIDs)-1-i] = uid
				}
			} else {
				sortedUIDs = allUIDs
			}
		} else {
			// Fetch ENVELOPE for all UIDs to sort globally
			var allSet imap.UIDSet
			for _, uid := range allUIDs {
				allSet.AddNum(uid)
			}
			allMsgs, err := c.Fetch(allSet, &imap.FetchOptions{
				UID:      true,
				Envelope: true,
			}).Collect()
			if err != nil {
				return fmt.Errorf("uid fetch envelopes: %w", err)
			}

			entries := make([]envEntry, 0, len(allMsgs))
			for _, m := range allMsgs {
				var key string
				if m.Envelope != nil {
					switch sortField {
					case "from":
						if len(m.Envelope.From) > 0 {
							a := m.Envelope.From[0]
							if a.Name != "" {
								key = strings.ToLower(decodeHeader(a.Name))
							} else {
								key = strings.ToLower(a.Mailbox + "@" + a.Host)
							}
						}
					case "subject":
						key = strings.ToLower(decodeHeader(m.Envelope.Subject))
					}
				}
				entries = append(entries, envEntry{uid: m.UID, key: key})
			}

			// Stable sort by key
			sortEntries(entries, sortDir)

			sortedUIDs = make([]imap.UID, len(entries))
			for i, e := range entries {
				sortedUIDs[i] = e.uid
			}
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
	return headers, total, err
}

type envEntry struct {
	uid imap.UID
	key string
}

func sortEntries(entries []envEntry, dir string) {
	n := len(entries)
	// simple insertion sort (stable, sufficient for typical mailbox sizes)
	for i := 1; i < n; i++ {
		for j := i; j > 0; j-- {
			cmp := strings.Compare(entries[j].key, entries[j-1].key)
			if dir == "asc" && cmp < 0 {
				entries[j], entries[j-1] = entries[j-1], entries[j]
			} else if dir == "desc" && cmp > 0 {
				entries[j], entries[j-1] = entries[j-1], entries[j]
			} else {
				break
			}
		}
	}
}

// FetchUnseenCount issues a STATUS command to retrieve the number of unseen
// messages in the given mailbox. Returns -1 on error.
func FetchUnseenCount(ctx context.Context, client *Client, mailboxName string) (int, error) {
	var count int
	err := client.Do(ctx, func(c *imapclient.Client) error {
		data, err := c.Status(mailboxName, &imap.StatusOptions{NumUnseen: true}).Wait()
		if err != nil {
			return err
		}
		if data.NumUnseen != nil {
			count = int(*data.NumUnseen)
		}
		return nil
	})
	return count, err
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
