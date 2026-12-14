package conformance

// Test fakes: an in-memory connection and codec (frames pass by reference,
// no protobuf), a fake world that advances a fake clock only when every
// goroutine is waiting, and fakeBrain, a frame-level stand-in for the SDK
// running the reference brain. They let the driver, the scenarios and the
// suite run without sockets, the codec or the SDK core.

import (
	"context"
	"encoding/binary"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// world holds the fake clock, the frame registry, the connections and the
// brain's scheduled actions.
type world struct {
	t   *testing.T
	clk *clock.Fake

	mu       sync.Mutex
	frames   map[uint64]wire.Frame
	nextKey  uint64
	conns    []*fakeConn
	schedule []scheduled
}

type scheduled struct {
	at time.Time
	fn func()
}

func newWorld(t *testing.T) *world {
	return &world{t: t, clk: clock.NewFake(time.Unix(1_700_000_000, 0)), frames: map[uint64]wire.Frame{}}
}

// codec implements frameCodec by registering frames under a key.
func (w *world) encode(f wire.Frame) ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.nextKey++
	w.frames[w.nextKey] = f
	return binary.BigEndian.AppendUint64(nil, w.nextKey), nil
}

func (w *world) decode(b []byte) (wire.Frame, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f, ok := w.frames[binary.BigEndian.Uint64(b)]
	if !ok {
		return nil, errors.New("unknown payload")
	}
	return f, nil
}

type worldCodec struct{ w *world }

func (c worldCodec) encode(f wire.Frame) ([]byte, error) { return c.w.encode(f) }
func (c worldCodec) decode(b []byte) (wire.Frame, error) { return c.w.decode(b) }

// after schedules fn to run once the fake clock reaches now+d.
func (w *world) after(d time.Duration, fn func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.schedule = append(w.schedule, scheduled{at: w.clk.Now().Add(d), fn: fn})
}

// settled reports whether a goroutine waits on the fake clock and every
// reader is idle, five checks in a row.
func (w *world) settled() bool {
	for range 5 {
		if w.clk.Pending() == 0 || !w.idle() {
			return false
		}
		runtime.Gosched()
	}
	return true
}

// idle reports whether every connection's reader is parked on an empty inbox.
func (w *world) idle() bool {
	w.mu.Lock()
	conns := slices.Clone(w.conns)
	w.mu.Unlock()
	for _, c := range conns {
		if !c.idle() {
			return false
		}
	}
	return true
}

// run calls fn on a goroutine and moves the fake clock whenever everything
// is waiting (settled): in steps of at most 10 ms, stopping at each scheduled brain
// action and running it. It fails the test if fake time runs past a minute.
func (w *world) run(fn func()) {
	w.t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	start := w.clk.Now()
	for {
		select {
		case <-done:
			return
		default:
		}
		// Move time only when the code under test waits on the clock and
		// every reader has drained its inbox, stably across a few yields
		// (a goroutine just woken may still hold a stale timer).
		if !w.settled() {
			runtime.Gosched()
			continue
		}
		next := w.clk.Now().Add(10 * time.Millisecond)
		w.mu.Lock()
		for _, s := range w.schedule {
			if s.at.Before(next) {
				next = s.at
			}
		}
		w.mu.Unlock()
		if d := next.Sub(w.clk.Now()); d > 0 {
			w.clk.Advance(d)
		}
		w.mu.Lock()
		now := w.clk.Now()
		var due []func()
		rest := w.schedule[:0]
		for _, s := range w.schedule {
			if !s.at.After(now) {
				due = append(due, s.fn)
			} else {
				rest = append(rest, s)
			}
		}
		w.schedule = rest
		w.mu.Unlock()
		for _, fn := range due {
			fn()
		}
		if w.clk.Now().Sub(start) > time.Minute {
			w.t.Fatal("fake time ran past a minute")
		}
	}
}

// fakeConn is an in-memory payloadConn. onSend sees every frame the driver
// sends (decoded) and may push the brain's answers.
type fakeConn struct {
	w      *world
	token  string
	onSend func(c *fakeConn, f wire.Frame)

	mu        sync.Mutex
	cond      *sync.Cond
	inbox     [][]byte
	waiting   bool
	closed    bool
	code      int
	connected bool
	sent      []wire.Frame
}

func (w *world) newConn(token string, onSend func(*fakeConn, wire.Frame)) *fakeConn {
	c := &fakeConn{w: w, token: token, onSend: onSend}
	c.cond = sync.NewCond(&c.mu)
	w.mu.Lock()
	w.conns = append(w.conns, c)
	w.mu.Unlock()
	return c
}

func (c *fakeConn) Connect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.connected = true
	return nil
}

func (c *fakeConn) SendPayload(ctx context.Context, payload []byte) error {
	f, err := c.w.decode(payload)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return &pyError{"ConnectionClosedError", "closed"}
	}
	c.sent = append(c.sent, f)
	c.mu.Unlock()
	if c.onSend != nil {
		c.onSend(c, f)
	}
	return nil
}

