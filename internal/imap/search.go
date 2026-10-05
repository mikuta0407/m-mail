package imap

import (
	"context"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// SearchCriteria holds the search parameters.
type SearchCriteria struct {
	Query   string // TEXT search (headers + body)
	From    string
	Subject string
	To      string
	Since   time.Time // zero = no limit
	Before  time.Time // zero = no limit
}

type SearchOptions struct {
	Offset int
	Limit  int
}

// SearchMessages searches a mailbox using IMAP SEARCH and returns matching
// headers newest-first, the total number of matches and the mailbox's
// UIDVALIDITY.
func SearchMessages(ctx context.Context, client *Client, mailboxName string, crit SearchCriteria, opts SearchOptions) ([]MessageHeader, int, uint32, error) {
	var headers []MessageHeader
	var total int
	var uidValidity uint32

	err := client.Do(ctx, func(c *imapclient.Client) error {
		selectData, err := selectMailbox(c, mailboxName, true, 0)
		if err != nil {
			return err
		}
		uidValidity = selectData.UIDValidity

		sc := &imap.SearchCriteria{}
		if crit.Query != "" {
			sc.Text = []string{crit.Query}
		}
		if crit.From != "" {
			sc.Header = append(sc.Header, imap.SearchCriteriaHeaderField{Key: "From", Value: crit.From})
		}
		if crit.Subject != "" {
			sc.Header = append(sc.Header, imap.SearchCriteriaHeaderField{Key: "Subject", Value: crit.Subject})
		}
		if crit.To != "" {
			sc.Header = append(sc.Header, imap.SearchCriteriaHeaderField{Key: "To", Value: crit.To})
		}
		if !crit.Since.IsZero() {
			sc.Since = crit.Since
		}
		if !crit.Before.IsZero() {
			sc.Before = crit.Before
		}

		searchData, err := c.UIDSearch(sc, nil).Wait()
		if err != nil {
			return err
		}

		allUIDs := searchData.AllUIDs()
		total = len(allUIDs)
		if len(allUIDs) == 0 {
			return nil
		}

		// Newest first: reverse UID order (UIDs are approximately date-ordered).
		reversed := make([]imap.UID, len(allUIDs))
		for i, uid := range allUIDs {
			reversed[len(allUIDs)-1-i] = uid
		}

		start := opts.Offset
		if start < 0 {
			start = 0
		}
		if start >= len(reversed) {
			return nil
		}
		end := len(reversed)
		if opts.Limit > 0 && start+opts.Limit < end {
			end = start + opts.Limit
		}
		reversed = reversed[start:end]

		var uidSet imap.UIDSet
		for _, uid := range reversed {
			uidSet.AddNum(uid)
		}

		msgs, err := c.Fetch(uidSet, &imap.FetchOptions{
			UID:        true,
			Flags:      true,
			Envelope:   true,
			RFC822Size: true,
		}).Collect()
		if err != nil {
			return err
		}

		byUID := make(map[imap.UID]*imapclient.FetchMessageBuffer, len(msgs))
		for _, m := range msgs {
			byUID[m.UID] = m
		}

		for _, uid := range reversed {
			m, ok := byUID[uid]
			if !ok {
				continue
			}
			h := MessageHeader{UID: uint32(m.UID), Size: m.RFC822Size}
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
