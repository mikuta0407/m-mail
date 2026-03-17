package handler

import "net/http"

// POST /api/send
func SendMessage(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}

// GET /api/outbox/:id
func OutboxGet(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}

// POST /api/drafts
func DraftCreate(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}

// PATCH /api/drafts/:mailboxID/:uid
func DraftUpdate(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}

// DELETE /api/drafts/:mailboxID/:uid
func DraftDelete(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}
