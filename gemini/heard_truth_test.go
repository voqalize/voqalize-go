package gemini

// Ports of the Python SDK's tests/unit/test_gemini_heard_truth.py:
// AppendToContext stays invisible to reconciliation, whatever it holds.
//
// Python opens the units by hand (_open_unit, _extend_unit, _awaiting); those
// are the voice core's unexported state, so here a scripted turn opens them,
// exactly as Respond does (tests/contract states the rule for every engine;
// this is only what is specific to GeminiBrain).

import (
	"context"
	"testing"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go"
)

// modelTexts is Python's _texts: each model turn's text.
func modelTexts(t *testing.T, b *coach) []string {
	var out []string
	for _, c := range b.contents(t) {
		if c.Role != "model" {
			continue
		}
		s := ""
		for _, p := range c.Parts {
			s += p.Text
		}
		out = append(out, s)
	}
	return out
}

// appended is Python's _appended: each user turn's text.
func appended(t *testing.T, b *coach) []string {
	var out []string
	for _, c := range b.contents(t) {
		if c.Role != "user" {
			continue
		}
		s := ""
		for _, p := range c.Parts {
			s += p.Text
		}
		out = append(out, s)
	}
	return out
}

func TestAnAppendedContentIsNotAUnitToReconcile(t *testing.T) {
	coachBubble(t, [][]*genai.GenerateContentResponse{text(true, "there are three options this morning")}, Options{},
		func(t *testing.T, b *coach, _ *call) {
			out, ctx := newSpeaker(context.Background())
			if err := b.Respond(ctx, b.session(), out); err != nil {
				t.Fatal(err)
			}
			if err := b.AppendToContext(userTurn("ON SCREEN: the flights tab")); err != nil {
				t.Fatal(err)
			}
			err := b.OnFinalize(context.Background(), b.session(), voqalize.Finalize{
				SpeechID:  out.ids[0],
				Heard:     "there are three",
				Generated: "there are three options this morning",
			})
			if err != nil {
				t.Fatal(err)
			}
			eq(t, "texts", modelTexts(t, b), []string{"there are three"})
			eq(t, "appended", appended(t, b), []string{"ON SCREEN: the flights tab"})
		})
}

// Python drops the unanswered call by hand (_drop_unanswered); here a
// barge-in during the tool does it, after the tool appended.
func TestAnAppendDoesNotSaveAnUnansweredCall(t *testing.T) {
	hops := [][]*genai.GenerateContentResponse{{
		chunk([]*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "slow", Args: map[string]any{}}}}, false),
		chunk(nil, true),
	}}
	coachBubble(t, hops, Options{}, func(t *testing.T, b *coach, _ *call) {
		out, ctx := newSpeaker(context.Background())
		done := make(chan error, 1)
		go func() { done <- b.Respond(ctx, b.session(), out) }()
		<-b.started
		out.cancel()
		<-done
		eq(t, "appended", appended(t, b), []string{"ON SCREEN: the flights tab"})
		// The call went; the append stayed.
		var roles []string
		for _, c := range b.contents(t) {
			roles = append(roles, c.Role)
		}
		eq(t, "roles", roles, []string{"user"})
	}, func(c *coach) {
		c.started = make(chan struct{})
		c.slow = func(ctx context.Context, _ *voqalize.Session) (string, error) {
			if err := c.AppendToContext(userTurn("ON SCREEN: the flights tab")); err != nil {
				return "", err
			}
			close(c.started)
			<-ctx.Done()
			return "never", nil
		}
	})
}
