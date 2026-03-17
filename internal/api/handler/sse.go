package handler

import (
	"net/http"

	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/notify"
)

// SSEEventsHandler returns a handler for GET /api/events.
func SSEEventsHandler(sessions *auth.SessionStore, broker *notify.Broker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, _ := sessions.GetUserID(r)
		if userID == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized", "UNAUTHORIZED")
			return
		}
		broker.ServeHTTP(userID, w, r)
	}
}
