package openai

// The port of Python's tests/unit/test_openai_brain.py: OpenAI's half of a
// whole brain — what a request carries, how the stream is read, how the
// context goes back in. Each runs a turn through the voice core, so each
// skips (requireCore) until builder VC's package voice lands; the request
// building and stream reading they rest on are tested on their own in
// provider_test.go and against Python's bodies in parity_test.go.
//
// test_usage_counts_reasoning_apart_from_output: provider_test.go
// (TestUsageCountsReasoningApartFromOutput), on the stream event itself.

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/shared"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/voicehook"
	"github.com/voqalize/voqalize-go/voice"
)

// guide is Python's _Guide: open_section (one model parameter) and where
// (no parameters, needs its result now).
type guide struct {
	*OpenAIBrain
	ran []string
}

func newGuide(client Responses, opts Options) *guide {
	g := &guide{}
	opts.SystemInstruction, opts.Model = "be brief", "gpt-x"
	opts.Tools = func() []voice.Tool {
		return []voice.Tool{
			voice.NewTool("open_section", "Open a section.",
				func(_ context.Context, _ *voqalize.Session, args sectionArgs) (string, error) {
					g.ran = append(g.ran, "open:"+string(args.Section))
					return "ok", nil
				}),
			voice.NeedsResultNow(voice.NewTool("where", "Where they are.",
				func(context.Context, *voqalize.Session, struct{}) (string, error) {
					g.ran = append(g.ran, "where")
					return "on pricing", nil
				})),
		}
	}
	g.OpenAIBrain = New(client, opts)
	return g
}

// drain is Python's _drain: one user message, what was said.
func drain(t *testing.T, b *guide, text string) []string {
	t.Helper()
	out := &speaker{}
	if err := b.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: text}, out); err != nil {
		t.Fatalf("turn: %v", err)
	}
	return out.got()
}

func finalize(t *testing.T, b *guide, id int64, heard, generated string) {
	t.Helper()
	if err := b.OnFinalize(context.Background(), nil, voqalize.Finalize{SpeechID: id, Heard: heard, Generated: generated}); err != nil {
		t.Fatal(err)
	}
}

func contextOf(t *testing.T, b *guide) []string {
	t.Helper()
	lines, ok := voicehook.Context(b.OpenAIBrain)
	if !ok {
		t.Fatal("no renderer for *OpenAIBrain")
	}
	return lines
}

// ─── The request ─────────────────────────────────────────────────────────────

func TestTheRequestKeepsTheConversationHere(t *testing.T) {
	requireCore(t)
	h := newHTTP(t, []event{say("Hi."), done()})
	drain(t, newGuide(h.responses(), Options{Reasoning: shared.ReasoningEffortLow}), "hello")

	reqs := h.requests(t)
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	req := reqs[0]
	if req["store"] != false {
		t.Errorf("store %v", req["store"])
	}
	if _, ok := req["previous_response_id"]; ok {
		t.Error("previous_response_id sent")
	}
	if req["instructions"] != "be brief" {
		t.Errorf("instructions %v", req["instructions"])
	}
	if !reflect.DeepEqual(req["reasoning"], map[string]any{"effort": "low"}) {
		t.Errorf("reasoning %v", req["reasoning"])
	}
	if !reflect.DeepEqual(req["include"], []any{"reasoning.encrypted_content"}) {
		t.Errorf("include %v", req["include"])
	}
	if !reflect.DeepEqual(req["input"], []any{map[string]any{"role": "user", "content": "hello"}}) {
		t.Errorf("input %v", req["input"])
	}
	if req["tool_choice"] != "auto" {
		t.Errorf("tool_choice %v", req["tool_choice"])
	}
}

