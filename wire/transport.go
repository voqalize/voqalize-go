package wire

// The WebSocket transport of the wire (the Python SDK's
// voqalize.sdk.wire.transport). Two wire shapes share one connection
// machinery:
//
//   - Wire, one session per connection: each message is one Envelope, the
//     session implicit in the URL. A brain never dials this leg (Voqalize
//     dials the brain); it is here to play the voice side in tests.
//   - MultiplexedWire, every session of one agent over a single connection
//     to Cortex's /agent endpoint: each message is [16-byte session id]
//     [Envelope]. voqalize.Serve runs on it.
//
// Reconnect lives here. Close codes: 4000 (NoAgent) is a PermanentClose and
// is never retried; any other close reconnects with backoff; Close (1000
// from this side) does not reconnect. An upgrade Cortex refuses with HTTP
// 401 or 403 is AuthRejected and is never retried either: a credential it
// refuses will not start working on attempt 12.
//
// After each successful reconnect the OnReconnect callback runs, and what it
// is for is teardown: the far side has lost the sessions this connection was
// carrying. A session is never resumed by replaying its SessionStartFrame.
//
// A drop is acted on by Recv once it has returned every message the dead
// connection delivered, or by a Send that hits it while no Recv is in
// progress (the messages no Recv took are then dropped, as in Python). The
// new connection reaches Send and Recv only after OnReconnect returned. Each
// connection is pinged every 20 s and dropped when a pong does not come
// within 20 s (the websockets client's keepalive), so a silent link
// reconnects.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/voqalize/voqalize-go/internal/transport"
)

// sessionIDLen is the length of the session-id prefix on the multiplexed
// /agent leg (Python's SESSION_ID_LEN).
const sessionIDLen = 16

// PermanentClose is the error Start, Send and Recv return once the far side
// closed with a non-retriable code (4000, NoAgent): the wire does not
// reconnect. AuthRejected unwraps to one, so errors.As(err, &pc) with a
// *PermanentClose matches both.
type PermanentClose struct {
	// Code is the close code.
	Code int
	// Reason is the close reason ("" when none).
	Reason string
}

// Error reads as Python's message, the reason as its repr:
// wire permanently closed: code=4000 reason='no_agent'
func (e *PermanentClose) Error() string {
	return fmt.Sprintf("wire permanently closed: code=%d reason=%s", e.Code, transport.PyStrRepr(e.Reason))
}

// AuthRejected is the error Start (and Send and Recv after a reconnect)
// returns when Cortex refused the handshake itself, with HTTP 401 or 403,
// before any upgrade: the API key is missing, revoked, or not an sk_ secret
// key for this agent. It is never retried. It unwraps to a *PermanentClose
// (Python's AuthRejected subclasses PermanentClose), so callers that treat a
// permanent close as fatal keep working; match it with errors.As to tell
// "your credential is wrong" apart from "there is no agent here".
type AuthRejected struct {
	// Code is the HTTP status, as Python's PermanentClose.code holds it.
	Code int
	// Reason is "" (Python's default).
	Reason string
	// Status is the HTTP status (401 or 403).
	Status int
}

// Error names the status and what to check, as Python's message does.
func (e *AuthRejected) Error() string {
	return fmt.Sprintf("Cortex refused the connection: HTTP %d. The API key is "+
		"missing, revoked, or is not an sk_ secret key for this agent — "+
		"check VOQAL_API_KEY against the key shown in the console.", e.Status)
}

// Unwrap returns the *PermanentClose an AuthRejected is.
func (e *AuthRejected) Unwrap() error {
	return &PermanentClose{Code: e.Code, Reason: e.Reason}
}

// ErrWireClosed is returned by Start, Send and Recv after Close (Python's
// WireClosed). Match it with errors.Is.
var ErrWireClosed = errors.New("Wire was closed by caller")

// WireConfig configures a Wire or MultiplexedWire. Zero values mean Python's
// defaults; for InitialBackoff, MaxBackoff and BackoffJitter a negative value
// means zero (Python's 0.0, taken literally).
type WireConfig struct {
	// URL is the ws:// or wss:// URL to dial.
	URL string
	// InitialBackoff is the wait after the first failed connect attempt;
	// 0 means 100 ms, and a negative value means no wait.
	InitialBackoff time.Duration
	// MaxBackoff caps the wait between attempts; 0 means 60 s, and a
	// negative value means a cap of zero (no wait).
	MaxBackoff time.Duration
	// BackoffMultiplier grows the wait after each failed attempt; 0 means 2.
	BackoffMultiplier float64
	// BackoffJitter varies each wait by up to ± this fraction of it; 0 means
	// 0.1, and a negative value means no jitter (Python's 0.0).
	BackoffJitter float64
	// ConnectTimeout bounds one connect attempt; 0 means 10 s.
	ConnectTimeout time.Duration
	// Headers are sent with every connect attempt.
	Headers map[string]string
	// HeadersProvider, when set, is called on every connect attempt so a
	// caller can rotate short-lived tokens; what it returns is merged over
	// Headers for that attempt only.
	HeadersProvider func() map[string]string
}

// OnReconnect is called after each successful reconnect (not after the first
// connect), before Send and Recv go on over the new connection's traffic. Use
// it to tear down what the far side lost. An error it returns is logged.
type OnReconnect func(ctx context.Context) error

