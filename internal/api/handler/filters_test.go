package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/api/handler"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

// A filter cannot be saved with a source that holds no mail (\Noselect)
// or whose only sources are its target.
func TestFilterCreate_RejectsUselessSources(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	manager, _ := newTestManager(t, db)
	ctx := context.Background()
	user := createTestUser(t, db, "owner@example.com", "pw")
	acc, err := db.CreateAccount(ctx, user, storagedb.CreateAccountParams{
		IMAPHost: "127.0.0.1", IMAPPort: 1, IMAPTLS: "none",
		SMTPHost: "127.0.0.1", SMTPPort: 1, SMTPTLS: "none",
		Username: "owner", EncryptedSecret: []byte("x"),
	})
	if err != nil {
		t.Fatal(err)
	}
	mailbox := func(name string, attrs ...string) storagedb.Mailbox {
		mb, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: name, Delimiter: "/", Attributes: attrs})
		if err != nil {
			t.Fatal(err)
		}
		return mb
	}
	inbox, parent, target := mailbox("INBOX"), mailbox("Parent", `\Noselect`), mailbox("Target")

	h := handler.NewFilterHandler(db, sessions, manager)
	r := chi.NewRouter()
	r.Post("/api/filters", h.Create)
	create := func(sources ...string) (int, string) {
		var conds []string
		for _, id := range sources {
			conds = append(conds, fmt.Sprintf(`{"field":"mailbox","value":%q}`, id))
		}
		body := fmt.Sprintf(`{"account_id":%q,"name":"f","enabled":true,"match_mode":"all","target_mailbox_id":%q,"conditions":[%s]}`,
			acc.ID, target.ID, strings.Join(conds, ","))
		req := withCookies(httptest.NewRequest(http.MethodPost, "/api/filters", strings.NewReader(body)), sessionCookies(t, sessions, user, 0))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var res struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res.Code
	}

	if status, code := create(parent.ID); status != http.StatusBadRequest || code != "MAILBOX_NOT_SELECTABLE" {
		t.Fatalf("noselect source: %d %s", status, code)
	}
	if status, code := create(inbox.ID, parent.ID); status != http.StatusBadRequest || code != "MAILBOX_NOT_SELECTABLE" {
		t.Fatalf("noselect among sources: %d %s", status, code)
	}
	if status, code := create(target.ID); status != http.StatusBadRequest || code != "SAME_MAILBOX" {
		t.Fatalf("source = target: %d %s", status, code)
	}
	if status, code := create(inbox.ID, target.ID); status != http.StatusCreated {
		t.Fatalf("valid filter: %d %s", status, code)
	}
	// A header presence condition next to the source folder, as the UI
	// sends it (operator set, value "").
	body := fmt.Sprintf(`{"account_id":%q,"name":"lists","enabled":true,"match_mode":"all","target_mailbox_id":%q,"conditions":[`+
		`{"field":"mailbox","operator":"contains","value":%q},{"field":"header","header_name":"List-Id","operator":"exists","value":""}]}`,
		acc.ID, target.ID, inbox.ID)
	req := withCookies(httptest.NewRequest(http.MethodPost, "/api/filters", strings.NewReader(body)), sessionCookies(t, sessions, user, 0))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("header exists filter: %d %s", rec.Code, rec.Body)
	}
	if filters, _ := db.ListFilters(ctx, user); len(filters) != 2 {
		t.Fatalf("stored %d filters, want 2", len(filters))
	}
}

// "Run all" needs an enabled filter and refuses while one of them runs.
func TestFilterRunAll(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	manager, _ := newTestManager(t, db)
	ctx := context.Background()
	user := createTestUser(t, db, "owner@example.com", "pw")
	acc, err := db.CreateAccount(ctx, user, storagedb.CreateAccountParams{
		IMAPHost: "127.0.0.1", IMAPPort: 1, IMAPTLS: "none",
		SMTPHost: "127.0.0.1", SMTPPort: 1, SMTPTLS: "none",
		Username: "owner", EncryptedSecret: []byte("x"),
	})
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: "Target", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	params := storagedb.FilterParams{
		AccountID: acc.ID, Name: "f", TargetMailboxID: target.ID,
		Conditions: []storagedb.FilterCondition{{Field: "mailbox", Value: inbox.ID}},
	}

	h := handler.NewFilterHandler(db, sessions, manager)
	r := chi.NewRouter()
	r.Post("/api/filters/run-all", h.RunAll)
	runAll := func() (int, string) {
		req := withCookies(httptest.NewRequest(http.MethodPost, "/api/filters/run-all", nil), sessionCookies(t, sessions, user, 0))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var res struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res.Code
	}

	// Only a disabled filter.
	if _, err := db.CreateFilter(ctx, user, params); err != nil {
		t.Fatal(err)
	}
	if status, code := runAll(); status != http.StatusBadRequest || code != "NO_ENABLED_FILTERS" {
		t.Fatalf("no enabled filters: %d %s", status, code)
	}

	params.Enabled = true
	if _, err := db.CreateFilter(ctx, user, params); err != nil {
		t.Fatal(err)
	}
	// The account is not connected: the run fails at once and the
	// filter can be run again.
	if status, code := runAll(); status != http.StatusAccepted {
		t.Fatalf("run all: %d %s", status, code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		status, code := runAll()
		if status == http.StatusAccepted {
			break
		}
		if code != "FILTER_RUNNING" || time.Now().After(deadline) {
			t.Fatalf("run all again: %d %s", status, code)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
