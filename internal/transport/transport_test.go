package transport

// Ports of the Python SDK's tests/wire/test_wire_reconnect.py and
// test_wire_auth_rejected.py (the connection machinery; the framing of each
// wire shape is tested in package wire), plus what Python leaves untested:
// the exact backoff schedule, jitter, the connect timeout, and the headers
// sent per attempt. Waits run on a fake clock; real sockets on localhost.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/voqalize/voqalize-go/internal/clock"
)

const failsafe = 5 * time.Second

func TestMain(m *testing.M) {
	if os.Getenv("VOQALIZE_TEST_LOG") == "" {
		slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	os.Exit(m.Run())
}

type permanentErr struct {
	code   int
	reason string
}

func (e *permanentErr) Error() string { return fmt.Sprintf("permanent %d %s", e.code, e.reason) }

type authErr struct{ status int }

func (e *authErr) Error() string { return fmt.Sprintf("auth %d", e.status) }

var errClosed = errors.New("closed")

func testErrors() Errors {
	return Errors{
		Permanent: func(code int, reason string) error { return &permanentErr{code, reason} },
		Auth:      func(status int) error { return &authErr{status} },
		Closed:    errClosed,
	}
}

// server is a localhost WebSocket server whose handler the test supplies per
// connection (by attempt number, from 1). It records every request.
type server struct {
	t   *testing.T
	srv *httptest.Server
	url string

	mu       sync.Mutex
	attempts int
	headers  []http.Header
	changed  chan struct{}
}

func newServer(t *testing.T, handle func(n int, w http.ResponseWriter, r *http.Request)) *server {
	s := &server{t: t, changed: make(chan struct{})}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.attempts++
		n := s.attempts
		s.headers = append(s.headers, r.Header.Clone())
		close(s.changed)
		s.changed = make(chan struct{})
		s.mu.Unlock()
		handle(n, w, r)
	}))
	t.Cleanup(s.srv.Close)
	s.url = "ws" + strings.TrimPrefix(s.srv.URL, "http")
	return s
}

func (s *server) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attempts
}

// awaitAttempts waits until n requests arrived.
func (s *server) awaitAttempts(n int) {
	s.t.Helper()
	deadline := time.NewTimer(failsafe)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		got, ch := s.attempts, s.changed
		s.mu.Unlock()
		if got >= n {
			return
		}
		select {
		case <-ch:
		case <-deadline.C:
			s.t.Fatalf("timed out waiting for %d attempts (got %d)", n, got)
		}
	}
}

func accept(t *testing.T, w http.ResponseWriter, r *http.Request) *websocket.Conn {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		t.Errorf("accept: %v", err)
		return nil
	}
	return ws
}

// recClock is a fake clock that counts the timers made per duration, so a
// test can wait for one wait in particular (the connect timeout's timer is
// pending too while a dial is in flight).
type recClock struct {
	*clock.Fake
	mu      sync.Mutex
	made    map[time.Duration]int
	changed chan struct{}
}

func newRecClock() *recClock {
	return &recClock{Fake: clock.NewFake(time.Unix(0, 0)), made: map[time.Duration]int{}, changed: make(chan struct{})}
}

func (c *recClock) NewTimer(d time.Duration) clock.Timer {
	tm := c.Fake.NewTimer(d)
	c.mu.Lock()
	c.made[d]++
	close(c.changed)
	c.changed = make(chan struct{})
	c.mu.Unlock()
	return tm
}

// await waits until n timers of duration d were made.
func (c *recClock) await(t *testing.T, d time.Duration, n int) {
	t.Helper()
	deadline := time.NewTimer(failsafe)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		got, ch := c.made[d], c.changed
		c.mu.Unlock()
		if got >= n {
			return
		}
		select {
		case <-ch:
		case <-deadline.C:
			t.Fatalf("timed out waiting for timer #%d of %v (made %d)", n, d, got)
		}
	}
}

