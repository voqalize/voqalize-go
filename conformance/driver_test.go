package conformance

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

var bg = context.Background()

// greeter answers SessionStart with "hello" on turn 1 and every UserMessage
// with "you said <text>", using speech ids from 1.
func greeter() func(*fakeConn, wire.Frame) {
	var seq uint64
	say := func(c *fakeConn, turn uint64, text string) {
		seq++
		c.push(&wire.SpeechStartFrame{SpeechID: seq, TurnID: turn}, &wire.SpeechChunkFrame{SpeechID: seq, Text: text}, &wire.SpeechEndFrame{SpeechID: seq})
	}
	return func(c *fakeConn, f wire.Frame) {
		switch f := f.(type) {
		case *wire.SessionStartFrame:
			say(c, 1, "hello")
		case *wire.UserMessageFrame:
			say(c, f.TurnID, "you said "+f.Text)
		}
	}
}

func finalizes(frames []wire.Frame) []wire.FinalizeFrame {
	var out []wire.FinalizeFrame
	for _, f := range frames {
		if fin, ok := f.(*wire.FinalizeFrame); ok {
			out = append(out, *fin)
		}
	}
	return out
}

func TestDriverGreetingAndTurn(t *testing.T) {
	w := newWorld(t)
	d, c := w.newTestDriver(greeter())
	var greet, turn *Turn
	var err1, err2 error
	w.run(func() {
		greet, err1 = d.StartSession(bg, StartOptions{})
		turn, err2 = d.UserSays(bg, "hi", TurnOptions{Language: "en"})
	})
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	if greet == nil || greet.TurnID != 1 || greet.Text() != "hello" || !greet.Completed {
		t.Fatalf("greeting = %+v", greet)
	}
	if turn.TurnID != 2 || turn.Text() != "you said hi" || !turn.Completed || turn.Interrupted || turn.Heard != nil {
		t.Fatalf("turn = %+v", turn)
	}
	sent := c.sentFrames()
	ss, ok := sent[0].(*wire.SessionStartFrame)
	if !ok || ss.SessionID != "conf-test" || ss.TurnID != 1 || ss.WireVersion != wire.WireVersion ||
		string(ss.Init) != "{}" || len(ss.Capabilities) != 5 {
		t.Fatalf("SessionStart = %+v", sent[0])
	}
	if um := sent[2].(*wire.UserMessageFrame); um.Text != "hi" || um.Language != "en" || um.TurnID != 2 {
		t.Fatalf("UserMessage = %+v", um)
	}
	want := []wire.FinalizeFrame{{SpeechID: 1, HeardText: "hello"}, {SpeechID: 2, HeardText: "you said hi"}}
	if got := finalizes(sent); !equalFinalizes(got, want) {
		t.Fatalf("finalizes = %+v, want %+v", got, want)
	}
	turns := d.Turns()
	if len(turns) != 2 || !turns[2].Finalized[2] || len(d.Log()) != 6 {
		t.Fatalf("turns = %+v, log = %d", turns, len(d.Log()))
	}
}

func equalFinalizes(a, b []wire.FinalizeFrame) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestDriverNoGreeting(t *testing.T) {
	w := newWorld(t)
	d, _ := w.newTestDriver(nil)
	var greet *Turn
	start := w.clk.Now()
	w.run(func() { greet, _ = d.StartSession(bg, StartOptions{}) })
	if greet != nil {
		t.Fatalf("greeting = %+v, want nil", greet)
	}
	if waited := w.clk.Now().Sub(start); waited < 3*time.Second || waited > 3100*time.Millisecond {
		t.Fatalf("waited %v, want the 3 s greeting timeout", waited)
	}
}

func TestDriverSilentTurnIsRecorded(t *testing.T) {
	// Python's _play_out does turns.setdefault: a turn the brain never spoke
	// on is still in turns, so check_bound_to_turn passes for it.
	w := newWorld(t)
	d, _ := w.newTestDriver(nil)
	var turn *Turn
	w.run(func() { turn, _ = d.UserSays(bg, "anyone?", TurnOptions{Timeout: time.Second}) })
	if turn.Completed || len(turn.Units) != 0 {
		t.Fatalf("turn = %+v", turn)
	}
	if _, ok := d.Turns()[turn.TurnID]; !ok {
		t.Fatal("silent turn not recorded")
	}
	if err := checkBracketsClosed(turn); err != nil {
		t.Fatal(err)
	}
	if err := checkCompleted(turn); err == nil {
		t.Fatal("checkCompleted passed a silent turn")
	}
}

