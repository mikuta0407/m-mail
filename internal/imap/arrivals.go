package imap

import (
	"strings"
	"sync"
	"time"
)

// arrivalSuppressTTL bounds how long a registered arrival is waited for:
// a message that never shows up (the move failed after all, the mailbox is
// not watched) must not silence a different message much later.
const arrivalSuppressTTL = 10 * time.Minute

// arrivalSuppressor remembers messages m-mail itself is about to put into
// a mailbox (filter catch-up and Run now moves, manual moves, appends), so
// the mailbox's IDLE loop does not announce them as new mail. Mailbox IDs
// are globally unique, so one registry serves every account.
type arrivalSuppressor struct {
	mu sync.Mutex
	// byMailbox: mailbox ID -> Message-ID -> expiry.
	byMailbox map[string]map[string]time.Time
	// counts: mailbox ID -> arrivals without a known Message-ID.
	counts map[string]*suppressCount
}

type suppressCount struct {
	n       int
	expires time.Time
}

// arrivals is the process-wide registry.
var arrivals = &arrivalSuppressor{
	byMailbox: map[string]map[string]time.Time{},
	counts:    map[string]*suppressCount{},
}

// normalizeMessageID strips whitespace and angle brackets, so IDs from the
// envelope and from a raw header compare equal.
func normalizeMessageID(id string) string {
	id = strings.TrimSpace(id)
	id = strings.TrimPrefix(id, "<")
	id = strings.TrimSuffix(id, ">")
	return strings.TrimSpace(id)
}

// suppressMessageIDs registers messages about to arrive in mailboxID.
// Empty IDs (messages without a Message-ID) are counted instead (see
// suppressCount).
func (s *arrivalSuppressor) suppressMessageIDs(mailboxID string, messageIDs []string) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked(now)
	unknown := 0
	for _, id := range messageIDs {
		id = normalizeMessageID(id)
		if id == "" {
			unknown++
			continue
		}
		ids := s.byMailbox[mailboxID]
		if ids == nil {
			ids = map[string]time.Time{}
			s.byMailbox[mailboxID] = ids
		}
		ids[id] = now.Add(arrivalSuppressTTL)
	}
	if unknown > 0 {
		s.addCountLocked(mailboxID, unknown, now)
	}
}

// suppressCount registers n arrivals in mailboxID of messages without a
// Message-ID: the next n new messages without one are not announced
// (within arrivalSuppressTTL).
func (s *arrivalSuppressor) suppressCount(mailboxID string, n int) {
	if n <= 0 {
		return
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked(now)
	s.addCountLocked(mailboxID, n, now)
}

func (s *arrivalSuppressor) addCountLocked(mailboxID string, n int, now time.Time) {
	c := s.counts[mailboxID]
	if c == nil {
		c = &suppressCount{}
		s.counts[mailboxID] = c
	}
	c.n += n
	c.expires = now.Add(arrivalSuppressTTL)
}

// unsuppressMessageID withdraws a registration (the move failed).
func (s *arrivalSuppressor) unsuppressMessageID(mailboxID, messageID string) {
	messageID = normalizeMessageID(messageID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if messageID == "" {
		if c := s.counts[mailboxID]; c != nil && c.n > 0 {
			c.n--
		}
		return
	}
	delete(s.byMailbox[mailboxID], messageID)
}

// take reports whether a message that just arrived in mailboxID was
// registered, and consumes the registration. A message with a Message-ID
// only matches that ID; the counted registrations are for messages
// without one, so only such a message consumes one of them (a counted
// registration that a message with a Message-ID consumed would leave the
// message it was meant for announced).
func (s *arrivalSuppressor) take(mailboxID, messageID string) bool {
	messageID = normalizeMessageID(messageID)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked(now)
	if messageID != "" {
		if ids := s.byMailbox[mailboxID]; ids != nil {
			if _, ok := ids[messageID]; ok {
				delete(ids, messageID)
				return true
			}
		}
		return false
	}
	if c := s.counts[mailboxID]; c != nil && c.n > 0 {
		c.n--
		return true
	}
	return false
}

// forget drops the registrations for mailboxID made before t. An IDLE
// loop calls it when it takes its baseline: messages already in the
// mailbox then are never announced (nor looked at with take), so their
// registrations would only linger and hide later, unrelated arrivals.
// Counted registrations go only if all of them are older than t.
func (s *arrivalSuppressor) forget(mailboxID string, t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := t.Add(arrivalSuppressTTL) // expiry of a registration made at t
	for id, exp := range s.byMailbox[mailboxID] {
		if exp.Before(cutoff) {
			delete(s.byMailbox[mailboxID], id)
		}
	}
	if len(s.byMailbox[mailboxID]) == 0 {
		delete(s.byMailbox, mailboxID)
	}
	if c := s.counts[mailboxID]; c != nil && c.expires.Before(cutoff) {
		delete(s.counts, mailboxID)
	}
}

func (s *arrivalSuppressor) expireLocked(now time.Time) {
	for mailboxID, ids := range s.byMailbox {
		for id, exp := range ids {
			if now.After(exp) {
				delete(ids, id)
			}
		}
		if len(ids) == 0 {
			delete(s.byMailbox, mailboxID)
		}
	}
	for mailboxID, c := range s.counts {
		if c.n <= 0 || now.After(c.expires) {
			delete(s.counts, mailboxID)
		}
	}
}
