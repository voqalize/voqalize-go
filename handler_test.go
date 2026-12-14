package voqalize

// Ports of the Python SDK's tests/direct/test_direct_end_to_end.py (the
// WebSocket leg Voqalize dials: ?session_id=, a bearer token, one envelope
// per binary message; 1008, 4000 and 1000 closes) against Handler on an
// httptest server, with a coder/websocket client playing Voqalize. The codec
// is a frame registry shared by both ends, so these run without the wire
// codec; one test uses the real codec and skips until it exists.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/runner"
	"github.com/voqalize/voqalize-go/wire"
)

// registry stands in for the wire codec: a message is a key into a table of
// frames both ends share.
type registry struct {
	mu     sync.Mutex
	frames map[string]wire.Frame
	next   int
}

func (r *registry) encode(f wire.Frame) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	key := "f" + strconv.Itoa(r.next)
	r.frames[key] = f
	return []byte(key)
}

func (r *registry) decode(b []byte) wire.Frame {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.frames[string(b)]
}

type registryConn struct {
	r *registry
	c runner.ByteConn
}

func (k registryConn) Recv(ctx context.Context) (wire.Frame, error) {
	b, err := k.c.Recv(ctx)
	if err != nil || len(b) == 0 {
		return nil, err
	}
	return k.r.decode(b), nil
}

func (k registryConn) Send(ctx context.Context, f wire.Frame) error {
	return k.c.Send(ctx, k.r.encode(f))
}

// wsServer serves Handler's code path on a test host.
type wsServer struct {
	t   *testing.T
	reg *registry
	url string
}

func newWSServer(t *testing.T, newBrain BrainFactory, opts HandlerOptions, realCodec bool) *wsServer {
	reg := &registry{frames: map[string]wire.Frame{}}
	fv := &fakeVerify{}
	h := &host{
		verify:            fv.verify,
		codec:             func(c runner.ByteConn) runner.FrameConn { return registryConn{reg, c} },
		clock:             clock.Real,
		warnNoExpectAgent: func() {},
	}
	if realCodec {
		h.codec = runner.Codec
	}
	srv := httptest.NewServer(&wsHandler{h: h, newBrain: newBrain, opts: opts})
	t.Cleanup(srv.Close)
	return &wsServer{t: t, reg: reg, url: "ws" + strings.TrimPrefix(srv.URL, "http")}
}

// wsClient is the Voqalize side of one connection.
type wsClient struct {
	t    *testing.T
	conn *websocket.Conn
	reg  *registry // nil: the real codec
}

func (s *wsServer) dial(query, authorization string) *wsClient {
	s.t.Helper()
	hdr := http.Header{}
	if authorization != "" {
		hdr.Set("Authorization", authorization)
	}
	return s.dialHeader(query, hdr)
}

func (s *wsServer) dialHeader(query string, hdr http.Header) *wsClient {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), failsafe)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, s.url+query, &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = conn.CloseNow() })
	return &wsClient{t: s.t, conn: conn, reg: s.reg}
}

func (c *wsClient) send(f wire.Frame) {
	c.t.Helper()
	var b []byte
	if c.reg != nil {
		b = c.reg.encode(f)
	} else {
		var err error
		if b, err = (wire.WireSerializer{}).Serialize(f); err != nil {
			c.t.Fatal(err)
		}
	}
	if err := c.conn.Write(context.Background(), websocket.MessageBinary, b); err != nil {
		c.t.Fatal(err)
	}
}

// recv reads the next frame; err is the read error (a close, a timeout).
func (c *wsClient) recv(timeout time.Duration) (wire.Frame, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, b, err := c.conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	if c.reg != nil {
		return c.reg.decode(b), nil
	}
	return (wire.WireSerializer{}).DeserializeMessage(b)
}