func config(url string, clk clock.Clock) Config {
	return Config{
		URL:               url,
		InitialBackoff:    DefaultInitialBackoff,
		MaxBackoff:        DefaultMaxBackoff,
		BackoffMultiplier: DefaultBackoffMultiplier,
		BackoffJitter:     0,
		ConnectTimeout:    DefaultConnectTimeout,
		Errors:            testErrors(),
		Clock:             clk,
	}
}

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), failsafe)
	t.Cleanup(cancel)
	return ctx
}

// awaitDrop waits until the live socket's reader has seen it end (the drop
// not yet acted on), so a Send cannot race the far side's close.
func awaitDrop(t *testing.T, c *Conn) {
	t.Helper()
	c.mu.Lock()
	s := c.cur
	c.mu.Unlock()
	if s == nil {
		t.Fatal("no live socket")
	}
	select {
	case <-s.dead:
	case <-time.After(failsafe):
		t.Fatal("the socket did not end")
	}
}

// test_reconnect_on_transient_close_and_fires_callback: the first connection
// sends a payload and closes 4001; Recv still returns the payload, the next
// Send acts on the drop (no Recv is in progress, as in Python's writer),
// reconnects, OnReconnect runs once, and the message goes out on the new
// socket, after OnReconnect returned.
func TestReconnectOnTransientCloseFiresCallback(t *testing.T) {
	got := make(chan []byte, 1)
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		ws := accept(t, w, r)
		if n == 1 {
			_ = ws.Write(context.Background(), websocket.MessageBinary, []byte("first-payload"))
			_ = ws.Close(CloseAgentGone, "agent_gone")
			return
		}
		_, data, err := ws.Read(context.Background())
		if err == nil {
			got <- data
		}
		_, _, _ = ws.Read(context.Background()) // hold open until the client closes
	})
	reconnected := make(chan struct{}, 4)
	cfg := config(srv.url, clock.NewFake(time.Unix(0, 0)))
	cfg.OnReconnect = func(context.Context) error { reconnected <- struct{}{}; return nil }
	c := New(cfg)
	defer c.Close()
	ctx := ctxT(t)
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	msg, err := c.Recv(ctx)
	if err != nil || string(msg) != "first-payload" {
		t.Fatalf("Recv = %q, %v", msg, err)
	}
	awaitDrop(t, c)
	if n := srv.count(); n != 1 {
		t.Fatalf("reconnected before anything acted on the drop: connections = %d", n)
	}
	if err := c.Send(ctx, []byte("second")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reconnected:
	default:
		t.Fatal("Send returned before OnReconnect ran")
	}
	select {
	case data := <-got:
		if string(data) != "second" {
			t.Fatalf("server got %q", data)
		}
	case <-ctx.Done():
		t.Fatal("the second connection got nothing")
	}
	if n := srv.count(); n != 2 {
		t.Fatalf("connections = %d, want 2", n)
	}
	if len(reconnected) != 0 {
		t.Fatal("OnReconnect ran more than once")
	}
}

// A Send on a dropped socket reconnects (no Recv is in progress), waits
// through the failed attempts, and goes out on the new socket.
func TestSendWaitsThroughReconnect(t *testing.T) {
	got := make(chan []byte, 1)
	release := make(chan struct{})
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 2 {
			http.Error(w, "not yet", http.StatusBadGateway)
			return
		}
		ws := accept(t, w, r)
		if n == 1 {
			<-release
			_ = ws.Close(CloseAgentGone, "")
			return
		}
		_, data, err := ws.Read(context.Background())
		if err == nil {
			got <- data
		}
		_, _, _ = ws.Read(context.Background())
	})
	clk := newRecClock()
	c := New(config(srv.url, clk))
	defer c.Close()
	ctx := ctxT(t)
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	close(release)
	awaitDrop(t, c)
	sent := make(chan error, 1)
	go func() { sent <- c.Send(ctx, []byte("queued")) }()
	clk.await(t, DefaultInitialBackoff, 1) // attempt 2 failed: disconnected, waiting
	clk.Advance(DefaultInitialBackoff)
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if data := <-got; string(data) != "queued" {
		t.Fatalf("server got %q", data)
	}
}

