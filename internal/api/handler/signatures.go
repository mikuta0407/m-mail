package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type SignatureHandler struct {
	db       *db.DB
	sessions *auth.SessionStore
}

func NewSignatureHandler(database *db.DB, sessions *auth.SessionStore) *SignatureHandler {
	return &SignatureHandler{db: database, sessions: sessions}
}

// GET /api/signatures
func (h *SignatureHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	sigs, err := h.db.ListSignatures(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, sigs)
}

// POST /api/signatures
func (h *SignatureHandler) Create(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	var req struct {
		Name      string `json:"name"`
		Body      string `json:"body"`
		IsDefault bool   `json:"is_default"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name required", "BAD_REQUEST")
		return
	}
	sig, err := h.db.CreateSignature(r.Context(), userID, req.Name, req.Body, req.IsDefault)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusCreated, sig)
}

// PUT /api/signatures/:sigID
func (h *SignatureHandler) Update(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	sigID := chi.URLParam(r, "sigID")
	var req struct {
		Name      string `json:"name"`
		Body      string `json:"body"`
		IsDefault bool   `json:"is_default"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name required", "BAD_REQUEST")
		return
	}
	sig, err := h.db.UpdateSignature(r.Context(), userID, sigID, req.Name, req.Body, req.IsDefault)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "signature not found", "NOT_FOUND")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, sig)
}

// DELETE /api/signatures/:sigID
func (h *SignatureHandler) Delete(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	sigID := chi.URLParam(r, "sigID")
	if err := h.db.DeleteSignature(r.Context(), userID, sigID); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "signature not found", "NOT_FOUND")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