func TestAModelParameterIsDeclaredFlat(t *testing.T) {
	requireCore(t)
	h := newHTTP(t, []event{say("Hi."), done()})
	drain(t, newGuide(h.responses(), Options{}), "hello")

	tools := map[string]map[string]any{}
	for _, x := range h.requests(t)[0]["tools"].([]any) {
		d := x.(map[string]any)
		tools[d["name"].(string)] = d
	}
	if tools["open_section"]["description"] != "Open a section." {
		t.Errorf("description %v", tools["open_section"]["description"])
	}
	params := tools["open_section"]["parameters"].(map[string]any)
	section := params["properties"].(map[string]any)["section"].(map[string]any)
	if !reflect.DeepEqual(section["enum"], []any{"pricing", "security"}) {
		t.Errorf("enum %v", section["enum"])
	}
	if !reflect.DeepEqual(params["required"], []any{"section"}) {
		t.Errorf("required %v", params["required"])
	}
	if !reflect.DeepEqual(tools["where"]["parameters"].(map[string]any)["properties"], map[string]any{}) {
		t.Errorf("where parameters %v", tools["where"]["parameters"])
	}
}

func TestNoReasoningSettingSendsNone(t *testing.T) {
	requireCore(t)
	h := newHTTP(t, []event{say("Hi."), done()})
	drain(t, newGuide(h.responses(), Options{}), "hello")
	req := h.requests(t)[0]
	for _, k := range []string{"reasoning", "include"} {
		if _, ok := req[k]; ok {
			t.Errorf("%s sent: %v", k, req[k])
		}
	}
}

func TestOptionsReachEveryRequest(t *testing.T) {
	requireCore(t)
	h := newHTTP(t, []event{say("Hi."), done()})
	drain(t, newGuide(h.responses(), Options{RequestOptions: []option.RequestOption{option.WithJSONSet("prompt_cache_key", "emily")}}), "hello")
	if got := h.requests(t)[0]["prompt_cache_key"]; got != "emily" {
		t.Fatalf("prompt_cache_key %v", got)
	}
}

func TestToolChoiceMapsToTheAPI(t *testing.T) {
	requireCore(t)
	h := newHTTP(t,
		[]event{say("Ok."), done()},
		[]event{callEv("open_section", `{"section": "pricing"}`, "c1"), done()})
	b := newGuide(h.responses(), Options{})
	ctx := context.Background()
	if err := b.RespondWith(ctx, nil, &speaker{}, voice.ToolChoiceNone); err != nil {
		t.Fatal(err)
	}
	if err := b.RespondWith(ctx, nil, &speaker{}, voice.ToolChoiceOnly("open_section")); err != nil {
		t.Fatal(err)
	}
	reqs := h.requests(t)
	if reqs[0]["tool_choice"] != "none" {
		t.Errorf("first %v", reqs[0]["tool_choice"])
	}
	if !reflect.DeepEqual(reqs[1]["tool_choice"], map[string]any{"type": "function", "name": "open_section"}) {
		t.Errorf("second %v", reqs[1]["tool_choice"])
	}
}

// ─── The stream and the context ──────────────────────────────────────────────

func TestSpeechGoesOutBeforeTheCallAndTheResultIsFiled(t *testing.T) {
	requireCore(t)
	h := newHTTP(t, []event{say("Opening "), say("it now."), callEv("open_section", `{"section": "pricing"}`, "c1"), done()})
	b := newGuide(h.responses(), Options{})
	shape := drain(t, b, "hello")

	if want := []string{"[", "Opening ", "it now.", "]"}; !reflect.DeepEqual(shape, want) {
		t.Errorf("said %q, want %q", shape, want)
	}
	if !reflect.DeepEqual(b.ran, []string{"open:pricing"}) {
		t.Errorf("ran %v", b.ran)
	}
	// One request: the result waits for the user's next message.
	if n := len(h.requests(t)); n != 1 {
		t.Errorf("%d requests", n)
	}
	// Python: roles == ["user", "model", "results"].
	want := []string{"user: hello", "model: Opening ", "model: it now.", `call: open_section{"section": "pricing"}`, "result: open_section -> ok"}
	if got := contextOf(t, b); !reflect.DeepEqual(got, want) {
		t.Errorf("context %q\nwant    %q", got, want)
	}
}

