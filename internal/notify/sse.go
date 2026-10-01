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
	// EventMailboxReset tells clients that cached UIDs of a mailbox are no
	// longer valid (UIDVALIDITY changed) and the mailbox must be refetched.
	EventMailboxReset EventType = "mailbox.reset"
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

// MailboxResetData is the payload for mailbox.reset events.
type MailboxResetData struct {
	AccountID   string `json:"account_id"`
	MailboxID   string `json:"mailbox_id"`
	UIDValidity uint32 `json:"uid_validity"`
}

// Address is an email address with optional display name.
type Address struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// Broker dispatches SSE events to connected clients per user.
type Broker struct {
	mu       sync.RWMutex
	clients  map[string][]chan Event // userID -> channels
	shutdown bool
}

func NewBroker() *Broker {
	return &Broker{clients: make(map[string][]chan Event)}
}

// Subscribe registers a channel for the given user.
// The returned function must be called to unsubscribe (e.g. defer unsub()).
// After Shutdown, the returned channel is already closed.
func (b *Broker) Subscribe(userID string) (<-chan Event, func()) {
	ch := make(chan Event, 16)
	b.mu.Lock()
	if b.shutdown {
		b.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	b.clients[userID] = append(b.clients[userID], ch)
	b.mu.Unlock()

	unsub := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		chs := b.clients[userID]
		for i, c := range chs {
			if c == ch {
				// Build a new slice instead of shifting in place, so the
				// backing array is never mutated under a concurrent reader.
				rest := make([]chan Event, 0, len(chs)-1)
				rest = append(rest, chs[:i]...)
				rest = append(rest, chs[i+1:]...)
				if len(rest) == 0 {
					delete(b.clients, userID)
				} else {
					b.clients[userID] = rest
				}
				close(ch)
				break
			}
		}
	}
	return ch, unsub
}

// Publish sends an event to all SSE connections for the given user.
func (b *Broker) Publish(userID string, event Event) {
	// Hold the read lock while sending: channels are only closed under the
	// write lock, so this can never send on a closed channel. Sends are
	// non-blocking, so the lock is held only briefly.
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ch := range b.clients[userID] {
		select {
		case ch <- event:
		default:
			// slow consumer: drop rather than block
		}
	}
}

// Shutdown closes every subscriber channel, which ends all open SSE streams.
// http.Server.Shutdown does not cancel in-flight requests, so without this
// long-lived SSE connections would block graceful shutdown until timeout.
func (b *Broker) Shutdown() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.shutdown = true
	for userID, chs := range b.clients {
		for _, ch := range chs {
			close(ch)
		}
		delete(b.clients, userID)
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

	// Commit the response right away: otherwise headers are only sent with
	// the first event or keepalive (up to 30s later), and proxies/clients
	// may treat the stream as not yet open or time out.
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, ": connected\n\n")
	flusher.Flush()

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
