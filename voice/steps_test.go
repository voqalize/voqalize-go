package voice

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/wire"
)

// Ports of the Python SDK's tests/unit/test_turn_steps.py, the voice core's
// half: what a turn did, on the wire, as TurnStep frames. Driven through
// voqalize.RunSession over an in-memory channel, as Voqalize drives a turn,
// so each step carries the turn it belongs to; inside a testing/synctest
// bubble, so the core's clock and the session's are the same virtual clock
// and the scripted model's pace is virtual time.
//
// The session.report_step half (test_report_step_needs_the_capability,
// test_report_step_outside_a_turn_needs_its_turn_id,
// test_a_step_with_no_start_is_placed_as_ending_now,
// test_a_step_for_a_turn_the_session_never_saw_needs_its_start) is ported in
// the root package's steps_test.go (phase 1).

type memChannel struct {
	inbox chan []byte
	mu    sync.Mutex
	out   [][]byte
}

var errClosed = errors.New("closed by the test")

func (c *memChannel) Send(ctx context.Context, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out = append(c.out, append([]byte(nil), data...))
	return nil
}

func (c *memChannel) Recv(ctx context.Context) ([]byte, error) {
	select {
	case b := <-c.inbox:
		if b == nil {
			return nil, errClosed
		}
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// session runs brain for one turn ("hello") on a session advertising caps,
// and returns every TurnStep frame it sent.
func session(t *testing.T, brain voqalize.Brain, caps ...wire.Capability) []*wire.TurnStepFrame {
	t.Helper()
	ser := wire.WireSerializer{}
	send := func(ch *memChannel, f wire.Frame) {
		b, err := ser.Serialize(f)
		if err != nil {
			t.Fatal(err)
		}
		ch.inbox <- b
	}
	ch := &memChannel{inbox: make(chan []byte, 16)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- voqalize.RunSession(ctx, ch, func(context.Context, voqalize.Identity) (voqalize.Brain, error) {
			return brain, nil
		}, voqalize.RunOptions{SessionID: "s", AllowUnverified: true})
	}()
	send(ch, &wire.SessionStartFrame{SessionID: "s", TurnID: 1, WireVersion: wire.WireVersion, Capabilities: caps})
	synctest.Wait()
	send(ch, &wire.UserMessageFrame{TurnID: 2, Text: "hello"})
	synctest.Wait()
	time.Sleep(time.Second) // virtual: lets the scripted model's pace run out
	synctest.Wait()
	ch.inbox <- nil
	<-done

	var steps []*wire.TurnStepFrame
	ch.mu.Lock()
	defer ch.mu.Unlock()
	for _, b := range ch.out {
		f, err := ser.DeserializeMessage(b)
		if err != nil {
			t.Fatal(err)
		}
		if s, ok := f.(*wire.TurnStepFrame); ok {
			steps = append(steps, s)
		}
	}
	return steps
}

// bubbleRig is a rig whose clock is the bubble's (the real clock, virtual
// inside synctest), with the model taking pace before each chunk.
func bubbleRig(script []fChunk, pace time.Duration, opts ...func(*Options)) *rig {
	r := newRig(script, opts...)
	r.core.clock = clock.Real
	r.model.pace = pace
	r.model.log = nil
	return r
}

func usage(prompt int64, cached, out, thoughts int64) *ModelUsage {
	return &ModelUsage{Input: &prompt, CachedInput: &cached, Output: &out, Reasoning: &thoughts}
}

func costing(hop []fChunk, u *ModelUsage) []fChunk {
	hop = append([]fChunk(nil), hop...)
	hop[len(hop)-1].usage = u
	return hop
}

// lookup is marked, so the turn asks twice: model, tool, model, in the order
// they ended, each with its own counts.
func TestATurnReportsEachRequestAndEachToolAsAStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := bubbleRig(join(
			costing(calls("lookup"), usage(100, 40, 5, 2)),
			// Gemini leaves out a zero count; once it reported the prompt, its
			// layer reports that as a zero, not an unknown.
			costing(text("It is 42."), usage(150, 0, 4, 0)),
		), 10*time.Millisecond)
		steps := session(t, r.core, wire.CapabilityTurnSteps)
		if len(steps) != 3 {
			t.Fatalf("%d steps", len(steps))
		}
		tool, first, second := steps[0], steps[1], steps[2]
		for _, s := range steps {
			if s.TurnID != 2 {
				t.Fatalf("turn id %d", s.TurnID)
			}
		}
		equal(t, "kinds", [][2]string{{tool.Kind, tool.Name}, {first.Kind, first.Name}, {second.Kind, second.Name}},
			[][2]string{{"tool", "lookup"}, {"model", "gemini-test"}, {"model", "gemini-test"}})
		if first.Provider != "google" || tool.Provider != "" {
			t.Fatal(first.Provider, tool.Provider)
		}
		equal(t, "first counts", first.Counts, map[string]uint64{
			"input_tokens": 100, "cached_input_tokens": 40, "output_tokens": 5, "reasoning_tokens": 2,
		})
		equal(t, "second counts", second.Counts, map[string]uint64{
			"input_tokens": 150, "cached_input_tokens": 0, "output_tokens": 4, "reasoning_tokens": 0,
		})
		// One timeline: the tool ran inside the first request's stream, and
		// the second request began after the first ended.
		ms := time.Millisecond
		if first.Start > tool.Start+ms ||
			tool.Start+tool.Duration > first.Start+first.Duration+ms ||
			second.Start < first.Start+first.Duration-ms {
			t.Fatalf("timeline: tool %v+%v first %v+%v second %v+%v",
				tool.Start, tool.Duration, first.Start, first.Duration, second.Start, second.Duration)
		}
		if first.Duration != 20*ms || second.Duration != 20*ms || second.Start != 20*ms {
			t.Fatalf("durations: first %v second %v at %v", first.Duration, second.Duration, second.Start)
		}
		if first.FirstOutput == nil || *first.FirstOutput != 10*ms {
			t.Fatalf("first output %v", first.FirstOutput)
		}
		if tool.FirstOutput != nil {
			t.Fatal("a tool has no first output")
		}
	})
}

