package imap

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// sortKeyDisplay is the RFC 5957 DISPLAY sort key (sort by From display name).
const sortKeyDisplay imapclient.SortKey = "DISPLAY"

// sortCacheEntry caches per-message sort keys for one mailbox so that sorting
// by date/from/subject without server-side SORT only needs to fetch envelopes of messages not seen before,
// instead of the whole mailbox on every page load.
type sortCacheEntry struct {
	uidValidity uint32
	keys        map[imap.UID]sortKeys
}

type sortKeys struct {
	from    string
	subject string
	// date is the Date header, or INTERNALDATE if it has none, which is
	// what SORT DATE (RFC 5256) orders by.
	date time.Time
}

// sortedUIDsLocked returns the UIDs of the selected mailbox matching
// criteria, ordered by sortField ("date" | "from" | "subject") and sortDir.
// It prefers server-side SORT (RFC 5256/5957), whose result already is the
// set of matching messages, so the criteria are evaluated once; otherwise
// it runs UID SEARCH and sorts with the local key cache. complete says the
// criteria select every message shown in lists, so cache entries of other
// UIDs are of expunged messages and can be dropped. Caller must be inside
// Client.Do.
//
// The local sort mirrors SORT: keys are compared as the server does (base
// subject, i;ascii-casemap), and ties are in mailbox (UID) order in both
// directions: SORT (REVERSE key) only reverses the key, not the tie order
// (RFC 5256 section 3).
func (client *Client) sortedUIDsLocked(c *imapclient.Client, mailboxName string, uidValidity uint32, criteria *imap.SearchCriteria, complete bool, sortField, sortDir string) ([]imap.UID, error) {
	if uids, ok := serverSort(c, criteria, sortField, sortDir); ok {
		return uids, nil
	}

	searchData, err := c.UIDSearch(criteria, nil).Wait()
	if err != nil {
		return nil, fmt.Errorf("uid search: %w", err)
	}
	allUIDs := searchData.AllUIDs()
	if len(allUIDs) == 0 {
		return allUIDs, nil
	}

	entry := client.sortCacheLocked(mailboxName, uidValidity)
	// Forget expunged messages.
	if complete {
		present := make(map[imap.UID]struct{}, len(allUIDs))
		for _, uid := range allUIDs {
			present[uid] = struct{}{}
		}
		for uid := range entry.keys {
			if _, ok := present[uid]; !ok {
				delete(entry.keys, uid)
			}
		}
	}
	if err := entry.fill(c, allUIDs); err != nil {
		return nil, err
	}

	uids := slices.Clone(allUIDs)
	sortUIDs(uids, entry.keys, sortField, sortDir)
	return uids, nil
}

// sortCacheLocked returns the sort key cache of mailboxName, emptied if
// the mailbox's UIDVALIDITY changed. Caller must be inside Client.Do.
func (client *Client) sortCacheLocked(mailboxName string, uidValidity uint32) *sortCacheEntry {
	if client.sortCache == nil {
		client.sortCache = make(map[string]*sortCacheEntry)
	}
	entry := client.sortCache[mailboxName]
	if entry == nil || entry.uidValidity != uidValidity {
		entry = &sortCacheEntry{uidValidity: uidValidity, keys: make(map[imap.UID]sortKeys)}
		client.sortCache[mailboxName] = entry
	}
	return entry
}

