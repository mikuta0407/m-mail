package handler

import "net/http"

// GET /api/mailboxes/:mailboxID/messages
func MessageList(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}

// GET /api/mailboxes/:mailboxID/messages/:uid
func MessageGet(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}

// GET /api/mailboxes/:mailboxID/messages/:uid/attachments/:partID
func AttachmentGet(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}

// GET /api/mailboxes/:mailboxID/messages/:uid/inline/:cid
func InlineGet(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}

// PATCH /api/mailboxes/:mailboxID/messages/:uid/flags
func FlagsUpdate(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}
