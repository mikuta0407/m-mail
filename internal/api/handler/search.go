package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/storage/db"

	imap "github.com/emersion/go-imap/v2"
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
//
// q, from, subject and to are split into whitespace-separated terms ("quoted
// phrases" stay one term) that must all match; to matches To or Cc. since
// and before are inclusive calendar dates compared with the Date header's
// date (IMAP SENTSINCE / SENTBEFORE, as written by the sender, time zone
// disregarded).
//
// With mailbox_id, a failed search is an error (400
// SEARCH_CHARSET_UNSUPPORTED if the server can't search the text, 404
// MAILBOX_NOT_FOUND, 502 IMAP_ERROR). Across mailboxes, \Noselect ones are
// skipped and failing ones are listed in failed_mailboxes with partial
// set; only when every mailbox failed is the search an error.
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
		if !imappkg.Selectable(mb) {
			writeError(w, http.StatusBadRequest, "the mailbox cannot hold messages", "MAILBOX_NOT_SELECTABLE")
			return
		}
		mailboxes = []db.Mailbox{mb}
	} else {
		all, err := h.db.ListMailboxes(r.Context(), accountID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		for _, mb := range all {
			if imappkg.Selectable(mb) {
				mailboxes = append(mailboxes, mb)
			}
		}
	}

	var results []searchResultItem
	total := 0
	candidateLimit := offset + limit
	failed := []string{}
	var lastErr error
	allBadCharset := true
	for _, mb := range mailboxes {
		headers, mailboxTotal, uidValidity, err := imappkg.SearchMessages(r.Context(), client, mb.Name, crit, imappkg.SearchOptions{Limit: candidateLimit})
		if err != nil {
			if errors.Is(err, context.Canceled) || specificMailboxID != "" {
				h.writeSearchError(w, accountID, err)
				return
			}
			if imappkg.IsMailboxGone(err) {
				h.manager.RequestResync(accountID)
			}
			slog.Warn("search failed in mailbox", "account", accountID, "mailbox", mb.Name, "error", err)
			failed = append(failed, mb.Name)
			lastErr = err
			allBadCharset = allBadCharset && isBadCharset(err)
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

	if len(mailboxes) > 0 && len(failed) == len(mailboxes) {
		if allBadCharset {
			h.writeSearchError(w, accountID, lastErr)
			return
		}
		slog.Warn("search failed in every mailbox", "account", accountID, "error", lastErr)
		writeError(w, http.StatusBadGateway, "the mail server could not complete the search", "IMAP_ERROR")
		return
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
		// Some mailboxes could not be searched: the results are incomplete.
		"partial":          len(failed) > 0,
		"failed_mailboxes": failed,
	})
}

// writeSearchError reports a failed search of a mailbox.
func (h *SearchHandler) writeSearchError(w http.ResponseWriter, accountID string, err error) {
	if isBadCharset(err) {
		writeError(w, http.StatusBadRequest, "the mail server cannot search for this text", "SEARCH_CHARSET_UNSUPPORTED")
		return
	}
	writeMailboxError(w, h.manager, accountID, "search", err)
}

// isBadCharset reports whether the server refused the search's charset
// (UTF-8, used for non-ASCII criteria): NO [BADCHARSET].
func isBadCharset(err error) bool {
	var imapErr *imap.Error
	return errors.As(err, &imapErr) && imapErr.Code == imap.ResponseCodeBadCharset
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
