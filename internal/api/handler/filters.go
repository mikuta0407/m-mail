package handler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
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
	// running holds the IDs of filters being run by Run.
	running sync.Map
}

func NewFilterHandler(database *db.DB, sessions *auth.SessionStore, manager *imappkg.AccountManager) *FilterHandler {
	return &FilterHandler{db: database, sessions: sessions, manager: manager}
}

// filterRunTimeout bounds one Run request.
const filterRunTimeout = 5 * time.Minute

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
	if !h.validateFilterParams(w, r, userID, "", &req) {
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
	if !h.validateFilterParams(w, r, userID, filterID, &req) {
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

// POST /api/filters/:filterID/run
// Applies the filter (even a disabled one) to the messages already in its
// source mailboxes. 200 {"scanned","matched","moved"}; a failed move ends
// the run with 502 IMAP_ERROR whose body also carries the counts so far.
func (h *FilterHandler) Run(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	filterID := chi.URLParam(r, "filterID")
	filter, err := h.db.GetFilter(r.Context(), userID, filterID)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "filter not found", "NOT_FOUND")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	client := h.manager.GetOpClient(filter.AccountID)
	if client == nil {
		writeError(w, http.StatusServiceUnavailable, "account not connected", "ACCOUNT_NOT_CONNECTED")
		return
	}
	if _, busy := h.running.LoadOrStore(filter.ID, struct{}{}); busy {
		writeError(w, http.StatusConflict, "the filter is already running", "FILTER_RUNNING")
		return
	}
	defer h.running.Delete(filter.ID)

	ctx, cancel := context.WithTimeout(r.Context(), filterRunTimeout)
	defer cancel()
	result, err := imappkg.RunFilter(ctx, client, h.db, h.manager.Broker(), userID, filter)
	if errors.Is(err, imappkg.ErrFilterTargetMissing) {
		writeError(w, http.StatusBadRequest, "target mailbox not found", "BAD_REQUEST")
		return
	}
	if err != nil {
		slog.Warn("filter run failed", "filter", filter.ID, "moved", result.Moved, "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": fmt.Sprintf("the mail server could not complete the run; %d of %d matching messages were moved",
				result.Moved, result.Matched),
			"code":    "IMAP_ERROR",
			"scanned": result.Scanned,
			"matched": result.Matched,
			"moved":   result.Moved,
		})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// validateFilterParams checks req for a create (filterID "") or an update
// of filterID and writes the error response if it is invalid.
func (h *FilterHandler) validateFilterParams(w http.ResponseWriter, r *http.Request, userID, filterID string, req *db.FilterParams) bool {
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
	if req.Enabled {
		cycle, err := h.filterCycle(r.Context(), filterID, req)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return false
		}
		if cycle != "" {
			writeError(w, http.StatusBadRequest,
				"enabled filters would move messages around in a loop ("+cycle+"); change the target or disable one of them",
				"BAD_REQUEST")
			return false
		}
	}
	return true
}

// filterCycle returns the mailbox names along a cycle that the account's
// enabled filters would form with req saved as filterID ("" = new), or "".
func (h *FilterHandler) filterCycle(ctx context.Context, filterID string, req *db.FilterParams) (string, error) {
	existing, err := h.db.ListEnabledFiltersForAccount(ctx, req.AccountID)
	if err != nil {
		return "", err
	}
	filters := slices.DeleteFunc(existing, func(f db.MailFilter) bool { return f.ID == filterID })
	filters = append(filters, db.MailFilter{
		ID:              filterID,
		Enabled:         true,
		TargetMailboxID: req.TargetMailboxID,
		Conditions:      req.Conditions,
	})
	cycle := db.FindFilterCycle(filters)
	if cycle == nil {
		return "", nil
	}
	mailboxes, err := h.db.ListMailboxes(ctx, req.AccountID)
	if err != nil {
		return "", err
	}
	names := make(map[string]string, len(mailboxes))
	for _, mb := range mailboxes {
		names[mb.ID] = mb.Name
	}
	parts := make([]string, len(cycle))
	for i, id := range cycle {
		parts[i] = cmp.Or(names[id], id)
	}
	return strings.Join(parts, " → "), nil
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
			if err != nil || mailbox.LastUIDSet {
				continue
			}
			// Filter from now on: mail delivered from here is filtered
			// (also the first one into an empty mailbox), older mail is
			// left alone unless the user runs the filter explicitly.
			uidValidity, lastUID, err := imappkg.MailboxEnd(ctx, client, mailbox.Name)
			if err != nil {
				continue
			}
			_ = h.db.InitializeLastUID(ctx, mailbox.ID, int64(uidValidity), int64(lastUID))
		}
	}()
}