func TestDriverBargeIn(t *testing.T) {
	w := newWorld(t)
	d, c := w.newTestDriver(func(c *fakeConn, f wire.Frame) {
		switch f := f.(type) {
		case *wire.UserMessageFrame:
			c.push(&wire.SpeechStartFrame{SpeechID: 3, TurnID: f.TurnID}, &wire.SpeechChunkFrame{SpeechID: 3, Text: "one. "})
		case *wire.InterruptionFrame:
			c.push(&wire.SpeechEndFrame{SpeechID: 3})
		}
	})
	var turn *Turn
	w.run(func() { turn, _ = d.BargeIn(bg, "count slowly", BargeInOptions{Interrupts: 2}) })
	if !turn.Interrupted || turn.Heard == nil || *turn.Heard != "one. " || !turn.Completed {
		t.Fatalf("turn = %+v", turn)
	}
	var kinds []string
	for _, f := range c.sentFrames() {
		switch f := f.(type) {
		case *wire.UserMessageFrame:
			kinds = append(kinds, "user")
		case *wire.InterruptionFrame:
			if f.ThroughTurn != 2 {
				t.Fatalf("through_turn %d", f.ThroughTurn)
			}
			kinds = append(kinds, "interrupt")
		case *wire.FinalizeFrame:
			kinds = append(kinds, "finalize:"+f.HeardText)
		}
	}
	if got := strings.Join(kinds, ","); got != "user,interrupt,interrupt,finalize:one. " {
		t.Fatalf("sent %s", got)
	}

	// A heard prefix overrides what arrived.
	w2 := newWorld(t)
	d2, c2 := w2.newTestDriver(func(c *fakeConn, f wire.Frame) {
		if f, ok := f.(*wire.UserMessageFrame); ok {
			c.push(&wire.SpeechStartFrame{SpeechID: 1, TurnID: f.TurnID}, &wire.SpeechChunkFrame{SpeechID: 1, Text: "abc"}, &wire.SpeechEndFrame{SpeechID: 1})
		}
	})
	prefix := "a"
	w2.run(func() { turn, _ = d2.BargeIn(bg, "x", BargeInOptions{WaitForComplete: true, HeardPrefix: &prefix}) })
	if *turn.Heard != "a" || finalizes(c2.sentFrames())[0].HeardText != "a" {
		t.Fatalf("turn = %+v", turn)
	}
}

func TestDriverBargeInBeforeAudio(t *testing.T) {
	w := newWorld(t)
	d, c := w.newTestDriver(func(c *fakeConn, f wire.Frame) {
		switch f := f.(type) {
		case *wire.UserMessageFrame:
			c.push(&wire.SpeechStartFrame{SpeechID: 9, TurnID: f.TurnID})
		case *wire.InterruptionFrame:
			c.push(&wire.SpeechEndFrame{SpeechID: 9})
		}
	})
	var turn *Turn
	start := w.clk.Now()
	w.run(func() { turn, _ = d.BargeIn(bg, "wait then x", BargeInOptions{NoWaitForSpeech: true}) })
	if turn.Heard == nil || *turn.Heard != "" {
		t.Fatalf("heard = %v", turn.Heard)
	}
	if fins := finalizes(c.sentFrames()); len(fins) != 1 || fins[0] != (wire.FinalizeFrame{SpeechID: 9}) {
		t.Fatalf("finalizes = %+v", fins)
	}
	// 150 ms beat, then the 250 ms quiet window.
	if waited := w.clk.Now().Sub(start); waited < 400*time.Millisecond {
		t.Fatalf("waited %v", waited)
	}

	// No unit at all: nothing to cut, Heard nil, nothing finalized.
	w2 := newWorld(t)
	d2, c2 := w2.newTestDriver(nil)
	w2.run(func() { turn, _ = d2.BargeIn(bg, "x", BargeInOptions{NoWaitForSpeech: true}) })
	if turn.Heard != nil || len(finalizes(c2.sentFrames())) != 0 {
		t.Fatalf("turn = %+v", turn)
	}
}

