package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	smtppkg "github.com/mikuta0407/m-mail/internal/smtp"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type AccountHandler struct {
	db       *db.DB
	sessions *auth.SessionStore
	crypto   *auth.Crypto
	manager  *imappkg.AccountManager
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
	imapPort := portStr(req.IMAPPort)
	if err := imappkg.TestConnection(
		req.IMAPHost, imapPort, req.IMAPTLS,
		req.Username, req.Password,
	); err != nil {
		writeError(w, http.StatusBadRequest,
			"IMAP connection failed: "+err.Error(), "IMAP_CONNECTION_FAILED")
		return
	}
	if err := smtppkg.TestConnection(
		req.SMTPHost, req.SMTPPort, req.SMTPTLS,
		req.Username, req.Password,
	); err != nil {
		writeError(w, http.StatusBadRequest,
			"SMTP connection failed: "+err.Error(), "SMTP_CONNECTION_FAILED")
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

	// Start IMAP sync for the new account in the background.
	// Use a 2-minute timeout so the goroutine does not run indefinitely.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		full, err := h.db.GetAccountWithSecret(ctx, account.ID)
		if err != nil {
			return
		}
		if err := h.manager.AddAccount(ctx, full, userID); err != nil {
			_ = err // logged by manager
		}
	}()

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
	if _, err := h.db.GetAccount(r.Context(), userID, accountID); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	password := req.Password
	if password == "" {
		full, err := h.db.GetAccountWithSecret(r.Context(), accountID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		decrypted, err := h.crypto.Decrypt(full.EncryptedSecret)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		password = string(decrypted)
	}

	// Always test the edited connection settings before saving.
	if err := imappkg.TestConnection(
		req.IMAPHost, portStr(req.IMAPPort), req.IMAPTLS,
		req.Username, password,
	); err != nil {
		writeError(w, http.StatusBadRequest, "IMAP connection failed: "+err.Error(), "IMAP_CONNECTION_FAILED")
		return
	}
	if err := smtppkg.TestConnection(
		req.SMTPHost, req.SMTPPort, req.SMTPTLS,
		req.Username, password,
	); err != nil {
		writeError(w, http.StatusBadRequest, "SMTP connection failed: "+err.Error(), "SMTP_CONNECTION_FAILED")
		return
	}

	// If password provided, re-encrypt it after validation.
	if req.Password != "" {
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

	// Restart IMAP sync for updated account
	go func() {
		full, err := h.db.GetAccountWithSecret(context.Background(), account.ID)
		if err != nil {
			return
		}
		// AddAccount replaces (and stops) any running instance.
		if err := h.manager.AddAccount(context.Background(), full, userID); err != nil {
			_ = err
		}
	}()

	writeJSON(w, http.StatusOK, account)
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
		writeError(w, http.StatusBadRequest, "connection failed: "+err.Error(), "CONNECTION_FAILED")
		return
	}
	if err := smtppkg.TestConnection(
		req.SMTPHost, req.SMTPPort, req.SMTPTLS,
		req.Username, req.Password,
	); err != nil {
		writeError(w, http.StatusBadRequest, "connection failed: "+err.Error(), "CONNECTION_FAILED")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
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
	if h.manager != nil {
		h.manager.StopAccount(accountID)
	}
	w.WriteHeader(http.StatusNoContent)
}
