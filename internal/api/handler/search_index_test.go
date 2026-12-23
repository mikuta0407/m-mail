package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikuta0407/m-mail/internal/searchindex"
)

// fakeIndex is a search index server holding messages, all of which match
// every search (of their folder).
type fakeIndex struct {
	newest   int64
	messages []searchindex.Message
	raw      map[string]string
	status   int // if set, every request fails with it
	code     string
	criteria searchindex.Criteria // of the last search
}

func (f *fakeIndex) matching(crit searchindex.Criteria) []searchindex.Message {
	return slices.DeleteFunc(slices.Clone(f.messages), func(m searchindex.Message) bool {
		return crit.Folder != "" && !slices.Contains(m.Folders, searchindex.Folder{Path: crit.Folder, IMAP: true})
	})
}

func (f *fakeIndex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer secret" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.status != 0 {
		w.WriteHeader(f.status)
		json.NewEncoder(w).Encode(map[string]string{"code": f.code})
		return
	}
	switch r.URL.Path {
	case "/v1/status":
		json.NewEncoder(w).Encode(searchindex.Status{Newest: f.newest})
	case "/v1/search":
		var req searchindex.SearchRequest
		json.NewDecoder(r.Body).Decode(&req)
		f.criteria = req.Criteria
		all := f.matching(req.Criteria)
		start := min(req.Offset, len(all))
		json.NewEncoder(w).Encode(searchindex.SearchResponse{
			Total: len(all), Messages: all[start:min(start+req.Limit, len(all))],
		})
	case "/v1/match":
		var req searchindex.MatchRequest
		json.NewDecoder(r.Body).Decode(&req)
		resp := searchindex.MatchResponse{IDs: []string{}}
		for _, m := range f.matching(req.Criteria) {
			if slices.Contains(req.IDs, m.ID) {
				resp.IDs = append(resp.IDs, m.ID)
			}
		}
		json.NewEncoder(w).Encode(resp)
	case "/v1/message":
		raw, ok := f.raw[r.URL.Query().Get("id")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			json.NewEncoder(w).Encode(map[string]string{"code": "NOT_FOUND"})
			return
		}
		w.Write([]byte(raw))
	}
}

func (e *messageEnv) useIndex(f *fakeIndex, accountID string) {
	e.t.Helper()
	srv := httptest.NewServer(f)
	e.t.Cleanup(srv.Close)
	client, err := searchindex.NewClient(searchindex.Config{URL: srv.URL, Token: "secret", AccountID: accountID})
	if err != nil {
		e.t.Fatal(err)
	}
	e.search.Index = client
}

type searchBody struct {
	Results []struct {
		MailboxID   string `json:"mailbox_id"`
		MailboxName string `json:"mailbox_name"`
		UID         uint32 `json:"uid"`
		Subject     string `json:"subject"`
		MessageID   string `json:"message_id"`
		Seen        bool   `json:"seen"`
		From        []struct{ Name, Address string }
	} `json:"results"`
	Total            int    `json:"total"`
	HasMore          bool   `json:"has_more"`
	Backend          string `json:"backend"`
	IndexUnavailable bool   `json:"index_unavailable"`
	RecentIncomplete bool   `json:"recent_incomplete"`
}

func (b searchBody) subjects() string {
	var out []string
	for _, r := range b.Results {
		out = append(out, r.Subject)
	}
	return strings.Join(out, "|")
}

func (e *messageEnv) searchFor(query string) searchBody {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/search?account_id="+e.account+"&"+query, "")
	var body searchBody
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
		e.t.Fatalf("search %s: %d %s", query, rec.Code, rec.Body.String())
	}
	return body
}

func testMail(id, subject string) string {
	return "Message-ID: <" + id + ">\r\nSubject: " + subject + "\r\nFrom: a@example.com\r\n" +
		"Date: " + time.Now().Format(time.RFC1123Z) + "\r\n\r\nhello\r\n"
}

func indexedAt(path string, imap bool) []searchindex.Folder {
	return []searchindex.Folder{{Path: path, IMAP: imap}}
}