func TestDriverSpeechCancel(t *testing.T) {
	w := newWorld(t)
	d, c := w.newTestDriver(func(c *fakeConn, f wire.Frame) {
		if f, ok := f.(*wire.UserMessageFrame); ok {
			switch f.Text {
			case "cancel":
				c.push(
					&wire.SpeechStartFrame{SpeechID: 5, TurnID: f.TurnID},
					&wire.SpeechChunkFrame{SpeechID: 5, Text: "a"},
					&wire.SpeechChunkFrame{SpeechID: 5, Text: "b"},
					&wire.SpeechCancelFrame{SpeechID: 5},
					&wire.SpeechChunkFrame{SpeechID: 5, Text: "late"},
					&wire.SpeechEndFrame{SpeechID: 5},
					&wire.SpeechCancelFrame{SpeechID: 5}, // a second cancel is a no-op
					&wire.SpeechStartFrame{SpeechID: 6, TurnID: f.TurnID},
					&wire.SpeechChunkFrame{SpeechID: 6, Text: "c"},
					&wire.SpeechEndFrame{SpeechID: 6},
				)
			case "fence":
				// 7 ended, 8 cancelled while 9 is open: 7 is finalized first
				// through HeardOnCancel, then 8, then 9 empty.
				c.push(
					&wire.SpeechStartFrame{SpeechID: 7, TurnID: f.TurnID},
					&wire.SpeechChunkFrame{SpeechID: 7, Text: "x"},
					&wire.SpeechChunkFrame{SpeechID: 7, Text: "y"},
					&wire.SpeechEndFrame{SpeechID: 7},
					&wire.SpeechStartFrame{SpeechID: 8, TurnID: f.TurnID},
					&wire.SpeechChunkFrame{SpeechID: 8, Text: "p"},
					&wire.SpeechStartFrame{SpeechID: 9, TurnID: f.TurnID},
					&wire.SpeechChunkFrame{SpeechID: 9, Text: "q"},
					&wire.SpeechCancelFrame{SpeechID: 8},
					&wire.SpeechCancelFrame{SpeechID: 99},
				)
			}
		}
	})
	d.HeardOnCancel = func(u SpeechObs) string {
		if len(u.Texts) > 0 {
			return u.Texts[0]
		}
		return ""
	}
	var turn, fence *Turn
	w.run(func() {
		turn, _ = d.UserSays(bg, "cancel", TurnOptions{})
		fence, _ = d.UserSays(bg, "fence", TurnOptions{})
	})
	cut := turn.Units[0]
	if !cut.Cancelled || !cut.Ended || cut.Text() != "ab" || turn.Units[1].Text() != "c" || !turn.Completed {
		t.Fatalf("turn = %+v", turn)
	}
	want := []wire.FinalizeFrame{
		{SpeechID: 5, HeardText: "a"}, {SpeechID: 6, HeardText: "c"},
		{SpeechID: 7, HeardText: "x"}, {SpeechID: 8, HeardText: "p"}, {SpeechID: 9, HeardText: ""},
	}
	if got := finalizes(c.sentFrames()); !equalFinalizes(got, want) {
		t.Fatalf("finalizes = %+v, want %+v", got, want)
	}
	if len(d.Cancels()) != 4 {
		t.Fatalf("cancels = %d", len(d.Cancels()))
	}
	if !fence.Units[2].Cancelled || fence.Units[2].Text() != "q" {
		t.Fatalf("fence = %+v", fence)
	}
	var protoErr *wire.ErrorFrame
	for _, f := range c.sentFrames() {
		if e, ok := f.(*wire.ErrorFrame); ok {
			protoErr = e
		}
	}
	if protoErr == nil || protoErr.Code != wire.ErrorCodeProtocol || protoErr.Fatal ||
		protoErr.Message != "SpeechCancel names speech 99, which this session never opened" {
		t.Fatalf("error frame = %+v", protoErr)
	}
}

