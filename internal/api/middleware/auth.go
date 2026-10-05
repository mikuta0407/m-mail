package middleware

import (
	"net/http"

	"github.com/mikuta0407/m-mail/internal/auth"
)

// SessionGenerationFunc returns the user's current session generation
// (users.session_generation).
type SessionGenerationFunc func(r *http.Request, userID string) (int64, error)

// RequireAuth rejects requests without a valid session with 401. Sessions
// whose generation differs from the user's current one (revoked by logout)
// or whose user no longer exists are rejected as well.
func RequireAuth(sessions *auth.SessionStore, currentGeneration SessionGenerationFunc) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userID, gen, err := sessions.GetSession(r)
			if err != nil || userID == "" {
				unauthorized(w)
				return
			}
			current, err := currentGeneration(r, userID)
			if err != nil || current != gen {
				unauthorized(w)
				return
			}
			// Best effort: the request is valid either way.
			_ = sessions.Renew(w, r)
			next.ServeHTTP(w, r)
		})
	}
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	w.Write([]byte(`{"error":"unauthorized","code":"UNAUTHORIZED"}`))
}

// RequireAdmin rejects requests from non-admin users with 403.
// Must be mounted after RequireAuth.
func RequireAdmin(sessions *auth.SessionStore, isAdmin func(r *http.Request, userID string) (bool, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userID, _ := sessions.GetUserID(r)
			ok, err := isAdmin(r, userID)
			if err != nil || !ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				w.Write([]byte(`{"error":"forbidden","code":"FORBIDDEN"}`))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
