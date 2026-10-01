package notify

import (
	"sync"
	"testing"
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
