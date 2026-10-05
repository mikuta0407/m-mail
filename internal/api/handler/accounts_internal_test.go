package handler

import (
	"testing"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

func TestNeedsIMAPRestart(t *testing.T) {
	cur := db.Account{
		DisplayName: "Work", SenderName: "Me", EmailAddress: "me@example.com",
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 465, SMTPTLS: "tls",
		Username: "me",
	}
	same := db.UpdateAccountParams{
		DisplayName: cur.DisplayName, SenderName: cur.SenderName, EmailAddress: cur.EmailAddress,
		IMAPHost: cur.IMAPHost, IMAPPort: cur.IMAPPort, IMAPTLS: cur.IMAPTLS,
		SMTPHost: cur.SMTPHost, SMTPPort: cur.SMTPPort, SMTPTLS: cur.SMTPTLS,
		Username: cur.Username,
	}
	cases := []struct {
		name string
		edit func(*db.UpdateAccountParams)
		want bool
	}{
		{"nothing", func(*db.UpdateAccountParams) {}, false},
		{"label", func(p *db.UpdateAccountParams) { p.DisplayName = "Home" }, false},
		{"sender name", func(p *db.UpdateAccountParams) { p.SenderName = "Someone" }, false},
		{"address", func(p *db.UpdateAccountParams) { p.EmailAddress = "alias@example.com" }, false},
		{"smtp only", func(p *db.UpdateAccountParams) { p.SMTPPort = 587; p.SMTPTLS = "starttls"; p.Password = "" }, false},
		{"password", func(p *db.UpdateAccountParams) { p.Password = "secret" }, true},
		{"imap host", func(p *db.UpdateAccountParams) { p.IMAPHost = "other.example.com" }, true},
		{"imap port", func(p *db.UpdateAccountParams) { p.IMAPPort = 143 }, true},
		{"imap tls", func(p *db.UpdateAccountParams) { p.IMAPTLS = "starttls" }, true},
		{"username", func(p *db.UpdateAccountParams) { p.Username = "me2" }, true},
	}
	for _, c := range cases {
		req := same
		c.edit(&req)
		if got := needsIMAPRestart(cur, req); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