func TestDriverSpeechCancelWithoutCapability(t *testing.T) {
	w := newWorld(t)
	d, c := w.newTestDriver(func(c *fakeConn, f wire.Frame) {
		if f, ok := f.(*wire.UserMessageFrame); ok {
			c.push(&wire.SpeechStartFrame{SpeechID: 1, TurnID: f.TurnID}, &wire.SpeechChunkFrame{SpeechID: 1, Text: "a"},
				&wire.SpeechCancelFrame{SpeechID: 1}, &wire.SpeechChunkFrame{SpeechID: 1, Text: "b"}, &wire.SpeechEndFrame{SpeechID: 1})
		}
	})
	d.Capabilities = []wire.Capability{wire.CapabilityLate}
	var turn *Turn
	w.run(func() { turn, _ = d.UserSays(bg, "x", TurnOptions{}) })
	if turn.Units[0].Cancelled || turn.Units[0].Text() != "ab" || len(d.Cancels()) != 1 {
		t.Fatalf("turn = %+v", turn)
	}
	if fins := finalizes(c.sentFrames()); len(fins) != 1 || fins[0].HeardText != "ab" {
		t.Fatalf("finalizes = %+v", fins)
	}
}

func TestDriverConfigureRequests(t *testing.T) {
	w := newWorld(t)
	var reqID uint64
	d, c := w.newTestDriver(func(c *fakeConn, f wire.Frame) {
		if _, ok := f.(*wire.UserMessageFrame); ok {
			reqID++
			c.push(&wire.ConfigureFrame{RequestID: reqID})
		}
	})
	w.run(func() {
		_, _ = d.UserSays(bg, "accept", TurnOptions{Timeout: 100 * time.Millisecond})
		d.Reject["configure"] = "no voices here"
		d.RejectCodes["configure"] = wire.ErrorCodeUnsupportedVoice
		_, _ = d.UserSays(bg, "reject", TurnOptions{Timeout: 100 * time.Millisecond})
		delete(d.RejectCodes, "configure")
		_, _ = d.UserSays(bg, "reject without code", TurnOptions{Timeout: 100 * time.Millisecond})
		d.Withhold["configure"] = true
		_, _ = d.UserSays(bg, "withhold", TurnOptions{Timeout: 100 * time.Millisecond})
	})
	var resps []*wire.ResponseFrame
	for _, f := range c.sentFrames() {
		if r, ok := f.(*wire.ResponseFrame); ok {
			resps = append(resps, r)
		}
	}
	if len(resps) != 3 || len(d.Requests()) != 4 {
		t.Fatalf("responses %d, requests %d", len(resps), len(d.Requests()))
	}
	if !resps[0].Accepted || resps[0].Detail != "" || resps[0].Code != nil || resps[0].RequestID != 1 {
		t.Fatalf("accept = %+v", resps[0])
	}
	if resps[1].Accepted || resps[1].Detail != "no voices here" || resps[1].Code == nil || *resps[1].Code != wire.ErrorCodeUnsupportedVoice {
		t.Fatalf("reject = %+v", resps[1])
	}
	if resps[2].Accepted || resps[2].Code != nil {
		t.Fatalf("reject without code = %+v", resps[2])
	}
}

