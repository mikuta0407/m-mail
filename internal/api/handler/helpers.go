package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	imappkg "github.com/mikuta0407/m-mail/internal/imap"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, message, code string) {
	writeJSON(w, status, map[string]string{"error": message, "code": code})
}

func stub501(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotImplemented, "not implemented", "NOT_IMPLEMENTED")
}

func portStr(port int) string {
	return strconv.Itoa(port)
}

// parseUID parses the {uid} URL parameter. UID 0 is rejected: IMAP UIDs
// start at 1, and go-imap would send 0 as "*" (the last message).
func parseUID(w http.ResponseWriter, r *http.Request) (uint32, bool) {
	uid, err := strconv.ParseUint(chi.URLParam(r, "uid"), 10, 32)
	if err != nil || uid == 0 {
		writeError(w, http.StatusBadRequest, "invalid uid", "BAD_REQUEST")
		return 0, false
	}
	return uint32(uid), true
}

// parseUIDValidity parses the optional uid_validity query parameter: the
// UIDVALIDITY the client's UID belongs to (0 = not checked).
func parseUIDValidity(w http.ResponseWriter, r *http.Request) (uint32, bool) {
	raw := r.URL.Query().Get("uid_validity")
	if raw == "" {
		return 0, true
	}
	v, err := strconv.ParseUint(raw, 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid uid_validity", "BAD_REQUEST")
		return 0, false
	}
	return uint32(v), true
}

// writeIMAPError maps an error of an IMAP operation to a response. Details
// of unexpected errors (server replies, addresses) are only logged.
func writeIMAPError(w http.ResponseWriter, op string, err error) {
	switch {
	case errors.Is(err, imappkg.ErrUIDValidityChanged):
		writeError(w, http.StatusConflict, "the mailbox changed on the server; reload it", "UIDVALIDITY_CHANGED")
	case errors.Is(err, imappkg.ErrMessageNotFound):
		writeError(w, http.StatusNotFound, "message not found", "NOT_FOUND")
	case errors.Is(err, imappkg.ErrMessageTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("the message is larger than %d MB and cannot be opened here", imappkg.MaxMessageSize>>20), "MESSAGE_TOO_LARGE")
	case errors.Is(err, imappkg.ErrNoSafeExpunge):
		writeError(w, http.StatusConflict,
			"the mail server cannot remove a single message (no UIDPLUS support)", "NO_SAFE_EXPUNGE")
	case errors.Is(err, context.Canceled):
		// The client went away; nobody reads the response.
		writeError(w, http.StatusServiceUnavailable, "request cancelled", "CANCELLED")
	default:
		slog.Warn("imap operation failed", "op", op, "error", err)
		writeError(w, http.StatusBadGateway, "the mail server could not complete the request", "IMAP_ERROR")
	}
}

// writeMailboxError is writeIMAPError for an operation on a mailbox of
// accountID. A mailbox the server says does not exist (deleted or renamed
// by another client) makes the account's mailbox list resync, so clients
// stop offering it, and is reported as 404 MAILBOX_NOT_FOUND.
func writeMailboxError(w http.ResponseWriter, manager *imappkg.AccountManager, accountID, op string, err error) {
	if imappkg.IsMailboxGone(err) {
		if manager != nil {
			manager.RequestResync(accountID)
		}
		writeError(w, http.StatusNotFound, "the mailbox no longer exists on the server", "MAILBOX_NOT_FOUND")
		return
	}
	writeIMAPError(w, op, err)
}

// maxFlagsPerRequest bounds the flags of one flags update.
const maxFlagsPerRequest = 16

// validFlag reports whether s is a flag clients may set or clear: one of the
// settable system flags or a keyword that is a valid IMAP atom. Anything
// else would make the IMAP encoder fail, closing the shared connection.
func validFlag(s string) bool {
	if strings.HasPrefix(s, `\`) {
		switch strings.ToLower(s) {
		case `\seen`, `\answered`, `\flagged`, `\deleted`, `\draft`:
			return true
		}
		return false
	}
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r >= 0x7f || strings.ContainsRune(`(){%*"\]`, r) {
			return false
		}
	}
	return true
}
