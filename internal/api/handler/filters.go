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
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type FilterHandler struct {
	db       *db.DB
	sessions *auth.SessionStore
	manager  *imappkg.AccountManager
}

func NewFilterHandler(database *db.DB, sessions *auth.SessionStore, manager *imappkg.AccountManager) *FilterHandler {
	return &FilterHandler{db: database, sessions: sessions, manager: manager}
}

// GET /api/filters
func (h *FilterHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	filters, err := h.db.ListFilters(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, filters)
}

// POST /api/filters
func (h *FilterHandler) Create(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	var req db.FilterParams
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if !h.validateFilterParams(w, r, userID, &req) {
		return
	}
	filter, err := h.db.CreateFilter(r.Context(), userID, req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.baselineSourceMailboxes(filter)
	writeJSON(w, http.StatusCreated, filter)
}

// PUT /api/filters/:filterID
func (h *FilterHandler) Update(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	filterID := chi.URLParam(r, "filterID")
	var req db.FilterParams
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if !h.validateFilterParams(w, r, userID, &req) {
		return
	}
	filter, err := h.db.UpdateFilter(r.Context(), userID, filterID, req)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "filter not found", "NOT_FOUND")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.baselineSourceMailboxes(filter)
	writeJSON(w, http.StatusOK, filter)
}

// DELETE /api/filters/:filterID
func (h *FilterHandler) Delete(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	filterID := chi.URLParam(r, "filterID")
	if err := h.db.DeleteFilter(r.Context(), userID, filterID); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "filter not found", "NOT_FOUND")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *FilterHandler) validateFilterParams(w http.ResponseWriter, r *http.Request, userID string, req *db.FilterParams) bool {
	req.Normalize()
	if err := req.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return false
	}
	if _, err := h.db.GetAccount(r.Context(), userID, req.AccountID); err != nil {
		writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
		return false
	}
	if !h.mailboxBelongsToAccount(r.Context(), req.TargetMailboxID, req.AccountID) {
		writeError(w, http.StatusBadRequest, "target mailbox not found", "BAD_REQUEST")
		return false
	}
	for _, condition := range req.Conditions {
		if condition.Field == "mailbox" && !h.mailboxBelongsToAccount(r.Context(), condition.Value, req.AccountID) {
			writeError(w, http.StatusBadRequest, "condition mailbox not found", "BAD_REQUEST")
			return false
		}
	}
	return true
}

func (h *FilterHandler) mailboxBelongsToAccount(ctx context.Context, mailboxID, accountID string) bool {
	mailbox, err := h.db.GetMailboxByID(ctx, mailboxID)
	return err == nil && mailbox.AccountID == accountID
}

func (h *FilterHandler) baselineSourceMailboxes(filter db.MailFilter) {
	client := h.manager.GetOpClient(filter.AccountID)
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		seen := map[string]bool{}
		for _, condition := range filter.Conditions {
			if condition.Field != "mailbox" || condition.Value == "" || seen[condition.Value] {
				continue
			}
			seen[condition.Value] = true
			mailbox, err := h.db.GetMailboxByID(ctx, condition.Value)
			if err != nil || mailbox.LastUID != 0 {
				continue
			}
			status, err := imappkg.SelectMailbox(ctx, client, mailbox.Name)
			if err != nil || status == nil || status.UIDNext == 0 {
				continue
			}
			_ = h.db.UpdateLastUIDIfZero(ctx, mailbox.ID, int64(status.UIDNext)-1)
		}
	}()
}