func TestIndexedSearchMergesRecentMail(t *testing.T) {
	e := newMessageEnv(t)
	now := time.Now().Unix()
	index := &fakeIndex{newest: now, messages: []searchindex.Message{
		{ID: "known@x", Subject: "hello known", Timestamp: now - 10, Tags: []string{"unread"}, Folders: indexedAt("INBOX", true), From: "Doe, Jane <jane@example.com>"},
		{ID: "old@x", Subject: "hello old", Timestamp: now - 1000, Folders: indexedAt("Gone", true)},
		{ID: "arch@x", Subject: "hello archived", Timestamp: now - 2000, Folders: indexedAt("archive/2020", false)},
	}}
	e.useIndex(index, e.account)
	e.appendRaw("INBOX", testMail("known@x", "hello known"))
	e.appendRaw("Archive", testMail("new@x", "hello new"))

	body := e.searchFor("q=hello&limit=10")
	if body.Backend != "index" || body.Total != 4 || body.HasMore || body.RecentIncomplete {
		t.Errorf("body = %+v", body)
	}
	if got := body.subjects(); got != "hello new|hello known|hello old|hello archived" {
		t.Fatalf("subjects = %s", got)
	}
	if r := body.Results[0]; r.UID == 0 || r.MailboxID != e.archive.ID || r.MessageID != "" {
		t.Errorf("recent result = %+v", r)
	}
	if r := body.Results[1]; r.UID != 0 || r.MailboxID != e.inbox.ID || r.MessageID != "known@x" || r.Seen ||
		len(r.From) != 1 || r.From[0].Address != "jane@example.com" {
		t.Errorf("indexed result = %+v", r)
	}
	if r := body.Results[2]; r.MailboxID != "" || r.MailboxName != "Gone" || !r.Seen {
		t.Errorf("result of an unknown folder = %+v", r)
	}
	if r := body.Results[3]; r.MailboxID != "" || r.MailboxName != "archive/2020" {
		t.Errorf("archived result = %+v", r)
	}

	// Pages join without gaps or repeats.
	var paged []string
	for _, offset := range []string{"0", "1", "2", "3"} {
		page := e.searchFor("q=hello&limit=1&offset=" + offset)
		if page.Total != 4 || page.HasMore != (offset != "3") {
			t.Errorf("page %s = %+v", offset, page)
		}
		paged = append(paged, page.subjects())
	}
	if got := strings.Join(paged, "|"); got != body.subjects() {
		t.Errorf("paged = %s", got)
	}

	// A message the index still has elsewhere is found in its new folder.
	e.appendRaw("Archive", testMail("known@x", "hello known"))
	if got := e.searchFor("q=hello&mailbox_id=" + e.archive.ID).subjects(); !strings.Contains(got, "hello known") {
		t.Errorf("moved message not found: %s", got)
	}
	if index.criteria.Folder != "Archive" {
		t.Errorf("folder = %q", index.criteria.Folder)
	}

	e.searchFor(`q=%22a+b%22+c&to=d&since=2024-03-12&before=2024-03-12&tz=Asia/Tokyo`)
	c := index.criteria
	if !slices.Equal(c.Text, []string{"a b", "c"}) || !slices.Equal(c.To, []string{"d"}) ||
		c.Since == nil || *c.Since != 1710169200 || c.Before == nil || *c.Before != 1710169200+86400 {
		t.Errorf("criteria = %+v", c)
	}
}

func TestIndexedSearchFallsBackToIMAP(t *testing.T) {
	e := newMessageEnv(t)
	e.appendRaw("INBOX", testMail("m@x", "hello"))
	index := &fakeIndex{status: http.StatusInternalServerError}
	e.useIndex(index, e.account)
	if b := e.searchFor("q=hello"); b.Backend != "imap" || !b.IndexUnavailable || b.Total != 1 || b.Results[0].UID != 1 {
		t.Errorf("failing index: %+v", b)
	}
	index.status, index.code = http.StatusUnprocessableEntity, searchindex.CodeUnsearchable
	if b := e.searchFor("q=hello"); b.Backend != "imap" || b.IndexUnavailable {
		t.Errorf("unsearchable terms: %+v", b)
	}
}

// The index holds one account's mail: no other account may reach it.
func TestIndexServesOnlyItsAccount(t *testing.T) {
	e := newMessageEnv(t)
	e.useIndex(&fakeIndex{raw: map[string]string{"m@x": testMail("m@x", "secret")}}, "another-account")
	if b := e.searchFor("q=hello"); b.Backend != "imap" || b.IndexUnavailable {
		t.Errorf("search: %+v", b)
	}
	for _, sub := range []string{"", "/location", "/raw", "/attachments/1", "/inline/x"} {
		for _, account := range []string{e.account, "another-account"} {
			rec := e.do(http.MethodGet, "/api/search/message"+sub+"?message_id=m@x&account_id="+account, "")
			if rec.Code != http.StatusNotFound {
				t.Errorf("%q for account %s: %d", sub, account, rec.Code)
			}
		}
	}
}

func TestIndexedMessage(t *testing.T) {
	e := newMessageEnv(t)
	html := "Message-ID: <a+b@x>\r\nSubject: indexed\r\nContent-Type: text/html\r\n\r\n<p>hi</p><script>alert(1)</script>\r\n"
	e.useIndex(&fakeIndex{raw: map[string]string{"a+b@x": html}}, e.account)
	get := func(sub, id string) *httptest.ResponseRecorder {
		return e.do(http.MethodGet, "/api/search/message"+sub+"?account_id="+e.account+"&message_id="+url.QueryEscape(id)+"&mailbox_id="+e.inbox.ID, "")
	}

	rec := get("", "a+b@x")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "hi") || strings.Contains(rec.Body.String(), "alert") {
		t.Errorf("detail: %d %s", rec.Code, rec.Body.String())
	}
	if rec := get("", "missing@x"); rec.Code != http.StatusNotFound {
		t.Errorf("missing: %d", rec.Code)
	}
	if rec := get("", "a\nb"); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid id: %d", rec.Code)
	}

	location := func() map[string]any {
		t.Helper()
		var out map[string]any
		if err := json.Unmarshal(get("/location", "a+b@x").Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// A longer ID containing the searched one is another message.
	e.appendRaw("INBOX", testMail("a+b@x.example", "other"))
	if l := location(); l["status"] != "missing" {
		t.Errorf("location = %v, want missing", l)
	}
	// Not in the hinted folder any more.
	e.appendRaw("Archive", html)
	if l := location(); l["status"] != "found" || l["mailbox_id"] != e.archive.ID || l["uid"] != float64(1) {
		t.Errorf("location = %v", l)
	}
}
