package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

	h := handler.NewAuthHandler(db, sessions, nil)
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

	h := handler.NewAuthHandler(db, sessions, nil)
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
	h := handler.NewAuthHandler(db, sessions, nil)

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
	requireAuth := apimw.RequireAuth(sessions, func(*http.Request, string) (int64, error) { return 0, nil })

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
	h := handler.NewAuthHandler(db, sessions, nil)

	body := `{"email":"newuser@example.com","password":"securepass"}`
	req := httptest.NewRequest(http.MethodPost, "/api/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Register(rec, req)

	if rec.Code != http.StatusCreated {
		t.Errorf("status = %d, want 201; body: %s", rec.Code, rec.Body.String())
	}
}

func TestRegister_AllowsSecondUser(t *testing.T) {
	db := openTestDB(t)
	h := handler.NewAuthHandler(db, newTestSessions(), nil)

	if rec := register(t, h, "first@example.com", "firstpass"); rec.Code != http.StatusCreated {
		t.Fatalf("first status = %d, want 201; body: %s", rec.Code, rec.Body.String())
	}
	if rec := register(t, h, "second@example.com", "secondpass"); rec.Code != http.StatusCreated {
		t.Errorf("status = %d, want 201; body: %s", rec.Code, rec.Body.String())
	}
}

func TestRegister_DuplicateEmail(t *testing.T) {
	db := openTestDB(t)
	h := handler.NewAuthHandler(db, newTestSessions(), nil)

	if rec := register(t, h, "dup@example.com", "password1"); rec.Code != http.StatusCreated {
		t.Fatalf("first status = %d, want 201; body: %s", rec.Code, rec.Body.String())
	}
	if rec := register(t, h, "dup@example.com", "password2"); rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409; body: %s", rec.Code, rec.Body.String())
	}
}

func register(t *testing.T, h *handler.AuthHandler, email, password string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"email": email, "password": password})
	req := httptest.NewRequest(http.MethodPost, "/api/register", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.Register(rec, req)
	return rec
}

func TestRegister_FirstUserIsAdminAndLoggedIn(t *testing.T) {
	db := openTestDB(t)
	h := handler.NewAuthHandler(db, newTestSessions(), nil)

	rec := register(t, h, "first@example.com", "securepass")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Set-Cookie") == "" {
		t.Error("expected session cookie after registration")
	}
	u, err := db.GetUserByEmail(context.Background(), "first@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !u.IsAdmin {
		t.Error("first user should be admin")
	}
}

func TestRegister_EnvOverrideFalseStillAllowsBootstrap(t *testing.T) {
	db := openTestDB(t)
	closed := false
	h := handler.NewAuthHandler(db, newTestSessions(), handler.NewRegistration(db, &closed))

	if rec := register(t, h, "first@example.com", "securepass"); rec.Code != http.StatusCreated {
		t.Fatalf("bootstrap status = %d, want 201", rec.Code)
	}
	if rec := register(t, h, "second@example.com", "securepass"); rec.Code != http.StatusForbidden {
		t.Fatalf("second status = %d, want 403", rec.Code)
	}
}