// test_permanent_close_on_4000: a 4000 close fails Recv and Send with the
// permanent error, and nothing reconnects.
func TestPermanentCloseOn4000(t *testing.T) {
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		ws := accept(t, w, r)
		_ = ws.Close(CloseNoAgent, "no_agent")
	})
	clk := newRecClock()
	c := New(config(srv.url, clk))
	defer c.Close()
	ctx := ctxT(t)
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := c.Recv(ctx)
	var pe *permanentErr
	if !errors.As(err, &pe) || pe.code != 4000 || pe.reason != "no_agent" {
		t.Fatalf("Recv err = %v, want permanent 4000 no_agent", err)
	}
	if err := c.Send(ctx, []byte("x")); !errors.As(err, &pe) {
		t.Fatalf("Send err = %v, want permanent", err)
	}
	clk.mu.Lock()
	waits := clk.made[DefaultInitialBackoff]
	clk.mu.Unlock()
	if waits != 0 {
		t.Fatal("a reconnect wait was started")
	}
	if n := srv.count(); n != 1 {
		t.Fatalf("connections = %d, want 1", n)
	}
}

// test_backoff_grows_when_no_server, made exact: waits of 50, 100, 200, 200
// ms (multiplier 2, capped at 200, no jitter) between failing attempts, and
// none sooner.
func TestBackoffGrowsAndCaps(t *testing.T) {
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	})
	clk := newRecClock()
	cfg := config(srv.url, clk)
	cfg.InitialBackoff = 50 * time.Millisecond
	cfg.MaxBackoff = 200 * time.Millisecond
	c := New(cfg)
	defer c.Close()
	ctx, cancel := context.WithCancel(ctxT(t))
	done := make(chan error, 1)
	go func() { done <- c.Start(ctx) }()

	seen := map[time.Duration]int{}
	for i, wait := range []time.Duration{50, 100, 200, 200} {
		wait *= time.Millisecond
		seen[wait]++
		clk.await(t, wait, seen[wait])
		clk.Advance(wait - time.Millisecond)
		if n := srv.count(); n != i+1 {
			t.Fatalf("attempt %d came before its %dms wait", n, wait)
		}
		clk.Advance(time.Millisecond)
	}
	srv.awaitAttempts(5)
	clk.await(t, 200*time.Millisecond, 3)
	select {
	case err := <-done:
		t.Fatalf("Start returned %v while the server is down", err)
	default:
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Start = %v, want context.Canceled", err)
	}
}

// Jitter varies each wait by up to ± BackoffJitter of it.
func TestJitter(t *testing.T) {
	for _, tc := range []struct {
		r    float64
		want time.Duration
	}{{0, 90 * time.Millisecond}, {0.5, 100 * time.Millisecond}, {0.75, 105 * time.Millisecond}} {
		c := New(Config{BackoffJitter: 0.1, Rand: func() float64 { return tc.r }})
		if got := c.jitter(100 * time.Millisecond); got != tc.want {
			t.Errorf("jitter(100ms) with rand %v = %v, want %v", tc.r, got, tc.want)
		}
	}
	c := New(Config{BackoffJitter: 0, Rand: func() float64 { return 0 }})
	if got := c.jitter(100 * time.Millisecond); got != 100*time.Millisecond {
		t.Errorf("no jitter: %v", got)
	}
}

// test_start_raises_instead_of_retrying: 401 and 403 are terminal at once.
func TestAuthRejectedIsTerminal(t *testing.T) {
	for _, status := range []int{401, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
				http.Error(w, "no", status)
			})
			clk := clock.NewFake(time.Unix(0, 0))
			c := New(config(srv.url, clk))
			defer c.Close()
			err := c.Start(ctxT(t))
			var ae *authErr
			if !errors.As(err, &ae) || ae.status != status {
				t.Fatalf("Start = %v, want auth %d", err, status)
			}
			if srv.count() != 1 || clk.Pending() != 0 {
				t.Fatalf("retried: attempts %d, timers %d", srv.count(), clk.Pending())
			}
			// And it stays terminal.
			if _, err := c.Recv(ctxT(t)); !errors.As(err, &ae) {
				t.Fatalf("Recv = %v", err)
			}
		})
	}
}

