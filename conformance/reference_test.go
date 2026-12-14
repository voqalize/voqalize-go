package conformance

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/wire"
)

// recSpeaker records a hook's speech as "start:N", "chunk:text", "end".
type recSpeaker struct {
	seq    int64
	events []string
}

func (s *recSpeaker) Start() (int64, error) {
	s.seq++
	s.events = append(s.events, fmt.Sprintf("start:%d", s.seq))
	return s.seq, nil
}
func (s *recSpeaker) Chunk(text string) error { s.events = append(s.events, "chunk:"+text); return nil }
func (s *recSpeaker) End() error              { s.events = append(s.events, "end"); return nil }

// recSession records dispatched actions and answers CancelSpeech.
type recSession struct {
	actions []voqalize.Action
	fin     voqalize.Finalize
	err     error
}

func (s *recSession) Dispatch(a voqalize.Action) error { s.actions = append(s.actions, a); return nil }
func (s *recSession) CancelSpeech(ctx context.Context, id int64) (voqalize.Finalize, error) {
	f := s.fin
	f.SpeechID = id
	return f, s.err
}

// speak runs one OnUserMessage on a fake clock, advancing it through the
// grammar's pauses.
func speak(t *testing.T, b *ConformanceBrain, sess refSession, text string) ([]string, error) {
	t.Helper()
	clk := clock.NewFake(time.Unix(0, 0))
	b.clk = clk
	out := &recSpeaker{}
	done := make(chan error, 1)
	go func() { done <- b.onUserMessage(context.Background(), sess, voqalize.UserMessage{Text: text}, out) }()
	for {
		select {
		case err := <-done:
			return out.events, err
		default:
		}
		if clk.Pending() > 0 {
			clk.Advance(10 * time.Millisecond)
		}
		runtime.Gosched()
	}
}

func TestReferenceGrammar(t *testing.T) {
	cases := []struct {
		text string
		want string
		err  string
	}{
		{"say banana", "start:1 chunk:banana end", ""},
		{"say ", "start:1 chunk: end", ""},
		{"two", "start:1 chunk:first end start:2 chunk:second end", ""},
		{"count slowly", "start:1 chunk:one.  chunk:two.  chunk:three.  chunk:NEVER_HEARD_AFTER_BARGE_IN end", ""},
		{"tell me beanstalk", "start:1 chunk:Once upon a time, the story of beanstalk.  chunk:unfolds to its conclusion. NEVER_HEARD_AFTER_BARGE_IN end", ""},
		{"wait then nothing", "start:1 chunk:delayed nothing end", ""},
		{"raise", "", "deliberate fault before any speech"},
		{"speak then raise ok", "start:1 chunk:ok end", "deliberate fault after speaking"},
		{"do open_panel", "start:1 chunk:on it end", ""},
		{"hello there", "start:1 chunk:you said hello there end", ""},
		{"Say banana", "start:1 chunk:you said Say banana end", ""},
	}
	for _, c := range cases {
		b := &ConformanceBrain{}
		sess := &recSession{}
		events, err := speak(t, b, sess, c.text)
		if got := strings.Join(events, " "); got != c.want {
			t.Errorf("%q: %s, want %s", c.text, got, c.want)
		}
		var fault *ReferenceBrainFault
		if c.err == "" && err != nil || c.err != "" && (!errors.As(err, &fault) || err.Error() != c.err) {
			t.Errorf("%q: err %v, want %q", c.text, err, c.err)
		}
		if m := b.Messages(); len(m) != 1 || string(m[0]) != `{"role": "user", "content": `+string(dumpValue(c.text))+`}` {
			t.Errorf("%q: messages %s", c.text, m)
		}
		if c.text == "do open_panel" {
			if len(sess.actions) != 1 || sess.actions[0] != (OpenPanel{Foo: "bar"}) {
				t.Errorf("actions %+v", sess.actions)
			}
		} else if len(sess.actions) != 0 {
			t.Errorf("%q: actions %+v", c.text, sess.actions)
		}
	}
}

func TestReferenceCancelAfter(t *testing.T) {
	b := &ConformanceBrain{}
	sess := &recSession{fin: voqalize.Finalize{Heard: GrammarCancelOpening, Generated: GrammarCancelOpening + "the answer is 42. "}}
	events, err := speak(t, b, sess, "cancel after the answer is 42")
	if err != nil {
		t.Fatal(err)
	}
	want := "start:1 chunk:Here is a hint:  chunk:the answer is 42.  chunk:NEVER_HEARD_AFTER_BARGE_IN end start:2 chunk:Let me put that differently. end"
	if got := strings.Join(events, " "); got != want {
		t.Fatalf("events %s", got)
	}
	if c := b.Cancelled(); len(c) != 1 || string(c[0]) != `{"speech_id": 1, "heard": "Here is a hint: ", "generated": "Here is a hint: the answer is 42. "}` {
		t.Fatalf("cancelled %s", c)
	}

	// A CancelSpeech failure fails the turn.
	sess.err = &voqalize.UnsupportedError{}
	if _, err := speak(t, &ConformanceBrain{}, sess, "cancel after x"); err == nil {
		t.Fatal("no error")
	}
}

