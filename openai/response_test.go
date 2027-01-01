package openai

// The port of test_openai_brain.py's tests of a response with several messages.

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"
	"github.com/openai/openai-go/v4/responses"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/voice"
)

const phaseFinal = "final_answer"

func openPricing() event { return callEv("open_section", `{"section": "pricing"}`, "c1") }

// whichMessages are the messages of one response, and what of them is spoken.
var whichMessages = []struct {
	name   string
	items  [][]event
	spoken string
}{
	{"the same answer twice", [][]event{phased(0, phaseCommentary, "It is ", "ten."), phased(1, phaseFinal, "It is ten.")}, "It is ten."},
	{"an answer in other words", [][]event{phased(0, phaseCommentary, "Which city?"), phased(1, phaseFinal, "I need a city.")}, "I need a city."},
	{"an empty answer", [][]event{phased(0, phaseCommentary, "Which city?"), phased(1, phaseFinal)}, "Which city?"},
	{"a blank answer", [][]event{phased(0, phaseCommentary, "Which city?"), phased(1, phaseFinal, " ", "\n")}, "Which city?"},
	// Python's whitespace, which is more than Go's.
	{"an answer of separators", [][]event{phased(0, phaseCommentary, "Which city?"), phased(1, phaseFinal, "\x1c\x1f")}, "Which city?"},
	{"an answer that opens with a blank", [][]event{phased(0, phaseCommentary, "Which city?"), phased(1, phaseFinal, "\n", "In Pune.")}, "In Pune."},
	{"commentary alone", [][]event{phased(0, phaseCommentary, "Which ", "city?")}, "Which city?"},
	{"commentary twice", [][]event{phased(0, phaseCommentary, "One."), phased(1, phaseCommentary, "Two.")}, "Two."},
	{"empty commentary after commentary", [][]event{phased(0, phaseCommentary, "One."), phased(1, phaseCommentary)}, "One."},
	{"commentary after the answer", [][]event{phased(0, phaseFinal, "It is ten."), phased(1, phaseCommentary, "It is ten.")}, "It is ten."},
	{"two answers", [][]event{phased(0, phaseFinal, "It is ten."), phased(1, phaseFinal, "Or eleven.")}, "It is ten. Or eleven."},
	{"no labels", [][]event{phased(0, "", "It is ten."), phased(1, "", "Or ", "eleven.")}, "It is ten. Or eleven."},
	{"no labels, and a space of its own", [][]event{phased(0, "", "It is ten."), phased(1, "", " Or eleven.")}, "It is ten. Or eleven."},
	{"commentary, then no label", [][]event{phased(0, phaseCommentary, "One."), phased(1, "", "Two.")}, "Two."},
}

func TestWhichMessagesOfAResponseAreSpoken(t *testing.T) {
	requireCore(t)
	for _, tc := range whichMessages {
		t.Run(tc.name, func(t *testing.T) {
			b := newGuide(newHTTP(t, append(slices.Concat(tc.items...), done())).responses(), Options{})
			if got := strings.Join(drain(t, b, "hi"), ""); got != "["+tc.spoken+"]" {
				t.Errorf("spoke %q, want %q", got, tc.spoken)
			}
			// The context holds what was spoken, and nothing that was left out.
			var said strings.Builder
			for _, line := range contextOf(t, b)[1:] {
				said.WriteString(strings.TrimPrefix(line, "model: "))
			}
			if said.String() != tc.spoken {
				t.Errorf("context says %q, want %q", said.String(), tc.spoken)
			}
		})
	}
}

// watcher is a speaker that calls said with each chunk.
type watcher struct {
	speaker
	said func(text string)
}

func (w *watcher) Chunk(text string) error {
	w.said(text)
	return w.speaker.Chunk(text)
}

