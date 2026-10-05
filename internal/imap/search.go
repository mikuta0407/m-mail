package imap

import (
	"context"
	"strings"
	"time"
	"unicode"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// SearchCriteria holds the search parameters. Query, From, Subject and To
// are split into terms (see SearchTerms) that must all match.
type SearchCriteria struct {
	Query   string // TEXT search (headers + body)
	From    string
	Subject string
	To      string // matches To or Cc
	// Since and Before compare with the date of the Date header (IMAP
	// SENTSINCE / SENTBEFORE), the date lists show and sort by. Only the
	// calendar date is used, as written in the header (the sender's time
	// zone): Since includes its day, Before excludes its day.
	Since  time.Time // zero = no limit
	Before time.Time // zero = no limit
}

type SearchOptions struct {
	Offset int
	Limit  int
}

// SearchTerms splits a search string into terms on whitespace; a "quoted
// phrase" is one term (an unterminated quote runs to the end).
func SearchTerms(s string) []string {
	var terms []string
	for {
		s = strings.TrimLeftFunc(s, unicode.IsSpace)
		if s == "" {
			return terms
		}
		var term string
		if s[0] == '"' {
			end := strings.IndexByte(s[1:], '"')
			if end < 0 {
				term, s = s[1:], ""
			} else {
				term, s = s[1:1+end], s[2+end:]
			}
			term = strings.TrimSpace(term)
		} else {
			end := strings.IndexFunc(s, unicode.IsSpace)
			if end < 0 {
				end = len(s)
			}
			term, s = s[:end], s[end:]
		}
		if term != "" {
			terms = append(terms, term)
		}
	}
}

// buildSearchCriteria converts crit to IMAP criteria: messages flagged
// \Deleted are left out (as in list views) and every term must match.
func buildSearchCriteria(crit SearchCriteria) *imap.SearchCriteria {
	sc := listCriteria()
	// TEXT matches the header and body, so a word of the Cc (or any other
	// header) is found by the free-text query too.
	sc.Text = append(sc.Text, SearchTerms(crit.Query)...)
	for _, term := range SearchTerms(crit.From) {
		sc.Header = append(sc.Header, imap.SearchCriteriaHeaderField{Key: "From", Value: term})
	}
	for _, term := range SearchTerms(crit.Subject) {
		sc.Header = append(sc.Header, imap.SearchCriteriaHeaderField{Key: "Subject", Value: term})
	}
	for _, term := range SearchTerms(crit.To) {
		sc.Or = append(sc.Or, [2]imap.SearchCriteria{
			{Header: []imap.SearchCriteriaHeaderField{{Key: "To", Value: term}}},
			{Header: []imap.SearchCriteriaHeaderField{{Key: "Cc", Value: term}}},
		})
	}
	sc.SentSince = crit.Since
	sc.SentBefore = crit.Before
	return sc
}

// SearchMessages searches a mailbox and returns matching headers
// newest-first (by message date, so results of several mailboxes can be
// merged by date), the total number of matches and the mailbox's
// UIDVALIDITY. Messages flagged \Deleted are left out, as in list views.
// With SORT, one UID SORT both finds and orders the matches.
func SearchMessages(ctx context.Context, client *Client, mailboxName string, crit SearchCriteria, opts SearchOptions) ([]MessageHeader, int, uint32, error) {
	var headers []MessageHeader
	var total int
	var uidValidity uint32

	sc := buildSearchCriteria(crit)
	err := client.Do(ctx, func(c *imapclient.Client) error {
		headers = nil
		selectData, err := selectMailbox(c, mailboxName, true, 0)
		if err != nil {
			return err
		}
		uidValidity = selectData.UIDValidity

		sorted, err := client.sortedUIDsLocked(c, mailboxName, selectData.UIDValidity, sc, false, "date", "desc")
		if err != nil {
			return err
		}
		total = len(sorted)

		start := max(opts.Offset, 0)
		if start >= len(sorted) {
			return nil
		}
		end := len(sorted)
		if opts.Limit > 0 && opts.Limit < end-start {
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