// test_a_server_that_is_merely_down_still_retries: other statuses, and a
// refused TCP connection, are retried.
func TestOtherFailuresRetry(t *testing.T) {
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if n < 3 {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		ws := accept(t, w, r)
		_, _, _ = ws.Read(context.Background())
	})
	clk := newRecClock()
	c := New(config(srv.url, clk))
	defer c.Close()
	done := make(chan error, 1)
	go func() { done <- c.Start(ctxT(t)) }()
	for i, wait := range []time.Duration{100 * time.Millisecond, 200 * time.Millisecond} {
		clk.await(t, wait, 1)
		if n := srv.count(); n != i+1 {
			t.Fatalf("attempts = %d, want %d", n, i+1)
		}
		clk.Advance(wait)
	}
	if err := <-done; err != nil {
		t.Fatalf("Start = %v", err)
	}

	// Nothing listening: retried, never terminal.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	clk2 := newRecClock()
	c2 := New(config("ws://"+addr+"/agent", clk2))
	ctx, cancel := context.WithCancel(ctxT(t))
	done2 := make(chan error, 1)
	go func() { done2 <- c2.Start(ctx) }()
	for _, wait := range []time.Duration{100, 200, 400} {
		clk2.await(t, wait*time.Millisecond, 1)
		clk2.Advance(wait * time.Millisecond)
	}
	cancel()
	if err := <-done2; !errors.Is(err, context.Canceled) {
		t.Fatalf("Start = %v, want context.Canceled", err)
	}
	c2.Close()
}

// A connect attempt that hangs is abandoned after ConnectTimeout (on the
// clock) and retried.
func TestConnectTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 1 {
			select { // never answer the first upgrade
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		ws := accept(t, w, r)
		_, _, _ = ws.Read(context.Background())
	})
	defer close(release)
	clk := newRecClock()
	cfg := config(srv.url, clk)
	cfg.ConnectTimeout = 3 * time.Second
	c := New(cfg)
	defer c.Close()
	done := make(chan error, 1)
	go func() { done <- c.Start(ctxT(t)) }()
	srv.awaitAttempts(1)
	clk.Advance(3 * time.Second) // the attempt times out
	clk.await(t, DefaultInitialBackoff, 1)
	clk.Advance(DefaultInitialBackoff)
	if err := <-done; err != nil {
		t.Fatalf("Start = %v", err)
	}
	if n := srv.count(); n != 2 {
		t.Fatalf("attempts = %d, want 2", n)
	}
}

// Headers go with every attempt, HeadersProvider's merged over them and
// called anew per attempt.
func TestHeadersPerAttempt(t *testing.T) {
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 1 {
			http.Error(w, "later", http.StatusBadGateway)
			return
		}
		ws := accept(t, w, r)
		_, _, _ = ws.Read(context.Background())
	})
	clk := newRecClock()
	cfg := config(srv.url, clk)
	cfg.Headers = map[string]string{"X-Agent-Version": "1.0.0", "Authorization": "static"}
	calls := 0
	cfg.HeadersProvider = func() map[string]string {
		calls++
		return map[string]string{"Authorization": fmt.Sprintf("Bearer t%d", calls)}
	}
	c := New(cfg)
	defer c.Close()
	done := make(chan error, 1)
	go func() { done <- c.Start(ctxT(t)) }()
	clk.await(t, DefaultInitialBackoff, 1)
	clk.Advance(time.Second)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for i, h := range srv.headers {
		if h.Get("X-Agent-Version") != "1.0.0" || h.Get("Authorization") != fmt.Sprintf("Bearer t%d", i+1) {
			t.Errorf("attempt %d headers: %v", i+1, h)
		}
	}
}

