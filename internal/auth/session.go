package auth

import (
	"net/http"
	"time"

	"github.com/gorilla/sessions"
)

const (
	sessionName          = "m-mail-session"
	sessionUserIDKey     = "user_id"
	sessionGenerationKey = "gen"
	sessionRenewedKey    = "renewed"
	sessionMaxAge        = 86400 * 7 // 7 days
	// sessionRenewAfter is how old a cookie gets before an authenticated
	// request re-issues it: the 7 days count from the last use, not login.
	sessionRenewAfter = 24 * time.Hour
)

// SessionMaxAge is the session cookie lifetime in seconds, counted from the
// last renewal.
const SessionMaxAge = sessionMaxAge

type SessionStore struct {
	store *sessions.CookieStore
}

func NewSessionStore(authKey, encKey []byte, secure bool) *SessionStore {
	var store *sessions.CookieStore
	if len(encKey) > 0 {
		store = sessions.NewCookieStore(authKey, encKey)
	} else {
		store = sessions.NewCookieStore(authKey)
	}
	store.Options = &sessions.Options{
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
	// Sets both the cookie Max-Age and the securecookie timestamp check, so a
	// captured cookie value stops validating server-side after the same time.
	store.MaxAge(sessionMaxAge)
	return &SessionStore{store: store}
}

func (s *SessionStore) GetUserID(r *http.Request) (string, error) {
	userID, _, err := s.GetSession(r)
	return userID, err
}

// GetSession returns the user ID and session generation stored in the
// cookie. Sessions issued before generations existed report generation 0.
func (s *SessionStore) GetSession(r *http.Request) (userID string, generation int64, err error) {
	session, err := s.store.Get(r, sessionName)
	if err != nil {
		return "", 0, err
	}
	userID, _ = session.Values[sessionUserIDKey].(string)
	generation, _ = session.Values[sessionGenerationKey].(int64)
	return userID, generation, nil
}

// SetUserID stores the user ID and the user's current session generation
// (users.session_generation) in the session cookie.
func (s *SessionStore) SetUserID(w http.ResponseWriter, r *http.Request, userID string, generation int64) error {
	// A cookie that can't be decoded (e.g. signed with a rotated key) yields
	// an error together with a fresh session; overwrite it rather than
	// failing, or users with a stale cookie could never log in again.
	session, _ := s.store.Get(r, sessionName)
	session.Values[sessionUserIDKey] = userID
	session.Values[sessionGenerationKey] = generation
	session.Values[sessionRenewedKey] = time.Now().Unix()
	return session.Save(r, w)
}

// Renew re-issues a valid session cookie once it is older than
// sessionRenewAfter, so active users are not logged out every 7 days.
// Call it only for requests already authenticated with this session.
func (s *SessionStore) Renew(w http.ResponseWriter, r *http.Request) error {
	session, err := s.store.Get(r, sessionName)
	if err != nil {
		return err
	}
	renewed, _ := session.Values[sessionRenewedKey].(int64)
	if time.Since(time.Unix(renewed, 0)) < sessionRenewAfter {
		return nil
	}
	session.Values[sessionRenewedKey] = time.Now().Unix()
	return session.Save(r, w)
}

func (s *SessionStore) Clear(w http.ResponseWriter, r *http.Request) error {
	session, _ := s.store.Get(r, sessionName) // see SetUserID
	session.Options.MaxAge = -1
	return session.Save(r, w)
}
