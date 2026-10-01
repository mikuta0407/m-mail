package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/netguard"
	smtppkg "github.com/mikuta0407/m-mail/internal/smtp"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type AccountHandler struct {
	db       *db.DB
	sessions *auth.SessionStore
	crypto   *auth.Crypto
	manager  *imappkg.AccountManager

	// lifecycleMu serialises bringing the manager in line with the DB
	// (see syncManager), so a create/update racing a delete can never leave
	// a deleted account running or a stale version of an account running.
	lifecycleMu sync.Mutex
}

func NewAccountHandler(database *db.DB, sessions *auth.SessionStore, crypto *auth.Crypto, manager *imappkg.AccountManager) *AccountHandler {
	return &AccountHandler{db: database, sessions: sessions, crypto: crypto, manager: manager}
}

// GET /api/accounts
func (h *AccountHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	accounts, err := h.db.ListAccounts(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, accounts)
}

// POST /api/accounts
func (h *AccountHandler) Create(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)

	var req db.CreateAccountParams
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if err := req.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}

	// Verify IMAP credentials before saving
	if err := imappkg.TestConnection(
		req.IMAPHost, portStr(req.IMAPPort), req.IMAPTLS,
		req.Username, req.Password,
	); err != nil {
		writeConnectionFailed(w, "IMAP", req.IMAPHost, err, "IMAP_CONNECTION_FAILED")
		return
	}
	if err := smtppkg.TestConnection(
		req.SMTPHost, req.SMTPPort, req.SMTPTLS,
		req.Username, req.Password,
	); err != nil {
		writeConnectionFailed(w, "SMTP", req.SMTPHost, err, "SMTP_CONNECTION_FAILED")
		return
	}

	// Encrypt password before storing
	encrypted, err := h.crypto.Encrypt([]byte(req.Password))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	req.EncryptedSecret = encrypted

	account, err := h.db.CreateAccount(r.Context(), userID, req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	// Start IMAP sync for the new account (non-blocking: the manager
	// connects in the background).
	h.syncManager(account.ID)

	writeJSON(w, http.StatusCreated, account)
}

// PUT /api/accounts/:accountID
func (h *AccountHandler) Update(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	accountID := chi.URLParam(r, "accountID")

	var req db.UpdateAccountParams
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if err := req.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}

	current, err := h.db.GetAccount(r.Context(), userID, accountID)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	// Changing where (or as whom) the stored password is sent requires
	// re-entering it; otherwise the saved credentials could be redirected
	// to an arbitrary server.
	if serverSettingsChanged(current, req) && req.Password == "" {
		writeError(w, http.StatusBadRequest,
			"password is required when changing server, port, TLS or username settings", "PASSWORD_REQUIRED")
		return
	}

	// Test the connection and re-encrypt whenever a password is given.
	// Server settings can only change together with a password (see above),
	// so every edited connection setting is verified before it is saved.
	if req.Password != "" {
		if err := imappkg.TestConnection(
			req.IMAPHost, portStr(req.IMAPPort), req.IMAPTLS,
			req.Username, req.Password,
		); err != nil {
			writeConnectionFailed(w, "IMAP", req.IMAPHost, err, "IMAP_CONNECTION_FAILED")
			return
		}
		if err := smtppkg.TestConnection(
			req.SMTPHost, req.SMTPPort, req.SMTPTLS,
			req.Username, req.Password,
		); err != nil {
			writeConnectionFailed(w, "SMTP", req.SMTPHost, err, "SMTP_CONNECTION_FAILED")
			return
		}
		encrypted, err := h.crypto.Encrypt([]byte(req.Password))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		req.EncryptedSecret = encrypted
	}

	account, err := h.db.UpdateAccount(r.Context(), userID, accountID, req)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	// Restart IMAP sync with the updated settings.
	h.syncManager(account.ID)

	writeJSON(w, http.StatusOK, account)
}

// serverSettingsChanged reports whether the update changes any field that
// determines where the stored password is sent.
func serverSettingsChanged(cur db.Account, req db.UpdateAccountParams) bool {
	return cur.IMAPHost != req.IMAPHost || cur.IMAPPort != req.IMAPPort || cur.IMAPTLS != req.IMAPTLS ||
		cur.SMTPHost != req.SMTPHost || cur.SMTPPort != req.SMTPPort || cur.SMTPTLS != req.SMTPTLS ||
		cur.Username != req.Username
}

// POST /api/accounts/test-connection
func (h *AccountHandler) TestConnection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IMAPHost string `json:"imap_host"`
		IMAPPort int    `json:"imap_port"`
		IMAPTLS  string `json:"imap_tls"`
		SMTPHost string `json:"smtp_host"`
		SMTPPort int    `json:"smtp_port"`
		SMTPTLS  string `json:"smtp_tls"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if err := imappkg.TestConnection(
		req.IMAPHost, portStr(req.IMAPPort), req.IMAPTLS,
		req.Username, req.Password,
	); err != nil {
		writeConnectionFailed(w, "IMAP", req.IMAPHost, err, "CONNECTION_FAILED")
		return
	}
	if err := smtppkg.TestConnection(
		req.SMTPHost, req.SMTPPort, req.SMTPTLS,
		req.Username, req.Password,
	); err != nil {
		writeConnectionFailed(w, "SMTP", req.SMTPHost, err, "CONNECTION_FAILED")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// writeConnectionFailed logs the detailed IMAP/SMTP error and returns a
// generic message: echoing raw dial/TLS errors would turn the endpoint into
// a network scanner (open/closed/filtered ports, banners, internal names).
func writeConnectionFailed(w http.ResponseWriter, proto, host string, err error, code string) {
	slog.Warn("connection test failed", "protocol", proto, "host", host, "error", err)
	if errors.Is(err, netguard.ErrForbiddenAddress) {
		writeError(w, http.StatusBadRequest,
			"the server address resolves to a private or local network; set ALLOW_PRIVATE_MAIL_HOSTS=true to allow it", "PRIVATE_HOST_FORBIDDEN")
		return
	}
	writeError(w, http.StatusBadRequest,
		"could not connect or log in to the "+proto+" server; check host, port, TLS mode and credentials", code)
}

// DELETE /api/accounts/:accountID
func (h *AccountHandler) Delete(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	accountID := chi.URLParam(r, "accountID")

	if err := h.db.DeleteAccount(r.Context(), userID, accountID); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	// Close the IMAP connections and stop IDLE loops of the deleted account.
	h.syncManager(accountID)
	w.WriteHeader(http.StatusNoContent)
}

// syncManager makes the IMAP manager reflect the account's current DB row:
// (re)started with the latest settings if it exists, stopped if it doesn't.
// Re-reading the row under lifecycleMu means concurrent create/update/delete
// requests always converge on the final DB state, whatever order they
// finish in. AddAccount only registers the account (connections are made in
// the background), so holding the lock here is cheap.
func (h *AccountHandler) syncManager(accountID string) {
	if h.manager == nil {
		return
	}
	h.lifecycleMu.Lock()
	defer h.lifecycleMu.Unlock()

	full, err := h.db.GetAccountWithSecret(context.Background(), accountID)
	if errors.Is(err, db.ErrNotFound) {
		h.manager.StopAccount(accountID)
		return
	}
	if err != nil {
		slog.Error("account: load for manager failed", "account", accountID, "error", err)
		return
	}
	// AddAccount replaces (and stops) any running instance.
	if err := h.manager.AddAccount(context.Background(), full, full.UserID); err != nil {
		slog.Warn("account: start failed", "account", accountID, "error", err)
	}
}
