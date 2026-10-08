package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/api/handler"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

// Filters exported refer to accounts and folders by address and name, and
// import back into the matching account, or into a chosen one.
func TestFilterExportImport(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	manager, _ := newTestManager(t, db)
	ctx := context.Background()
	user := createTestUser(t, db, "owner@example.com", "pw")
	account := func(username string) storagedb.Account {
		acc, err := db.CreateAccount(ctx, user, storagedb.CreateAccountParams{
			IMAPHost: "127.0.0.1", IMAPPort: 1, IMAPTLS: "none",
			SMTPHost: "127.0.0.1", SMTPPort: 1, SMTPTLS: "none",
			Username: username, EmailAddress: username + "@example.com", EncryptedSecret: []byte("x"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return acc
	}
	mailbox := func(acc storagedb.Account, name string) storagedb.Mailbox {
		mb, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: name, Delimiter: "/"})
		if err != nil {
			t.Fatal(err)
		}
		return mb
	}
	acc1, acc2 := account("one"), account("two")
	inbox1, lists1 := mailbox(acc1, "INBOX"), mailbox(acc1, "Lists/Go")
	inbox2, lists2 := mailbox(acc2, "INBOX"), mailbox(acc2, "Lists/Go")
	original, err := db.CreateFilter(ctx, user, storagedb.FilterParams{
		AccountID: acc1.ID, Name: "golang-nuts", Enabled: true, MatchMode: "any",
		TargetMailboxID: lists1.ID,
		Conditions: []storagedb.FilterCondition{
			{Field: "mailbox", Value: inbox1.ID},
			{Field: "header", HeaderName: "List-Id", Value: "golang-nuts.googlegroups.com"},
			{Field: "from", Value: "golang"},
			{Field: "header", HeaderName: "List-Unsubscribe", Operator: storagedb.OperatorExists},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	h := handler.NewFilterHandler(db, sessions, manager)
	r := chi.NewRouter()
	r.Get("/api/filters/export", h.Export)
	r.Post("/api/filters/import", h.Import)
	cookies := sessionCookies(t, sessions, user, 0)
	do := func(method, target, body string) *httptest.ResponseRecorder {
		req := withCookies(httptest.NewRequest(method, target, strings.NewReader(body)), cookies)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	type importResult struct {
		Imported []storagedb.MailFilter `json:"imported"`
		Skipped  []struct {
			Index int    `json:"index"`
			Code  string `json:"code"`
		} `json:"skipped"`
	}
	importDoc := func(query, body string) importResult {
		t.Helper()
		rec := do(http.MethodPost, "/api/filters/import"+query, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("import%s: %d %s", query, rec.Code, rec.Body)
		}
		var res importResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res
	}

	rec := do(http.MethodGet, "/api/filters/export", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	exported := rec.Body.String()
	for _, want := range []string{`"format":"m-mail-filters"`, `"target_mailbox":"Lists/Go"`, `"value":"INBOX"`, `"email_address":"one@example.com"`, `"operator":"exists"`} {
		if !strings.Contains(exported, want) {
			t.Fatalf("export lacks %s: %s", want, exported)
		}
	}
	if strings.Contains(exported, inbox1.ID) || strings.Contains(exported, acc1.ID) {
		t.Fatalf("export contains IDs: %s", exported)
	}

	// The same filter exists already.
	if res := importDoc("", exported); len(res.Imported) != 0 || len(res.Skipped) != 1 || res.Skipped[0].Code != "DUPLICATE" {
		t.Fatalf("re-import: %+v", res)
	}

	if err := db.DeleteFilter(ctx, user, original.ID); err != nil {
		t.Fatal(err)
	}
	res := importDoc("", exported)
	if len(res.Imported) != 1 || len(res.Skipped) != 0 {
		t.Fatalf("import: %+v", res)
	}
	got := res.Imported[0]
	if got.AccountID != acc1.ID || got.TargetMailboxID != lists1.ID || !got.Enabled || got.MatchMode != "any" ||
		len(got.Conditions) != 4 || got.Conditions[0].Value != inbox1.ID || got.Conditions[1].HeaderName != "List-Id" ||
		got.Conditions[1].Operator != storagedb.OperatorContains || got.Conditions[3].Operator != storagedb.OperatorExists {
		t.Fatalf("imported filter: %+v", got)
	}

	// Into another account, disabled.
	res = importDoc("?account_id="+acc2.ID+"&disable=1", exported)
	if len(res.Imported) != 1 {
		t.Fatalf("import into account 2: %+v", res)
	}
	got = res.Imported[0]
	if got.AccountID != acc2.ID || got.TargetMailboxID != lists2.ID || got.Enabled || got.Conditions[0].Value != inbox2.ID {
		t.Fatalf("filter imported into account 2: %+v", got)
	}

	// Unknown folders and accounts are skipped, the rest is imported.
	doc := `{"format":"m-mail-filters","version":1,"filters":[
		{"name":"a","enabled":false,"match_mode":"all","account":{"email_address":"one@example.com"},"target_mailbox":"Nope","conditions":[{"field":"mailbox","value":"INBOX"}]},
		{"name":"b","enabled":false,"match_mode":"all","account":{"email_address":"other@example.com"},"target_mailbox":"Lists/Go","conditions":[{"field":"mailbox","value":"INBOX"}]},
		{"name":"c","enabled":false,"match_mode":"all","account":{"email_address":"ONE@example.com"},"target_mailbox":"Lists/Go","conditions":[{"field":"mailbox","value":"inbox"}]}
	]}`
	res = importDoc("", doc)
	if len(res.Imported) != 1 || res.Imported[0].Name != "c" || res.Imported[0].AccountID != acc1.ID || len(res.Skipped) != 2 ||
		res.Skipped[0].Code != "MAILBOX_NOT_FOUND" || res.Skipped[1].Code != "ACCOUNT_NOT_FOUND" {
		t.Fatalf("partial import: %+v", res)
	}

	for _, bad := range []string{`not json`, `{"filters":[]}`, `{"format":"m-mail-filters","version":2,"filters":[]}`} {
		if rec := do(http.MethodPost, "/api/filters/import", bad); rec.Code != http.StatusBadRequest {
			t.Fatalf("import %s: %d", bad, rec.Code)
		}
	}
	if rec := do(http.MethodPost, "/api/filters/import?account_id=missing", exported); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown account_id: %d", rec.Code)
	}
}

// PUT /api/filters replaces all filters by a document, only when every
// filter is valid; dry_run only validates.
func TestFilterReplace(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	manager, _ := newTestManager(t, db)
	ctx := context.Background()
	user := createTestUser(t, db, "owner@example.com", "pw")
	acc, err := db.CreateAccount(ctx, user, storagedb.CreateAccountParams{
		IMAPHost: "127.0.0.1", IMAPPort: 1, IMAPTLS: "none",
		SMTPHost: "127.0.0.1", SMTPPort: 1, SMTPTLS: "none",
		Username: "one", EmailAddress: "one@example.com", EncryptedSecret: []byte("x"),
	})
	if err != nil {
		t.Fatal(err)
	}
	mailbox := func(name string) storagedb.Mailbox {
		mb, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: name, Delimiter: "/"})
		if err != nil {
			t.Fatal(err)
		}
		return mb
	}
	inbox, lists, archive := mailbox("INBOX"), mailbox("Lists"), mailbox("Archive")
	old, err := db.CreateFilter(ctx, user, storagedb.FilterParams{
		AccountID: acc.ID, Name: "old", TargetMailboxID: archive.ID,
		Conditions: []storagedb.FilterCondition{{Field: "mailbox", Value: inbox.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}

	h := handler.NewFilterHandler(db, sessions, manager)
	r := chi.NewRouter()
	r.Put("/api/filters", h.Replace)
	type issue struct {
		Index int    `json:"index"`
		Path  string `json:"path"`
		Code  string `json:"code"`
	}
	put := func(query, body string) (valid bool, issues []issue, filters []storagedb.MailFilter) {
		t.Helper()
		req := withCookies(httptest.NewRequest(http.MethodPut, "/api/filters"+query, strings.NewReader(body)), sessionCookies(t, sessions, user, 0))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT%s: %d %s", query, rec.Code, rec.Body)
		}
		var res struct {
			Valid   bool                   `json:"valid"`
			Errors  []issue                `json:"errors"`
			Filters []storagedb.MailFilter `json:"filters"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res.Valid, res.Errors, res.Filters
	}
	doc := func(filters ...string) string {
		return `{"format":"m-mail-filters","version":1,"filters":[` + strings.Join(filters, ",") + `]}`
	}
	filter := func(name, source, target string, enabled bool) string {
		return fmt.Sprintf(`{"name":%q,"enabled":%t,"account":{"email_address":"one@example.com"},"target_mailbox":%q,`+
			`"conditions":[{"field":"mailbox","value":%q},{"field":"header","header_name":"List-Id","operator":"exists"}]}`,
			name, enabled, target, source)
	}
	names := func() string {
		all, _ := db.ListFilters(ctx, user)
		var s []string
		for _, f := range all {
			s = append(s, f.Name)
		}
		return strings.Join(s, ",")
	}

	// Invalid: unknown folder (with its path), a filter without a name.
	valid, issues, _ := put("", doc(
		filter("a", "INBOX", "Lists", true),
		filter("b", "Nope", "Lists", true),
		filter("", "INBOX", "Archive", true),
	))
	if valid || len(issues) != 2 || issues[0].Index != 1 || issues[0].Path != "conditions[0].value" || issues[0].Code != "MAILBOX_NOT_FOUND" ||
		issues[1].Index != 2 || issues[1].Code != "BAD_REQUEST" {
		t.Fatalf("invalid document: %v %+v", valid, issues)
	}
	// A loop among the new filters (the old one does not count).
	if valid, issues, _ := put("", doc(filter("a", "INBOX", "Lists", true), filter("b", "Lists", "INBOX", true))); valid ||
		len(issues) != 1 || issues[0].Index != -1 || issues[0].Code != "FILTER_CYCLE" {
		t.Fatalf("loop: %v %+v", valid, issues)
	}
	if names() != "old" {
		t.Fatalf("an invalid document changed the filters: %s", names())
	}

	good := doc(filter("second", "Lists", "Archive", true), filter("first", "INBOX", "Lists", false))
	if valid, issues, filters := put("?dry_run=1", good); !valid || len(issues) != 0 || filters != nil || names() != "old" {
		t.Fatalf("dry run: %v %+v %v (%s)", valid, issues, filters, names())
	}
	valid, _, filters := put("", good)
	if !valid || len(filters) != 2 || names() != "second,first" {
		t.Fatalf("replace: %v %d (%s)", valid, len(filters), names())
	}
	if filters[0].TargetMailboxID != archive.ID || filters[0].Conditions[0].Value != lists.ID ||
		filters[0].Conditions[1].Operator != storagedb.OperatorExists || filters[1].Enabled {
		t.Fatalf("replaced filters: %+v", filters)
	}
	if _, err := db.GetFilter(ctx, user, old.ID); err == nil {
		t.Fatal("the old filter is still there")
	}
	// An empty document removes every filter.
	if valid, _, _ := put("", doc()); !valid || names() != "" {
		t.Fatalf("empty document: %v (%s)", valid, names())
	}
}
