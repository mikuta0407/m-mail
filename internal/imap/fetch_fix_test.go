package imap

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"
)

func TestPageBoundsNeverOverflows(t *testing.T) {
	cases := []struct {
		page, size, total int
		start, end        int
		ok                bool
	}{
		{1, 50, 120, 0, 50, true},
		{3, 50, 120, 100, 120, true},
		{4, 50, 120, 0, 0, false},
		{0, 50, 120, 0, 0, false},
		{1, 50, 0, 0, 0, false},
		{math.MaxInt, 50, 120, 0, 0, false},
		{math.MaxInt/50 + 2, 50, 120, 0, 0, false},
	}
	for _, tc := range cases {
		start, end, ok := pageBounds(tc.page, tc.size, tc.total)
		if start != tc.start || end != tc.end || ok != tc.ok {
			t.Errorf("pageBounds(%d, %d, %d) = %d, %d, %v", tc.page, tc.size, tc.total, start, end, ok)
		}
	}
}

func TestFetchHeadersHugePage(t *testing.T) {
	s := startServer(t)
	a := s.admin(t)
	appendMsg(t, a, "one")
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	headers, total, _, err := FetchHeaders(context.Background(), c, "INBOX", math.MaxInt/50+2, 50, "date", "desc")
	if err != nil || len(headers) != 0 || total != 1 {
		t.Fatalf("got %d headers, total %d, err %v", len(headers), total, err)
	}
}

