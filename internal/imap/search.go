package imap

import (
	"context"
	"fmt"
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
	// Since and Before compare with the date of the Date header (or
	// INTERNALDATE without one), the date lists show and sort by. Only the
	// calendar date is used (Since and Before are midnight UTC of a date):
	// Since includes its day, Before excludes its day. Without Location
	// that is the date as written in the header, in the sender's time zone
	// (IMAP SENTSINCE / SENTBEFORE); with Location, the date in that zone
	// (the reader's), as the list shows it.
	Since    time.Time // zero = no limit
	Before   time.Time // zero = no limit
	Location *time.Location
	// ArrivedSince limits the search to messages received (INTERNALDATE) on
	// or after its calendar date. Zero = no limit.
	ArrivedSince time.Time
}

// localDates reports whether crit has a date range to compare in
// crit.Location.
func (crit SearchCriteria) localDates() bool {
	return crit.Location != nil && (!crit.Since.IsZero() || !crit.Before.IsZero())
}

// localDateMargin is how many days a date in one time zone can differ
// from the same instant's date in another: UTC offsets range from -12:00
// to +14:00, 26 hours apart.
const localDateMargin = 2

// inLocalRange reports whether date, in crit.Location, falls on a day of
// crit's range.
func (crit SearchCriteria) inLocalRange(date time.Time) bool {
	if date.IsZero() {
		return false
	}
	y, m, d := date.In(crit.Location).Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return (crit.Since.IsZero() || !day.Before(crit.Since)) &&
		(crit.Before.IsZero() || day.Before(crit.Before))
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
	sc.Since = crit.ArrivedSince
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
	if !crit.localDates() {
		sc.SentSince = crit.Since
		sc.SentBefore = crit.Before
		return sc
	}
	// Candidates: every message whose sender's date could be a day of the
	// range in the reader's zone, and messages without a Date header (which
	// SENTSINCE / SENTBEFORE never match, but lists date by INTERNALDATE).
	// filterLocalDatesLocked then checks their dates.
	var dated imap.SearchCriteria
	if !crit.Since.IsZero() {
		dated.SentSince = crit.Since.AddDate(0, 0, -localDateMargin)
	}
	if !crit.Before.IsZero() {
		dated.SentBefore = crit.Before.AddDate(0, 0, localDateMargin)
	}
	undated := imap.SearchCriteria{Not: []imap.SearchCriteria{{
		Header: []imap.SearchCriteriaHeaderField{{Key: "Date", Value: ""}},
	}}}
	sc.Or = append(sc.Or, [2]imap.SearchCriteria{dated, undated})
	return sc
}

// filterLocalDatesLocked narrows candidates (UIDs of the selected mailbox,
// found with the widened range of buildSearchCriteria) to the messages
// whose date falls in crit's range in crit.Location, keeping their order.
// Messages whose sender's date is more than localDateMargin days inside
// the range are in it in any zone; the server finds them, so only the
// dates of the others, near the range's ends or without a Date header, are
// fetched (through the sort key cache). Caller must be inside Client.Do.
func (client *Client) filterLocalDatesLocked(c *imapclient.Client, mailboxName string, uidValidity uint32, candidates []imap.UID, crit SearchCriteria) ([]imap.UID, error) {
	if len(candidates) == 0 {
		return candidates, nil
	}
	sure := map[imap.UID]bool{}
	// Servers differ on how messages without a Date header compare (some
	// treat them as dated 1970): those are always checked here.
	inner := &imap.SearchCriteria{
		UID:    []imap.UIDSet{imap.UIDSetNum(candidates...)},
		Header: []imap.SearchCriteriaHeaderField{{Key: "Date", Value: ""}},
	}
	if !crit.Since.IsZero() {
		inner.SentSince = crit.Since.AddDate(0, 0, localDateMargin)
	}
	if !crit.Before.IsZero() {
		inner.SentBefore = crit.Before.AddDate(0, 0, -localDateMargin)
	}
	if inner.SentSince.IsZero() || inner.SentBefore.IsZero() || inner.SentSince.Before(inner.SentBefore) {
		data, err := c.UIDSearch(inner, nil).Wait()
		if err != nil {
			return nil, fmt.Errorf("uid search: %w", err)
		}
		for _, uid := range data.AllUIDs() {
			sure[uid] = true
		}
	}

	var edge []imap.UID
	for _, uid := range candidates {
		if !sure[uid] {
			edge = append(edge, uid)
		}
	}
	entry := client.sortCacheLocked(mailboxName, uidValidity)
	if err := entry.fill(c, edge); err != nil {
		return nil, err
	}
	out := make([]imap.UID, 0, len(candidates))
	for _, uid := range candidates {
		if sure[uid] {
			out = append(out, uid)
		} else if k, ok := entry.keys[uid]; ok && crit.inLocalRange(k.date) {
			out = append(out, uid)
		}
	}
	return out, nil
}

// SearchMessages searches a mailbox and returns matching headers
// newest-first (by message date, so results of several mailboxes can be
// merged by date), the total number of matches and the mailbox's
// UIDVALIDITY. Messages flagged \Deleted are left out, as in list views.
// With SORT, one UID SORT both finds and orders the matches. A date range
// in crit.Location is applied before counting and paging.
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
		if crit.localDates() {
			sorted, err = client.filterLocalDatesLocked(c, mailboxName, selectData.UIDValidity, sorted, crit)
			if err != nil {
				return err
			}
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
