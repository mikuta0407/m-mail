package auth

import (
	"net/http"

	"github.com/gorilla/sessions"
)

const (
	sessionName       = "m-mail-session"
	sessionUserIDKey  = "user_id"
	sessionMaxAge     = 86400 * 7 // 7 days
)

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
		MaxAge:   sessionMaxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
	return &SessionStore{store: store}
}

func (s *SessionStore) GetUserID(r *http.Request) (string, error) {
	session, err := s.store.Get(r, sessionName)
	if err != nil {
		return "", err
	}
	userID, _ := session.Values[sessionUserIDKey].(string)
	return userID, nil
}

func (s *SessionStore) SetUserID(w http.ResponseWriter, r *http.Request, userID string) error {
	// A cookie that can't be decoded (e.g. signed with a rotated key) yields
	// an error together with a fresh session; overwrite it rather than
	// failing, or users with a stale cookie could never log in again.
	session, _ := s.store.Get(r, sessionName)
	session.Values[sessionUserIDKey] = userID
	return session.Save(r, w)
}

func (s *SessionStore) Clear(w http.ResponseWriter, r *http.Request) error {
	session, _ := s.store.Get(r, sessionName) // see SetUserID
	session.Options.MaxAge = -1
	return session.Save(r, w)
}