func TestDriverDumpAndRTVI(t *testing.T) {
	w := newWorld(t)
	d, c := w.newTestDriver(func(c *fakeConn, f wire.Frame) {
		if f, ok := f.(*wire.RTVIFrame); ok && strings.Contains(string(f.Data), ConformanceDumpEvent) {
			c.push(
				&wire.RTVIFrame{Type: wire.RTVITypeUICommand, Data: wire.JSON(`["not", "an", "object"]`)},
				&wire.RTVIFrame{Type: wire.RTVITypeServerMessage, Data: wire.JSON(`{"command": "x"}`)},
				&wire.RTVIFrame{Type: wire.RTVITypeUICommand, Data: wire.JSON(`{"command": "__voqal.conformance.state", "payload": {"messages": [], "z": 1}}`)},
			)
		}
	})
	var state any
	var err error
	w.run(func() { state, err = d.dumpConversation(bg, 0) })
	if err != nil {
		t.Fatal(err)
	}
	if pyRepr(state) != "{'messages': [], 'z': 1}" {
		t.Fatalf("state = %s", pyRepr(state))
	}
	if len(d.RTVI()) != 3 || len(d.UICommands()) != 1 {
		t.Fatalf("rtvi %d ui %d", len(d.RTVI()), len(d.UICommands()))
	}
	sent := c.sentFrames()[0].(*wire.RTVIFrame)
	if sent.Type != wire.RTVITypeClientMessage || string(sent.Data) != `{"t": "__voqal.conformance.dump", "d": {}}` || sent.ID != nil {
		t.Fatalf("dump request = %+v %s", sent, sent.Data)
	}

	// No answer: TimeoutError, as Python raises.
	w2 := newWorld(t)
	d2, _ := w2.newTestDriver(nil)
	w2.run(func() { _, err = d2.dumpConversation(bg, time.Second) })
	if err == nil || errorText(err) != "TimeoutError: brain did not echo __voqal.conformance.state" {
		t.Fatalf("err = %v", err)
	}
}

func TestDriverDumpFalsyPayload(t *testing.T) {
	w := newWorld(t)
	d, _ := w.newTestDriver(func(c *fakeConn, f wire.Frame) {
		if _, ok := f.(*wire.RTVIFrame); ok {
			c.push(&wire.RTVIFrame{Type: wire.RTVITypeUICommand, Data: wire.JSON(`{"command": "__voqal.conformance.state", "payload": null}`)})
		}
	})
	var state any
	w.run(func() { state, _ = d.dumpConversation(bg, 0) })
	if o, ok := state.(pyjson.Object); !ok || len(o) != 0 {
		t.Fatalf("state = %#v", state)
	}
}

func TestDriverWaitClosed(t *testing.T) {
	w := newWorld(t)
	d, c := w.newTestDriver(nil)
	c.closeWith(4000)
	var code int
	w.run(func() { code = d.WaitClosed(bg, 3*time.Second) })
	if code != 4000 || d.CloseCode() != 4000 {
		t.Fatalf("code = %d", code)
	}

	w2 := newWorld(t)
	d2, _ := w2.newTestDriver(nil)
	start := w2.clk.Now()
	w2.run(func() { code = d2.WaitClosed(bg, 2*time.Second) })
	if code != 0 || w2.clk.Now().Sub(start) < 2*time.Second {
		t.Fatalf("code = %d after %v", code, w2.clk.Now().Sub(start))
	}
}

func TestDriverUserIdleAndCancel(t *testing.T) {
	w := newWorld(t)
	d, c := w.newTestDriver(nil)
	reason := "bye"
	w.run(func() {
		_, _ = d.UserIdle(bg, IdleOptions{Timeout: time.Millisecond})
		_, _ = d.UserIdle(bg, IdleOptions{Level: 3, Idle: 45 * time.Second, Timeout: time.Millisecond})
		_ = d.SendCancel(bg, &reason)
	})
	sent := c.sentFrames()
	a, b := sent[0].(*wire.UserIdleFrame), sent[1].(*wire.UserIdleFrame)
	if *a != (wire.UserIdleFrame{TurnID: 2, Level: 1, Idle: 30 * time.Second}) || *b != (wire.UserIdleFrame{TurnID: 3, Level: 3, Idle: 45 * time.Second}) {
		t.Fatalf("idle frames %+v %+v", a, b)
	}
	if cf := sent[2].(*wire.CancelFrame); cf.Reason == nil || *cf.Reason != "bye" {
		t.Fatalf("cancel = %+v", cf)
	}
}

func TestDriverAccessorsCopy(t *testing.T) {
	w := newWorld(t)
	d, _ := w.newTestDriver(greeter())
	w.run(func() { _, _ = d.StartSession(bg, StartOptions{}) })
	turns := d.Turns()
	turns[1].Units[0].Texts[0] = "mutated"
	turns[1].Finalized[42] = true
	if again := d.Turns(); again[1].Units[0].Texts[0] != "hello" || again[1].Finalized[42] {
		t.Fatal("Turns returned shared state")
	}
	log := d.Log()
	log[0] = Recorded{}
	if d.Log()[0].Frame == nil {
		t.Fatal("Log returned shared state")
	}
}

