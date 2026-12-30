package voice

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/sessionhook"
	"github.com/voqalize/voqalize-go/wire"
)

// A redial goes on with the core of the socket that dropped. What Python's
// demos do is start a new brain, whose queue is empty, and give it the old
// one's history, so the expected histories here are those of
//
//	new = type(old)(...); new.__dict__.update({k: v for k, v in vars(old).items() if k != "_awaiting"})

func TestAfterARedialAFinalizeIsForTheNewSocketsUnit(t *testing.T) {
	r := newRig(join(text("First, spoken and never finalized."), text("Second answer.")))
	r.turn(t)
	r.core.ForgetUnfinalized(nil)
	r.turn(t)
	r.finalize(t, 1, "Second", "Second answer.")
	equal(t, "history", r.history(), []string{
		"user: hello", "model: First, spoken and never finalized.", "user: hello", "model: Second"})
	// Nothing is awaited now: a finalize for a unit this core did not open is
	// kept as words of its own, as the greeting's is.
	r.finalize(t, 2, "Welcome back.", "Welcome back.")
	equal(t, "last", r.history()[4], "model: Welcome back.")
}

// redialing drops the socket while its Start is being taken.
type redialing struct {
	voqalize.Speaker
	core *VoiceCore[*fTurn, *fRequest]
}

func (d redialing) Start() (int64, error) {
	id, err := d.Speaker.Start()
	d.core.ForgetUnfinalized(nil)
	return id, err
}

func TestAUnitOfTheDroppedSocketDoesNotJoinTheNewQueue(t *testing.T) {
	r := newRig(join(text("Old."), text("New.")))
	old := redialing{&recSpeaker{ctx: context.Background()}, r.core}
	if err := r.core.SayLine(old, "Old line.", SayLineOptions{Remember: true}); err != nil {
		t.Fatal(err)
	}
	if err := r.core.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: "hi"}, old); err != nil {
		t.Fatal(err)
	}
	r.turn(t)
	r.finalize(t, 1, "Ne", "New.")
	equal(t, "history", r.history(), []string{"model: Old line.", "user: hi", "model: Old.", "user: hello", "model: Ne"})
}

func TestALineWhoseStartMeetsTheRedialDoesNotJoinTheNewQueue(t *testing.T) {
	r := newRig(text("New."))
	old := redialing{&recSpeaker{ctx: context.Background()}, r.core}
	if err := r.core.SayLine(old, "Old line.", SayLineOptions{Remember: true}); err != nil {
		t.Fatal(err)
	}
	r.turn(t)
	r.finalize(t, 1, "Ne", "New.")
	equal(t, "history", r.history(), []string{"model: Old line.", "user: hello", "model: Ne"})
}

// ─── Two real sockets of one call ───────────────────────────────────────────

// socket is a connection as RunSession sees it, driven frame by frame.
type socket struct {
	t        *testing.T
	in, sent chan []byte
	over     chan error
}

func (c *socket) Send(_ context.Context, data []byte) error { c.sent <- data; return nil }

