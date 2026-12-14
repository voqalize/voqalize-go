package voqalize

// Session.ReportStep: what a turn did, on the wire. Ported from the
// session.report_step half of the Python SDK's tests/unit/test_turn_steps.py
// (the voice-core half belongs to the Go voice brains, phase 3), plus the
// in-turn default, which Python reads from a context variable and Go from the
// Session the speaking hook was handed.

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

func turnSteps(fs []wire.Frame) []*wire.TurnStepFrame {
	var out []*wire.TurnStepFrame
	for _, f := range fs {
		if s, ok := f.(*wire.TurnStepFrame); ok {
			out = append(out, s)
		}
	}
	return out
}

func turnPtr(n uint64) *uint64 { return &n }

func TestReportStepNeedsTheCapability(t *testing.T) {
	c, rec, _ := newCore()
	if c.base.CanReportSteps() {
		t.Fatal("CanReportSteps without the capability")
	}
	err := c.base.ReportStep(TurnStep{Kind: "database", Name: "orders", Duration: 5 * time.Millisecond}, turnPtr(1))
	var u *UnsupportedError
	if !errors.As(err, &u) || u.Op != "report_step" || u.Capability != wire.CapabilityTurnSteps || !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v", err)
	}
	if len(rec.frames) != 0 {
		t.Fatalf("sent %s", frameNames(rec.frames))
	}
}

func TestReportStepOutsideATurnNeedsItsTurnID(t *testing.T) {
	c, rec, _ := newCore(wire.CapabilityTurnSteps)
	c.beganTurn(1)
	err := c.base.ReportStep(TurnStep{Kind: "database", Name: "orders", Duration: 5 * time.Millisecond}, nil)
	if err == nil || err.Error() != "report_step was called outside a turn without a turn_id; pass the turn the step belongs to." {
		t.Fatalf("err = %v", err)
	}
	err = c.base.ReportStep(TurnStep{Kind: "database", Name: "orders", Duration: 5 * time.Millisecond,
		Counts: map[string]uint64{"rows": 14}}, turnPtr(1))
	if err != nil {
		t.Fatal(err)
	}
	steps := turnSteps(rec.frames)
	if len(steps) != 1 {
		t.Fatalf("frames = %s", frameNames(rec.frames))
	}
	s := steps[0]
	if s.TurnID != 1 || s.Kind != "database" || s.Name != "orders" || s.Provider != "" ||
		!maps.Equal(s.Counts, map[string]uint64{"rows": 14}) || s.Duration != 5*time.Millisecond || s.FirstOutput != nil {
		t.Fatalf("step = %+v", s)
	}
}

// Turn 1 began when the session opened; a step reported now with no Start
// began Duration before now, and one too long for the turn starts at its
// beginning.
func TestReportStepWithNoStartIsPlacedAsEndingNow(t *testing.T) {
	c, rec, clk := newCore(wire.CapabilityTurnSteps)
	c.beganTurn(1)
	clk.Advance(400 * time.Millisecond)
	report := func(step TurnStep) {
		t.Helper()
		if err := c.base.ReportStep(step, turnPtr(1)); err != nil {
			t.Fatal(err)
		}
	}
	report(TurnStep{Kind: "http", Name: "weather", Duration: 0})
	report(TurnStep{Kind: "http", Name: "weather", Duration: 100 * time.Millisecond})
	report(TurnStep{Kind: "http", Name: "weather", Duration: 1000 * time.Second})
	report(TurnStep{Kind: "mcp", Name: "calendar", Duration: 30 * time.Millisecond, Start: new(250 * time.Millisecond)})
	var starts []time.Duration
	for _, s := range turnSteps(rec.frames) {
		starts = append(starts, s.Start)
	}
	want := []time.Duration{400 * time.Millisecond, 300 * time.Millisecond, 0, 250 * time.Millisecond}
	if len(starts) != len(want) {
		t.Fatalf("starts = %v", starts)
	}
	for i := range want {
		if starts[i] != want[i] {
			t.Fatalf("starts = %v, want %v", starts, want)
		}
	}
}

