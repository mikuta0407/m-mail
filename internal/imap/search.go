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
// headers newest-first (by message date, so results of several mailboxes
// can be merged by date), the total number of matches and the mailbox's
// UIDVALIDITY. Messages flagged \Deleted are left out, as in list views.
func SearchMessages(ctx context.Context, client *Client, mailboxName string, crit SearchCriteria, opts SearchOptions) ([]MessageHeader, int, uint32, error) {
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

		sc := listCriteria()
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

		sorted, err := client.sortedUIDsLocked(c, mailboxName, selectData.UIDValidity, sc, allUIDs, false, "date", "desc")
		if err != nil {
			return err
		}
		total = len(sorted)

		start := max(opts.Offset, 0)
		if start >= len(sorted) {
			return nil
		}
		end := len(sorted)
		if opts.Limit > 0 && start+opts.Limit < end {
			end = start + opts.Limit
		}
		headers, err = fetchHeaderPage(c, sorted[start:end])
		return err
	})

	if headers == nil {
		headers = []MessageHeader{}
	}
	return headers, total, uidValidity, err
}
