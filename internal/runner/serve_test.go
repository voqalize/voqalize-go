package runner

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// memConn is an in-memory FrameConn: the test plays Voqalize on the other end.
type memConn struct {
	in     chan wire.Frame // Voqalize → brain
	closed chan struct{}   // the peer closed the socket
	once   sync.Once

	mu      sync.Mutex
	sent    []wire.Frame // brain → Voqalize
	sendErr error
	changed chan struct{}
}

func newMemConn() *memConn {
	return &memConn{in: make(chan wire.Frame, 1024), closed: make(chan struct{}), changed: make(chan struct{})}
}

func (c *memConn) Recv(ctx context.Context) (wire.Frame, error) {
	select {
	case f := <-c.in:
		return f, nil
	case <-c.closed:
		return nil, errors.New("connection closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *memConn) Send(ctx context.Context, f wire.Frame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sendErr != nil {
		return c.sendErr
	}
	c.sent = append(c.sent, f)
	close(c.changed)
	c.changed = make(chan struct{})
	return nil
}

func (c *memConn) close() { c.once.Do(func() { close(c.closed) }) }

func (c *memConn) frames() []wire.Frame {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]wire.Frame(nil), c.sent...)
}

func (c *memConn) until(t *testing.T, what string, pred func([]wire.Frame) bool) {
	t.Helper()
	deadline := time.NewTimer(failsafe)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		ok := pred(c.sent)
		changed := c.changed
		c.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-changed:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// echoAdapter answers each UserMessage with one chunk and, at Close, sends a
// farewell RTVI (to show Serve flushes what teardown sent).
type echoAdapter struct {
	em     Emitter
	mu     sync.Mutex
	seen   []string
	closed bool
}

func (a *echoAdapter) HandleFrame(_ context.Context, f wire.Frame) {
	if m, ok := f.(*wire.UserMessageFrame); ok {
		a.mu.Lock()
		a.seen = append(a.seen, m.Text)
		a.mu.Unlock()
		a.em.Send(&wire.SpeechChunkFrame{SpeechID: 1, Text: "echo: " + m.Text})
	}
}
func (a *echoAdapter) SettleResponse(*wire.ResponseFrame) {}
func (a *echoAdapter) Close(context.Context) {
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	a.em.Send(&wire.RTVIFrame{Type: wire.RTVITypeServerMessage})
}

func serve(t *testing.T, conn FrameConn, ctx context.Context) (*echoAdapter, <-chan error) {
	t.Helper()
	var ad *echoAdapter
	built := make(chan struct{})
	errc := make(chan error, 1)
	go func() {
		errc <- Serve(ctx, conn, func(em Emitter) Adapter {
			ad = &echoAdapter{em: em}
			close(built)
			return ad
		}, Options{})
	}()
	<-built
	return ad, errc
}

func wait(t *testing.T, errc <-chan error) error {
	t.Helper()
	select {
	case err := <-errc:
		return err
	case <-time.After(failsafe):
		t.Fatal("Serve did not return")
		return nil
	}
}

func TestServeRoundTripAndEnd(t *testing.T) {
	conn := newMemConn()
	ad, errc := serve(t, conn, context.Background())
	conn.in <- &wire.UserMessageFrame{TurnID: 2, Text: "ping"}
	conn.in <- &wire.UserMessageFrame{TurnID: 3, Text: "pong"}
	conn.in <- &wire.EndFrame{}
	if err := wait(t, errc); err != nil {
		t.Fatalf("Serve after End = %v", err)
	}
	var got []string
	for _, f := range conn.frames() {
		switch f := f.(type) {
		case *wire.SpeechChunkFrame:
			got = append(got, f.Text)
		case *wire.RTVIFrame:
			got = append(got, "farewell")
		}
	}
	// Serial dispatch in wire order, and what teardown sent is flushed.
	if strings.Join(got, "|") != "echo: ping|echo: pong|farewell" {
		t.Fatalf("wrote %v", got)
	}
	if !ad.closed {
		t.Fatal("adapter not closed")
	}
}

func TestServeSkipsNilFrames(t *testing.T) {
	conn := newMemConn()
	_, errc := serve(t, conn, context.Background())
	conn.in <- nil
	conn.in <- &wire.UserMessageFrame{Text: "after"}
	conn.until(t, "the echo", func(fs []wire.Frame) bool { return len(fs) == 1 })
	conn.in <- &wire.CancelFrame{}
	if err := wait(t, errc); err != nil {
		t.Fatal(err)
	}
}

func TestServePeerCloseEndsTheSessionWithoutError(t *testing.T) {
	conn := newMemConn()
	ad, errc := serve(t, conn, context.Background())
	conn.in <- &wire.UserMessageFrame{Text: "hi"}
	conn.until(t, "the echo", func(fs []wire.Frame) bool { return len(fs) >= 1 })
	conn.close()
	if err := wait(t, errc); err != nil {
		t.Fatalf("Serve after the peer closed = %v, want nil", err)
	}
	if !ad.closed {
		t.Fatal("adapter not closed on socket close")
	}
}

func TestServeContextCancelReturnsItsError(t *testing.T) {
	conn := newMemConn()
	ctx, cancel := context.WithCancel(context.Background())
	ad, errc := serve(t, conn, ctx)
	cancel()
	if err := wait(t, errc); !errors.Is(err, context.Canceled) {
		t.Fatalf("Serve = %v, want context.Canceled", err)
	}
	if !ad.closed {
		t.Fatal("adapter not closed")
	}
}

func TestServeWriterStopsOnASendError(t *testing.T) {
	conn := newMemConn()
	conn.sendErr = errors.New("socket gone")
	_, errc := serve(t, conn, context.Background())
	conn.in <- &wire.UserMessageFrame{Text: "x"}
	conn.in <- &wire.EndFrame{}
	if err := wait(t, errc); err != nil {
		t.Fatal(err)
	}
}

// ─── Codec (needs builder W's WireSerializer) ─────────────────────────────────

// codecReady skips a test while wire.WireSerializer is still a stub.
func codecReady(t *testing.T) {
	t.Helper()
	defer func() {
		if p := recover(); p != nil {
			t.Skipf("wire.WireSerializer not implemented yet (%v); enabled after merge", p)
		}
	}()
	_, _ = wire.WireSerializer{}.Serialize(&wire.EndFrame{})
}

// byteConn is an in-memory ByteConn.
type byteConn struct {
	in  chan []byte
	out chan []byte
}

func (c *byteConn) Send(_ context.Context, b []byte) error { c.out <- b; return nil }
func (c *byteConn) Recv(ctx context.Context) ([]byte, error) {
	select {
	case b, ok := <-c.in:
		if !ok {
			return nil, errors.New("closed")
		}
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestCodecSkipsEmptyAndMalformedMessages(t *testing.T) {
	codecReady(t)
	var ser wire.WireSerializer
	bc := &byteConn{in: make(chan []byte, 8), out: make(chan []byte, 8)}
	fc := Codec(bc)
	ctx := context.Background()

	bc.in <- []byte{}
	if f, err := fc.Recv(ctx); f != nil || err != nil {
		t.Fatalf("empty message = %v, %v; want skipped", f, err)
	}
	bc.in <- []byte{0xff, 0xff, 0xff}
	if f, err := fc.Recv(ctx); f != nil || err != nil {
		t.Fatalf("malformed message = %v, %v; want skipped", f, err)
	}
	// An envelope body this build has never heard of (field 99) is skipped.
	bc.in <- []byte{0x9a, 0x06, 0x00}
	if f, err := fc.Recv(ctx); f != nil || err != nil {
		t.Fatalf("unknown body = %v, %v; want skipped", f, err)
	}
	b, err := ser.Serialize(&wire.UserMessageFrame{TurnID: 2, Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	bc.in <- b
	f, err := fc.Recv(ctx)
	if m, ok := f.(*wire.UserMessageFrame); err != nil || !ok || m.Text != "hi" {
		t.Fatalf("Recv = %#v, %v", f, err)
	}
	if err := fc.Send(ctx, &wire.SpeechEndFrame{SpeechID: 3}); err != nil {
		t.Fatal(err)
	}
	back, err := ser.Deserialize(<-bc.out)
	if e, ok := back.(*wire.SpeechEndFrame); err != nil || !ok || e.SpeechID != 3 {
		t.Fatalf("Send wrote %#v, %v", back, err)
	}
	close(bc.in)
	if _, err := fc.Recv(ctx); err == nil {
		t.Fatal("a closed channel must end the session")
	}
}