func (c *fakeConn) RecvPayload(ctx context.Context) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.inbox) == 0 && !c.closed {
		c.waiting = true
		c.cond.Wait()
	}
	c.waiting = false
	if len(c.inbox) > 0 {
		p := c.inbox[0]
		c.inbox = c.inbox[1:]
		return p, nil
	}
	return nil, errors.New("closed")
}

func (c *fakeConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.cond.Broadcast()
	return nil
}

func (c *fakeConn) CloseCode() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.code
}

func (c *fakeConn) idle() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return (c.waiting || c.closed || !c.connected) && len(c.inbox) == 0
}

// push delivers brain frames to the driver.
func (c *fakeConn) push(frames ...wire.Frame) {
	for _, f := range frames {
		b, _ := c.w.encode(f)
		c.mu.Lock()
		if !c.closed {
			c.inbox = append(c.inbox, b)
		}
		c.cond.Broadcast()
		c.mu.Unlock()
	}
}

// pushRaw delivers payloads as they are, undecodable ones included.
func (c *fakeConn) pushRaw(payloads ...[]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.inbox = append(c.inbox, payloads...)
	}
	c.cond.Broadcast()
}

// pushThenClose delivers frames and closes the socket with code in one step:
// the close is seen before the driver reads the frames (a send fails), and
// the frames are still received, as Python websockets' read-ahead does.
func (c *fakeConn) pushThenClose(code int, frames ...wire.Frame) {
	var payloads [][]byte
	for _, f := range frames {
		b, _ := c.w.encode(f)
		payloads = append(payloads, b)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.inbox = append(c.inbox, payloads...)
	c.closed, c.code = true, code
	c.cond.Broadcast()
}

// closeWith closes the socket from the brain's side with code.
func (c *fakeConn) closeWith(code int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed, c.code = true, code
	c.cond.Broadcast()
}

func (c *fakeConn) sentFrames() []wire.Frame {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.sent)
}

// newTestDriver returns an opened driver over a fake connection.
func (w *world) newTestDriver(onSend func(*fakeConn, wire.Frame)) (*VoqalizeDriver, *fakeConn) {
	c := w.newConn("", onSend)
	d := newDriver(c, worldCodec{w}, w.clk, "conf-test")
	if err := d.Open(context.Background()); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = d.Close() })
	return d, c
}

// ─── fakeBrain: the reference brain, at the wire ─────────────────────────────

// fakeBrain plays the SDK running ConformanceBrain, frame by frame: the same
// grammar, the same committed state, the same dump answer. Timed replies run
// on the world's schedule.
type fakeBrain struct {
	w *world

	mu          sync.Mutex
	speechSeq   uint64
	watermark   uint64
	open        map[uint64]uint64 // open speech id → turn
	generated   map[uint64]string
	pendingCut  map[uint64]func(heard string)
	messages    []any
	appMessages []any
	cancelled   []any
}

func newFakeBrain(w *world) *fakeBrain {
	return &fakeBrain{w: w, open: map[uint64]uint64{}, generated: map[uint64]string{}, pendingCut: map[uint64]func(string){}}
}

func (b *fakeBrain) dial(brainURL, sessionID, token string) payloadConn {
	// A fresh brain per connection, as the SDK builds one per session.
	nb := newFakeBrain(b.w)
	return b.w.newConn(token, nb.onSend)
}

// unit helpers (b.mu held by callers of the Locked ones).
func (b *fakeBrain) startLocked(turn uint64) (uint64, wire.Frame) {
	b.speechSeq++
	id := b.speechSeq
	b.open[id] = turn
	return id, &wire.SpeechStartFrame{SpeechID: id, TurnID: turn}
}

func (b *fakeBrain) chunkLocked(id uint64, text string) wire.Frame {
	b.generated[id] += text
	return &wire.SpeechChunkFrame{SpeechID: id, Text: text}
}

func (b *fakeBrain) endLocked(id uint64) wire.Frame {
	delete(b.open, id)
	return &wire.SpeechEndFrame{SpeechID: id}
}

func (b *fakeBrain) sayLocked(turn uint64, texts ...string) []wire.Frame {
	id, start := b.startLocked(turn)
	out := []wire.Frame{start}
	for _, t := range texts {
		out = append(out, b.chunkLocked(id, t))
	}
	return append(out, b.endLocked(id))
}

func (b *fakeBrain) cutLocked(turn uint64) bool { return turn <= b.watermark }

func (b *fakeBrain) state() wire.JSON {
	b.mu.Lock()
	defer b.mu.Unlock()
	return dumpValue(obj(
		"command", ConformanceStateAction,
		"payload", obj(
			"messages", append([]any{}, b.messages...),
			"app_messages", append([]any{}, b.appMessages...),
			"cancelled", append([]any{}, b.cancelled...),
		),
	))
}

