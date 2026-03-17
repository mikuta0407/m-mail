package handler

import "net/http"

// GET /api/accounts/:accountID/mailboxes
func MailboxList(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}
