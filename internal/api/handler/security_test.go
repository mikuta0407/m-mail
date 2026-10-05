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

	"github.com/mikuta0407/m-mail/internal/api/handler"
	apimw "github.com/mikuta0407/m-mail/internal/api/middleware"
	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/netguard"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

// sessionCookies returns cookies for a session of userID at the given generation.
func sessionCookies(t *testing.T, sessions *auth.SessionStore, userID string, gen int64) []*http.Cookie {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := sessions.SetUserID(rec, httptest.NewRequest(http.MethodGet, "/", nil), userID, gen); err != nil {
		t.Fatal(err)
	}
	return rec.Result().Cookies()
}

func withCookies(req *http.Request, cookies []*http.Cookie) *http.Request {
	for _, c := range cookies {
		req.AddCookie(c)
	}
	return req
}

func newTestManager(t *testing.T, db *storagedb.DB) (*imappkg.AccountManager, *auth.Crypto) {
	t.Helper()
	crypto, err := auth.NewCrypto(bytes.Repeat([]byte{0x03}, 32))
	if err != nil {
		t.Fatal(err)
	}
	m := imappkg.NewAccountManager(db, nil, crypto)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		m.Shutdown(ctx)
	})
	return m, crypto
}

func TestLogout_RevokesAllSessions(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	createTestUser(t, db, "alice@example.com", "password123")
	h := handler.NewAuthHandler(db, sessions, nil)

	login := func() []*http.Cookie {
		req := httptest.NewRequest(http.MethodPost, "/api/login",
			strings.NewReader(`{"email":"alice@example.com","password":"password123"}`))
		rec := httptest.NewRecorder()
		h.Login(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("login status = %d", rec.Code)
		}
		return rec.Result().Cookies()
	}
	deviceA, deviceB := login(), login()

	protected := apimw.RequireAuth(sessions, func(r *http.Request, userID string) (int64, error) {
		return db.GetSessionGeneration(r.Context(), userID)
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	status := func(cookies []*http.Cookie) int {
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, withCookies(httptest.NewRequest(http.MethodGet, "/api/me", nil), cookies))
		return rec.Code
	}

	if got := status(deviceB); got != http.StatusOK {
		t.Fatalf("before logout: status = %d, want 200", got)
	}

	rec := httptest.NewRecorder()
	h.Logout(rec, withCookies(httptest.NewRequest(http.MethodPost, "/api/logout", nil), deviceA))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d", rec.Code)
	}

	// The cookie of the other device (and a replayed copy of device A's)
	// must no longer be accepted.
	if got := status(deviceB); got != http.StatusUnauthorized {
		t.Errorf("other device after logout: status = %d, want 401", got)
	}
	if got := status(deviceA); got != http.StatusUnauthorized {
		t.Errorf("replayed cookie after logout: status = %d, want 401", got)
	}
	if got := status(login()); got != http.StatusOK {
		t.Errorf("fresh login after logout: status = %d, want 200", got)
	}
}

func TestLogin_EmailCaseInsensitive(t *testing.T) {
	db := openTestDB(t)
	createTestUser(t, db, "alice@example.com", "password123")
	h := handler.NewAuthHandler(db, newTestSessions(), nil)

	req := httptest.NewRequest(http.MethodPost, "/api/login",
		strings.NewReader(`{"email":"  Alice@Example.COM ","password":"password123"}`))
	rec := httptest.NewRecorder()
	h.Login(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
}

func TestRegister_EmailNormalised(t *testing.T) {
	db := openTestDB(t)
	open := true
	h := handler.NewAuthHandler(db, newTestSessions(), handler.NewRegistration(db, &open))

	if rec := register(t, h, " First@Example.com", "securepass"); rec.Code != http.StatusCreated {
		t.Fatalf("status = %d", rec.Code)
	}
	if _, err := db.GetUserByEmail(context.Background(), "first@example.com"); err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if rec := register(t, h, "FIRST@example.com", "securepass"); rec.Code != http.StatusConflict {
		t.Fatalf("case-only duplicate: status = %d, want 409", rec.Code)
	}
}

func TestNotificationUpdate_OtherUsersMailbox(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	manager, _ := newTestManager(t, db)
	ctx := context.Background()

	attacker := createTestUser(t, db, "attacker@example.com", "pw")
	victim := createTestUser(t, db, "victim@example.com", "pw")
	acc, err := db.CreateAccount(ctx, victim, storagedb.CreateAccountParams{
		IMAPHost: "127.0.0.1", IMAPPort: 1, IMAPTLS: "none",
		SMTPHost: "127.0.0.1", SMTPPort: 1, SMTPTLS: "none",
		Username: "victim", EncryptedSecret: []byte("x"),
	})
	if err != nil {
		t.Fatal(err)
	}
	mb, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}

	h := handler.NewSettingsHandler(db, sessions, manager)
	r := chi.NewRouter()
	r.Put("/api/settings/notifications/{mailboxID}", h.NotificationUpdate)

	req := withCookies(httptest.NewRequest(http.MethodPut, "/api/settings/notifications/"+mb.ID,
		strings.NewReader(`{"notify_enabled":true,"desktop_enabled":true}`)), sessionCookies(t, sessions, attacker, 0))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM mailbox_notification_prefs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("pref rows = %d, want 0 (nothing may be written)", n)
	}

	// The owner can update it.
	req = withCookies(httptest.NewRequest(http.MethodPut, "/api/settings/notifications/"+mb.ID,
		strings.NewReader(`{"notify_enabled":false,"desktop_enabled":true}`)), sessionCookies(t, sessions, victim, 0))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
}