// A tool step lasts as long as the tool ran.
func TestAToolStepIsTimedAroundTheTool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := bubbleRig(calls("ping"), 0)
		r.coach.during = func() { time.Sleep(15 * time.Millisecond) }
		steps := session(t, r.core, wire.CapabilityTurnSteps)
		var tools int
		for _, st := range steps {
			if st.Kind == "tool" {
				tools++
				if st.Duration != 15*time.Millisecond {
					t.Fatalf("tool step lasted %v", st.Duration)
				}
			}
		}
		if tools != 1 {
			t.Fatalf("%d tool steps", tools)
		}
	})
}

func TestCountsTheAPINeverReportedStayOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := bubbleRig(text("Hi."), 0)
		steps := session(t, r.core, wire.CapabilityTurnSteps)
		if len(steps) != 1 || steps[0].Kind != "model" || len(steps[0].Counts) != 0 {
			t.Fatalf("%+v", steps)
		}
	})
}

func TestNothingIsSentToAVoqalizeThatDoesNotRecordThem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := bubbleRig(calls("ping"), 0)
		if steps := session(t, r.core); len(steps) != 0 {
			t.Fatalf("%+v", steps)
		}
	})
}

// test_report_steps_false_keeps_them_off_the_wire and
// test_the_constructor_takes_the_opt_out: Options.NoReportSteps.
func TestNoReportStepsKeepsThemOffTheWire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := bubbleRig(calls("ping"), 0, func(o *Options) { o.NoReportSteps = true })
		if !r.core.opts.NoReportSteps {
			t.Fatal("the option did not reach the core")
		}
		if steps := session(t, r.core, wire.CapabilityTurnSteps); len(steps) != 0 {
			t.Fatalf("%+v", steps)
		}
	})
}

// The turn line: hops, calls, times, and the summed counts; never speech.
func TestATurnLogsWhatItCostAndNeverWhatWasSaid(t *testing.T) {
	r := newRig(join(
		costing(calls("lookup"), usage(100, 40, 5, 2)),
		costing(text("It is 42."), usage(150, 0, 4, 0)),
	))
	logs := captureLogs(t, slog.LevelInfo)
	r.turn(t)
	lines := logs()
	want := "turn: model=gemini-test hops=2 calls=1 awaited=1 speechless=no open=0ms speak=0ms total=0ms prompt=250 cached=40 output=9 thoughts=2"
	if !anyContains(lines, want) {
		t.Fatalf("logs %q", lines)
	}
	if anyContains(lines, "It is 42") {
		t.Fatal("speech reached the log")
	}
}

func TestATurnThatNeverSpokeReportsNoTimeToSpeech(t *testing.T) {
	r := newRig(calls("ping"))
	logs := captureLogs(t, slog.LevelInfo)
	r.turn(t)
	if !anyContains(logs(), "speechless=yes open=0ms speak=none total=0ms — no usage reported") {
		t.Fatalf("logs %q", logs())
	}
}