// Close: Send, Recv and Start return Errors.Closed, a waiting Recv wakes,
// and the far side sees 1000.
func TestClose(t *testing.T) {
	closeCode := make(chan websocket.StatusCode, 1)
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		ws := accept(t, w, r)
		_, _, err := ws.Read(context.Background())
		closeCode <- websocket.CloseStatus(err)
	})
	clk := clock.NewFake(time.Unix(0, 0))
	c := New(config(srv.url, clk))
	ctx := ctxT(t)
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	recvErr := make(chan error, 1)
	go func() { _, err := c.Recv(ctx); recvErr <- err }()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-recvErr; !errors.Is(err, errClosed) {
		t.Fatalf("waiting Recv = %v", err)
	}
	if err := c.Send(ctx, []byte("x")); !errors.Is(err, errClosed) {
		t.Fatalf("Send = %v", err)
	}
	if err := c.Start(ctx); !errors.Is(err, errClosed) {
		t.Fatalf("Start = %v", err)
	}
	if code := <-closeCode; code != websocket.StatusNormalClosure {
		t.Fatalf("far side saw %v", code)
	}
	if srv.count() != 1 || clk.Pending() != 0 {
		t.Fatal("reconnected after Close")
	}
}

// Recv returns the messages received before a drop, in order, before acting
// on it; a text message is an error and the next Recv goes on.
func TestRecvOrderAcrossDrop(t *testing.T) {
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		ws := accept(t, w, r)
		if n == 1 {
			for _, m := range []string{"a", "b"} {
				_ = ws.Write(context.Background(), websocket.MessageBinary, []byte(m))
			}
			_ = ws.Write(context.Background(), websocket.MessageText, []byte("text"))
			_ = ws.Write(context.Background(), websocket.MessageBinary, []byte("c"))
			_ = ws.CloseNow() // no close frame: transient
			return
		}
		_ = ws.Write(context.Background(), websocket.MessageBinary, []byte("d"))
		_, _, _ = ws.Read(context.Background())
	})
	c := New(config(srv.url, clock.NewFake(time.Unix(0, 0))))
	defer c.Close()
	ctx := ctxT(t)
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	var got []string
	for range 5 {
		m, err := c.Recv(ctx)
		if err != nil {
			got = append(got, "err:"+err.Error())
			continue
		}
		got = append(got, string(m))
	}
	want := "a b err:" + ErrText.Error() + " c d"
	if strings.Join(got, " ") != want {
		t.Fatalf("got %q, want %q", strings.Join(got, " "), want)
	}
}

// A cancelled Start returns ctx's error and leaves the Conn usable to close.
func TestStartCancelled(t *testing.T) {
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	})
	clk := newRecClock()
	c := New(config(srv.url, clk))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Start(ctx) }()
	clk.await(t, DefaultInitialBackoff, 1)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Start = %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPyStrRepr(t *testing.T) {
	for in, want := range map[string]string{"": "''", "no_agent": "'no_agent'", "it's": `"it's"`, "a\nb": `'a\nb'`} {
		if got := PyStrRepr(in); got != want {
			t.Errorf("PyStrRepr(%q) = %s, want %s", in, got, want)
		}
	}
}

// Python's reader sees every message the dead socket delivered, then the
// drop, and only then reconnects and runs on_reconnect. Nothing reconnects
// while Recv has not drained the old socket, and OnReconnect runs between
// the old connection's messages and the new one's.
func TestRecvDrainsBeforeReconnect(t *testing.T) {
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		ws := accept(t, w, r)
		if n == 1 {
			_ = ws.Write(context.Background(), websocket.MessageBinary, []byte("a"))
			_ = ws.Write(context.Background(), websocket.MessageBinary, []byte("b"))
			_ = ws.Close(CloseAgentGone, "")
			return
		}
		_ = ws.Write(context.Background(), websocket.MessageBinary, []byte("c"))
		_, _, _ = ws.Read(context.Background())
	})
	var mu sync.Mutex
	var seen []string
	cfg := config(srv.url, clock.NewFake(time.Unix(0, 0)))
	cfg.OnReconnect = func(context.Context) error {
		mu.Lock()
		seen = append(seen, "reconnect")
		mu.Unlock()
		return nil
	}
	c := New(cfg)
	defer c.Close()
	ctx := ctxT(t)
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	awaitDrop(t, c)
	// The old code reconnected here, in the background; give it the chance.
	time.Sleep(100 * time.Millisecond)
	if n := srv.count(); n != 1 {
		t.Fatalf("reconnected before Recv drained the dead socket: connections = %d", n)
	}
	for range 3 {
		m, err := c.Recv(ctx)
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		seen = append(seen, string(m))
		mu.Unlock()
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(seen, " "); got != "a b reconnect c" {
		t.Fatalf("order = %q, want %q", got, "a b reconnect c")
	}
}

