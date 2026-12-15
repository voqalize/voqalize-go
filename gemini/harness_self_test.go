package gemini

// The harness itself, checked now on a brain that is not a GeminiBrain: the
// turn tests that use it skip until the voice core lands, and a harness bug
// should not wait for that to show.

import (
	"context"
	"testing"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/wire"
)

type echoBrain struct {
	sess *voqalize.Session
}

func (e *echoBrain) OnSessionStart(_ context.Context, s *voqalize.Session) error {
	e.sess = s
	return nil
}

func (e *echoBrain) OnUserMessage(_ context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	if err := s.Dispatch(showAction{Name: msg.Text}); err != nil {
		return err
	}
	if _, err := out.Start(); err != nil {
		return err
	}
	if err := out.Chunk(msg.Text); err != nil {
		return err
	}
	return out.End()
}

func TestTheHarness(t *testing.T) {
	inBubble(t, func(t *testing.T) {
		b := &echoBrain{}
		c := open(t, b)
		if b.sess == nil {
			t.Fatal("OnSessionStart did not run before open returned")
		}
		c.turn("glucose")
		var kinds []string
		for _, f := range c.ch.frames() {
			switch f := f.(type) {
			case *wire.RTVIFrame:
				kinds = append(kinds, "rtvi")
				if f.TurnID == nil || *f.TurnID != 2 {
					t.Errorf("rtvi turn %v", f.TurnID)
				}
			case *wire.SpeechStartFrame:
				kinds = append(kinds, "start")
			case *wire.SpeechChunkFrame:
				kinds = append(kinds, f.Text)
			case *wire.SpeechEndFrame:
				kinds = append(kinds, "end")
			}
		}
		eq(t, "frames", kinds, []string{"rtvi", "start", "glucose", "end"})

		out, ctx := newSpeaker(context.Background())
		out.cutAt = func(ev string) bool { return ev == "b" }
		err := b.OnUserMessage(ctx, b.sess, voqalize.UserMessage{Text: "b"}, out)
		if err == nil {
			t.Error("a cut speaker returned nil")
		}
		eq(t, "speech", out.shape(), []string{"[", "b"})
		c.close()
	})
}