func TestBaseSubject(t *testing.T) {
	cases := map[string]string{
		"Hello":                          "Hello",
		"Re: Hello":                      "Hello",
		"RE: re: Fwd: FW: Hello":         "Hello",
		"Re[2]: Hello":                   "Hello",
		"Re [list]: Hello":               "Hello",
		"[ml-name:123] Re: Hello":        "Hello",
		"[Fwd: Hello]":                   "Hello",
		"Hello (fwd)":                    "Hello",
		"Hello (Fwd) (fwd)  ":            "Hello",
		"  Re:   Hello\t  world  ":       "Hello world",
		"[only a blob]":                  "[only a blob]",
		"Rebate offer":                   "Rebate offer",
		"Fwd: [Fwd: Re: Hello (fwd)]":    "Hello",
		"Re: 日本語の件名":                     "日本語の件名",
		"Re:":                            "",
		"Freedom: is not a leader":       "Freedom: is not a leader",
		"Fwd : spaced":                   "spaced",
		"[a] [b] Re: [c] multiple blobs": "multiple blobs",
	}
	for in, want := range cases {
		if got := baseSubject(in); got != want {
			t.Errorf("baseSubject(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSortUIDsMatchesServerSortSemantics(t *testing.T) {
	d1 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	keys := map[imap.UID]sortKeys{
		1: {subject: asciiLower(baseSubject("Re: beta")), date: d2, from: "bob"},
		2: {subject: asciiLower(baseSubject("Alpha")), date: d1, from: "alice"},
		3: {subject: asciiLower(baseSubject("beta")), date: d2, from: "bob"},
		4: {subject: asciiLower(baseSubject("[list] alpha")), date: d1, from: "alice"},
	}
	cases := []struct {
		field, dir string
		want       []imap.UID
	}{
		// Ties are in UID order in both directions, as with
		// SORT (REVERSE key).
		{"subject", "asc", []imap.UID{2, 4, 1, 3}},
		{"subject", "desc", []imap.UID{1, 3, 2, 4}},
		{"date", "asc", []imap.UID{2, 4, 1, 3}},
		{"date", "desc", []imap.UID{1, 3, 2, 4}},
		{"from", "asc", []imap.UID{2, 4, 1, 3}},
		{"from", "desc", []imap.UID{1, 3, 2, 4}},
	}
	for _, tc := range cases {
		uids := []imap.UID{1, 2, 3, 4}
		sortUIDs(uids, keys, tc.field, tc.dir)
		if !slices.Equal(uids, tc.want) {
			t.Errorf("sortUIDs(%s %s) = %v, want %v", tc.field, tc.dir, uids, tc.want)
		}
	}
}

func TestSearchTerms(t *testing.T) {
	cases := map[string][]string{
		"":                       nil,
		"  hello  ":              {"hello"},
		"hello world":            {"hello", "world"},
		`"exact phrase" other`:   {"exact phrase", "other"},
		`a "unterminated phrase`: {"a", "unterminated phrase"},
		"全角　スペース":                {"全角", "スペース"},
		`"" empty`:               {"empty"},
	}
	for in, want := range cases {
		if got := SearchTerms(in); !slices.Equal(got, want) {
			t.Errorf("SearchTerms(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildSearchCriteria(t *testing.T) {
	since := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	before := time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC)
	sc := buildSearchCriteria(SearchCriteria{
		Query: `meeting "next week"`, From: "alice", To: "bob", Subject: "re plan",
		Since: since, Before: before,
	})
	if !slices.Equal(sc.Text, []string{"meeting", "next week"}) {
		t.Errorf("Text = %q", sc.Text)
	}
	if len(sc.Header) != 3 || sc.Header[0].Key != "From" || sc.Header[1].Value != "re" || sc.Header[2].Value != "plan" {
		t.Errorf("Header = %+v", sc.Header)
	}
	if len(sc.Or) != 1 || sc.Or[0][0].Header[0].Key != "To" || sc.Or[0][1].Header[0].Key != "Cc" {
		t.Errorf("Or = %+v", sc.Or)
	}
	if !sc.SentSince.Equal(since) || !sc.SentBefore.Equal(before) || !sc.Since.IsZero() || !sc.Before.IsZero() {
		t.Errorf("dates: sentsince %v sentbefore %v since %v before %v", sc.SentSince, sc.SentBefore, sc.Since, sc.Before)
	}
	if !slices.Contains(sc.NotFlag, imap.FlagDeleted) {
		t.Errorf("NotFlag = %v, want \\Deleted excluded", sc.NotFlag)
	}
}

func TestSearchMessagesMultiWordAndCc(t *testing.T) {
	s := startServer(t)
	a := s.admin(t)
	appendDated(t, a, "quarterly budget review", time.Date(2024, 3, 10, 9, 0, 0, 0, time.UTC))
	appendDated(t, a, "budget", time.Date(2024, 3, 11, 9, 0, 0, 0, time.UTC))
	appendDated(t, a, "review of the quarterly budget", time.Date(2024, 3, 20, 9, 0, 0, 0, time.UTC))

	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()
	subjects := func(crit SearchCriteria) []string {
		t.Helper()
		headers, total, _, err := SearchMessages(ctx, c, "INBOX", crit, SearchOptions{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, h := range headers {
			out = append(out, h.Subject)
		}
		if total != len(out) {
			t.Errorf("total %d, got %d results", total, len(out))
		}
		return out
	}
	if got := subjects(SearchCriteria{Query: "quarterly review"}); strings.Join(got, "|") != "review of the quarterly budget|quarterly budget review" {
		t.Errorf("multi-word query = %q", got)
	}
	if got := subjects(SearchCriteria{Query: `"quarterly budget"`}); strings.Join(got, "|") != "review of the quarterly budget|quarterly budget review" {
		t.Errorf("phrase query = %q", got)
	}
	if got := subjects(SearchCriteria{Query: `"budget review"`}); strings.Join(got, "|") != "quarterly budget review" {
		t.Errorf("phrase query = %q", got)
	}
	// Date header based: Since includes its day, Before excludes its day.
	got := subjects(SearchCriteria{Query: "budget", Since: time.Date(2024, 3, 11, 0, 0, 0, 0, time.UTC), Before: time.Date(2024, 3, 20, 0, 0, 0, 0, time.UTC)})
	if strings.Join(got, "|") != "budget" {
		t.Errorf("date range = %q", got)
	}
	if got := subjects(SearchCriteria{To: testUser}); len(got) != 3 {
		t.Errorf("To search = %q", got)
	}
}