// transportConfig applies the defaults and the error mapping.
func transportConfig(cfg WireConfig, onReconnect OnReconnect) transport.Config {
	tc := transport.Config{
		URL:               cfg.URL,
		InitialBackoff:    cfg.InitialBackoff,
		MaxBackoff:        cfg.MaxBackoff,
		BackoffMultiplier: cfg.BackoffMultiplier,
		BackoffJitter:     cfg.BackoffJitter,
		ConnectTimeout:    cfg.ConnectTimeout,
		Headers:           cfg.Headers,
		HeadersProvider:   cfg.HeadersProvider,
		Errors: transport.Errors{
			Permanent: func(code int, reason string) error { return &PermanentClose{Code: code, Reason: reason} },
			Auth:      func(status int) error { return &AuthRejected{Code: status, Status: status} },
			Closed:    ErrWireClosed,
		},
	}
	if onReconnect != nil {
		tc.OnReconnect = onReconnect
	}
	switch {
	case tc.InitialBackoff == 0:
		tc.InitialBackoff = transport.DefaultInitialBackoff
	case tc.InitialBackoff < 0:
		tc.InitialBackoff = 0
	}
	switch {
	case tc.MaxBackoff == 0:
		tc.MaxBackoff = transport.DefaultMaxBackoff
	case tc.MaxBackoff < 0:
		tc.MaxBackoff = 0
	}
	if tc.BackoffMultiplier == 0 {
		tc.BackoffMultiplier = transport.DefaultBackoffMultiplier
	}
	switch {
	case tc.BackoffJitter == 0:
		tc.BackoffJitter = transport.DefaultBackoffJitter
	case tc.BackoffJitter < 0:
		tc.BackoffJitter = 0
	}
	if tc.ConnectTimeout == 0 {
		tc.ConnectTimeout = transport.DefaultConnectTimeout
	}
	return tc
}

// Wire is the voice leg of the wire: one session per connection, each binary
// message one Envelope. Voqalize dials the brain's URL with ?session_id=, so
// a brain never dials this leg (RunSession is handed a socket its server
// already accepted); it is here to play the voice side in tests.
//
// Send and Recv wait through a reconnect. Safe for concurrent use: one Send
// and one Recv at a time each, in call order.
type Wire struct {
	c *transport.Conn
}

// NewWire returns an unconnected Wire; call Start. onReconnect may be nil.
func NewWire(cfg WireConfig, onReconnect OnReconnect) *Wire {
	return &Wire{c: transport.New(transportConfig(cfg, onReconnect))}
}

// Start makes the first connection, retrying with backoff. It returns nil
// once connected; an *AuthRejected or *PermanentClose when the first
// connect was refused for good; ErrWireClosed after Close; or ctx's error.
func (w *Wire) Start(ctx context.Context) error { return w.c.Start(ctx) }

// Close closes the connection with 1000 and stops reconnecting. Send and
// Recv return ErrWireClosed from then on. It always returns nil.
func (w *Wire) Close() error { return w.c.Close() }

// Send sends one binary message, waiting through a reconnect.
//
// Cancelling ctx while the message is being written closes the socket (a
// WebSocket cannot abandon half a message), and the wire reconnects: the far
// side loses the session the connection carried, and OnReconnect runs.
// Cancel a Send only when that is what you want.
func (w *Wire) Send(ctx context.Context, payload []byte) error {
	return w.c.Send(ctx, payload)
}

// Recv receives one binary message, waiting through a reconnect. A text or
// an empty message is an error (the next Recv goes on).
func (w *Wire) Recv(ctx context.Context) ([]byte, error) {
	msg, err := w.c.Recv(ctx)
	if err != nil {
		return nil, err
	}
	if len(msg) == 0 {
		return nil, errors.New("wire received empty websocket message")
	}
	return msg, nil
}

// MultiplexedWire is the agent leg of the wire: every session of one agent
// over one connection to Cortex's /agent endpoint. Each binary message is
// [16-byte session id][Envelope]; Cortex inserts and strips the prefix.
//
// Send and Recv wait through a reconnect. Safe for concurrent use: one Send
// and one Recv at a time each, in call order.
type MultiplexedWire struct {
	c *transport.Conn
}

// NewMultiplexedWire returns an unconnected MultiplexedWire; call Start.
// onReconnect may be nil.
func NewMultiplexedWire(cfg WireConfig, onReconnect OnReconnect) *MultiplexedWire {
	return &MultiplexedWire{c: transport.New(transportConfig(cfg, onReconnect))}
}

// Start makes the first connection, as Wire.Start does.
func (w *MultiplexedWire) Start(ctx context.Context) error { return w.c.Start(ctx) }

// Close closes the connection with 1000 and stops reconnecting, as
// Wire.Close does.
func (w *MultiplexedWire) Close() error { return w.c.Close() }

// Send sends [sessionID][payload] as one binary message, waiting through a
// reconnect.
//
// Cancelling ctx while the message is being written closes the socket (a
// WebSocket cannot abandon half a message), and the wire reconnects: Cortex
// drops every session the connection carried, not only sessionID, and
// OnReconnect runs.
// Cancel a Send only when that is what you want.
func (w *MultiplexedWire) Send(ctx context.Context, sessionID [16]byte, payload []byte) error {
	msg := make([]byte, 0, sessionIDLen+len(payload))
	msg = append(msg, sessionID[:]...)
	msg = append(msg, payload...)
	return w.c.Send(ctx, msg)
}

// Recv receives one [session id][payload] message. A text message, or one
// shorter than 16 bytes, is an error (the next Recv goes on).
func (w *MultiplexedWire) Recv(ctx context.Context) (sessionID [16]byte, payload []byte, err error) {
	msg, err := w.c.Recv(ctx)
	if err != nil {
		return sessionID, nil, err
	}
	if len(msg) < sessionIDLen {
		return sessionID, nil, fmt.Errorf(
			"multiplexed wire received short message (%d bytes); need at least %d", len(msg), sessionIDLen)
	}
	copy(sessionID[:], msg[:sessionIDLen])
	return sessionID, msg[sessionIDLen:], nil
}
