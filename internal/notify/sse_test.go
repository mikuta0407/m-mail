package notify

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// Concurrent publish and unsubscribe must not panic (send on closed channel)
// or deliver to the wrong subscriber. Run with -race.
func TestBrokerPublishUnsubscribeRace(t *testing.T) {
	b := NewBroker()
	var wg sync.WaitGroup
	stop := make(chan struct{})

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				b.Publish("u1", Event{Type: EventMailNew})
			}
		}
	}()

	for i := 0; i < 2000; i++ {
		_, unsub1 := b.Subscribe("u1")
		_, unsub2 := b.Subscribe("u1")
		unsub1()
		unsub2()
	}
	close(stop)
	wg.Wait()
}

func TestBrokerShutdownClosesSubscribers(t *testing.T) {
	b := NewBroker()
	ch, unsub := b.Subscribe("u1")
	b.Shutdown()
	if _, ok := <-ch; ok {
		t.Fatal("expected channel to be closed after Shutdown")
	}
	unsub() // must not double-close

	late, unsubLate := b.Subscribe("u1")
	if _, ok := <-late; ok {
		t.Fatal("expected subscription after Shutdown to be closed")
	}
	unsubLate()
	b.Publish("u1", Event{Type: EventMailNew}) // must not panic
}

// Headers must be sent as soon as the stream is subscribed, not with the
// first event or keepalive.
func TestServeHTTPFlushesHeadersImmediately(t *testing.T) {
	b := NewBroker()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.ServeHTTP("u1", w, r, nil)
	}))
	defer srv.Close()
	defer b.Shutdown()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("headers not received promptly: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d, content-type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	b.Publish("u1", Event{Type: EventUnreadCount, Data: UnreadCountData{MailboxID: "m1", UnreadCount: 3}})
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if sc.Text() == "event: unread.count" {
			return
		}
	}
	t.Fatalf("event not received: %v", sc.Err())
}

// A subscriber that missed an event is marked, so its stream sends resync.
func TestPublishMarksDroppedSubscriber(t *testing.T) {
	b := NewBroker()
	sub, unsub, err := b.subscribe("u1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unsub()
	for i := 0; i < cap(sub.ch)+1; i++ {
		b.Publish("u1", Event{Type: EventMailNew})
	}
	if !sub.dropped.Load() {
		t.Fatal("overflowing publish did not mark the subscriber")
	}
}

func TestServeHTTPLimitsConnectionsPerUser(t *testing.T) {
	b := NewBroker()
	defer b.Shutdown()
	for i := 0; i < MaxConnectionsPerUser; i++ {
		if _, _, err := b.subscribe("u1", MaxConnectionsPerUser); err != nil {
			t.Fatalf("subscription %d: %v", i, err)
		}
	}
	if _, _, err := b.subscribe("u1", MaxConnectionsPerUser); err != ErrTooManyConnections {
		t.Fatalf("err = %v, want ErrTooManyConnections", err)
	}
	if _, _, err := b.subscribe("u2", MaxConnectionsPerUser); err != nil {
		t.Fatalf("other user: %v", err)
	}
}

// Streams end when the user is disconnected (logout) or, at the next
// keepalive, when authorization no longer holds (revoked session).
func TestServeHTTPEndsOnDisconnectAndRevocation(t *testing.T) {
	old := keepaliveInterval
	keepaliveInterval = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveInterval = old })

	b := NewBroker()
	defer b.Shutdown()
	var revoked sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := r.URL.Query().Get("u")
		b.ServeHTTP(user, w, r, func(context.Context) bool {
			_, gone := revoked.Load(user)
			return !gone
		})
	}))
	defer srv.Close()

	ended := func(user string) <-chan struct{} {
		done := make(chan struct{})
		resp, err := http.Get(srv.URL + "?u=" + user)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			defer close(done)
			defer resp.Body.Close()
			io.Copy(io.Discard, resp.Body)
		}()
		return done
	}

	disconnected := ended("u1")
	revokedDone := ended("u2")
	time.Sleep(50 * time.Millisecond)
	b.DisconnectUser("u1")
	revoked.Store("u2", true)
	for name, ch := range map[string]<-chan struct{}{"disconnect": disconnected, "revocation": revokedDone} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("stream did not end after %s", name)
		}
	}
}
