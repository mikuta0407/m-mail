package imap

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	dbpkg "github.com/mikuta0407/m-mail/db"
	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

const (
	testUser = "user@example.com"
	testPass = "secret"
)

// trackingListener records accepted connections so tests can simulate a
// network drop by closing them server-side.
type trackingListener struct {
	net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func (l *trackingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.mu.Lock()
		l.conns = append(l.conns, c)
		l.mu.Unlock()
	}
	return c, err
}

func (l *trackingListener) dropAll() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.conns {
		c.Close()
	}
	l.conns = nil
}

type testServer struct {
	host, port string
	ln         *trackingListener
}

func startServer(t *testing.T) *testServer {
	t.Helper()
	mem := imapmemserver.New()
	user := imapmemserver.NewUser(testUser, testPass)
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	mem.AddUser(user)

	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps: imap.CapSet{
			imap.CapIMAP4rev1: {},
			imap.CapIdle:      {},
			imap.CapUIDPlus:   {},
		},
		InsecureAuth: true,
		Logger:       nopLogger{},
	})
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := &trackingListener{Listener: raw}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	host, port, _ := net.SplitHostPort(raw.Addr().String())
	return &testServer{host: host, port: port, ln: ln}
}

type nopLogger struct{}

func (nopLogger) Printf(string, ...any) {}

// admin returns a separate raw connection used to manipulate the mailbox.
func (s *testServer) admin(t *testing.T) *imapclient.Client {
	t.Helper()
	c, err := dial(connectParams{host: s.host, port: s.port, tlsMode: "none", username: testUser, password: testPass}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func appendMsg(t *testing.T, c *imapclient.Client, subject string) {
	t.Helper()
	raw := fmt.Sprintf("From: a@example.com\r\nTo: %s\r\nSubject: %s\r\n\r\nbody\r\n", testUser, subject)
	cmd := c.Append("INBOX", int64(len(raw)), nil)
	if _, err := cmd.Write([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestClientReconnectsAfterConnectionDrop(t *testing.T) {
	s := startServer(t)
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()

	if err := c.Ping(ctx); err != nil {
		t.Fatalf("first ping: %v", err)
	}
	s.ln.dropAll()

	// Must recover transparently: no error surfaced to the caller.
	deadline := time.Now().Add(5 * time.Second)
	var err error
	for time.Now().Before(deadline) {
		if err = c.Ping(ctx); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("ping after drop never recovered: %v", err)
}

func TestClientCloseIsFinal(t *testing.T) {
	s := startServer(t)
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	if err := c.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := c.Ping(context.Background()); !errors.Is(err, ErrClientClosed) {
		t.Fatalf("err = %v, want ErrClientClosed", err)
	}
}

func TestClientDoHonoursContextWhileWaiting(t *testing.T) {
	s := startServer(t)
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()

	release := make(chan struct{})
	started := make(chan struct{})
	go c.Do(context.Background(), func(*imapclient.Client) error {
		close(started)
		<-release
		return nil
	})
	<-started
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := c.Ping(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
}

// idleHarness runs IDLELoop for INBOX and collects mail.new subjects.
type idleHarness struct {
	events <-chan notify.Event
}

func startIDLE(t *testing.T, s *testServer) *idleHarness {
	t.Helper()
	database, err := db.New(":memory:", dbpkg.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	broker := notify.NewBroker()
	events, unsub := broker.Subscribe("u1")
	t.Cleanup(unsub)

	var port int
	fmt.Sscanf(s.port, "%d", &port)
	cfg := IDLEConfig{
		Account: db.AccountWithSecret{Account: db.Account{
			ID: "acc1", IMAPHost: s.host, IMAPPort: port, IMAPTLS: "none", Username: testUser,
		}},
		Mailbox:  db.Mailbox{ID: "mb1", Name: "INBOX"},
		UserID:   "u1",
		Password: testPass,
		Broker:   broker,
		Database: database,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		IDLELoop(ctx, cfg)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	h := &idleHarness{events: events}
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.SyncStatusData)
		return ev.Type == notify.EventSyncStatus && ok && d.Status == "idle"
	}, "initial idle status")
	return h
}

func (h *idleHarness) waitFor(t *testing.T, match func(notify.Event) bool, what string) notify.Event {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev := <-h.events:
			if match(ev) {
				return ev
			}
		case <-timeout:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (h *idleHarness) waitMailNew(t *testing.T, subject string) {
	t.Helper()
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.MailNewData)
		return ev.Type == notify.EventMailNew && ok && d.Subject == subject
	}, "mail.new "+subject)
}

// Old behaviour compared message counts, so an expunge followed by a new
// message (count 3 → 2 → 3) produced no notification.
func TestIDLEDetectsNewMailAfterExpunge(t *testing.T) {
	s := startServer(t)
	a := s.admin(t)
	for i := 1; i <= 3; i++ {
		appendMsg(t, a, fmt.Sprintf("old %d", i))
	}
	h := startIDLE(t, s)

	if _, err := a.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	var seq imap.SeqSet
	seq.AddNum(1)
	if err := a.Store(seq, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.Expunge().Close(); err != nil {
		t.Fatal(err)
	}
	appendMsg(t, a, "fresh")

	h.waitMailNew(t, "fresh")
}

// Old behaviour blocked forever on a dropped IDLE connection; it must now
// reconnect and report mail that arrived while it was down.
func TestIDLEReconnectsAndCatchesUp(t *testing.T) {
	old := idleRetryDelay
	idleRetryDelay = 200 * time.Millisecond
	t.Cleanup(func() { idleRetryDelay = old })

	s := startServer(t)
	h := startIDLE(t, s)

	s.ln.dropAll()
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.SyncStatusData)
		return ev.Type == notify.EventSyncStatus && ok && d.Status == "error"
	}, "error status after drop")

	a := s.admin(t)
	appendMsg(t, a, "while down")
	h.waitMailNew(t, "while down")
}

func TestSortedUIDsLocalFallbackUsesCache(t *testing.T) {
	s := startServer(t)
	a := s.admin(t)
	for _, subj := range []string{"banana", "apple", "cherry"} {
		appendMsg(t, a, subj)
	}

	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	headers, total, err := FetchHeaders(context.Background(), c, "INBOX", 1, 50, "subject", "asc")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range headers {
		got = append(got, h.Subject)
	}
	if total != 3 || strings.Join(got, ",") != "apple,banana,cherry" {
		t.Fatalf("got %v (total %d)", got, total)
	}
	if n := len(c.sortCache["INBOX"].keys); n != 3 {
		t.Fatalf("cache has %d entries, want 3", n)
	}

	appendMsg(t, a, "aardvark")
	headers, _, err = FetchHeaders(context.Background(), c, "INBOX", 1, 50, "subject", "desc")
	if err != nil {
		t.Fatal(err)
	}
	if headers[len(headers)-1].Subject != "aardvark" || headers[0].Subject != "cherry" {
		t.Fatalf("unexpected desc order: first %q last %q", headers[0].Subject, headers[len(headers)-1].Subject)
	}
}