func TestALineAheadOfACallGoesOutAheadOfIt(t *testing.T) {
	requireCore(t)
	for name, end := range map[string][]event{"ended": {done()}, "no final event": nil} {
		t.Run(name, func(t *testing.T) {
			script := slices.Concat(phased(0, phaseCommentary, "Opening it."), []event{openPricing()}, end)
			b := newGuide(newHTTP(t, script).responses(), Options{})
			var ranAt []int
			out := &watcher{said: func(string) { ranAt = append(ranAt, len(b.ran)) }}
			if err := b.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: "hi"}, out); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(out.got(), ""); got != "[Opening it.]" || !reflect.DeepEqual(ranAt, []int{0}) {
				t.Errorf("spoke %q with %v tools run", got, ranAt)
			}
			if !reflect.DeepEqual(b.ran, []string{"open:pricing"}) {
				t.Errorf("ran %v", b.ran)
			}
		})
	}
}

func TestAnAnswerAfterACallReplacesTheLineAheadOfIt(t *testing.T) {
	requireCore(t)
	script := slices.Concat([]event{thought()}, phased(1, phaseCommentary, "It is ten."), []event{openPricing()},
		phased(3, phaseFinal, "It is ten."), []event{done()})
	h := newHTTP(t, script, []event{say("Bye."), done()})
	b := newGuide(h.responses(), Options{})
	if got := strings.Join(drain(t, b, "hi"), ""); got != "[It is ten.]" {
		t.Errorf("spoke %q", got)
	}
	if !reflect.DeepEqual(b.ran, []string{"open:pricing"}) {
		t.Errorf("ran %v", b.ran)
	}
	drain(t, b, "hi")
	var kinds []any
	input := h.requests(t)[1]["input"].([]any)
	for _, x := range input {
		item := x.(map[string]any)
		if kind, ok := item["type"]; ok {
			kinds = append(kinds, kind)
		} else {
			kinds = append(kinds, item["role"])
		}
	}
	if want := []any{"user", "reasoning", "function_call", "assistant", "function_call_output", "user"}; !reflect.DeepEqual(kinds, want) {
		t.Fatalf("sent %v, want %v", kinds, want)
	}
	if want := (map[string]any{"role": "assistant", "content": "It is ten.", "phase": phaseFinal}); !reflect.DeepEqual(input[3], want) {
		t.Errorf("sent back %v, want %v", input[3], want)
	}
}

// Each piece goes out before the next is read, labelled as the answer or not
// labelled at all; commentary waits for the end.
func TestAnAnswerIsNotHeld(t *testing.T) {
	pieces := []string{"It is ten. ", "Shall I book it? ", "It takes a minute."}
	for _, tc := range []struct {
		phase string
		read  int
	}{{phaseFinal, 1}, {"", 1}, {phaseCommentary, len(pieces)}} {
		answer, read, out := newResponse(), 0, 0
		for _, e := range append(phased(0, tc.phase, pieces...), done()) {
			if e["type"] == "response.output_text.delta" {
				read++
			}
			chunks, err := answer.read(ev(t, e))
			if err != nil {
				t.Fatal(err)
			}
			if len(chunks) > 0 && out == 0 {
				out = read
			}
		}
		if out != tc.read {
			t.Errorf("phase %q: the first words went out after %d pieces, want %d", tc.phase, out, tc.read)
		}
	}
}

// brokenResponses streams events, then fails with err; or, with cancel, ends
// quietly once cancel has run.
type brokenResponses struct {
	events [][]byte
	err    error
	cancel func()
}

type brokenDecoder struct {
	eventDecoder
	r *brokenResponses
}

func (d *brokenDecoder) Next() bool {
	if d.eventDecoder.Next() {
		return true
	}
	if d.r.cancel != nil {
		d.r.cancel()
	}
	return false
}

func (d *brokenDecoder) Err() error { return d.r.err }

func (r *brokenResponses) NewStreaming(context.Context, responses.ResponseNewParams, ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
	return ssestream.NewStream[responses.ResponseStreamEventUnion](&brokenDecoder{eventDecoder{events: r.events}, r}, nil)
}

