package handler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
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
	filter, err := h.createFilter(r.Context(), userID, req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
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
	old, err := h.db.GetFilter(r.Context(), userID, filterID)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "filter not found", "NOT_FOUND")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if req.Enabled {
		// Sources this filter starts to apply to: all of them when it is
		// (re-)enabled, else those added.
		var activeBefore map[string]bool
		if old.Enabled && old.AccountID == req.AccountID {
			activeBefore = filterSources(old.Conditions)
		}
		newSources := map[string]bool{}
		for id := range filterSources(req.Conditions) {
			if !activeBefore[id] {
				newSources[id] = true
			}
		}
		if err := h.resetStaleSourcePositions(r.Context(), filterID, req.AccountID, newSources); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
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
	h.manager.RefreshFilterSources(userID)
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
	h.manager.RefreshFilterSources(userID)
	w.WriteHeader(http.StatusNoContent)
}

// PUT /api/filters/order
// Body {"ids": [...]}: all of the user's filter IDs in the order they are
// to be evaluated (the first matching filter moves a message). 409
// FILTER_ORDER_MISMATCH if they are not exactly the user's filters.
func (h *FilterHandler) Reorder(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if err := h.db.ReorderFilters(r.Context(), userID, req.IDs); errors.Is(err, db.ErrFilterOrderMismatch) {
		writeError(w, http.StatusConflict, "the filters changed meanwhile; reload them", "FILTER_ORDER_MISMATCH")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	filters, err := h.db.ListFilters(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, filters)
}

// POST /api/filters/:filterID/run
// Applies the filter (even a disabled one) to the messages already in its
// source mailboxes. The run happens in the background: 202 {"started":
// true} once it started; its result arrives as a filter.run_done event
// (scanned / matched / moved, and error if it stopped early). A run that
// was interrupted continues where it stopped when started again.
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
	if client := h.manager.GetOpClient(filter.AccountID); client == nil {
		writeError(w, http.StatusServiceUnavailable, "account not connected", "ACCOUNT_NOT_CONNECTED")
		return
	}
	target, err := h.db.GetMailboxByID(r.Context(), filter.TargetMailboxID)
	if filter.TargetMailboxID == "" || err != nil || target.AccountID != filter.AccountID {
		writeError(w, http.StatusBadRequest, "target mailbox not found", "BAD_REQUEST")
		return
	}
	if !target.Selectable() {
		writeError(w, http.StatusBadRequest, "target mailbox cannot receive mail", "BAD_REQUEST")
		return
	}
	if _, busy := h.running.LoadOrStore(filter.ID, struct{}{}); busy {
		writeError(w, http.StatusConflict, "the filter is already running", "FILTER_RUNNING")
		return
	}
	if err := h.manager.StartFilterRun(userID, filter, func() { h.running.Delete(filter.ID) }); err != nil {
		writeError(w, http.StatusServiceUnavailable, "account not connected", "ACCOUNT_NOT_CONNECTED")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}

// POST /api/filters/run-all
// Runs all enabled filters of the user one after another, from the top of
// the list (as Run does for one; a filter whose account is not connected
// fails). 202 {"started": true, "filters": n}; each result arrives as a
// filter.run_done event with run_all set, the totals as a
// filter.run_all_done event. 409 FILTER_RUNNING if one of them is running.
func (h *FilterHandler) RunAll(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	all, err := h.db.ListFilters(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	filters := slices.DeleteFunc(all, func(f db.MailFilter) bool { return !f.Enabled || f.TargetMailboxID == "" })
	if len(filters) == 0 {
		writeError(w, http.StatusBadRequest, "there are no enabled filters", "NO_ENABLED_FILTERS")
		return
	}
	for i, f := range filters {
		if _, busy := h.running.LoadOrStore(f.ID, struct{}{}); busy {
			for _, started := range filters[:i] {
				h.running.Delete(started.ID)
			}
			writeError(w, http.StatusConflict, "filter "+f.Name+" is already running", "FILTER_RUNNING")
			return
		}
	}
	if err := h.manager.StartFilterRunAll(userID, filters, func(id string) { h.running.Delete(id) }); err != nil {
		writeError(w, http.StatusServiceUnavailable, "the server is shutting down", "UNAVAILABLE")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "filters": len(filters)})
}

// validateFilterParams checks req for a create (filterID "") or an update
// of filterID and writes the error response if it is invalid.
func (h *FilterHandler) validateFilterParams(w http.ResponseWriter, r *http.Request, userID, filterID string, req *db.FilterParams) bool {
	if err := h.checkFilterParams(r.Context(), userID, filterID, req, true); err != nil {
		writeError(w, err.status, err.message, err.code)
		return false
	}
	return true
}

// filterParamsError is why checkFilterParams rejected a filter.
type filterParamsError struct {
	status  int
	message string
	code    string
}

// checkFilterParams normalizes req and checks it for a create (filterID
// "") or an update of filterID. checkCycle also checks that it forms no
// cycle with the account's other enabled filters.
func (h *FilterHandler) checkFilterParams(ctx context.Context, userID, filterID string, req *db.FilterParams, checkCycle bool) *filterParamsError {
	invalid := func(message, code string) *filterParamsError {
		return &filterParamsError{status: http.StatusBadRequest, message: message, code: code}
	}
	req.Normalize()
	if err := req.Validate(); err != nil {
		return invalid(err.Error(), "BAD_REQUEST")
	}
	if _, err := h.db.GetAccount(ctx, userID, req.AccountID); err != nil {
		return &filterParamsError{status: http.StatusNotFound, message: "account not found", code: "NOT_FOUND"}
	}
	target, err := h.db.GetMailboxByID(ctx, req.TargetMailboxID)
	if err != nil || target.AccountID != req.AccountID {
		return invalid("target mailbox not found", "BAD_REQUEST")
	}
	if !target.Selectable() {
		return invalid("target mailbox cannot receive mail (\\Noselect)", "BAD_REQUEST")
	}
	onlyTarget := true
	for _, condition := range req.Conditions {
		if condition.Field != "mailbox" {
			continue
		}
		source, err := h.db.GetMailboxByID(ctx, condition.Value)
		if err != nil || source.AccountID != req.AccountID {
			return invalid("condition mailbox not found", "BAD_REQUEST")
		}
		if !source.Selectable() {
			// It holds no mail: the filter would never apply.
			return invalid("source mailbox "+source.Name+" cannot hold mail (\\Noselect)", "MAILBOX_NOT_SELECTABLE")
		}
		if source.ID != target.ID {
			onlyTarget = false
		}
	}
	if onlyTarget {
		// Messages are never moved to the mailbox they are in.
		return invalid("the filter would move messages to the mailbox they are already in; choose a different target or source mailbox",
			"SAME_MAILBOX")
	}
	if req.Enabled && checkCycle {
		cycle, err := h.filterCycle(ctx, filterID, req)
		if err != nil {
			return &filterParamsError{status: http.StatusInternalServerError, message: "internal error", code: "INTERNAL_ERROR"}
		}
		if cycle != "" {
			return invalid("enabled filters would move messages around in a loop ("+cycle+"); change the target or disable one of them",
				"BAD_REQUEST")
		}
	}
	return nil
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

// filterSources returns the source mailbox IDs of conditions.
func filterSources(conditions []db.FilterCondition) map[string]bool {
	ids := map[string]bool{}
	for _, c := range conditions {
		if c.Field == "mailbox" && c.Value != "" {
			ids[c.Value] = true
		}
	}
	return ids
}

// resetStaleSourcePositions forgets the filter pass position of the given
// source mailboxes of a filter (filterID, "" = new) about to be saved
// enabled, so automatic filtering starts at their current end. A position
// only advances while some enabled filter covers the mailbox: without the
// reset, a filter enabled (or a source added) later would be applied to
// everything delivered meanwhile. Mailboxes another enabled filter covers
// already, or whose IDLE loop is watching them, have an up-to-date position
// and keep it. It must run before the filter is saved, so no filter pass
// sees the filter together with the stale position.
func (h *FilterHandler) resetStaleSourcePositions(ctx context.Context, filterID, accountID string, sources map[string]bool) error {
	if len(sources) == 0 {
		return nil
	}
	enabled, err := h.db.ListEnabledFiltersForAccount(ctx, accountID)
	if err != nil {
		return err
	}
	covered := map[string]bool{}
	for _, f := range enabled {
		if f.ID == filterID {
			continue
		}
		for id := range filterSources(f.Conditions) {
			covered[id] = true
		}
	}
	for id := range sources {
		if covered[id] || h.manager.IsIDLEWatching(accountID, id) {
			continue
		}
		if err := h.db.ClearLastUID(ctx, id); err != nil {
			return err
		}
	}
	return nil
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
