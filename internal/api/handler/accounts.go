package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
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

	// Start IMAP sync for the new account in the background
	go func() {
		full, err := h.db.GetAccountWithSecret(context.Background(), account.ID)
		if err != nil {
			return
		}
		if err := h.manager.AddAccount(context.Background(), full, userID); err != nil {
			_ = err // logged by manager
		}
	}()

	writeJSON(w, http.StatusCreated, account)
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
	w.WriteHeader(http.StatusNoContent)
}
