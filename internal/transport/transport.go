// Package transport is the connect/reconnect/close machinery behind
// wire.Wire and wire.MultiplexedWire (the Python SDK's
// voqalize.sdk.wire.transport._Connection), and behind voqalize.Serve's agent
// leg. It knows WebSocket messages, not frames, and does not import package
// wire: the caller maps its terminal conditions to errors (Config.Errors), so
// package wire can wrap it and package voqalize can use it with a fake clock.
//
// Behaviour, as in Python:
//   - Start dials until it connects, fails terminally or ctx ends. A failed
//     attempt waits a backoff (InitialBackoff, times BackoffMultiplier per
//     failure, capped at MaxBackoff, each wait jittered by ±BackoffJitter of
//     itself) and tries again; each attempt is bounded by ConnectTimeout.
//   - An HTTP 401 or 403 answer to the upgrade is terminal (Errors.Auth): the
//     credential is wrong and retrying will not fix it. Close code 4000
//     (NoAgent) is terminal (Errors.Permanent). Every other failure or close
//     reconnects with backoff, and OnReconnect runs after each successful
//     reconnect.
//   - Close closes with 1000 and stops reconnecting; Send and Recv then
//     return Errors.Closed.
//
// One difference: a dropped socket is noticed (and the reconnect started) by
// the goroutine reading it, as soon as it drops, where Python notices on the
// next send or recv. What callers see is the same: messages received before
// the drop are still returned by Recv first, and Send waits for the new
// socket.
package transport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/voqalize/voqalize-go/internal/clock"
)

// Close codes, as Cortex uses them.
const (
	CloseNoAgent   = 4000 // permanent; runtime leg only
	CloseAgentGone = 4001 // transient; runtime leg only
)

// ReadLimit is the largest message read: the Python websockets client's
// default max_size (1 MiB).
const ReadLimit = 1 << 20

// Python's WireConfig defaults.
const (
	DefaultInitialBackoff    = 100 * time.Millisecond
	DefaultMaxBackoff        = 60 * time.Second
	DefaultBackoffMultiplier = 2.0
	DefaultBackoffJitter     = 0.1
	DefaultConnectTimeout    = 10 * time.Second
)

// fatalHTTPStatus reports whether an upgrade answered with status is terminal
// (Python's FATAL_HTTP_STATUSES).
func fatalHTTPStatus(status int) bool { return status == 401 || status == 403 }

// Errors maps the terminal conditions to the caller's error values.
type Errors struct {
	// Permanent is the error for a non-retriable close code.
	Permanent func(code int, reason string) error
	// Auth is the error for an upgrade refused with HTTP 401/403.
	Auth func(status int) error
	// Closed is returned by Send and Recv after Close.
	Closed error
}

// Config configures a Conn. Durations and factors are used as given (the
// caller applies defaults).
type Config struct {
	URL               string
	InitialBackoff    time.Duration
	MaxBackoff        time.Duration
	BackoffMultiplier float64
	BackoffJitter     float64 // <= 0: no jitter
	ConnectTimeout    time.Duration
	Headers           map[string]string
	// HeadersProvider is called on every connect attempt; what it returns is
	// merged over Headers for that attempt only.
	HeadersProvider func() map[string]string
	// OnReconnect runs after each successful reconnect (not the first
	// connect). An error is logged.
	OnReconnect func(ctx context.Context) error
	Errors      Errors

	Clock clock.Clock    // nil: clock.Real
	Rand  func() float64 // nil: math/rand/v2 Float64; in [0, 1)
}

// Conn is one logical connection that survives transient drops.
type Conn struct {
	cfg  Config
	clk  clock.Clock
	rand func() float64

	life   context.Context // cancelled by Close: stops reconnecting
	cancel context.CancelFunc

	mu           sync.Mutex
	cur          *sock         // the live socket; nil while disconnected
	changed      chan struct{} // closed (and replaced) on every state change
	closed       bool
	permanent    error
	reconnecting bool
	wg           sync.WaitGroup // reconnect goroutines and socket readers

	sendSem chan struct{} // one Send at a time, in order (Python's send lock)
	recvSem chan struct{} // one Recv at a time
	rsock   *sock         // the socket Recv drains (held by recvSem)
}

// New returns an unconnected Conn; call Start.
func New(cfg Config) *Conn {
	c := &Conn{
		cfg:     cfg,
		clk:     cfg.Clock,
		rand:    cfg.Rand,
		changed: make(chan struct{}),
		sendSem: make(chan struct{}, 1),
		recvSem: make(chan struct{}, 1),
	}
	if c.clk == nil {
		c.clk = clock.Real
	}
	if c.rand == nil {
		c.rand = rand.Float64
	}
	c.life, c.cancel = context.WithCancel(context.Background())
	return c
}

