package voqalize

import (
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// Python: round(2.5) == 2, round(3.5) == 4, round(-2.5) == -2.
func TestRoundMsIsPythonsRound(t *testing.T) {
	us := time.Microsecond
	for _, c := range []struct{ in, want time.Duration }{
		{0, 0},
		{499 * us, 0},
		{500 * us, 0},
		{501 * us, time.Millisecond},
		{1500 * us, 2 * time.Millisecond},
		{2500 * us, 2 * time.Millisecond},
		{2500*us + 1, 3 * time.Millisecond},
		{3500 * us, 4 * time.Millisecond},
		{3499 * us, 3 * time.Millisecond},
		{-2500 * us, -2 * time.Millisecond},
		{-3500 * us, -4 * time.Millisecond},
		{-2600 * us, -3 * time.Millisecond},
		{1000500 * us, 1000 * time.Millisecond},
	} {
		if got := roundMs(c.in); got != c.want {
			t.Errorf("roundMs(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

// ReportStep places a step with no Start at round(elapsed ms) − duration, with
// Python's round: 2.5 ms elapsed is 2, 3.5 ms is 4.
func TestReportStepRoundsElapsedTiesToEven(t *testing.T) {
	c, rec, clk := newCore(wire.CapabilityTurnSteps)
	c.beganTurn(1)
	clk.Advance(2500 * time.Microsecond)
	if err := c.base.ReportStep(TurnStep{Kind: "http"}, turnPtr(1)); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Millisecond)
	if err := c.base.ReportStep(TurnStep{Kind: "http"}, turnPtr(1)); err != nil {
		t.Fatal(err)
	}
	steps := turnSteps(rec.frames)
	if len(steps) != 2 || steps[0].Start != 2*time.Millisecond || steps[1].Start != 4*time.Millisecond {
		t.Fatalf("steps = %+v", steps)
	}
}
