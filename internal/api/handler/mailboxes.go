package handler

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type MailboxHandler struct {
	db       *db.DB
	sessions *auth.SessionStore
	manager  *imappkg.AccountManager
}

func NewMailboxHandler(database *db.DB, sessions *auth.SessionStore, manager *imappkg.AccountManager) *MailboxHandler {
	return &MailboxHandler{db: database, sessions: sessions, manager: manager}
}

// GET /api/accounts/:accountID/mailboxes
func (h *MailboxHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	accountID := chi.URLParam(r, "accountID")

	// Verify the user owns this account
	if _, err := h.db.GetAccount(r.Context(), userID, accountID); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	mailboxes, err := h.db.ListMailboxes(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	roles := imappkg.MailboxRoles(mailboxes)
	resp := make([]mailboxResponse, len(mailboxes))
	for i, mb := range mailboxes {
		resp[i] = mailboxResponse{Mailbox: mb, Role: roles[mb.ID]}
	}
	writeJSON(w, http.StatusOK, resp)
}

// mailboxResponse is a mailbox as listed to clients.
type mailboxResponse struct {
	db.Mailbox
	// Role is "inbox", "drafts", "sent", "trash", "junk", "archive" or "",
	// resolved exactly as the server picks e.g. the Drafts mailbox
	// (imap.MailboxRoles); at most one mailbox per account has each role.
	Role string `json:"role"`
}

// POST /api/accounts/:accountID/mailboxes/refresh-unread
// Fetches UNSEEN count for every mailbox via IMAP STATUS and persists to DB.
// Called on app startup so the sidebar shows correct badge counts immediately.
func (h *MailboxHandler) RefreshUnread(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	accountID := chi.URLParam(r, "accountID")

	if _, err := h.db.GetAccount(r.Context(), userID, accountID); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	client := h.manager.GetOpClient(accountID)
	if client == nil {
		writeError(w, http.StatusServiceUnavailable, "account not connected", "ACCOUNT_NOT_CONNECTED")
		return
	}

	mailboxes, err := h.db.ListMailboxes(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	resync := false
	for _, mb := range mailboxes {
		if !imappkg.Selectable(mb) {
			continue // no messages to count (STATUS would fail)
		}
		count, err := imappkg.FetchUnseenCount(r.Context(), client, mb.Name)
		if err != nil {
			// A mailbox gone from the server means the cached list is stale.
			resync = resync || imappkg.IsMailboxGone(err)
			continue // skip unreachable folders; don't abort
		}
		_ = h.db.UpdateUnreadCount(r.Context(), mb.ID, count)
	}

	if resync {
		h.manager.RequestResync(accountID)
	}

	w.WriteHeader(http.StatusNoContent)
}