func (c *socket) Recv(ctx context.Context) ([]byte, error) {
	select {
	case data, up := <-c.in:
		if !up {
			return nil, io.EOF
		}
		return data, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// connect runs brain on a new socket of session "call".
func connect(t *testing.T, brain voqalize.Brain) *socket {
	c := &socket{t: t, in: make(chan []byte, 16), sent: make(chan []byte, 256), over: make(chan error, 1)}
	go func() {
		c.over <- voqalize.RunSession(context.Background(), c,
			func(context.Context, voqalize.Identity) (voqalize.Brain, error) { return brain, nil },
			voqalize.RunOptions{SessionID: "call", AllowUnverified: true})
	}()
	c.put(&wire.SessionStartFrame{SessionID: "call", WireVersion: wire.WireVersion, TurnID: 1})
	return c
}

func (c *socket) put(f wire.Frame) {
	c.t.Helper()
	data, err := wire.WireSerializer{}.Serialize(f)
	if err != nil {
		c.t.Fatal(err)
	}
	c.in <- data
}

// say puts a user message in and waits for the reply's end.
func (c *socket) say(turn uint64) {
	c.t.Helper()
	c.put(&wire.UserMessageFrame{TurnID: turn, Text: "hello"})
	c.spoken()
}

func (c *socket) spoken() {
	c.t.Helper()
	for {
		select {
		case data := <-c.sent:
			f, err := wire.WireSerializer{}.DeserializeMessage(data)
			if err != nil {
				c.t.Fatal(err)
			}
			if _, ok := f.(*wire.SpeechEndFrame); ok {
				return
			}
		case <-time.After(10 * time.Second):
			c.t.Fatal("the brain said nothing")
		}
	}
}

// hangUp ends the session once everything put in before is handled.
func (c *socket) hangUp() {
	c.t.Helper()
	c.put(&wire.EndFrame{})
	if err := <-c.over; err != nil {
		c.t.Fatal(err)
	}
}

// desk is a brain that goes on with the core of the one before it.
type desk struct {
	*VoiceCore[*fTurn, *fRequest]
	before *desk
	// finalizing, when set, gets a value as OnFinalize begins, which then waits
	// for proceed.
	finalizing, proceed chan struct{}
	// line, when set, is waited for by each turn, which then says it.
	line chan string
	// wrap, when set, is put around the Speaker of each turn.
	wrap func(voqalize.Speaker) voqalize.Speaker
	// started, when set, is closed when the session has started.
	started chan struct{}
}

func (d *desk) OnSessionStart(_ context.Context, s *voqalize.Session) error {
	if d.before != nil {
		d.VoiceCore = d.before.VoiceCore
		d.ForgetUnfinalized(s)
	}
	if d.started != nil {
		close(d.started)
	}
	return nil
}

func (d *desk) OnFinalize(ctx context.Context, s *voqalize.Session, fin voqalize.Finalize) error {
	if d.finalizing != nil {
		d.finalizing <- struct{}{}
		<-d.proceed
	}
	return d.VoiceCore.OnFinalize(ctx, s, fin)
}

func (d *desk) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	if d.wrap != nil {
		out = d.wrap(out)
	}
	if d.line != nil {
		return d.SayLine(out, <-d.line, SayLineOptions{Remember: true})
	}
	return d.VoiceCore.OnUserMessage(ctx, s, msg, out)
}

var afterBoth = []string{"user: hello", "model: Fir", "user: hello", "model: Sec"}

// Voqalize dials again when it sees the old socket fail, which this process may
// not have seen: the finalize it had sent arrives after the redial.
func TestAFinalizeInFlightWhenVoqalizeRedials(t *testing.T) {
	r := newRig(join(text("First."), text("Second.")))
	first := &desk{VoiceCore: r.core}
	old := connect(t, first)
	old.say(2)
	next := connect(t, &desk{before: first})
	next.say(2)
	old.put(&wire.FinalizeFrame{SpeechID: 1, HeardText: "Fir"})
	old.hangUp()
	next.put(&wire.FinalizeFrame{SpeechID: 1, HeardText: "Sec"})
	next.hangUp()
	equal(t, "history", r.history(), afterBoth)
}

// Teardown waits for the hooks under way: a brain whose own OnFinalize takes a
// while calls the core's after the socket is gone.
func TestAFinalizeUnderWayWhenTheSocketDrops(t *testing.T) {
	r := newRig(join(text("First."), text("Second.")))
	first := &desk{VoiceCore: r.core, finalizing: make(chan struct{}), proceed: make(chan struct{})}
	old := connect(t, first)
	old.say(2)
	old.put(&wire.FinalizeFrame{SpeechID: 1, HeardText: "Fir"})
	<-first.finalizing
	close(old.in)
	next := connect(t, &desk{before: first})
	next.say(2)
	first.proceed <- struct{}{}
	if err := <-old.over; err != nil {
		t.Fatal(err)
	}
	next.put(&wire.FinalizeFrame{SpeechID: 1, HeardText: "Sec"})
	next.hangUp()
	equal(t, "history", r.history(), afterBoth)
}

// A line has no Session to say which socket it is for.
func TestALineOfTheOldSocketAfterTheRedial(t *testing.T) {
	r := newRig(text("New."))
	first := &desk{VoiceCore: r.core, line: make(chan string)}
	old := connect(t, first)
	old.put(&wire.UserMessageFrame{TurnID: 2, Text: "hello"})
	second := &desk{before: first, line: make(chan string)}
	next := connect(t, second)
	next.put(&wire.UserMessageFrame{TurnID: 2, Text: "hello"})
	second.line <- "New line."
	next.spoken()
	first.line <- "Old line."
	old.spoken()
	second.line = nil
	next.put(&wire.FinalizeFrame{SpeechID: 1, HeardText: "New"})
	next.say(3)
	old.put(&wire.FinalizeFrame{SpeechID: 1, HeardText: "Old"})
	old.hangUp()
	next.put(&wire.FinalizeFrame{SpeechID: 2, HeardText: "Ne"})
	next.hangUp()
	equal(t, "history", r.history(), []string{"model: New", "model: Old", "user: hello", "model: Ne"})
}

// wrapper is a brain's own Speaker around the SDK's.
type wrapper struct {
	voqalize.Speaker
	keepsID bool
	// before, when set, runs as Start is called.
	before func()
}

func (w wrapper) Start() (int64, error) {
	if w.before != nil {
		w.before()
	}
	id, err := w.Speaker.Start()
	if !w.keepsID {
		id = 0
	}
	return id, err
}

// Three sockets of one call each say a line and then report it, in every order.
func TestALineIsFinalizedOnItsOwnSocket(t *testing.T) {
	orders := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for kind, wrap := range map[string]func(voqalize.Speaker) voqalize.Speaker{
		"the SDK's Speaker":        nil,
		"a wrapper":                func(out voqalize.Speaker) voqalize.Speaker { return wrapper{Speaker: out, keepsID: true} },
		"a wrapper that returns 0": func(out voqalize.Speaker) voqalize.Speaker { return wrapper{Speaker: out} },
	} {
		for _, spoken := range orders {
			for _, reported := range orders {
				r := newRig(nil)
				var desks [3]*desk
				var sockets [3]*socket
				for i := range desks {
					desks[i] = &desk{VoiceCore: r.core, line: make(chan string), wrap: wrap}
					if i > 0 {
						desks[i].before = desks[0]
					}
					sockets[i] = connect(t, desks[i])
					// The turn has begun, so the session has started.
					sockets[i].put(&wire.UserMessageFrame{TurnID: 2, Text: "hello"})
					desks[i].line <- "Welcome."
					sockets[i].spoken()
					sockets[i].put(&wire.FinalizeFrame{SpeechID: 1, HeardText: "Welcome."})
					sockets[i].put(&wire.UserMessageFrame{TurnID: 3, Text: "hello"})
				}
				lines := [3]string{"First line.", "Second line.", "Third line."}
				want := []string{"model: Welcome.", "model: Welcome.", "model: Welcome."}
				for _, i := range spoken {
					desks[i].line <- lines[i]
					sockets[i].spoken()
					want = append(want, "model: "+lines[i][:4])
				}
				for _, i := range reported {
					sockets[i].put(&wire.FinalizeFrame{SpeechID: 2, HeardText: lines[i][:4]})
					sockets[i].hangUp()
				}
				equal(t, fmt.Sprintf("%s, spoken %v, reported %v", kind, spoken, reported), r.history(), want)
			}
		}
	}
}

// The new socket opens a unit while the old one is opening its second.
func TestTwoSocketsOpenAUnitAtOnce(t *testing.T) {
	for name, c := range map[string]struct {
		line    bool // a line of the brain's, or the model's words
		keepsID bool
		already int // units the new socket has spoken before
	}{
		"a line, the id above the new socket's": {line: true, keepsID: true},
		"a line, the id below the new socket's": {line: true, keepsID: true, already: 2},
		"the model's words":                     {},
	} {
		r := newRig(text("Old words."))
		first := &desk{VoiceCore: r.core, line: make(chan string, 1)}
		old := connect(t, first)
		first.line <- "One."
		old.say(2)
		old.put(&wire.FinalizeFrame{SpeechID: 1, HeardText: "One."})
		second := &desk{before: first, line: make(chan string, 1), started: make(chan struct{})}
		next := connect(t, second)
		<-second.started
		want := []string{"model: One."}
		for i := range c.already {
			second.line <- "Before."
			next.say(uint64(2 + i))
			next.put(&wire.FinalizeFrame{SpeechID: uint64(1 + i), HeardText: "Before."})
			want = append(want, "model: Before.")
		}
		first.wrap = func(out voqalize.Speaker) voqalize.Speaker {
			return wrapper{Speaker: out, keepsID: c.keepsID, before: func() {
				second.line <- "New words."
				next.say(uint64(2 + c.already))
			}}
		}
		// The model's turn is in the context before it speaks.
		if c.line {
			first.line <- "Old words."
			want = append(want, "model: New", "model: Old")
		} else {
			first.line = nil
			want = append(want, "user: hello", "model: Old", "model: New")
		}
		old.say(3)
		old.put(&wire.FinalizeFrame{SpeechID: 2, HeardText: "Old"})
		old.hangUp()
		next.put(&wire.FinalizeFrame{SpeechID: uint64(1 + c.already), HeardText: "New"})
		next.hangUp()
		equal(t, name, r.history(), want)
	}
}

// The SDK's own Speaker says which socket it is on: what other sockets do
// meanwhile is not looked at.
func TestTheSDKsSpeakerIsNotGuessedAt(t *testing.T) {
	was := sessionhook.LastSpeech
	defer func() { sessionhook.LastSpeech = was }()
	sessionhook.LastSpeech = func(any) int64 { t.Error("guessed"); return 0 }
	r := newRig(nil)
	first := &desk{VoiceCore: r.core}
	next := connect(t, &desk{before: first, wrap: func(out voqalize.Speaker) voqalize.Speaker {
		if err := r.core.SayLine(out, "A line.", SayLineOptions{Remember: true}); err != nil {
			t.Error(err)
		}
		return out
	}})
	next.say(2)
	next.put(&wire.FinalizeFrame{SpeechID: 1, HeardText: "A"})
	next.hangUp()
	equal(t, "history", r.history()[:1], []string{"model: A"})
}

// A brain's own test has no socket: a nil Session, or a zero one.
func TestARedialInATestWithoutSockets(t *testing.T) {
	for _, s := range []*voqalize.Session{nil, {}} {
		r := newRig(nil)
		r.core.ForgetUnfinalized(s)
		if err := r.core.SayLine(&recSpeaker{ctx: context.Background()}, "A line.", SayLineOptions{Remember: true}); err != nil {
			t.Fatal(err)
		}
		if err := r.core.OnFinalize(context.Background(), s, voqalize.Finalize{SpeechID: 1, Heard: "A"}); err != nil {
			t.Fatal(err)
		}
		equal(t, "history", r.history(), []string{"model: A"})
	}
}