// The new socket reaches neither Recv nor Send until OnReconnect returned:
// what the new connection carries is never seen before the teardown.
func TestNewSocketHeldUntilOnReconnectReturns(t *testing.T) {
	got := make(chan []byte, 1)
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		ws := accept(t, w, r)
		if n == 1 {
			_ = ws.Close(CloseAgentGone, "")
			return
		}
		_ = ws.Write(context.Background(), websocket.MessageBinary, []byte("new"))
		_, data, err := ws.Read(context.Background())
		if err == nil {
			got <- data
		}
		_, _, _ = ws.Read(context.Background())
	})
	entered, release := make(chan struct{}), make(chan struct{})
	cfg := config(srv.url, clock.NewFake(time.Unix(0, 0)))
	cfg.OnReconnect = func(context.Context) error {
		close(entered)
		<-release
		return nil
	}
	c := New(cfg)
	defer c.Close()
	ctx := ctxT(t)
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	type result struct {
		m   []byte
		err error
	}
	recvd := make(chan result, 1)
	go func() {
		m, err := c.Recv(ctx)
		recvd <- result{m, err}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("OnReconnect did not run")
	}
	// The new connection's message has reached its socket's queue.
	deadline := time.Now().Add(failsafe)
	for {
		c.mu.Lock()
		p := c.pending
		c.mu.Unlock()
		if p == nil {
			t.Fatal("the new socket is live while OnReconnect runs")
		}
		p.mu.Lock()
		n := len(p.queue)
		p.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the new connection's message did not arrive")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case r := <-recvd:
		t.Fatalf("Recv returned %q, %v while OnReconnect runs", r.m, r.err)
	default:
	}
	sctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	err := c.Send(sctx, []byte("early"))
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Send while OnReconnect runs = %v, want it to wait", err)
	}
	close(release)
	if r := <-recvd; r.err != nil || string(r.m) != "new" {
		t.Fatalf("Recv = %q, %v; want \"new\"", r.m, r.err)
	}
	if err := c.Send(ctx, []byte("after")); err != nil {
		t.Fatal(err)
	}
	if data := <-got; string(data) != "after" {
		t.Fatalf("server got %q, want \"after\"", data)
	}
}

// A Send that acts on the drop (no Recv in progress) drops what the dead
// socket delivered and no Recv took, as Python's next recv reads the new
// socket.
func TestSendActingOnDropDiscardsUnread(t *testing.T) {
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		ws := accept(t, w, r)
		if n == 1 {
			_ = ws.Write(context.Background(), websocket.MessageBinary, []byte("stale"))
			_ = ws.Close(CloseAgentGone, "")
			return
		}
		_, _, _ = ws.Read(context.Background())
		_ = ws.Write(context.Background(), websocket.MessageBinary, []byte("fresh"))
		_, _, _ = ws.Read(context.Background())
	})
	c := New(config(srv.url, clock.NewFake(time.Unix(0, 0))))
	defer c.Close()
	ctx := ctxT(t)
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	awaitDrop(t, c)
	if err := c.Send(ctx, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if m, err := c.Recv(ctx); err != nil || string(m) != "fresh" {
		t.Fatalf("Recv = %q, %v; want \"fresh\"", m, err)
	}
}