func TestTheContextGoesBackInAsResponsesItems(t *testing.T) {
	requireCore(t)
	h := newHTTP(t,
		[]event{thought(), say("Opening it."), callEv("open_section", `{"section": "pricing"}`, "c1"), done()},
		[]event{say("Sure."), done()})
	b := newGuide(h.responses(), Options{})
	drain(t, b, "hello")
	finalize(t, b, 1, "Opening it.", "Opening it.")
	drain(t, b, "thanks")

	second := h.requests(t)[1]["input"].([]any)
	item := func(i int) map[string]any { return second[i].(map[string]any) }
	if !reflect.DeepEqual(item(0), map[string]any{"role": "user", "content": "hello"}) {
		t.Errorf("0: %v", item(0))
	}
	if item(1)["type"] != "reasoning" || item(1)["encrypted_content"] != "opaque" {
		t.Errorf("1: %v", item(1))
	}
	if _, ok := item(1)["status"]; ok {
		t.Errorf("1 kept its status: %v", item(1))
	}
	if !reflect.DeepEqual(item(2), map[string]any{"role": "assistant", "content": "Opening it."}) {
		t.Errorf("2: %v", item(2))
	}
	if !reflect.DeepEqual(item(3), map[string]any{"type": "function_call", "call_id": "c1", "name": "open_section", "arguments": `{"section": "pricing"}`}) {
		t.Errorf("3: %v", item(3))
	}
	if item(4)["type"] != "function_call_output" || item(4)["call_id"] != "c1" || !strings.Contains(item(4)["output"].(string), `"result":"ok"`) {
		t.Errorf("4: %v", item(4))
	}
	if !reflect.DeepEqual(item(5), map[string]any{"role": "user", "content": "thanks"}) {
		t.Errorf("5: %v", item(5))
	}
}

func TestHeardTruthCutsTheReplyAndDropsReasoningLeftWithNothing(t *testing.T) {
	requireCore(t)
	h := newHTTP(t,
		[]event{thought(), say("One. "), say("Two. "), say("Three."), done()},
		[]event{say("Ok."), done()})
	b := newGuide(h.responses(), Options{})
	drain(t, b, "hello")
	// The user heard nothing of it: the words leave, and the reasoning that
	// produced them goes too, since the API refuses reasoning that precedes
	// nothing.
	finalize(t, b, 1, "", "One. Two. Three.")
	drain(t, b, "again")

	want := []any{map[string]any{"role": "user", "content": "hello"}, map[string]any{"role": "user", "content": "again"}}
	if got := h.requests(t)[1]["input"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("input %v", got)
	}
}

func TestHeardTruthKeepsTheHeardPrefix(t *testing.T) {
	requireCore(t)
	h := newHTTP(t,
		[]event{say("One. "), say("Two. "), say("Three."), done()},
		[]event{say("Ok."), done()})
	b := newGuide(h.responses(), Options{})
	drain(t, b, "hello")
	finalize(t, b, 1, "One. Tw", "One. Two. Three.")
	drain(t, b, "again")

	got := h.requests(t)[1]["input"].([]any)[1]
	if !reflect.DeepEqual(got, map[string]any{"role": "assistant", "content": "One. Tw"}) {
		t.Fatalf("input[1] %v", got)
	}
}

func TestAMarkedToolAsksAgainWithItsResult(t *testing.T) {
	requireCore(t)
	h := newHTTP(t,
		[]event{callEv("where", "{}", "c1"), done()},
		[]event{say("You are on pricing."), done()})
	b := newGuide(h.responses(), Options{})
	shape := drain(t, b, "hello")

	if !reflect.DeepEqual(b.ran, []string{"where"}) {
		t.Errorf("ran %v", b.ran)
	}
	if want := []string{"[", "You are on pricing.", "]"}; !reflect.DeepEqual(shape, want) {
		t.Errorf("said %q", shape)
	}
	second := h.requests(t)[1]["input"].([]any)
	last := second[len(second)-1].(map[string]any)
	if last["type"] != "function_call_output" || !strings.Contains(last["output"].(string), "on pricing") {
		t.Errorf("last item %v", last)
	}
}

