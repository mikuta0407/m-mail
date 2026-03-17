package handler

import "net/http"

// GET /api/settings/notifications
func NotificationList(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}

// PUT /api/settings/notifications/:mailboxID
func NotificationUpdate(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}
