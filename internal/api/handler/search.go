package handler

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type SearchHandler struct {
	db       *db.DB
	sessions *auth.SessionStore
	manager  *imappkg.AccountManager
}

func NewSearchHandler(database *db.DB, sessions *auth.SessionStore, manager *imappkg.AccountManager) *SearchHandler {
	return &SearchHandler{db: database, sessions: sessions, manager: manager}
}

type searchResultItem struct {
	MailboxID   string            `json:"mailbox_id"`
	MailboxName string            `json:"mailbox_name"`
	AccountID   string            `json:"account_id"`
	UID         uint32            `json:"uid"`
	UIDValidity uint32            `json:"uid_validity"`
	Subject     string            `json:"subject"`
	From        []imappkg.Address `json:"from"`
	To          []imappkg.Address `json:"to"`
	Date        time.Time         `json:"date"`
	Flags       []string          `json:"flags"`
	Size        int64             `json:"size"`
	Seen        bool              `json:"seen"`
}

const (
	defaultSearchLimit = 50
	maxSearchLimit     = 100
	// maxSearchOffset bounds paging: every page re-fetches offset+limit
	// candidates from each mailbox, so deep pages get expensive. Users are
	// expected to refine the search instead.
	maxSearchOffset = 1000
)

// Search handles GET /api/search
// Query params: account_id, mailbox_id (optional), q, from, subject, to, since, before (YYYY-MM-DD), offset, limit
func (h *SearchHandler) Search(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)

	accountID := r.URL.Query().Get("account_id")
	if accountID == "" {
		writeError(w, http.StatusBadRequest, "account_id is required", "BAD_REQUEST")
		return
	}

	offset := parseNonNegativeInt(r.URL.Query().Get("offset"), 0)
	limit := parseNonNegativeInt(r.URL.Query().Get("limit"), defaultSearchLimit)
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	if limit > maxSearchLimit {
		limit = maxSearchLimit
	}
	if offset > maxSearchOffset {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("offset must not exceed %d; refine the search", maxSearchOffset), "BAD_REQUEST")
		return
	}

	// Verify user owns this account
	if _, err := h.db.GetAccount(r.Context(), userID, accountID); err != nil {
		writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
		return
	}

	crit := imappkg.SearchCriteria{
		Query:   strings.TrimSpace(r.URL.Query().Get("q")),
		From:    strings.TrimSpace(r.URL.Query().Get("from")),
		Subject: strings.TrimSpace(r.URL.Query().Get("subject")),
		To:      strings.TrimSpace(r.URL.Query().Get("to")),
	}

	if s := r.URL.Query().Get("since"); s != "" {
		t, err := time.Parse(time.DateOnly, s)
		if err != nil {
			writeError(w, http.StatusBadRequest, "since must be a date (YYYY-MM-DD)", "BAD_REQUEST")
			return
		}
		crit.Since = t
	}
	if b := r.URL.Query().Get("before"); b != "" {
		t, err := time.Parse(time.DateOnly, b)
		if err != nil {
			writeError(w, http.StatusBadRequest, "before must be a date (YYYY-MM-DD)", "BAD_REQUEST")
			return
		}
		// Add one day so "before 2024-01-10" includes Jan 10 itself
		crit.Before = t.AddDate(0, 0, 1)
	}

	// At least one criterion required
	if crit.Query == "" && crit.From == "" && crit.Subject == "" && crit.To == "" && crit.Since.IsZero() && crit.Before.IsZero() {
		writeError(w, http.StatusBadRequest, "at least one search criterion is required", "BAD_REQUEST")
		return
	}

	client := h.manager.GetOpClient(accountID)
	if client == nil {
		writeError(w, http.StatusServiceUnavailable, "account not connected", "ACCOUNT_NOT_CONNECTED")
		return
	}

	specificMailboxID := r.URL.Query().Get("mailbox_id")

	var mailboxes []db.Mailbox
	if specificMailboxID != "" {
		mb, err := h.db.GetMailboxByID(r.Context(), specificMailboxID)
		if err != nil {
			writeError(w, http.StatusNotFound, "mailbox not found", "NOT_FOUND")
			return
		}
		if mb.AccountID != accountID {
			writeError(w, http.StatusForbidden, "forbidden", "FORBIDDEN")
			return
		}
		mailboxes = []db.Mailbox{mb}
	} else {
		var err error
		mailboxes, err = h.db.ListMailboxes(r.Context(), accountID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
	}

	var results []searchResultItem
	total := 0
	candidateLimit := offset + limit
	for _, mb := range mailboxes {
		headers, mailboxTotal, uidValidity, err := imappkg.SearchMessages(r.Context(), client, mb.Name, crit, imappkg.SearchOptions{Limit: candidateLimit})
		if err != nil {
			// Skip mailboxes that fail (e.g. not selectable)
			continue
		}
		total += mailboxTotal
		for _, h := range headers {
			results = append(results, searchResultItem{
				MailboxID:   mb.ID,
				MailboxName: mb.Name,
				AccountID:   accountID,
				UID:         h.UID,
				UIDValidity: uidValidity,
				Subject:     h.Subject,
				From:        h.From,
				To:          h.To,
				Date:        h.Date,
				Flags:       h.Flags,
				Size:        h.Size,
				Seen:        h.Seen,
			})
		}
	}

	// Sort all results by date desc
	sort.SliceStable(results, func(i, j int) bool { return results[i].Date.After(results[j].Date) })

	if results == nil {
		results = []searchResultItem{}
	}
	if offset < len(results) {
		end := offset + limit
		if end > len(results) {
			end = len(results)
		}
		results = results[offset:end]
	} else {
		results = []searchResultItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"results":  results,
		"total":    total,
		"offset":   offset,
		"limit":    limit,
		"has_more": offset+len(results) < total && offset+limit <= maxSearchOffset,
	})
}

func parseNonNegativeInt(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}
