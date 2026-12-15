package gemini

import (
	"context"
	"io"
	"iter"
	"log/slog"
	"os"
	"testing"
	"time"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go"
)

// TestMain keeps the core's logs out of the output unless VOQALIZE_TEST_LOG
// is set (a test that reads them captures them itself).
func TestMain(m *testing.M) {
	if os.Getenv("VOQALIZE_TEST_LOG") == "" {
		slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	os.Exit(m.Run())
}

// gatedModels is scriptedModels whose second request waits, mid-stream,
// until the test has finalized the first unit.
type gatedModels struct {
	*scriptedModels
	n int
}

func (g *gatedModels) GenerateContentStream(ctx context.Context, model string, contents []*genai.Content, config *genai.GenerateContentConfig) iter.Seq2[*genai.GenerateContentResponse, error] {
	g.n++
	inner := g.scriptedModels.GenerateContentStream(ctx, model, contents, config)
	if g.n != 2 {
		return inner
	}
	return func(yield func(*genai.GenerateContentResponse, error) bool) {
		// Mid-stream, with no signal to the test (a channel would order
		// the finalize after the request was built, which nothing does in
		// a real session): bubble time lets the finalize land first.
		time.Sleep(2 * time.Hour)
		for r, err := range inner {
			if !yield(r, err) {
				return
			}
		}
	}
}

// TestAFinalizeWhileARequestStreams: OnFinalize rewrites a unit's text (in
// place, under the core's lock) while the next request of the same turn is
// streaming. The request must carry what the context said when it was made,
// and under -race nothing the stream reads may be what the finalize writes.
//
// It needs the voice core to call Provider.ModelStream (which copies the
// contents before it returns) inside the locked section where it clones the
// history (voice/turn.go, respondTurn's loop), so the copy is ordered before
// any finalize. Until the core does, -race reports this race (SetPartText /
// SetTurnParts in reconcile against copyContents), so the test runs only
// with VOQALIZE_GM_FINALIZE_RACE=1.
func TestAFinalizeWhileARequestStreams(t *testing.T) {
	needCore(t)
	if os.Getenv("VOQALIZE_GM_FINALIZE_RACE") == "" {
		t.Skip("needs the core to call ModelStream under its lock (voice/turn.go); set VOQALIZE_GM_FINALIZE_RACE=1 to run")
	}
	models := &gatedModels{
		scriptedModels: newModels(
			[]*genai.GenerateContentResponse{
				chunk([]*genai.Part{{Text: "there are three options"}}, false),
				chunk([]*genai.Part{callPart("lookup")}, true),
			},
			text(true, "Done."),
		),
	}
	inBubble(t, func(t *testing.T) {
		b := &coach{models: models.scriptedModels}
		opts := Options{SystemInstruction: "be brief", Tools: b.toolList}
		b.GeminiBrain = New(models, opts)
		open(t, b)
		out, ctx := newSpeaker(context.Background())
		done := make(chan error, 1)
		go func() { done <- b.OnUserMessage(ctx, b.session(), voqalize.UserMessage{Text: "hello"}, out) }()
		time.Sleep(time.Hour) // the turn is now streaming its second request
		if err := b.OnFinalize(context.Background(), b.session(), voqalize.Finalize{
			SpeechID: 1, Heard: "there are", Generated: "there are three options",
		}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		reqs, _ := models.all()
		eq(t, "requests", len(reqs), 2)
		eq(t, "second request's model turn", reqs[1][1].Parts[0].Text, "there are three options")
		h := b.history(t)
		eq(t, "heard", h[1], "model: there are|call:lookup")
	})
}