// With RecvDriven a Send that hits the drop waits, and only Recv (once it
// drained the dead socket) reconnects.
func TestRecvDrivenSendWaitsForRecv(t *testing.T) {
	got := make(chan []byte, 1)
	srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		ws := accept(t, w, r)
		if n == 1 {
			_ = ws.Write(context.Background(), websocket.MessageBinary, []byte("old"))
			_ = ws.Close(CloseAgentGone, "")
			return
		}
		_, data, err := ws.Read(context.Background())
		if err == nil {
			got <- data
		}
		_, _, _ = ws.Read(context.Background())
	})
	cfg := config(srv.url, clock.NewFake(time.Unix(0, 0)))
	cfg.RecvDriven = true
	c := New(cfg)
	defer c.Close()
	ctx := ctxT(t)
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	awaitDrop(t, c)
	sent := make(chan error, 1)
	go func() { sent <- c.Send(ctx, []byte("out")) }()
	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-sent:
		t.Fatalf("Send returned %v before Recv acted on the drop", err)
	default:
	}
	if n := srv.count(); n != 1 {
		t.Fatalf("Send reconnected a RecvDriven Conn: connections = %d", n)
	}
	if m, err := c.Recv(ctx); err != nil || string(m) != "old" {
		t.Fatalf("Recv = %q, %v; want \"old\"", m, err)
	}
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _, _ = c.Recv(rctx) }() // drains the end: reconnects
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if data := <-got; string(data) != "out" {
		t.Fatalf("server got %q", data)
	}
}

// websockets' keepalive (ping_interval=20, ping_timeout=20): a ping 20 s
// after connecting, and a link whose pong has not come 20 s later is dropped
// and reconnected; an answered ping keeps it.
func TestKeepalive(t *testing.T) {
	t.Run("silent link reconnects", func(t *testing.T) {
		hold := make(chan struct{})
		t.Cleanup(func() { close(hold) })
		srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
			ws := accept(t, w, r)
			if n == 1 {
				<-hold // never reads: pings go unanswered
				_ = ws.CloseNow()
				return
			}
			_, _, _ = ws.Read(context.Background())
		})
		clk := newRecClock()
		reconnected := make(chan struct{}, 1)
		cfg := config(srv.url, clk)
		cfg.OnReconnect = func(context.Context) error { reconnected <- struct{}{}; return nil }
		c := New(cfg)
		defer c.Close()
		ctx := ctxT(t)
		if err := c.Start(ctx); err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		s := c.cur
		c.mu.Unlock()
		rctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() { _, _ = c.Recv(rctx) }()

		clk.await(t, PingInterval, 1)
		clk.Advance(PingInterval) // 20 s: the ping goes out
		clk.await(t, PingTimeout, 2)
		clk.Advance(PingTimeout - time.Millisecond)
		select {
		case <-s.dead:
			t.Fatal("dropped before the pong timeout")
		case <-time.After(20 * time.Millisecond):
		}
		clk.Advance(time.Millisecond) // 40 s: no pong
		select {
		case <-s.dead:
		case <-ctx.Done():
			t.Fatal("a silent link was not dropped at the pong timeout")
		}
		select {
		case <-reconnected:
		case <-ctx.Done():
			t.Fatal("did not reconnect after the pong timeout")
		}
		if n := srv.count(); n != 2 {
			t.Fatalf("connections = %d, want 2", n)
		}
	})
	t.Run("answered ping keeps the link", func(t *testing.T) {
		srv := newServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
			ws := accept(t, w, r)
			_, _, _ = ws.Read(context.Background()) // reading answers pings
		})
		clk := newRecClock()
		c := New(config(srv.url, clk))
		defer c.Close()
		ctx := ctxT(t)
		if err := c.Start(ctx); err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		s := c.cur
		c.mu.Unlock()
		clk.await(t, PingInterval, 1)
		clk.Advance(PingInterval)
		clk.await(t, PingInterval, 3) // the pong came: the next ping is scheduled
		clk.Advance(PingTimeout)      // past the first ping's pong deadline: the second ping
		clk.await(t, PingInterval, 5) // answered too: the third is scheduled
		select {
		case <-s.dead:
			t.Fatal("an answered link was dropped")
		case <-time.After(20 * time.Millisecond):
		}
		if n := srv.count(); n != 1 {
			t.Fatalf("connections = %d, want 1", n)
		}
	})
}