func TestReferencePauseEndsOnCut(t *testing.T) {
	b := &ConformanceBrain{clk: clock.NewFake(time.Unix(0, 0))}
	ctx, cancel := context.WithCancel(context.Background())
	out := &recSpeaker{}
	done := make(chan error, 1)
	go func() { done <- b.onUserMessage(ctx, &recSession{}, voqalize.UserMessage{Text: "tell me x"}, out) }()
	for b.clk.(*clock.Fake).Pending() == 0 {
		runtime.Gosched()
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if got := strings.Join(out.events, " "); got != "start:1 chunk:Once upon a time, the story of x. " {
		t.Fatalf("events %s", got)
	}
}

func TestReferenceRTVIAndFinalize(t *testing.T) {
	b := &ConformanceBrain{}
	sess := &recSession{}
	msgs := []voqalize.RTVIMessage{
		{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`{"t": "cart_opened", "d": {"page": "checkout"}}`)},
		{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`{"t": "no_data", "d": []}`)},
		{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`{"d": 1}`)},
		{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`["not a dict"]`)},
		{Type: wire.RTVITypeUIEvent, Data: wire.JSON(`{"t": "ignored"}`)},
	}
	for _, m := range msgs {
		if err := b.onRTVI(sess, m); err != nil {
			t.Fatal(err)
		}
	}
	got := b.AppMessages()
	want := []string{
		`{"name": "cart_opened", "data": {"page": "checkout"}}`,
		`{"name": "no_data", "data": {}}`,
		`{"name": null, "data": 1}`,
	}
	if len(got) != len(want) {
		t.Fatalf("app messages %s", got)
	}
	for i := range want {
		if string(got[i]) != want[i] {
			t.Errorf("app message %d = %s, want %s", i, got[i], want[i])
		}
	}

	_ = b.OnFinalize(context.Background(), nil, voqalize.Finalize{SpeechID: 1, Heard: "hello", Generated: "hello"})
	_ = b.OnFinalize(context.Background(), nil, voqalize.Finalize{SpeechID: 2, Heard: "", Generated: "x"})
	if m := b.Messages(); len(m) != 1 || string(m[0]) != `{"role": "assistant", "content": "hello"}` {
		t.Fatalf("messages %s", m)
	}

	// The dump request answers with State.
	if err := b.onRTVI(sess, voqalize.RTVIMessage{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`{"t": "__voqal.conformance.dump", "d": {}}`)}); err != nil {
		t.Fatal(err)
	}
	if len(sess.actions) != 1 {
		t.Fatalf("actions %+v", sess.actions)
	}
	st, ok := sess.actions[0].(ConformanceState)
	if !ok || len(st.Messages) != 1 || len(st.AppMessages) != 3 || st.Cancelled == nil || len(st.Cancelled) != 0 {
		t.Fatalf("state %+v", sess.actions[0])
	}
	if st.ActionName() != ConformanceStateAction {
		t.Fatal(st.ActionName())
	}
}

func TestReferenceIdleAndHooks(t *testing.T) {
	b := &ConformanceBrain{}
	out := &recSpeaker{}
	if err := b.OnUserIdle(context.Background(), nil, voqalize.UserIdle{Level: 2}, out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(out.events, " "); got != "start:1 chunk:still there 2 end" {
		t.Fatal(got)
	}
	if len(b.Messages()) != 0 {
		t.Fatal("idle recorded a user turn")
	}
	if g, err := b.Greet(context.Background(), nil); g != "hello" || err != nil {
		t.Fatal(g, err)
	}
	st := (&ConformanceBrain{}).State()
	if st.Messages == nil || st.AppMessages == nil || st.Cancelled == nil {
		t.Fatal("State has nil lists: they would encode as null, not []")
	}
	brain, err := NewConformanceBrain(context.Background(), voqalize.Identity{})
	if err != nil {
		t.Fatal(err)
	}
	// Every optional hook the Python reference brain has.
	var _ voqalize.Greeter = brain.(*ConformanceBrain)
	var _ voqalize.IdleHandler = brain.(*ConformanceBrain)
	var _ voqalize.RTVIHandler = brain.(*ConformanceBrain)
	var _ voqalize.Finalizer = brain.(*ConformanceBrain)
	var _ voqalize.ErrorHandler = brain.(*ConformanceBrain)
	var _ voqalize.SessionStarter = brain.(*ConformanceBrain)
	var _ voqalize.SessionEnder = brain.(*ConformanceBrain)
}
