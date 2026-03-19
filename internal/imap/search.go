package imap

import (
	"context"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// SearchCriteria holds the search parameters.
type SearchCriteria struct {
	Query   string    // TEXT search (headers + body)
	From    string
	Subject string
	To      string
	Since   time.Time // zero = no limit
	Before  time.Time // zero = no limit
}

// SearchMessages searches a mailbox using IMAP SEARCH and returns up to 200 matching headers newest-first.
func SearchMessages(ctx context.Context, client *Client, mailboxName string, crit SearchCriteria) ([]MessageHeader, error) {
	var headers []MessageHeader

	err := client.Do(ctx, func(c *imapclient.Client) error {
		if _, err := c.Select(mailboxName, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
			return err
		}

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
		if len(allUIDs) == 0 {
			return nil
		}

		// Newest first: reverse UID order (UIDs are approximately date-ordered).
		// Cap at 200 results.
		const maxResults = 200
		reversed := make([]imap.UID, len(allUIDs))
		for i, uid := range allUIDs {
			reversed[len(allUIDs)-1-i] = uid
		}
		if len(reversed) > maxResults {
			reversed = reversed[:maxResults]
		}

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
	return headers, err
}