func TestBadArgumentsGoBackToTheModelAsAnError(t *testing.T) {
	requireCore(t)
	h := newHTTP(t,
		[]event{callEv("open_section", `{"section": "nowhere"}`, "c1"), done()},
		[]event{say("Ok."), done()})
	b := newGuide(h.responses(), Options{})
	drain(t, b, "hello")

	if len(b.ran) != 0 {
		t.Errorf("ran %v", b.ran)
	}
	// Python reads the results turn (_history[-1]); here it is the next
	// request's last-but-one item.
	drain(t, b, "well?")
	second := h.requests(t)[1]["input"].([]any)
	results := second[len(second)-2].(map[string]any)
	if results["type"] != "function_call_output" || !strings.Contains(results["output"].(string), `"error"`) {
		t.Fatalf("results %v", results)
	}
}

func TestARefusalIsSpoken(t *testing.T) {
	requireCore(t)
	h := newHTTP(t, []event{refuse("I can't help with that."), done()})
	shape := drain(t, newGuide(h.responses(), Options{}), "hello")
	if want := []string{"[", "I can't help with that.", "]"}; !reflect.DeepEqual(shape, want) {
		t.Fatalf("said %q", shape)
	}
}

func TestAFailedResponseRaises(t *testing.T) {
	requireCore(t)
	failed := event{"type": "response.failed", "sequence_number": 1, "response": map[string]any{"error": map[string]any{"code": "server_error", "message": "The server had an error."}}}
	h := newHTTP(t, []event{failed})
	b := newGuide(h.responses(), Options{})
	err := b.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: "hello"}, &speaker{})
	if err == nil || !strings.Contains(err.Error(), "server_error") {
		t.Fatalf("error %v", err)
	}
}

// ─── The brain's own members ─────────────────────────────────────────────────

func TestBrainAccessors(t *testing.T) {
	requireCore(t)
	h := newHTTP(t, []event{say("Hi."), done()})
	b := newGuide(h.responses(), Options{})
	if b.Model() != "gpt-x" || b.ProviderName() != "openai" || b.SystemInstruction() != "be brief" {
		t.Fatalf("%q %q %q", b.Model(), b.ProviderName(), b.SystemInstruction())
	}
	if n := len(b.Tools()); n != 2 {
		t.Fatalf("%d tools", n)
	}
	b.SetSystemInstruction("be kind")
	drain(t, b, "hello")
	if got := h.requests(t)[0]["instructions"]; got != "be kind" {
		t.Fatalf("instructions %v", got)
	}
}

// A note goes in as a user message.
func TestAppendNoteGoesInAsAUserMessage(t *testing.T) {
	requireCore(t)
	h := newHTTP(t, []event{say("Hi."), done()})
	b := newGuide(h.responses(), Options{})
	b.AppendNote("(They opened pricing.)")
	drain(t, b, "hello")
	want := []any{map[string]any{"role": "user", "content": "(They opened pricing.)"}, map[string]any{"role": "user", "content": "hello"}}
	if got := h.requests(t)[0]["input"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("input %v", got)
	}
}

// Heard truth may land while the next request is being built and streamed:
// the request carries the reply either as generated or as heard, never a
// mix, and (under -race) nothing reads a part while it is rewritten.
func TestFinalizeWhileARequestStreams(t *testing.T) {
	requireCore(t)
	for range 30 {
		h := newHTTP(t,
			[]event{say("One. "), say("Two. "), say("Three."), done()},
			[]event{say("Ok."), say("Sure."), done()})
		b := newGuide(h.responses(), Options{})
		drain(t, b, "hello")
		start := make(chan struct{})
		errs := make(chan error, 2)
		go func() {
			<-start
			errs <- b.OnFinalize(context.Background(), nil, voqalize.Finalize{SpeechID: 1, Heard: "One. Tw", Generated: "One. Two. Three."})
		}()
		go func() {
			<-start
			errs <- b.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: "again"}, &speaker{})
		}()
		close(start)
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		got := h.requests(t)[1]["input"].([]any)
		said := []any{}
		for _, item := range got {
			if m := item.(map[string]any); m["role"] == "assistant" {
				said = append(said, m["content"])
			}
		}
		if !reflect.DeepEqual(said, []any{"One. Two. Three."}) && !reflect.DeepEqual(said, []any{"One. Tw"}) {
			t.Fatalf("the request carried %v", said)
		}
	}
}
