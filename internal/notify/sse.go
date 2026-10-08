package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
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
	// EventMailboxesChanged tells clients that the mailbox list of an
	// account changed on the server (mailboxes added, removed or their
	// attributes changed) and must be refetched.
	EventMailboxesChanged EventType = "mailboxes.changed"
	// EventMailNewBatch replaces the individual mail.new events of one
	// check when more than a few messages arrived in a mailbox at once, so
	// clients show a single "N new messages" notification.
	EventMailNewBatch EventType = "mail.new_batch"
	// EventFilterRunDone reports the result of an asynchronous filter run
	// (POST /api/filters/{id}/run).
	EventFilterRunDone EventType = "filter.run_done"
	// EventFilterRunAllDone reports the totals of a run of all enabled
	// filters (POST /api/filters/run-all), after its filter.run_done events.
	EventFilterRunAllDone EventType = "filter.run_all_done"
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

// MailNewBatchData is the payload for mail.new_batch events.
type MailNewBatchData struct {
	AccountID string `json:"account_id"`
	MailboxID string `json:"mailbox_id"`
	Count     int    `json:"count"`
}

// FilterRunDoneData is the payload for filter.run_done events.
type FilterRunDoneData struct {
	FilterID string `json:"filter_id"`
	Scanned  int    `json:"scanned"`
	Matched  int    `json:"matched"`
	Moved    int    `json:"moved"`
	// Skipped counts matching messages the server refused to move.
	Skipped int    `json:"skipped"`
	Error   string `json:"error,omitempty"`
	// RunAll is set when the run is part of a run of all enabled filters.
	RunAll bool `json:"run_all,omitempty"`
}

// FilterRunAllDoneData is the payload for filter.run_all_done events.
type FilterRunAllDoneData struct {
	Filters int `json:"filters"`
	Scanned int `json:"scanned"`
	Matched int `json:"matched"`
	Moved   int `json:"moved"`
	Skipped int `json:"skipped"`
	// Failed counts the runs that stopped early or could not start.
	Failed int `json:"failed"`
}

// MailMovedData is the payload for mail.moved events.
type MailMovedData struct {
	AccountID       string `json:"account_id"`
	SourceMailboxID string `json:"source_mailbox_id"`
	TargetMailboxID string `json:"target_mailbox_id"`
	// UID is the moved message's UID in the source mailbox; 0 for a bulk
	// move of Count messages (a filter run), whose UIDs are not listed.
	UID        uint32 `json:"uid"`
	Count      int    `json:"count,omitempty"`
	FilterID   string `json:"filter_id,omitempty"`
	FilterName string `json:"filter_name,omitempty"`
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

// MailboxesChangedData is the payload for mailboxes.changed events.
type MailboxesChangedData struct {
	AccountID string `json:"account_id"`
}

// Address is an email address with optional display name.
type Address struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// EventResync tells a client that events for it were dropped (it read too
// slowly), so it must refetch everything instead of relying on events.
const EventResync EventType = "resync"

// MaxConnectionsPerUser bounds the concurrent SSE streams of one user.
const MaxConnectionsPerUser = 10

// ErrTooManyConnections is returned when a user has MaxConnectionsPerUser
// streams open already.
var ErrTooManyConnections = errors.New("notify: too many SSE connections")

// subscriber is one SSE connection.
type subscriber struct {
	ch chan Event
	// dropped is set when an event could not be queued for this subscriber.
	dropped atomic.Bool
}

// Broker dispatches SSE events to connected clients per user.
type Broker struct {
	mu       sync.RWMutex
	clients  map[string][]*subscriber // userID -> connections
	shutdown bool
}

func NewBroker() *Broker {
	return &Broker{clients: make(map[string][]*subscriber)}
}

// Subscribe registers a channel for the given user.
// The returned function must be called to unsubscribe (e.g. defer unsub()).
// After Shutdown or DisconnectUser, the returned channel is closed.
func (b *Broker) Subscribe(userID string) (<-chan Event, func()) {
	sub, unsub, _ := b.subscribe(userID, 0)
	return sub.ch, unsub
}

// subscribe registers a subscriber. With limit > 0, it fails if the user
// already has limit subscribers.
func (b *Broker) subscribe(userID string, limit int) (*subscriber, func(), error) {
	sub := &subscriber{ch: make(chan Event, 16)}
	b.mu.Lock()
	if b.shutdown {
		b.mu.Unlock()
		close(sub.ch)
		return sub, func() {}, nil
	}
	if limit > 0 && len(b.clients[userID]) >= limit {
		b.mu.Unlock()
		return nil, nil, ErrTooManyConnections
	}
	b.clients[userID] = append(b.clients[userID], sub)
	b.mu.Unlock()

	unsub := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		subs := b.clients[userID]
		for i, c := range subs {
			if c == sub {
				// Build a new slice instead of shifting in place, so the
				// backing array is never mutated under a concurrent reader.
				rest := make([]*subscriber, 0, len(subs)-1)
				rest = append(rest, subs[:i]...)
				rest = append(rest, subs[i+1:]...)
				if len(rest) == 0 {
					delete(b.clients, userID)
				} else {
					b.clients[userID] = rest
				}
				close(sub.ch)
				break
			}
		}
	}
	return sub, unsub, nil
}

