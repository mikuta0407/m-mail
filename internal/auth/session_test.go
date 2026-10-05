package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSessionRenew(t *testing.T) {
	store := NewSessionStore([]byte("0123456789abcdef0123456789abcdef"), nil, false)

	// Log in, then present the cookie on a later request.
	rec := httptest.NewRecorder()
	if err := store.SetUserID(rec, httptest.NewRequest(http.MethodPost, "/", nil), "u1", 3); err != nil {
		t.Fatal(err)
	}
	withCookies := func(rec *httptest.ResponseRecorder) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		for _, c := range rec.Result().Cookies() {
			req.AddCookie(c)
		}
		return req
	}

	// A fresh cookie is not re-issued.
	fresh := httptest.NewRecorder()
	if err := store.Renew(fresh, withCookies(rec)); err != nil {
		t.Fatal(err)
	}
	if len(fresh.Result().Cookies()) != 0 {
		t.Error("fresh session re-issued")
	}

	// An old one is, keeping the user and generation.
	req := withCookies(rec)
	session, _ := store.store.Get(req, sessionName)
	session.Values[sessionRenewedKey] = time.Now().Add(-2 * sessionRenewAfter).Unix()
	old := httptest.NewRecorder()
	if err := session.Save(req, old); err != nil {
		t.Fatal(err)
	}
	renewed := httptest.NewRecorder()
	if err := store.Renew(renewed, withCookies(old)); err != nil {
		t.Fatal(err)
	}
	if len(renewed.Result().Cookies()) != 1 {
		t.Fatal("old session not re-issued")
	}
	userID, gen, err := store.GetSession(withCookies(renewed))
	if err != nil || userID != "u1" || gen != 3 {
		t.Errorf("renewed session: %q %d %v", userID, gen, err)
	}
}