func TestAccountUpdate_ServerChangeRequiresPassword(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	manager, crypto := newTestManager(t, db)
	ctx := context.Background()

	userID := createTestUser(t, db, "alice@example.com", "pw")
	secret, _ := crypto.Encrypt([]byte("imap-pw"))
	acc, err := db.CreateAccount(ctx, userID, storagedb.CreateAccountParams{
		DisplayName: "Old", IMAPHost: "127.0.0.1", IMAPPort: 1, IMAPTLS: "none",
		SMTPHost: "127.0.0.1", SMTPPort: 1, SMTPTLS: "none",
		Username: "alice@example.com", EncryptedSecret: secret,
	})
	if err != nil {
		t.Fatal(err)
	}

	h := handler.NewAccountHandler(db, sessions, crypto, manager)
	r := chi.NewRouter()
	r.Put("/api/accounts/{accountID}", h.Update)
	r.Delete("/api/accounts/{accountID}", h.Delete)
	cookies := sessionCookies(t, sessions, userID, 0)

	put := func(body map[string]any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		req := withCookies(httptest.NewRequest(http.MethodPut, "/api/accounts/"+acc.ID, bytes.NewReader(b)), cookies)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	base := func() map[string]any {
		return map[string]any{
			"display_name": "Old", "imap_host": "127.0.0.1", "imap_port": 1, "imap_tls": "none",
			"smtp_host": "127.0.0.1", "smtp_port": 1, "smtp_tls": "none", "username": "alice@example.com",
		}
	}

	for _, field := range []struct {
		key string
		val any
	}{{"imap_host", "evil.example.com"}, {"smtp_host", "evil.example.com"}, {"smtp_port", 25}, {"username", "bob@example.com"}} {
		body := base()
		body[field.key] = field.val
		rec := put(body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "PASSWORD_REQUIRED") {
			t.Errorf("change %s without password: status = %d body = %s, want 400 PASSWORD_REQUIRED",
				field.key, rec.Code, rec.Body.String())
		}
	}

	// Changing only the display name keeps working without a password,
	// and leaves the running sync alone (no reconnect).
	full, err := db.GetAccountWithSecret(ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.AddAccount(ctx, full, userID); err != nil {
		t.Fatal(err)
	}
	running := manager.GetOpClient(acc.ID)
	body := base()
	body["display_name"] = "New"
	if rec := put(body); rec.Code != http.StatusOK {
		t.Fatalf("display name change: status = %d; body: %s", rec.Code, rec.Body.String())
	}
	if c := manager.GetOpClient(acc.ID); c == nil || c != running {
		t.Error("label-only update restarted (or stopped) the account")
	}

	// Deleting stops it.
	req := withCookies(httptest.NewRequest(http.MethodDelete, "/api/accounts/"+acc.ID, nil), cookies)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", rec.Code)
	}
	if manager.GetOpClient(acc.ID) != nil {
		t.Error("deleted account is still running")
	}
}

func TestTestConnection_GenericError(t *testing.T) {
	db := openTestDB(t)
	manager, crypto := newTestManager(t, db)
	h := handler.NewAccountHandler(db, newTestSessions(), crypto, manager)

	req := httptest.NewRequest(http.MethodPost, "/api/accounts/test-connection",
		strings.NewReader(`{"imap_host":"127.0.0.1","imap_port":1,"imap_tls":"none","username":"u","password":"p"}`))
	rec := httptest.NewRecorder()
	h.TestConnection(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if body := rec.Body.String(); strings.Contains(body, "127.0.0.1") || strings.Contains(body, "refused") {
		t.Errorf("raw dial error leaked to client: %s", body)
	}
}

func TestTestConnection_PrivateHostForbidden(t *testing.T) {
	netguard.Configure(false)
	t.Cleanup(func() { netguard.Configure(true) })

	db := openTestDB(t)
	manager, crypto := newTestManager(t, db)
	h := handler.NewAccountHandler(db, newTestSessions(), crypto, manager)

	req := httptest.NewRequest(http.MethodPost, "/api/accounts/test-connection",
		strings.NewReader(`{"imap_host":"127.0.0.1","imap_port":1,"imap_tls":"none","username":"u","password":"p"}`))
	rec := httptest.NewRecorder()
	h.TestConnection(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "PRIVATE_HOST_FORBIDDEN") {
		t.Errorf("body = %s, want PRIVATE_HOST_FORBIDDEN", body)
	}
}
