package voice

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/wire"
)

// A call that arrives after a finalize took its unit out of the context
// (nothing of the unit's speech was heard, and the model still streams).
// Python's _file raises there: the tool has run, no result is filed, no tool
// step is reported, no follow-up request is made, and the turn ends with the
// error. Found by the phase-4 fuzz (min_G2_first_output, min_T2).

// heardNothing finalizes the unit the moment its first chunk is spoken, as
// heard "".
type heardNothing struct {
	voqalize.Speaker
	core *VoiceCore[*fTurn, *fRequest]
	s    *voqalize.Session
	id   int64
	done bool
}

func (h *heardNothing) Start() (int64, error) {
	id, err := h.Speaker.Start()
	h.id = id
	return id, err
}

func (h *heardNothing) Chunk(text string) error {
	if err := h.Speaker.Chunk(text); err != nil {
		return err
	}
	if !h.done {
		h.done = true
		return h.core.OnFinalize(context.Background(), h.s, voqalize.Finalize{SpeechID: h.id, Heard: ""})
	}
	return nil
}

// droppedUnitScript speaks, then calls lookup (marked: its result is needed
// now) in the same response; a second response would answer.
func droppedUnitScript() []fChunk {
	return join(sayAndCall("Ꭰ", "lookup"), text("It is 42."))
}

func TestACallAfterItsUnitWasDroppedRunsAndFilesNothing(t *testing.T) {
	r := newRig(droppedUnitScript())
	logs := captureLogs(t, slog.LevelInfo)
	sp := &heardNothing{Speaker: &recSpeaker{ctx: context.Background()}, core: r.core}
	err := r.core.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: "hello"}, sp)
	if err == nil || !strings.Contains(err.Error(), "the result of lookup was not filed") {
		t.Fatalf("err %v", err)
	}
	equal(t, "ran", r.coach.Ran(), []string{"lookup"})
	equal(t, "requests", len(r.model.requests), 1)
	equal(t, "history", r.history(), []string{"user: hello"})
	if !anyContains(logs(), "hops=1 calls=0 awaited=0") {
		t.Fatalf("logs %q", logs())
	}
}

// droppingBrain is the core, with each turn's speaker finalizing its first
// chunk as heard nothing.
type droppingBrain struct {
	*VoiceCore[*fTurn, *fRequest]
}

func (b droppingBrain) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	return b.VoiceCore.OnUserMessage(ctx, s, msg, &heardNothing{Speaker: out, core: b.VoiceCore, s: s})
}

func TestACallAfterItsUnitWasDroppedReportsNoToolStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := bubbleRig(droppedUnitScript(), time.Millisecond)
		steps := session(t, droppingBrain{r.core}, wire.CapabilityTurnSteps)
		var kinds []string
		for _, s := range steps {
			kinds = append(kinds, s.Kind+":"+s.Name)
		}
		equal(t, "steps", kinds, []string{"model:gemini-test"})
		equal(t, "ran", r.coach.Ran(), []string{"lookup"})
	})
}