// Publish sends an event to all SSE connections for the given user.
func (b *Broker) Publish(userID string, event Event) {
	// Hold the read lock while sending: channels are only closed under the
	// write lock, so this can never send on a closed channel. Sends are
	// non-blocking, so the lock is held only briefly.
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, sub := range b.clients[userID] {
		select {
		case sub.ch <- event:
		default:
			// Slow consumer: drop rather than block, and have the
			// connection tell its client to resync.
			sub.dropped.Store(true)
		}
	}
}

// DisconnectUser ends every SSE stream of the user, e.g. when their sessions
// are revoked by logout.
func (b *Broker) DisconnectUser(userID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, sub := range b.clients[userID] {
		close(sub.ch)
	}
	delete(b.clients, userID)
}

// Shutdown closes every subscriber channel, which ends all open SSE streams.
// http.Server.Shutdown does not cancel in-flight requests, so without this
// long-lived SSE connections would block graceful shutdown until timeout.
func (b *Broker) Shutdown() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.shutdown = true
	for userID, subs := range b.clients {
		for _, sub := range subs {
			close(sub.ch)
		}
		delete(b.clients, userID)
	}
}

// keepaliveInterval is how often an idle stream gets a keepalive comment
// (and its authorization is re-checked). A variable so tests can shorten it.
var keepaliveInterval = 30 * time.Second

// ServeHTTP handles a `GET /api/events` request as an SSE stream.
// The caller is responsible for authentication before reaching this handler;
// authorized, if non-nil, is re-checked with every keepalive and the stream
// ends once it returns false (e.g. the session was revoked).
func (b *Broker) ServeHTTP(userID string, w http.ResponseWriter, r *http.Request, authorized func(context.Context) bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	sub, unsub, err := b.subscribe(userID, MaxConnectionsPerUser)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"error":"too many open event streams","code":"TOO_MANY_CONNECTIONS"}`))
		return
	}
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Commit the response right away: otherwise headers are only sent with
	// the first event or keepalive (up to 30s later), and proxies/clients
	// may treat the stream as not yet open or time out.
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, ": connected\n\n")
	flusher.Flush()

	keepalive := time.NewTicker(keepaliveInterval)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			if authorized != nil && !authorized(r.Context()) {
				return
			}
			fmt.Fprintf(w, ": keepalive\n\n")
		case ev, ok := <-sub.ch:
			if !ok {
				return
			}
			data, err := json.Marshal(ev.Data)
			if err != nil {
				slog.Error("sse: marshal event data", "error", err)
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data)
		}
		if sub.dropped.Swap(false) {
			fmt.Fprintf(w, "event: %s\ndata: {}\n\n", EventResync)
		}
		flusher.Flush()
	}
}
