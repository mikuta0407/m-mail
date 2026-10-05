package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// notifyPrefMu serialises enabling notifications with the IDLE limit
// check (see NotificationUpdate).
var notifyPrefMu sync.Mutex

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

	mailbox, err := h.db.GetMailboxByID(r.Context(), mailboxID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if req.NotifyEnabled && !oldPref.NotifyEnabled {
		// Every notify-enabled mailbox needs its own IDLE connection:
		// refuse what could never be watched instead of storing a setting
		// that silently does nothing.
		if !mailbox.Selectable() {
			writeError(w, http.StatusBadRequest, "this mailbox cannot be opened, so it cannot be watched for new mail", "MAILBOX_NOT_SELECTABLE")
			return
		}
		// The count and the write are serialised, so two concurrent
		// requests cannot both take the last connection.
		notifyPrefMu.Lock()
		defer notifyPrefMu.Unlock()
		n, err := h.db.CountNotifyMailboxes(r.Context(), mailbox.AccountID, mailboxID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		if n >= imappkg.MaxIDLEConnections {
			writeError(w, http.StatusConflict,
				fmt.Sprintf("notifications can be enabled for at most %d mailboxes per account", imappkg.MaxIDLEConnections),
				"IDLE_LIMIT_REACHED")
			return
		}
	}

	if err := h.db.UpsertNotificationPref(r.Context(), userID, mailboxID, req.NotifyEnabled, req.DesktopEnabled); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	// Update IDLE connections if notify_enabled changed. Both directions
	// run synchronously (starting a loop needs no network round trip), and
	// the manager applies the stored settings, so quick on/off toggles
	// always end with the loops matching the last stored value.
	if oldPref.NotifyEnabled != req.NotifyEnabled {
		if req.NotifyEnabled {
			if err := h.manager.AddIDLEMailbox(r.Context(), mailbox.AccountID, mailboxID); err != nil {
				slog.Warn("settings: start IDLE failed", "mailbox", mailboxID, "error", err)
			}
		} else {
			h.manager.RemoveIDLEMailbox(mailbox.AccountID, mailboxID)
		}
	}

	pref, err := h.db.GetNotificationPref(r.Context(), userID, mailboxID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, pref)
}
