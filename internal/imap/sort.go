package imap

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// sortKeyDisplay is the RFC 5957 DISPLAY sort key (sort by From display name).
const sortKeyDisplay imapclient.SortKey = "DISPLAY"

// sortCacheEntry caches per-message sort keys for one mailbox so that sorting
// by from/subject only needs to fetch envelopes of messages not seen before,
// instead of the whole mailbox on every page load.
type sortCacheEntry struct {
	uidValidity uint32
	keys        map[imap.UID]sortKeys
}

type sortKeys struct {
	from    string
	subject string
}

// sortedUIDsLocked returns all UIDs of the selected mailbox ordered by
// sortField ("from" | "subject") and sortDir. It prefers server-side SORT
// (RFC 5256/5957) and otherwise falls back to the local key cache.
// Caller must be inside Client.Do.
func (client *Client) sortedUIDsLocked(c *imapclient.Client, mailboxName string, uidValidity uint32, allUIDs []imap.UID, sortField, sortDir string) ([]imap.UID, error) {
	if uids, ok := serverSort(c, sortField, sortDir); ok {
		return uids, nil
	}

	if client.sortCache == nil {
		client.sortCache = make(map[string]*sortCacheEntry)
	}
	entry := client.sortCache[mailboxName]
	if entry == nil || entry.uidValidity != uidValidity {
		entry = &sortCacheEntry{uidValidity: uidValidity, keys: make(map[imap.UID]sortKeys)}
		client.sortCache[mailboxName] = entry
	}

	present := make(map[imap.UID]struct{}, len(allUIDs))
	var missing imap.UIDSet
	for _, uid := range allUIDs {
		present[uid] = struct{}{}
		if _, ok := entry.keys[uid]; !ok {
			missing.AddNum(uid)
		}
	}
	// Forget expunged messages.
	for uid := range entry.keys {
		if _, ok := present[uid]; !ok {
			delete(entry.keys, uid)
		}
	}

	if len(missing) > 0 {
		msgs, err := c.Fetch(missing, &imap.FetchOptions{UID: true, Envelope: true}).Collect()
		if err != nil {
			return nil, fmt.Errorf("uid fetch envelopes: %w", err)
		}
		for _, m := range msgs {
			entry.keys[m.UID] = envelopeSortKeys(m.Envelope)
		}
	}

	key := func(uid imap.UID) string {
		k := entry.keys[uid]
		if sortField == "from" {
			return k.from
		}
		return k.subject
	}
	uids := slices.Clone(allUIDs)
	slices.SortStableFunc(uids, func(a, b imap.UID) int {
		c := strings.Compare(key(a), key(b))
		if c == 0 {
			// Tie-break newest first so equal keys have a stable, useful order.
			return cmp.Compare(b, a)
		}
		if sortDir == "desc" {
			return -c
		}
		return c
	})
	return uids, nil
}

// serverSort uses UID SORT when the server supports the needed sort key.
// ok is false when the caller should fall back to local sorting.
func serverSort(c *imapclient.Client, sortField, sortDir string) ([]imap.UID, bool) {
	caps := c.Caps()
	if !caps.Has(imap.CapSort) {
		return nil, false
	}
	var key imapclient.SortKey
	switch sortField {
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
		SearchCriteria: &imap.SearchCriteria{},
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
		if a.Name != "" {
			k.from = strings.ToLower(decodeHeader(a.Name))
		} else {
			k.from = strings.ToLower(a.Mailbox + "@" + a.Host)
		}
	}
	k.subject = strings.ToLower(decodeHeader(env.Subject))
	return k
}
