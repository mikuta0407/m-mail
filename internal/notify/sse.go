package notify

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// EventType identifies the SSE event type.
type EventType string

const (
	EventMailNew     EventType = "mail.new"
	EventMailMoved   EventType = "mail.moved"
	EventUnreadCount EventType = "unread.count"
	EventFlagsUpdate EventType = "flags.updated"
	EventSyncStatus  EventType = "sync.status"
)

// Event is a single SSE event.
type Event struct {
	Type EventType `json:"type"`
	Data any       `json:"data"`
}

// MailNewData is the payload for mail.new events.
type MailNewData struct {
	AccountID string    `json:"account_id"`
	MailboxID string    `json:"mailbox_id"`
	UID       uint32    `json:"uid"`
	Subject   string    `json:"subject"`
	From      []Address `json:"from"`
	Date      time.Time `json:"date"`
}

// MailMovedData is the payload for mail.moved events.
type MailMovedData struct {
	AccountID       string `json:"account_id"`
	SourceMailboxID string `json:"source_mailbox_id"`
	TargetMailboxID string `json:"target_mailbox_id"`
	UID             uint32 `json:"uid"`
	FilterID        string `json:"filter_id,omitempty"`
	FilterName      string `json:"filter_name,omitempty"`
}

// UnreadCountData is the payload for unread.count events.
type UnreadCountData struct {
	MailboxID   string `json:"mailbox_id"`
	UnreadCount uint32 `json:"unread_count"`
}

// FlagsUpdatedData is the payload for flags.updated events.
type FlagsUpdatedData struct {
	MailboxID string   `json:"mailbox_id"`
	UID       uint32   `json:"uid"`
	Flags     []string `json:"flags"`
}

// SyncStatusData is the payload for sync.status events.
type SyncStatusData struct {
	AccountID string `json:"account_id"`
	Status    string `json:"status"` // "syncing" | "idle" | "error"
	Message   string `json:"message,omitempty"`
}

// Address is an email address with optional display name.
type Address struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// Broker dispatches SSE events to connected clients per user.
type Broker struct {
	mu      sync.RWMutex
	clients map[string][]chan Event // userID -> channels
}

func NewBroker() *Broker {
	return &Broker{clients: make(map[string][]chan Event)}
}

// Subscribe registers a channel for the given user.
// The returned function must be called to unsubscribe (e.g. defer unsub()).
func (b *Broker) Subscribe(userID string) (<-chan Event, func()) {
	ch := make(chan Event, 16)
	b.mu.Lock()
	b.clients[userID] = append(b.clients[userID], ch)
	b.mu.Unlock()

	unsub := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		chs := b.clients[userID]
		for i, c := range chs {
			if c == ch {
				b.clients[userID] = append(chs[:i], chs[i+1:]...)
				close(ch)
				break
			}
		}
		if len(b.clients[userID]) == 0 {
			delete(b.clients, userID)
		}
	}
	return ch, unsub
}

// Publish sends an event to all SSE connections for the given user.
func (b *Broker) Publish(userID string, event Event) {
	b.mu.RLock()
	chs := b.clients[userID]
	b.mu.RUnlock()
	for _, ch := range chs {
		select {
		case ch <- event:
		default:
			// slow consumer: drop rather than block
		}
	}
}

// ServeHTTP handles a `GET /api/events` request as an SSE stream.
// The caller is responsible for authentication before reaching this handler.
func (b *Broker) ServeHTTP(userID string, w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	events, unsub := b.Subscribe(userID)
	defer unsub()

	// Send a comment as a keepalive every 30s
	keepalive := time.NewTicker(30 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			fmt.Fprintf(w, ": keepalive\n\n")
			flusher.Flush()
		case ev, ok := <-events:
			if !ok {
				return
			}
			data, err := json.Marshal(ev.Data)
			if err != nil {
				slog.Error("sse: marshal event data", "error", err)
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data)
			flusher.Flush()
		}
	}
}