func TestReportStepForATurnTheSessionNeverSawNeedsItsStart(t *testing.T) {
	c, rec, _ := newCore(wire.CapabilityTurnSteps)
	err := c.base.ReportStep(TurnStep{Kind: "http", Name: "weather", Duration: 3 * time.Millisecond}, turnPtr(99))
	if err == nil || err.Error() != "report_step: turn 99 began too long ago to place the step; give its start_ms." {
		t.Fatalf("err = %v", err)
	}
	// With its Start it needs nothing remembered.
	if err := c.base.ReportStep(TurnStep{Kind: "http", Start: new(time.Duration(0))}, turnPtr(99)); err != nil {
		t.Fatal(err)
	}
	if n := len(turnSteps(rec.frames)); n != 1 {
		t.Fatalf("%d steps", n)
	}
}

func TestReportStepRemembersTheNewestTurns(t *testing.T) {
	c, _, _ := newCore(wire.CapabilityTurnSteps)
	for turn := uint64(1); turn <= turnsRemembered+1; turn++ {
		c.beganTurn(turn)
	}
	c.beganTurn(2) // seen again: keeps its place
	step := TurnStep{Kind: "tool", Name: "ping"}
	if err := c.base.ReportStep(step, turnPtr(1)); err == nil || !strings.Contains(err.Error(), "start_ms") {
		t.Fatalf("turn 1: err = %v", err)
	}
	for _, turn := range []uint64{2, turnsRemembered + 1} {
		if err := c.base.ReportStep(step, turnPtr(turn)); err != nil {
			t.Fatalf("turn %d: %v", turn, err)
		}
	}
}

// Inside a speaking hook, the Session it was handed knows its turn, deferred
// calls included, and the step is timed from the turn's stimulus.
func TestReportStepInsideATurnNamesThatTurn(t *testing.T) {
	v := newVoq(t)
	v.open(&fnBrain{onMessage: func(_ context.Context, s *Session, _ UserMessage, out Speaker) error {
		defer s.ReportStep(TurnStep{Kind: "model", Name: "m", Provider: "google", Duration: 0}, nil) //nolint:errcheck
		return s.ReportStep(TurnStep{Kind: "tool", Name: "lookup", Duration: 0, FirstOutput: new(time.Millisecond)}, nil)
	}})
	turn := v.says("what is it?")
	v.until("two steps", func() bool { return len(turnSteps(v.log)) == 2 })
	steps := turnSteps(v.frames())
	if steps[0].TurnID != turn || steps[1].TurnID != turn {
		t.Fatalf("steps = %+v %+v, want turn %d", steps[0], steps[1], turn)
	}
	if steps[0].Kind != "tool" || *steps[0].FirstOutput != time.Millisecond || steps[1].Provider != "google" {
		t.Fatalf("steps = %+v %+v", steps[0], steps[1])
	}
	// The fake clock never moved: the work ended as its stimulus arrived.
	if steps[0].Start != 0 || steps[1].Start != 0 {
		t.Fatalf("starts %v %v", steps[0].Start, steps[1].Start)
	}
}

// A step's counts go out as a copy: the brain may reuse its map.
func TestReportStepSendsACopyOfTheCounts(t *testing.T) {
	c, rec, _ := newCore(wire.CapabilityTurnSteps)
	counts := map[string]uint64{"input_tokens": 10}
	if err := c.base.ReportStep(TurnStep{Kind: "model", Start: new(time.Duration(0)), Counts: counts}, turnPtr(1)); err != nil {
		t.Fatal(err)
	}
	counts["input_tokens"] = 99
	if got := turnSteps(rec.frames)[0].Counts["input_tokens"]; got != 10 {
		t.Fatalf("sent %d", got)
	}
}
