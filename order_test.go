package voqalize

// The order turns begin in (adapter.go spawnTurn): Python spawns every turn as
// an asyncio task, and the loop starts tasks first in, first out, each running
// until its first await. These cases queue frames behind a consumer held in
// OnSessionStart, so several turns are spawned back to back the moment it is
// released, which is where goroutine scheduling used to decide the order.
// Run them with -race -count=200: before the fix the greeting ones failed in
// a share of runs, never in all of them.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go/wire"
)

// speech renders the speech frames of the log, in order.
func speech(fs []wire.Frame) string {
	var out []string
	for _, f := range fs {
		switch f := f.(type) {
		case *wire.SpeechStartFrame:
			out = append(out, fmt.Sprintf("start(%d,turn %d)", f.SpeechID, f.TurnID))
		case *wire.SpeechChunkFrame:
			out = append(out, fmt.Sprintf("chunk(%d,%q)", f.SpeechID, f.Text))
		case *wire.SpeechEndFrame:
			out = append(out, fmt.Sprintf("end(%d)", f.SpeechID))
		}
	}
	return strings.Join(out, " ")
}

// heldStart is a brain whose OnSessionStart holds the consumer until release
// is closed, so frames sent meanwhile queue behind it.
func heldStart(b *fnBrain) (brain *fnBrain, release func()) {
	ch := make(chan struct{})
	b.onStart = func(ctx context.Context, _ *Session) error {
		select {
		case <-ch:
		case <-ctx.Done():
		}
		return nil
	}
	return b, func() { close(ch) }
}

func (v *voq) endedUnits(n int) {
	v.t.Helper()
	v.until(fmt.Sprintf("%d ended units", n), func() bool {
		ended := 0
		for _, u := range v.units {
			if u.ended {
				ended++
			}
		}
		return ended >= n
	})
}

// The parity case configure_bypasses_lanes: a message queued while
// OnSessionStart runs is answered after the greeting, whole, and its speech
// is the second unit (brain.py _start spawns the greeting before the feeder
// takes the queued message).
func TestGreetingFinishesBeforeQueuedTurn(t *testing.T) {
	v := newVoq(t)
	brain, release := heldStart(echo("Vanakkam"))
	v.open(brain)
	v.says("queued")
	release()
	v.endedUnits(2)

	want := `start(1,turn 1) chunk(1,"Vanakkam") end(1) start(2,turn 2) chunk(2,"echo: queued") end(2)`
	if got := speech(v.frames()); got != want {
		t.Fatalf("speech:\n got %s\nwant %s", got, want)
	}
}

// The same for an idle turn: every turn queued behind the greeting waits for
// it, whichever hook answers.
func TestGreetingFinishesBeforeQueuedIdle(t *testing.T) {
	v := newVoq(t)
	b := echo("Vanakkam")
	b.onIdle = func(_ context.Context, _ *Session, _ UserIdle, out Speaker) error {
		return say(out, "still there?")
	}
	brain, release := heldStart(b)
	v.open(brain)
	v.send(&wire.UserIdleFrame{TurnID: 2, Level: 1})
	release()
	v.endedUnits(2)

	want := `start(1,turn 1) chunk(1,"Vanakkam") end(1) start(2,turn 2) chunk(2,"still there?") end(2)`
	if got := speech(v.frames()); got != want {
		t.Fatalf("speech:\n got %s\nwant %s", got, want)
	}
}

// A greeting cut before it began never speaks, and the turn queued behind it
// still runs: the order of turns never leaves one waiting on a dead one.
func TestCutGreetingDoesNotHoldLaterTurns(t *testing.T) {
	v := newVoq(t)
	brain, release := heldStart(echo("Hello"))
	v.open(brain)
	v.says("after")
	release()
	v.send(&wire.InterruptionFrame{ThroughTurn: 1})
	v.until("turn 2 spoke", func() bool {
		for _, id := range v.turnUnits[2] {
			if v.units[id].ended {
				return true
			}
		}
		return false
	})
	fs := v.frames()
	last1, first2 := -1, len(fs)
	for i, f := range fs {
		if s, ok := f.(*wire.SpeechStartFrame); ok {
			if s.TurnID == 1 {
				last1 = i
			} else if i < first2 {
				first2 = i
			}
		}
	}
	if last1 > first2 {
		t.Fatalf("the greeting spoke after turn 2: %s", speech(fs))
	}
}

// An app message queued behind a held OnSessionStart waits for the greeting
// too: its OnRTVI frame lands after the greeting's whole unit, never before
// or inside it (Python's greeting runs whole before any task queued behind
// it).
func TestGreetingFinishesBeforeQueuedAppMessage(t *testing.T) {
	v := newVoq(t)
	b := echo("Vanakkam")
	sent := make(chan struct{})
	b.onRTVI = func(_ context.Context, s *Session, _ RTVIMessage) error {
		defer close(sent)
		return s.SendRTVI(wire.RTVITypeServerMessage, map[string]any{"tapped": true}, nil)
	}
	brain, release := heldStart(b)
	v.open(brain)
	v.send(&wire.RTVIFrame{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`{"t": "tap"}`)})
	release()
	<-sent
	v.endedUnits(1)
	v.until("app frame sent", func() bool { // runs with v.mu held
		for _, f := range v.log {
			if r, ok := f.(*wire.RTVIFrame); ok && r.Type == wire.RTVITypeServerMessage {
				return true
			}
		}
		return false
	})

	endAt, rtviAt := -1, -1
	for i, f := range v.frames() {
		switch f := f.(type) {
		case *wire.SpeechEndFrame:
			if f.SpeechID == 1 && endAt < 0 {
				endAt = i
			}
		case *wire.RTVIFrame:
			if f.Type == wire.RTVITypeServerMessage && rtviAt < 0 {
				rtviAt = i
			}
		}
	}
	if endAt < 0 || rtviAt < endAt {
		t.Fatalf("app frame at %d, greeting ended at %d: %s", rtviAt, endAt, speech(v.frames()))
	}
}