func TestRegister_ShortPassword(t *testing.T) {
	db := openTestDB(t)
	h := handler.NewAuthHandler(db, newTestSessions(), nil)
	if rec := register(t, h, "first@example.com", "short"); rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestAdminSettings_ToggleRegistration(t *testing.T) {
	db := openTestDB(t)
	reg := handler.NewRegistration(db, nil)
	authH := handler.NewAuthHandler(db, newTestSessions(), reg)
	adminH := handler.NewAdminHandler(db, reg)
	register(t, authH, "admin@example.com", "securepass")

	setRegistration := func(enabled bool) {
		t.Helper()
		body, _ := json.Marshal(map[string]bool{"registration_enabled": enabled})
		req := httptest.NewRequest(http.MethodPut, "/api/admin/settings", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		adminH.SettingsUpdate(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("update status = %d; body: %s", rec.Code, rec.Body.String())
		}
	}

	setRegistration(false)
	if rec := register(t, authH, "second@example.com", "securepass"); rec.Code != http.StatusForbidden {
		t.Fatalf("status after disabling = %d, want 403", rec.Code)
	}

	setRegistration(true)
	if rec := register(t, authH, "second@example.com", "securepass"); rec.Code != http.StatusCreated {
		t.Fatalf("status after enabling = %d, want 201", rec.Code)
	}
	u, _ := db.GetUserByEmail(context.Background(), "second@example.com")
	if u.IsAdmin {
		t.Error("second user must not be admin")
	}
}

func TestAdminSettings_LockedByEnv(t *testing.T) {
	db := openTestDB(t)
	open := true
	adminH := handler.NewAdminHandler(db, handler.NewRegistration(db, &open))

	req := httptest.NewRequest(http.MethodPut, "/api/admin/settings",
		strings.NewReader(`{"registration_enabled":false}`))
	rec := httptest.NewRecorder()
	adminH.SettingsUpdate(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

func TestRequireAdmin(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	adminID := createTestUser(t, db, "admin@example.com", "pw")
	userID := createTestUser(t, db, "user@example.com", "pw")

	isAdmin := func(r *http.Request, id string) (bool, error) {
		u, err := db.GetUserByID(r.Context(), id)
		return u.IsAdmin, err
	}
	h := apimw.RequireAdmin(sessions, isAdmin)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for _, tc := range []struct {
		id   string
		want int
	}{{adminID, http.StatusOK}, {userID, http.StatusForbidden}} {
		// Obtain a session cookie for the user.
		setRec := httptest.NewRecorder()
		setReq := httptest.NewRequest(http.MethodGet, "/", nil)
		if err := sessions.SetUserID(setRec, setReq, tc.id, 0); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/admin/settings", nil)
		for _, c := range setRec.Result().Cookies() {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("user %s: status = %d, want %d", tc.id, rec.Code, tc.want)
		}
	}
}

func TestLogin_WithUndecodableSessionCookie(t *testing.T) {
	db := openTestDB(t)
	createTestUser(t, db, "alice@example.com", "password123")

	// Cookie issued under a different (rotated) key.
	oldSessions := auth.NewSessionStore(bytes.Repeat([]byte{0x02}, 64), nil, false)
	setRec := httptest.NewRecorder()
	if err := oldSessions.SetUserID(setRec, httptest.NewRequest(http.MethodGet, "/", nil), "stale", 0); err != nil {
		t.Fatal(err)
	}

	h := handler.NewAuthHandler(db, newTestSessions(), nil)
	req := httptest.NewRequest(http.MethodPost, "/api/login",
		strings.NewReader(`{"email":"alice@example.com","password":"password123"}`))
	for _, c := range setRec.Result().Cookies() {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.Login(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
}

// Failed logins are limited per email address, independent of the client IP.
func TestLogin_FailuresLimitedPerEmail(t *testing.T) {
	db := openTestDB(t)
	createTestUser(t, db, "victim@example.com", "correct-password")
	h := handler.NewAuthHandler(db, newTestSessions(), nil)
	limiter := apimw.NewRateLimiter(2, time.Minute)
	defer limiter.Stop()
	h.LoginFailures = limiter

	login := func(password string) int {
		body := `{"email":"Victim@example.com","password":"` + password + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.Login(rec, req)
		return rec.Code
	}
	if c := login("wrong1"); c != http.StatusUnauthorized {
		t.Fatalf("first failure: %d", c)
	}
	if c := login("wrong2"); c != http.StatusUnauthorized {
		t.Fatalf("second failure: %d", c)
	}
	if c := login("correct-password"); c != http.StatusTooManyRequests {
		t.Fatalf("after the limit: %d, want 429", c)
	}
}

func TestRegister_PasswordTooLong(t *testing.T) {
	db := openTestDB(t)
	h := handler.NewAuthHandler(db, newTestSessions(), nil)
	body := `{"email":"long@example.com","password":"` + strings.Repeat("x", 73) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.Register(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "PASSWORD_TOO_LONG") {
		t.Fatalf("status %d body %s, want 400 PASSWORD_TOO_LONG", rec.Code, rec.Body)
	}
}