func TestWithSessionID(t *testing.T) {
	cases := map[string]string{
		"ws://127.0.0.1:8787":                   "ws://127.0.0.1:8787?session_id=conf-1",
		"ws://h/brain?x=1&session_id=old&y=a+b": "ws://h/brain?x=1&y=a+b&session_id=conf-1",
		"wss://h/p?blank=&k=v%2Fw":              "wss://h/p?blank=&k=v%2Fw&session_id=conf-1",
		"ws://h/p?flag":                         "ws://h/p?flag=&session_id=conf-1",
	}
	for in, want := range cases {
		if got := NewDirectConnection(in, "conf-1", "").URL(); got != want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
}

// The reader dies on a frame it cannot decode (Python's reader task raises):
// the close that follows it is never seen (a wait runs out), and Close
// returns the error. (The fake world needs an empty inbox to move its clock,
// so nothing else follows.)
func TestDriverReaderDiesOnUndecodableFrame(t *testing.T) {
	w := newWorld(t)
	d, c := w.newTestDriver(nil)
	c.pushRaw([]byte("garbage!")) // eight bytes, under no key
	c.closeWith(1000)             // unseen: the reader is gone
	var code int
	start := w.clk.Now()
	w.run(func() { code = d.WaitClosed(bg, time.Second) })
	if code != 0 || w.clk.Now().Sub(start) < time.Second || len(d.Log()) != 0 {
		t.Fatalf("code %d after %v, log %d", code, w.clk.Now().Sub(start), len(d.Log()))
	}
	err := d.Close()
	var re *readerError
	if !errors.As(err, &re) || err.Error() != "the driver's reader stopped: errorString: unknown payload" {
		t.Fatalf("Close = %v", err)
	}
}

// The reader dies when an answer it sends fails (Python's _route send is not
// caught): here the brain asked for a configure and closed at once.
func TestDriverReaderDiesOnFailedSend(t *testing.T) {
	w := newWorld(t)
	d, c := w.newTestDriver(nil)
	c.pushThenClose(4000, &wire.ConfigureFrame{RequestID: 1})
	var code int
	w.run(func() { code = d.WaitClosed(bg, time.Second) })
	if code != 0 || len(d.Requests()) != 1 || len(d.Log()) != 1 {
		t.Fatalf("code %d, requests %d, log %d", code, len(d.Requests()), len(d.Log()))
	}
	if err := d.Close(); err == nil || err.Error() != "the driver's reader stopped: ConnectionClosedError: closed" {
		t.Fatalf("Close = %v", err)
	}
}

// A clean session closes with no error, and so does its context.
func TestDriverCloseClean(t *testing.T) {
	w := newWorld(t)
	d, _ := w.newTestDriver(greeter())
	w.run(func() { _, _ = d.StartSession(bg, StartOptions{}) })
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
}

// A Turn's Units are a snapshot; the scenarios read the live units where
// Python reads Turn.units after a later wait.
func TestTurnLiveUnits(t *testing.T) {
	w := newWorld(t)
	d, c := w.newTestDriver(greeter())
	var turn *Turn
	w.run(func() {
		_, _ = d.StartSession(bg, StartOptions{})
		turn, _ = d.UserSays(bg, "hi", TurnOptions{})
		n := len(d.Log())
		c.push(&wire.SpeechChunkFrame{SpeechID: 2, Text: " (late)"})
		_, _ = d.waitFor(bg, func() bool { return len(d.log) > n }, time.Second)
	})
	if turn.Text() != "you said hi" || len(turn.Units) != 1 {
		t.Fatalf("snapshot %q", turn.Text())
	}
	if got := turn.currentText(); got != "you said hi (late)" {
		t.Fatalf("live %q", got)
	}
	if u := turn.currentUnits(); len(u) != 1 || u[0].Texts[1] != " (late)" {
		t.Fatalf("live units %+v", u)
	}
	// A Turn not made by a driver reads its Units.
	plain := Turn{Units: []SpeechObs{{Texts: []string{"x"}}}}
	if plain.currentText() != "x" {
		t.Fatal(plain.currentText())
	}
}
