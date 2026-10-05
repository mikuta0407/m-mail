package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type SettingsHandler struct {
	db       *db.DB
	sessions *auth.SessionStore
	manager  *imappkg.AccountManager
}

func NewSettingsHandler(database *db.DB, sessions *auth.SessionStore, manager *imappkg.AccountManager) *SettingsHandler {
	return &SettingsHandler{db: database, sessions: sessions, manager: manager}
}

// GET /api/settings/notifications
func (h *SettingsHandler) NotificationList(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)

	prefs, err := h.db.GetNotificationPrefs(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, prefs)
}

// PUT /api/settings/notifications/:mailboxID
func (h *SettingsHandler) NotificationUpdate(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	var req struct {
		NotifyEnabled  bool `json:"notify_enabled"`
		DesktopEnabled bool `json:"desktop_enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}

	// Get old pref to detect changes. This also verifies that the mailbox
	// belongs to the user (mailbox -> account -> user) before anything is
	// written or any IDLE connection is touched.
	oldPref, err := h.db.GetNotificationPref(r.Context(), userID, mailboxID)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "mailbox not found", "NOT_FOUND")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	if err := h.db.UpsertNotificationPref(r.Context(), userID, mailboxID, req.NotifyEnabled, req.DesktopEnabled); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	// Update IDLE connections if notify_enabled changed. Both directions
	// run synchronously (starting a loop needs no network round trip), and
	// AddIDLEMailbox re-checks the stored setting under the manager lock,
	// so quick on/off toggles always end with the loop matching the last
	// stored value.
	if oldPref.NotifyEnabled != req.NotifyEnabled {
		mailbox, err := h.db.GetMailboxByID(r.Context(), mailboxID)
		if err == nil {
			if req.NotifyEnabled {
				if err := h.manager.AddIDLEMailbox(r.Context(), mailbox.AccountID, mailboxID); err != nil {
					slog.Warn("settings: start IDLE failed", "mailbox", mailboxID, "error", err)
				}
			} else {
				h.manager.RemoveIDLEMailbox(mailbox.AccountID, mailboxID)
			}
		}
	}

	pref, err := h.db.GetNotificationPref(r.Context(), userID, mailboxID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, pref)
}
