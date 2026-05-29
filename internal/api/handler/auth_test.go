package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	dbpkg "github.com/mikuta0407/m-mail/db"
	"github.com/mikuta0407/m-mail/internal/api/handler"
	apimw "github.com/mikuta0407/m-mail/internal/api/middleware"
	"github.com/mikuta0407/m-mail/internal/auth"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

// testAuthKey is a 64-byte key for session signing in tests.
var testAuthKey = bytes.Repeat([]byte{0x01}, 64)

func openTestDB(t *testing.T) *storagedb.DB {
	t.Helper()
	db, err := storagedb.New(":memory:", dbpkg.Migrations)
	if err != nil {
		t.Fatalf("openTestDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func newTestSessions() *auth.SessionStore {
	return auth.NewSessionStore(testAuthKey, nil, false)
}

// createTestUser inserts a user with a bcrypt-hashed password and returns the user ID.
func createTestUser(t *testing.T, db *storagedb.DB, email, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	user, err := db.CreateUser(context.Background(), email, string(hash))
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return user.ID
}

func TestLogin_Success(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	createTestUser(t, db, "alice@example.com", "password123")

	h := handler.NewAuthHandler(db, sessions)
	body := `{"email":"alice@example.com","password":"password123"}`
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Login(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	json.NewDecoder(rec.Body).Decode(&resp)
	if resp["user"] == nil {
		t.Error("response missing 'user' field")
	}
	if rec.Header().Get("Set-Cookie") == "" {
		t.Error("expected Set-Cookie header for session")
	}
}

func TestLogin_WrongPassword(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	createTestUser(t, db, "bob@example.com", "correctpass")

	h := handler.NewAuthHandler(db, sessions)
	body := `{"email":"bob@example.com","password":"wrongpass"}`
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Login(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestLogin_UnknownEmail(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	h := handler.NewAuthHandler(db, sessions)

	body := `{"email":"nobody@example.com","password":"pw"}`
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Login(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestRequireAuth_WithoutSession(t *testing.T) {
	sessions := newTestSessions()
	requireAuth := apimw.RequireAuth(sessions)

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	r := chi.NewRouter()
	r.With(requireAuth).Get("/api/me", inner)

	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestRegister_Success(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	h := handler.NewAuthHandler(db, sessions)

	body := `{"email":"newuser@example.com","password":"securepass"}`
	req := httptest.NewRequest(http.MethodPost, "/api/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Register(rec, req)

	if rec.Code != http.StatusCreated {
		t.Errorf("status = %d, want 201; body: %s", rec.Code, rec.Body.String())
	}
}

func TestRegister_ClosedAfterFirstUser(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	createTestUser(t, db, "existing@example.com", "pw")
	h := handler.NewAuthHandler(db, sessions)

	body := `{"email":"second@example.com","password":"another"}`
	req := httptest.NewRequest(http.MethodPost, "/api/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Register(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}