// collect reads frames until pred holds over them.
func (c *wsClient) collect(pred func([]wire.Frame) bool) []wire.Frame {
	c.t.Helper()
	var fs []wire.Frame
	for !pred(fs) {
		f, err := c.recv(failsafe)
		if err != nil {
			c.t.Fatalf("after %s: %v", frameNames(fs), err)
		}
		if f != nil {
			fs = append(fs, f)
		}
	}
	return fs
}

// closed reads until the connection closes and returns the close error.
func (c *wsClient) closed() error {
	for {
		if _, err := c.recv(failsafe); err != nil {
			return err
		}
	}
}

func saidText(substr string) func([]wire.Frame) bool {
	return func(fs []wire.Frame) bool {
		for _, f := range fs {
			if c, ok := f.(*wire.SpeechChunkFrame); ok && strings.Contains(c.Text, substr) {
				return true
			}
		}
		return false
	}
}

func closeCode(err error) websocket.StatusCode { return websocket.CloseStatus(err) }

func echoFactory(context.Context, Identity) (Brain, error) { return echo("hi there"), nil }

func TestHandlerRoundTripGreetingAndEcho(t *testing.T) {
	s := newWSServer(t, echoFactory, HandlerOptions{AllowUnverified: true}, false)
	c := s.dial("?session_id=s1", "")
	c.send(&wire.SessionStartFrame{SessionID: "s1", TurnID: 1, WireVersion: wire.WireVersion})
	c.collect(saidText("hi there"))
	c.send(&wire.UserMessageFrame{TurnID: 2, Text: "ping"})
	c.collect(saidText("echo: ping"))
	c.send(&wire.EndFrame{})
	err := c.closed()
	if code := closeCode(err); code != websocket.StatusNormalClosure {
		t.Fatalf("closed with %v (%v), want 1000", code, err)
	}
}

// Python's websockets server checks no Origin; the token is the auth. A
// caller dialling with any Origin (a browser-based test client, a proxy that
// sets one) is accepted like one that sends none.
func TestHandlerAcceptsAnyOrigin(t *testing.T) {
	s := newWSServer(t, echoFactory, HandlerOptions{AllowUnverified: true}, false)
	c := s.dialHeader("?session_id=s1", http.Header{"Origin": {"https://elsewhere.example"}})
	c.send(&wire.SessionStartFrame{SessionID: "s1", TurnID: 1, WireVersion: wire.WireVersion})
	c.collect(saidText("hi there"))
}

func TestHandlerClosesWithoutASessionID(t *testing.T) {
	built := false
	s := newWSServer(t, func(context.Context, Identity) (Brain, error) { built = true; return plainBrain{}, nil },
		HandlerOptions{AllowUnverified: true}, false)
	for _, q := range []string{"", "?session_id=", "?other=1"} {
		c := s.dial(q, "")
		_, err := c.recv(failsafe)
		if code := closeCode(err); code != websocket.StatusPolicyViolation {
			t.Fatalf("%q: closed with %v, want 1008", q, code)
		}
	}
	if built {
		t.Fatal("a brain was built for a connection with no session id")
	}
}

func TestHandlerClosesARejectedToken4000(t *testing.T) {
	built := false
	s := newWSServer(t, func(context.Context, Identity) (Brain, error) { built = true; return plainBrain{}, nil },
		HandlerOptions{PublicKeys: []string{"PEM"}, ExpectAgent: []string{"mine"}}, false)
	for _, auth := range []string{"", "Bearer forged", agentToken("theirs")} {
		c := s.dial("?session_id=s", auth)
		_, err := c.recv(failsafe)
		if code := closeCode(err); code != 4000 {
			t.Fatalf("token %q: closed with %v (%v), want 4000", auth, code, err)
		}
	}
	if built {
		t.Fatal("a brain was built for a rejected token")
	}
	// The right agent runs, and its identity reaches the session.
	s2 := newWSServer(t, identityBrain(nil), HandlerOptions{PublicKeys: []string{"PEM"}, ExpectAgent: []string{"mine"}}, false)
	c := s2.dial("?session_id=s", agentToken("mine"))
	c.send(&wire.SessionStartFrame{SessionID: "s", TurnID: 1, WireVersion: wire.WireVersion})
	c.collect(saidText("for mine"))
}