// fill fetches the keys of those uids (of the selected mailbox) that are
// not cached yet. Messages expunged meanwhile get no keys.
func (entry *sortCacheEntry) fill(c *imapclient.Client, uids []imap.UID) error {
	var missing imap.UIDSet
	for _, uid := range uids {
		if _, ok := entry.keys[uid]; !ok {
			missing.AddNum(uid)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	msgs, err := c.Fetch(missing, &imap.FetchOptions{UID: true, Envelope: true, InternalDate: true}).Collect()
	if err != nil {
		return fmt.Errorf("uid fetch envelopes: %w", err)
	}
	for _, m := range msgs {
		k := envelopeSortKeys(m.Envelope)
		if k.date.IsZero() {
			k.date = m.InternalDate
		}
		entry.keys[m.UID] = k
	}
	return nil
}

// sortUIDs orders uids by their keys like SORT (see sortedUIDsLocked).
func sortUIDs(uids []imap.UID, keys map[imap.UID]sortKeys, sortField, sortDir string) {
	slices.SortFunc(uids, func(a, b imap.UID) int {
		ka, kb := keys[a], keys[b]
		var c int
		switch sortField {
		case "from":
			c = strings.Compare(ka.from, kb.from)
		case "subject":
			c = strings.Compare(ka.subject, kb.subject)
		default:
			c = ka.date.Compare(kb.date)
		}
		if sortDir == "desc" {
			c = -c
		}
		return cmp.Or(c, cmp.Compare(a, b))
	})
}

// serverSort uses UID SORT when the server supports the needed sort key.
// ok is false when the caller should fall back to local sorting.
func serverSort(c *imapclient.Client, criteria *imap.SearchCriteria, sortField, sortDir string) ([]imap.UID, bool) {
	caps := c.Caps()
	if !caps.Has(imap.CapSort) {
		return nil, false
	}
	var key imapclient.SortKey
	switch sortField {
	case "date":
		key = imapclient.SortKeyDate
	case "subject":
		key = imapclient.SortKeySubject
	case "from":
		// Plain SORT FROM orders by mailbox local-part, not the display name
		// users see, so only use server-side sort when DISPLAY is available.
		if !caps.Has(imap.Cap("SORT=DISPLAY")) {
			return nil, false
		}
		key = sortKeyDisplay
	default:
		return nil, false
	}

	nums, err := c.UIDSort(&imapclient.SortOptions{
		SearchCriteria: criteria,
		SortCriteria: []imapclient.SortCriterion{
			{Key: key, Reverse: sortDir == "desc"},
		},
	}).Wait()
	if err != nil {
		// Some servers advertise SORT but reject particular keys; fall back.
		return nil, false
	}
	uids := make([]imap.UID, len(nums))
	for i, n := range nums {
		uids[i] = imap.UID(n)
	}
	return uids, true
}

func envelopeSortKeys(env *imap.Envelope) sortKeys {
	var k sortKeys
	if env == nil {
		return k
	}
	if len(env.From) > 0 {
		a := env.From[0]
		if name := decodeHeader(a.Name); name != "" {
			k.from = asciiLower(name)
		} else {
			k.from = asciiLower(a.Mailbox + "@" + a.Host)
		}
	}
	k.subject = asciiLower(baseSubject(decodeHeader(env.Subject)))
	k.date = env.Date
	return k
}

// asciiLower folds ASCII letters only, like the i;ascii-casemap collation
// SORT uses.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

// baseSubject extracts the RFC 5256 section 2.1 base subject of a decoded
// subject: whitespace is collapsed, then "(fwd)" trailers, "Re:" / "Fw:" /
// "Fwd:" leaders (with optional "[blob]"s, e.g. list tags) and "[Fwd: ...]"
// wrappers are removed repeatedly.
func baseSubject(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	for {
		// (2) trailers
		for {
			t := strings.TrimRight(s, " ")
			if len(t) >= 5 && strings.EqualFold(t[len(t)-5:], "(fwd)") {
				t = t[:len(t)-5]
			}
			if t == s {
				break
			}
			s = t
		}
		// (3)-(5) leaders and blobs
		for {
			t := strings.TrimLeft(s, " ")
			t = stripRefwd(t)
			if rest, ok := stripBlob(t); ok && strings.TrimSpace(rest) != "" {
				t = rest
			}
			if t == s {
				break
			}
			s = t
		}
		// (6) [fwd: ...] wrapper
		if len(s) >= 6 && strings.EqualFold(s[:5], "[fwd:") && strings.HasSuffix(s, "]") {
			s = s[5 : len(s)-1]
			continue
		}
		return strings.TrimSpace(s)
	}
}

// stripRefwd removes one subj-refwd leader: ("re" / "fw" / "fwd") *WSP
// *subj-blob ":" (RFC 5256 section 5), or returns s unchanged.
func stripRefwd(s string) string {
	l := strings.ToLower(s)
	var n int
	switch {
	case strings.HasPrefix(l, "fwd"):
		n = 3
	case strings.HasPrefix(l, "fw"), strings.HasPrefix(l, "re"):
		n = 2
	default:
		return s
	}
	rest := strings.TrimLeft(s[n:], " ")
	for {
		r, ok := stripBlob(rest)
		if !ok {
			break
		}
		rest = r
	}
	if !strings.HasPrefix(rest, ":") {
		return s
	}
	return rest[1:]
}

// stripBlob removes one leading subj-blob: "[" *BLOBCHAR "]" *WSP.
func stripBlob(s string) (string, bool) {
	if !strings.HasPrefix(s, "[") {
		return s, false
	}
	end := strings.IndexAny(s[1:], "[]")
	if end < 0 || s[1+end] != ']' {
		return s, false
	}
	return strings.TrimLeft(s[end+2:], " "), true
}