// sock is one WebSocket connection and the goroutine reading it. The reader
// queues every message (unbounded, as a websockets client buffers), so the
// close code is known as soon as the far side closes.
type sock struct {
	ws     *websocket.Conn
	mu     sync.Mutex
	queue  []message
	err    error         // the read error that ended the socket
	notify chan struct{} // cap 1: a message was queued
	dead   chan struct{} // closed once err is set and the Conn has been told
}

type message struct {
	typ  websocket.MessageType
	data []byte
}

func (c *Conn) changedLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// Start makes the first connection. It returns nil once connected, the
// terminal error (Errors.Auth, Errors.Permanent) if the first connect was
// refused, Errors.Closed if Close was called, or ctx's error.
func (c *Conn) Start(ctx context.Context) error {
	if err := c.loop(ctx, true); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.terminalLocked()
}

func (c *Conn) terminalLocked() error {
	if c.permanent != nil {
		return c.permanent
	}
	if c.closed {
		return c.cfg.Errors.Closed
	}
	return nil
}

// Close closes the socket with 1000 and stops reconnecting. Send and Recv
// return Errors.Closed from then on. It waits for the Conn's goroutines
// (an OnReconnect in progress included) to finish.
func (c *Conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		c.wg.Wait()
		return nil
	}
	c.closed = true
	s := c.cur
	c.cur = nil
	c.changedLocked()
	c.mu.Unlock()
	c.cancel()
	if s != nil {
		_ = s.ws.Close(websocket.StatusNormalClosure, "")
	}
	c.wg.Wait()
	return nil
}