func TestHandlerSkipsTextMessages(t *testing.T) {
	s := newWSServer(t, echoFactory, HandlerOptions{AllowUnverified: true}, false)
	c := s.dial("?session_id=s", "")
	if err := c.conn.Write(context.Background(), websocket.MessageText, []byte("hello?")); err != nil {
		t.Fatal(err)
	}
	c.send(&wire.SessionStartFrame{SessionID: "s", TurnID: 1, WireVersion: wire.WireVersion})
	c.collect(saidText("hi there"))
}

func TestHandlerInterruptionCancelsTheTurnItNames(t *testing.T) {
	started := make(chan struct{})
	s := newWSServer(t, func(context.Context, Identity) (Brain, error) {
		return &fnBrain{onMessage: func(ctx context.Context, _ *Session, _ UserMessage, out Speaker) error {
			if _, err := out.Start(); err != nil {
				return err
			}
			close(started)
			<-ctx.Done() // cut by the barge-in
			if err := out.Chunk("you should never hear this"); err == nil {
				t.Error("a cut turn's Chunk succeeded")
			}
			return out.End()
		}}, nil
	}, HandlerOptions{AllowUnverified: true}, false)
	c := s.dial("?session_id=s", "")
	c.send(&wire.SessionStartFrame{SessionID: "s", TurnID: 1, WireVersion: wire.WireVersion})
	c.send(&wire.UserMessageFrame{TurnID: 2, Text: "hello"})
	c.collect(func(fs []wire.Frame) bool { return has[*wire.SpeechStartFrame](fs) })
	<-started
	c.send(&wire.InterruptionFrame{ThroughTurn: 2})
	// Nothing comes back: no acknowledgement, no speech, no End.
	c.send(&wire.EndFrame{})
	f, err := c.recv(failsafe)
	if f != nil || closeCode(err) != websocket.StatusNormalClosure {
		t.Fatalf("after the barge-in got %T, %v; want only the 1000 close", f, err)
	}
}

func TestHandlerEndsTheSessionWhenVoqalizeHangsUp(t *testing.T) {
	ended := make(chan struct{})
	started := make(chan struct{})
	s := newWSServer(t, func(context.Context, Identity) (Brain, error) {
		return &fnBrain{
			onStart: func(context.Context, *Session) error { close(started); return nil },
			onEnd:   func(context.Context, *Session) error { close(ended); return nil },
		}, nil
	}, HandlerOptions{AllowUnverified: true}, false)
	c := s.dial("?session_id=s", "")
	c.send(&wire.SessionStartFrame{SessionID: "s", TurnID: 1, WireVersion: wire.WireVersion})
	<-started
	_ = c.conn.Close(websocket.StatusNormalClosure, "")
	select {
	case <-ended:
	case <-time.After(failsafe):
		t.Fatal("OnSessionEnd did not run after the socket closed")
	}
}

func TestHandlerWithTheRealCodec(t *testing.T) {
	func() {
		defer func() {
			if p := recover(); p != nil {
				t.Skipf("wire.WireSerializer not implemented yet (%v); enabled after merge", p)
			}
		}()
		_, _ = wire.WireSerializer{}.Serialize(&wire.EndFrame{})
	}()
	s := newWSServer(t, echoFactory, HandlerOptions{AllowUnverified: true}, true)
	c := s.dial("?session_id=s", "")
	c.reg = nil
	c.send(&wire.SessionStartFrame{SessionID: "s", TurnID: 1, WireVersion: wire.WireVersion})
	c.collect(saidText("hi there"))
	c.send(&wire.UserMessageFrame{TurnID: 2, Text: "ping"})
	c.collect(saidText("echo: ping"))
	c.send(&wire.EndFrame{})
	if err := c.closed(); closeCode(err) != websocket.StatusNormalClosure {
		t.Fatalf("close: %v", err)
	}
}