func (b *fakeBrain) onSend(c *fakeConn, f wire.Frame) {
	switch f := f.(type) {
	case *wire.SessionStartFrame:
		b.mu.Lock()
		out := b.sayLocked(GreetingTurn, GrammarGreetingText)
		b.mu.Unlock()
		c.push(out...)
	case *wire.FinalizeFrame:
		b.mu.Lock()
		if f.HeardText != "" {
			b.messages = append(b.messages, msg("assistant", f.HeardText))
		}
		cont := b.pendingCut[f.SpeechID]
		delete(b.pendingCut, f.SpeechID)
		b.mu.Unlock()
		if cont != nil {
			cont(f.HeardText)
		}
	case *wire.InterruptionFrame:
		b.mu.Lock()
		b.watermark = max(b.watermark, f.ThroughTurn)
		var out []wire.Frame
		for id, turn := range b.open {
			if turn <= b.watermark {
				out = append(out, b.endLocked(id))
			}
		}
		b.mu.Unlock()
		c.push(out...)
	case *wire.UserIdleFrame:
		b.mu.Lock()
		out := b.sayLocked(f.TurnID, GrammarIdleNudge+" "+strconv.Itoa(int(f.Level)))
		b.mu.Unlock()
		c.push(out...)
	case *wire.RTVIFrame:
		v, _ := parseValue(f.Data)
		o, ok := v.(pyjson.Object)
		if f.Type != wire.RTVITypeClientMessage || !ok {
			return
		}
		name, _ := o.Get("t")
		payload, _ := o.Get("d")
		if !pyTruthy(payload) {
			payload = pyjson.Object{}
		}
		if pyEqual(name, ConformanceDumpEvent) {
			c.push(&wire.RTVIFrame{Type: wire.RTVITypeUICommand, Data: b.state()})
			return
		}
		b.mu.Lock()
		b.appMessages = append(b.appMessages, obj("name", name, "data", payload))
		b.mu.Unlock()
	case *wire.UserMessageFrame:
		b.userMessage(c, f.TurnID, f.Text)
	}
}

func (b *fakeBrain) userMessage(c *fakeConn, turn uint64, text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.messages = append(b.messages, msg("user", text))
	push := func(fs ...wire.Frame) {
		b.mu.Unlock()
		c.push(fs...)
		b.mu.Lock()
	}
	// slow opens a unit, speaks the opening chunks, then after pause speaks
	// tail and closes it, unless a barge-in cut the turn first.
	slow := func(opening []string, pause time.Duration, tail string) {
		id, start := b.startLocked(turn)
		out := []wire.Frame{start}
		for _, o := range opening {
			out = append(out, b.chunkLocked(id, o))
		}
		push(out...)
		b.w.after(pause, func() {
			b.mu.Lock()
			if b.cutLocked(turn) {
				b.mu.Unlock()
				return
			}
			out := []wire.Frame{b.chunkLocked(id, tail), b.endLocked(id)}
			b.mu.Unlock()
			c.push(out...)
		})
	}
	switch {
	case strings.HasPrefix(text, GrammarSayPrefix):
		push(b.sayLocked(turn, text[len(GrammarSayPrefix):])...)
	case text == GrammarTwo:
		push(append(b.sayLocked(turn, GrammarTwoFirst), b.sayLocked(turn, GrammarTwoSecond)...)...)
	case text == GrammarCountSlowly:
		slow([]string{"one. ", "two. ", "three. "}, 600*time.Millisecond, GrammarBargeSentinel)
	case strings.HasPrefix(text, GrammarStoryPrefix):
		slow([]string{StoryOpening(text[len(GrammarStoryPrefix):])}, 500*time.Millisecond, GrammarStoryTail+GrammarBargeSentinel)
	case strings.HasPrefix(text, GrammarSilentPrefix):
		slow(nil, 500*time.Millisecond, "delayed "+text[len(GrammarSilentPrefix):])
	case strings.HasPrefix(text, GrammarCancelPrefix):
		id, start := b.startLocked(turn)
		frames := []wire.Frame{start, b.chunkLocked(id, GrammarCancelOpening), b.chunkLocked(id, text[len(GrammarCancelPrefix):]+". ")}
		// CancelSpeech: the unit is closed now; its Finalize resumes the turn.
		delete(b.open, id)
		b.pendingCut[id] = func(heard string) {
			b.mu.Lock()
			b.cancelled = append(b.cancelled, obj(
				"speech_id", pyjson.Number(strconv.FormatUint(id, 10)),
				"heard", heard,
				"generated", b.generated[id],
			))
			out := b.sayLocked(turn, GrammarCancelCorrection)
			b.mu.Unlock()
			c.push(out...)
		}
		push(append(frames, &wire.SpeechCancelFrame{SpeechID: id})...)
	case text == GrammarRaise:
	case strings.HasPrefix(text, GrammarSpeakRaisePrefix):
		push(b.sayLocked(turn, text[len(GrammarSpeakRaisePrefix):])...)
	case strings.HasPrefix(text, GrammarDoPrefix):
		out := b.sayLocked(turn, "on it")
		out = append(out, &wire.RTVIFrame{Type: wire.RTVITypeUICommand,
			Data: dumpValue(obj("command", "open_panel", "payload", obj("foo", "bar")))})
		push(out...)
	default:
		push(b.sayLocked(turn, "you said "+text)...)
	}
}
