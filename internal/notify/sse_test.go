package notify

import (
	"bufio"
	"context"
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
		b.ServeHTTP("u1", w, r)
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