// Held words are not spoken, and held calls not run, when the response failed,
// the connection broke or the turn was cut.
func TestCommentaryOfAResponseThatFailedIsNotSpoken(t *testing.T) {
	line := append(phased(0, phaseCommentary, "Opening it."), openPricing())
	encoded := func(events []event) (out [][]byte) {
		for _, e := range events {
			out = append(out, eventJSON(t, e))
		}
		return out
	}
	failed := event{"type": "response.failed", "response": map[string]any{"id": "resp_1", "object": "response",
		"status": "failed", "output": []any{}, "error": map[string]any{"code": "server_error", "message": "down"}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for name, client := range map[string]Responses{
		"failed": &brokenResponses{events: encoded(append(slices.Clone(line), failed))},
		"error event": &brokenResponses{events: encoded(append(slices.Clone(line),
			event{"type": "error", "code": "x", "message": "down", "param": nil}))},
		"broken": &brokenResponses{events: encoded(line), err: errors.New("connection reset")},
		"cut":    &brokenResponses{events: encoded(line), cancel: cancel},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := ctx
			if name != "cut" {
				ctx = context.Background()
			}
			p := &provider{client: client, model: "m"}
			var got error
			for chunk, err := range p.ModelStream(ctx, nil, p.TurnRequest(nil, voice.ToolChoice{})) {
				if len(chunk.Parts) > 0 {
					t.Errorf("passed on %+v", chunk.Parts[0])
				}
				got = err
			}
			if got == nil {
				t.Error("no error")
			}
		})
	}
}

// OpenAI asks for phase back on every message it put one on.
func TestWhatAMessageWasGoesBackWithIt(t *testing.T) {
	requireCore(t)
	h := newHTTP(t,
		slices.Concat(phased(0, phaseCommentary, "Let me look."), []event{openPricing(), done()}),
		append(phased(0, phaseFinal, "Here."), done()),
		[]event{say("Bye."), done()})
	b := newGuide(h.responses(), Options{})
	for range 3 {
		drain(t, b, "hi")
	}
	var said []any
	for _, x := range h.requests(t)[2]["input"].([]any) {
		if item := x.(map[string]any); item["role"] == "assistant" {
			said = append(said, item)
		}
	}
	if want := []any{
		map[string]any{"role": "assistant", "content": "Let me look.", "phase": phaseCommentary},
		map[string]any{"role": "assistant", "content": "Here.", "phase": phaseFinal},
	}; !reflect.DeepEqual(said, want) {
		t.Errorf("sent back %v, want %v", said, want)
	}
}

// Words of two phases next to each other stay two messages.
func TestAPhaseIsOneMessage(t *testing.T) {
	text := func(s, phase string) *part { return &part{kind: kindText, text: s, phase: phase} }
	h := newHTTP(t, []event{done()})
	p := &provider{client: h.responses(), model: "m"}
	turns := []*turn{{role: "model", parts: []*part{text("A", "x"), text("b", "x"), text("C", "y"), text("D", "")}}}
	for range p.ModelStream(context.Background(), turns, p.TurnRequest(nil, voice.ToolChoice{})) {
	}
	want := []any{
		map[string]any{"role": "assistant", "content": "Ab", "phase": "x"},
		map[string]any{"role": "assistant", "content": "C", "phase": "y"},
		map[string]any{"role": "assistant", "content": "D"},
	}
	if got := h.requests(t)[0]["input"]; !reflect.DeepEqual(got, want) {
		t.Errorf("sent %v, want %v", got, want)
	}
}

// What was held goes out ahead of the chunk that says the response is over,
// which carries its usage.
func TestHeldWordsGoOutAheadOfTheEnd(t *testing.T) {
	r := newResponse()
	var got []voice.ModelChunk
	for _, e := range slices.Concat(phased(0, phaseCommentary, "One moment."), []event{openPricing(), done()}) {
		var ev responses.ResponseStreamEventUnion
		if err := ev.UnmarshalJSON(eventJSON(t, e)); err != nil {
			t.Fatal(err)
		}
		chunks, err := r.read(ev)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, chunks...)
	}
	if len(got) != 3 || got[0].Finished || got[1].Finished || !got[2].Finished {
		t.Errorf("got %+v, want the line, the call, then the end", got)
	}
}
