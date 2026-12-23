package searchd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikuta0407/m-mail/internal/searchindex"
)

func TestBuildQuery(t *testing.T) {
	since, before := int64(100), int64(200)
	for _, tc := range []struct {
		crit searchindex.Criteria
		want string
	}{
		{searchindex.Criteria{}, `*`},
		{searchindex.Criteria{Text: []string{"meeting", "会議"}}, `meeting and "会議"`},
		{searchindex.Criteria{Text: []string{"meet*", "me*"}}, `meet* and "me*"`},
		{searchindex.Criteria{Text: []string{"or", "NOT"}}, `"or" and "NOT"`},
		{searchindex.Criteria{Text: []string{"tag:x", `a" or *`, "(b)"}}, `"tag:x" and "a  or *" and "(b)"`},
		{searchindex.Criteria{From: []string{"a@example.com"}, To: []string{"bob"}, Subject: []string{"x y"}},
			`from:"a@example.com" and to:bob and subject:"x y"`},
		{searchindex.Criteria{Since: &since, Before: &before}, `date:@100..@199`},
		{searchindex.Criteria{Since: &since}, `date:@100..`},
		{searchindex.Criteria{Before: &before}, `date:..@199`},
		{searchindex.Criteria{Folder: `A "b"/c`}, `folder:"imap/A ""b""/c"`},
	} {
		got, err := buildQuery(tc.crit, "imap")
		if err != nil || got != tc.want {
			t.Errorf("%+v: %s, %v; want %s", tc.crit, got, err, tc.want)
		}
	}
	if _, err := buildQuery(searchindex.Criteria{Text: []string{"ok", "--"}}, ""); err != errUnsearchable {
		t.Errorf("punctuation: %v", err)
	}
	if got := idsQuery([]string{"a@x", `b"c`}); got != `(id:"a@x" or id:"b""c")` {
		t.Errorf("idsQuery = %s", got)
	}
}

func TestAllowed(t *testing.T) {
	allow := []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	for addr, want := range map[string]bool{
		"192.0.2.7:1234":          true,
		"[::ffff:192.0.2.7]:1234": true,
		"198.51.100.1:1234":       false,
		"garbage":                 false,
	} {
		if got := allowed(allow, addr); got != want {
			t.Errorf("%s: %v", addr, got)
		}
	}
}

func TestLoadConfigRequiresProtection(t *testing.T) {
	t.Setenv("SEARCHD_TOKEN", strings.Repeat("x", 32))
	load := func(listen, cert, allow string) error {
		t.Setenv("SEARCHD_LISTEN", listen)
		t.Setenv("SEARCHD_TLS_CERT", cert)
		t.Setenv("SEARCHD_TLS_KEY", cert)
		t.Setenv("SEARCHD_ALLOW_FROM", allow)
		_, err := LoadConfig()
		return err
	}
	if err := load("127.0.0.1:1", "", ""); err != nil {
		t.Errorf("loopback: %v", err)
	}
	if err := load(":1", "c.pem", "192.0.2.1"); err != nil {
		t.Errorf("TLS and allowlist: %v", err)
	}
	if load(":1", "", "192.0.2.1") == nil {
		t.Error("public address without TLS accepted")
	}
	if load(":1", "c.pem", "") == nil {
		t.Error("public address without allowlist accepted")
	}
	t.Setenv("SEARCHD_IMAP_ROOT", "../x")
	if load("127.0.0.1:1", "", "") == nil {
		t.Error("IMAP root outside the mail root accepted")
	}
	t.Setenv("SEARCHD_IMAP_ROOT", "")
	t.Setenv("SEARCHD_TOKEN", "short")
	if load("127.0.0.1:1", "", "") == nil {
		t.Error("short token accepted")
	}
}

// fakeNotmuch is a notmuch command that knows the message m@x, stored in an
// IMAP folder and in an archive, and evil@x, a link out of the mail root.
func fakeNotmuch(t *testing.T) (bin string) {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "mail")
	for name, content := range map[string]string{
		"mail/imap/INBOX/Sub/cur/1:2,S": "Subject: s\r\n\r\nbody\r\n",
		"outside":                       "outside",
	} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "outside"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
root='` + root + `'
for q; do :; done
case "$*" in
config*) echo "$root" ;;
count*) echo 3 ;;
*--output=files*evil*) echo "[\"$root/link\"]" ;;
*--output=files*m@x*) echo "[\"$root/gone\", \"$root/imap/INBOX/Sub/cur/1:2,S\"]" ;;
*--output=files*) echo '[]' ;;
search*) echo '["m@x", "vanished@x"]' ;;
show*) echo "[[[null, [[{\"id\": \"m@x\", \"timestamp\": 5, \"tags\": [\"unread\"], \"filename\": [\"$root/archive/cur/9\", \"$root/imap/INBOX/Sub/cur/1:2,S\"], \"headers\": {\"Subject\": \"s\", \"From\": \"f\"}}, []]]]]]" ;;
*) exit 1 ;;
esac
`
	bin = filepath.Join(dir, "notmuch")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestServer(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	h, err := NewHandler(context.Background(), &Config{Notmuch: fakeNotmuch(t), IMAPRoot: "imap", Token: token})
	if err != nil {
		t.Fatal(err)
	}
	do := func(auth, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for _, auth := range []string{"", token, "Bearer ", "Bearer x" + token} {
		if rec := do(auth, "GET", "/v1/status", ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("auth %q: %d", auth, rec.Code)
		}
	}
	bearer := "Bearer " + token
	if rec := do(bearer, "GET", "/v1/status", ""); strings.TrimSpace(rec.Body.String()) != `{"newest":5}` {
		t.Errorf("status: %d %s", rec.Code, rec.Body)
	}

	rec := do(bearer, "POST", "/v1/search", `{"text":["x"],"limit":10}`)
	var found searchindex.SearchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &found); err != nil {
		t.Fatalf("search: %d %s", rec.Code, rec.Body)
	}
	if found.Total != 3 || len(found.Messages) != 1 {
		t.Fatalf("search = %+v", found)
	}
	m := found.Messages[0]
	want := []searchindex.Folder{{Path: "archive"}, {Path: "INBOX/Sub", IMAP: true}}
	if m.ID != "m@x" || len(m.Folders) != 2 || m.Folders[0] != want[0] || m.Folders[1] != want[1] || m.Size == 0 {
		t.Errorf("message = %+v", m)
	}

	if rec := do(bearer, "POST", "/v1/search", `{"text":["x"],"limit":100000}`); rec.Code != http.StatusBadRequest {
		t.Errorf("huge limit: %d", rec.Code)
	}
	if rec := do(bearer, "POST", "/v1/search", `{"text":["?"],"limit":1}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("unsearchable: %d", rec.Code)
	}
	if rec := do(bearer, "POST", "/v1/match", `{"ids":["m@x"]}`); rec.Code != http.StatusOK {
		t.Errorf("match: %d", rec.Code)
	}
	if rec := do(bearer, "GET", "/v1/message?id=m@x", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "body") {
		t.Errorf("message: %d %s", rec.Code, rec.Body)
	}
	for _, id := range []string{"none@x", "evil@x"} {
		if rec := do(bearer, "GET", "/v1/message?id="+id, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", id, rec.Code, rec.Body)
		}
	}
}
