package handler

import "net/http"

// GET /api/events — SSE endpoint (stub until realtime-events task)
func SSEEvents(w http.ResponseWriter, r *http.Request) {
	stub501(w, r)
}
