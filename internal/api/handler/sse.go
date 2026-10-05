package handler

import (
	"context"
	"net/http"

	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// SSEEventsHandler returns a handler for GET /api/events. The session is
// re-validated periodically, so a stream opened with a session that is
// later revoked (logout from another device) does not keep receiving mail
// notifications.
func SSEEventsHandler(sessions *auth.SessionStore, database *db.DB, broker *notify.Broker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, generation, err := sessions.GetSession(r)
		if err != nil || userID == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized", "UNAUTHORIZED")
			return
		}
		broker.ServeHTTP(userID, w, r, func(ctx context.Context) bool {
			current, err := database.GetSessionGeneration(ctx, userID)
			return err == nil && current == generation
		})
	}
}
