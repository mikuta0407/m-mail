package handler

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type MailboxHandler struct {
	db       *db.DB
	sessions *auth.SessionStore
}

func NewMailboxHandler(database *db.DB, sessions *auth.SessionStore) *MailboxHandler {
	return &MailboxHandler{db: database, sessions: sessions}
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
	writeJSON(w, http.StatusOK, mailboxes)
}