// waitConnected returns the live socket, waiting through a reconnect.
func (c *Conn) waitConnected(ctx context.Context) (*sock, error) {
	for {
		c.mu.Lock()
		if err := c.terminalLocked(); err != nil {
			c.mu.Unlock()
			return nil, err
		}
		if c.cur != nil {
			s := c.cur
			c.mu.Unlock()
			return s, nil
		}
		ch := c.changed
		c.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Send writes one binary message, waiting through a reconnect. A socket that
// fails mid-write is reconnected and the message written to the new one.
// Cancelling ctx during the write closes the socket (a WebSocket cannot
// abandon half a message), which then reconnects.
func (c *Conn) Send(ctx context.Context, payload []byte) error {
	select {
	case c.sendSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.sendSem }()
	for {
		s, err := c.waitConnected(ctx)
		if err != nil {
			return err
		}
		err = s.ws.Write(ctx, websocket.MessageBinary, payload)
		if err == nil {
			return nil
		}
		// The socket is broken. Let its reader finish, so the close code is
		// read and the Conn told, then wait for what comes next.
		_ = s.ws.CloseNow()
		<-s.dead
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// ErrText is returned by Recv for a text message.
var ErrText = errors.New("wire received TEXT websocket frame; expected BINARY")

// Recv returns the next binary message, waiting through a reconnect. Messages
// received before a drop are returned before the drop is acted on. A text
// message returns ErrText (the next Recv goes on).
func (c *Conn) Recv(ctx context.Context) ([]byte, error) {
	select {
	case c.recvSem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.recvSem }()
	for {
		c.mu.Lock()
		closed := c.closed
		c.mu.Unlock()
		if closed {
			return nil, c.cfg.Errors.Closed
		}
		if c.rsock == nil {
			s, err := c.waitConnected(ctx)
			if err != nil {
				return nil, err
			}
			c.rsock = s
		}
		s := c.rsock
		s.mu.Lock()
		if len(s.queue) > 0 {
			m := s.queue[0]
			s.queue[0] = message{}
			s.queue = s.queue[1:]
			s.mu.Unlock()
			if m.typ != websocket.MessageBinary {
				return nil, ErrText
			}
			return m.data, nil
		}
		ended := s.err != nil
		s.mu.Unlock()
		if ended {
			<-s.dead // the Conn has been told; what follows is its next state
			c.rsock = nil
			continue
		}
		select {
		case <-s.notify:
		case <-s.dead:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// read is a socket's reader goroutine.
func (c *Conn) read(s *sock) {
	defer c.wg.Done()
	for {
		typ, data, err := s.ws.Read(context.Background())
		s.mu.Lock()
		if err != nil {
			s.err = err
			s.mu.Unlock()
			c.disconnected(s)
			close(s.dead)
			return
		}
		s.queue = append(s.queue, message{typ: typ, data: data})
		s.mu.Unlock()
		select {
		case s.notify <- struct{}{}:
		default:
		}
	}
}

// disconnected reacts to s ending (Python's _handle_disconnect): a terminal
// close code fails the Conn, anything else reconnects in the background.
func (c *Conn) disconnected(s *sock) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur != s {
		return // Close already let it go
	}
	c.cur = nil
	c.changedLocked()

	code, reason := closeStatus(s.err)
	slog.Info(fmt.Sprintf("wire: connection closed code=%s reason=%s", codeText(code), PyStrRepr(reason)))
	if c.closed {
		return
	}
	if code == CloseNoAgent {
		c.permanent = c.cfg.Errors.Permanent(code, reason)
		c.changedLocked()
		return
	}
	if !c.reconnecting {
		c.reconnecting = true
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			_ = c.loop(c.life, false)
			c.mu.Lock()
			c.reconnecting = false
			c.mu.Unlock()
		}()
	}
}

// closeStatus is the close code and reason of a read error; code -1 when
// the socket ended without a close frame (Python's None).
func closeStatus(err error) (int, string) {
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		return int(ce.Code), ce.Reason
	}
	return -1, ""
}

func codeText(code int) string {
	if code < 0 {
		return "None"
	}
	return fmt.Sprint(code)
}

// loop dials until connected, failed terminally, closed, or ctx ends
// (Python's _reconnect_loop). It returns only ctx's error; the terminal
// outcomes are recorded on the Conn.
func (c *Conn) loop(ctx context.Context, first bool) error {
	delay := c.cfg.InitialBackoff
	attempt := 0
	for {
		c.mu.Lock()
		stop := c.closed || c.permanent != nil
		c.mu.Unlock()
		if stop {
			return nil
		}

		attempt++
		header := http.Header{}
		for k, v := range c.cfg.Headers {
			header.Set(k, v)
		}
		if c.cfg.HeadersProvider != nil {
			for k, v := range c.cfg.HeadersProvider() {
				header.Set(k, v)
			}
		}
		ws, status, err := c.dial(ctx, header)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if fatalHTTPStatus(status) {
				terminal := c.cfg.Errors.Auth(status)
				c.mu.Lock()
				c.permanent = terminal
				c.changedLocked()
				c.mu.Unlock()
				slog.Error(fmt.Sprintf("wire: connect attempt %d refused; not retrying: %v", attempt, terminal))
				return nil
			}
			slog.Warn(fmt.Sprintf("wire: connect attempt %d failed (%v); retrying in %.2fs",
				attempt, err, delay.Seconds()))
			t := c.clk.NewTimer(c.jitter(delay))
			select {
			case <-t.C():
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			}
			delay = min(time.Duration(float64(delay)*c.cfg.BackoffMultiplier), c.cfg.MaxBackoff)
			continue
		}

		ws.SetReadLimit(ReadLimit)
		s := &sock{ws: ws, notify: make(chan struct{}, 1), dead: make(chan struct{})}
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			_ = ws.Close(websocket.StatusNormalClosure, "")
			return nil
		}
		c.cur = s
		c.changedLocked()
		c.wg.Add(1)
		go c.read(s)
		c.mu.Unlock()
		slog.Info(fmt.Sprintf("wire: connected to %s (attempt %d, first=%s)", c.cfg.URL, attempt, pyBool(first)))

		if !first && c.cfg.OnReconnect != nil {
			if err := c.cfg.OnReconnect(ctx); err != nil {
				slog.Error("wire: on_reconnect callback raised", "err", err)
			}
		}
		return nil
	}
}

// dial makes one connect attempt bounded by ConnectTimeout (on the Conn's
// clock). status is the HTTP status of a refused upgrade, else 0.
func (c *Conn) dial(ctx context.Context, header http.Header) (*websocket.Conn, int, error) {
	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	t := c.clk.NewTimer(c.cfg.ConnectTimeout)
	defer t.Stop()
	timedOut := make(chan struct{})
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-t.C():
			close(timedOut)
			cancel()
		case <-stopWatch:
		}
	}()
	ws, resp, err := websocket.Dial(dctx, c.cfg.URL, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
			if resp.Body != nil {
				_ = resp.Body.Close()
			}
		}
		select {
		case <-timedOut:
			err = fmt.Errorf("connect timed out after %v: %w", c.cfg.ConnectTimeout, err)
		default:
		}
		return nil, status, err
	}
	return ws, 0, nil
}

func (c *Conn) jitter(d time.Duration) time.Duration {
	j := c.cfg.BackoffJitter
	if j <= 0 {
		return d
	}
	return time.Duration(float64(d) * (1 + j*(2*c.rand()-1)))
}

func pyBool(b bool) string {
	if b {
		return "True"
	}
	return "False"
}
