package openai

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/openai/openai-go/v4/responses"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/voice"
)

// OpenAI's half on its own: the context methods, request building, the
// stream and the helpers, without the voice core.

func ev(t *testing.T, e event) responses.ResponseStreamEventUnion {
	t.Helper()
	var u responses.ResponseStreamEventUnion
	if err := json.Unmarshal(eventJSON(t, e), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func ptr(n int64) *int64 { return &n }

// ─── The context ─────────────────────────────────────────────────────────────

func TestContextMethods(t *testing.T) {
	p := &provider{}
	u := p.NewUserTurn("hi")
	if u.role != "user" || u.text() != "hi" {
		t.Fatalf("user turn %+v", u)
	}
	if r := p.RetryNoteTurn(); r.role != "user" || r.text() != voice.RetryText {
		t.Fatalf("retry note %+v", r)
	}
	if r := p.NewResultsTurn(); r.role != "results" || len(r.parts) != 0 {
		t.Fatalf("results turn %+v", r)
	}
	text := p.NewTextPart("Hello")
	call := &part{kind: kindCall, callID: "c1", name: "open", arguments: "{}"}
	thought := &part{kind: kindReasoning, raw: json.RawMessage(`{"type":"reasoning"}`)}
	m := p.NewModelTurn([]any{thought, text, call})
	if m.role != "model" {
		t.Fatalf("model turn role %q", m.role)
	}
	got := p.TurnParts(m)
	if len(got) != 3 || got[0] != any(thought) || got[1] != text || got[2] != any(call) {
		t.Fatalf("parts are not the same values: %v", got)
	}
	// TurnParts is a copy: changing it leaves the turn alone.
	got[0] = text
	if m.parts[0] != thought {
		t.Fatal("TurnParts returned the turn's own slice")
	}
	p.SetTurnParts(m, []any{text})
	if len(m.parts) != 1 || m.parts[0] != text {
		t.Fatalf("SetTurnParts: %v", m.parts)
	}
	if p.PartText(text) != "Hello" || p.PartText(call) != "" || p.PartText(thought) != "" {
		t.Fatal("PartText")
	}
	p.SetPartText(text, "He")
	if p.PartText(text) != "He" || m.text() != "He" {
		t.Fatal("SetPartText did not change the part in place")
	}
	if !p.PartIsThought(thought) || p.PartIsThought(text) || p.PartIsThought(call) {
		t.Fatal("PartIsThought")
	}
	if !p.PartIsCall(call) || p.PartIsCall(text) || p.PartIsCall(thought) {
		t.Fatal("PartIsCall")
	}
	if p.CallName(call) != "open" {
		t.Fatal("CallName")
	}
	// Two fresh turns are two turns.
	if p.NewUserTurn("x") == p.NewUserTurn("x") {
		t.Fatal("turns compare equal")
	}
}

func TestRequestSettings(t *testing.T) {
	p := &provider{}
	tools := []voice.Tool{{Name: "a"}, {Name: "b"}}
	r := p.TurnRequest(tools, voice.ToolChoice{})
	if r.choice != voice.ToolChoiceAuto {
		t.Fatalf("zero choice reads as %v, want auto", r.choice)
	}
	if got := p.TurnRequest(tools, voice.ToolChoiceOnly("b")).choice; got != voice.ToolChoiceOnly("b") {
		t.Fatalf("only: %v", got)
	}
	now := p.AnswerNowRequest(r)
	if now.choice != voice.ToolChoiceNone || len(now.tools) != 2 {
		t.Fatalf("answer now: %+v", now)
	}
	if r.choice != voice.ToolChoiceAuto {
		t.Fatal("AnswerNowRequest changed the request it was given")
	}
	m := p.RequestTools(now)
	if len(m) != 2 || m["a"].Name != "a" || m["b"].Name != "b" {
		t.Fatalf("RequestTools: %v", m)
	}
}

// ─── The request ─────────────────────────────────────────────────────────────

func inputJSON(t *testing.T, contents []*turn) string {
	t.Helper()
	b, err := json.Marshal(input(contents))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInputItems(t *testing.T) {
	reasoning := func() *part {
		return &part{kind: kindReasoning, raw: json.RawMessage(`{"id":"rs_1","summary":[],"type":"reasoning","encrypted_content":"opaque"}`)}
	}
	call := &part{kind: kindCall, callID: "c1", name: "open", arguments: `{"section": "pricing"}`}
	cases := []struct {
		name     string
		contents []*turn
		want     string
	}{
		{"user", []*turn{{role: "user", parts: []*part{{kind: kindText, text: "a"}, {kind: kindText, text: "b"}}}}, `[{"content":"ab","role":"user"}]`},
		{"empty user", []*turn{{role: "user"}}, `[{"content":"","role":"user"}]`},
		{"results", []*turn{{role: "results", parts: []*part{{kind: kindCallOutput, callID: "c1", output: `{"result":"ok"}`}, {kind: kindCallOutput, callID: "c2", output: "{}"}}}},
			`[{"output":"{\"result\":\"ok\"}","call_id":"c1","type":"function_call_output"},{"output":"{}","call_id":"c2","type":"function_call_output"}]`},
		{"text runs around a call", []*turn{{role: "model", parts: []*part{{kind: kindText, text: "One "}, {kind: kindText, text: "two."}, call, {kind: kindText, text: "Three."}}}},
			`[{"content":"One two.","role":"assistant"},{"arguments":"{\"section\": \"pricing\"}","call_id":"c1","name":"open","type":"function_call"},{"content":"Three.","role":"assistant"}]`},
		{"an empty text part is still a run", []*turn{{role: "model", parts: []*part{{kind: kindText, text: ""}}}}, `[{"content":"","role":"assistant"}]`},
		{"reasoning ahead of words", []*turn{{role: "model", parts: []*part{reasoning(), {kind: kindText, text: "Hi."}}}},
			`[{"id":"rs_1","summary":[],"type":"reasoning","encrypted_content":"opaque"},{"content":"Hi.","role":"assistant"}]`},
		{"reasoning ahead of nothing", []*turn{{role: "model", parts: []*part{reasoning()}}}, `[]`},
		{"reasoning ahead of reasoning only", []*turn{{role: "model", parts: []*part{reasoning(), reasoning()}}}, `[]`},
		{"reasoning, reasoning, call", []*turn{{role: "model", parts: []*part{reasoning(), reasoning(), call}}},
			`[{"id":"rs_1","summary":[],"type":"reasoning","encrypted_content":"opaque"},{"id":"rs_1","summary":[],"type":"reasoning","encrypted_content":"opaque"},{"arguments":"{\"section\": \"pricing\"}","call_id":"c1","name":"open","type":"function_call"}]`},
		{"an empty model turn", []*turn{{role: "model"}}, `[]`},
		{"nothing", nil, `[]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := inputJSON(t, c.contents); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

// The scripted Responses of the seam (ssestream over scripted events)
// records the params as they marshal: the HTTP body less NewStreaming's own
// "stream" and the RequestOptions, which it records apart.
func TestScriptedResponsesSeam(t *testing.T) {
	f := newScripted(t, []event{thought(), say("Hi"), say(""), callEv("open", "{}", "c1"), {"type": "response.in_progress"}, done()})
	p := &provider{client: f, model: "gpt-x", instruction: "be brief", reasoning: "low"}
	var kinds []voice.PartKind
	var last voice.ModelChunk
	for chunk, err := range p.ModelStream(context.Background(), []*turn{p.NewUserTurn("hello")}, p.TurnRequest(nil, voice.ToolChoice{})) {
		if err != nil {
			t.Fatal(err)
		}
		for _, pt := range chunk.Parts {
			kinds = append(kinds, pt.Kind)
		}
		last = chunk
	}
	if want := []voice.PartKind{voice.KindThought, voice.KindText, voice.KindCall}; !reflect.DeepEqual(kinds, want) {
		t.Fatalf("kinds %v, want %v", kinds, want)
	}
	if !last.Finished || last.Usage == nil || *last.Usage.Input != 100 {
		t.Fatalf("last chunk %+v", last)
	}
	want := map[string]any{
		"model": "gpt-x", "instructions": "be brief", "store": false,
		"input":     []any{map[string]any{"role": "user", "content": "hello"}},
		"reasoning": map[string]any{"effort": "low"},
		"include":   []any{"reasoning.encrypted_content"},
	}
	if !reflect.DeepEqual(f.bodies[0], want) {
		t.Fatalf("params %v\nwant   %v", f.bodies[0], want)
	}
}

func TestNoToolsNoToolChoice(t *testing.T) {
	h := newHTTP(t, []event{say("Hi."), done()})
	p := &provider{client: h.responses(), model: "gpt-x", instruction: ""}
	for range p.ModelStream(context.Background(), nil, p.TurnRequest(nil, voice.ToolChoiceNone)) {
	}
	body := h.requests(t)[0]
	for _, k := range []string{"tools", "tool_choice", "reasoning", "include", "previous_response_id"} {
		if _, ok := body[k]; ok {
			t.Errorf("%s sent with no tools and no reasoning: %v", k, body)
		}
	}
	if body["instructions"] != "" || body["stream"] != true || body["store"] != false {
		t.Errorf("body %v", body)
	}
}

// The prompt is read for each request, so a change reaches the next one.
func TestSystemInstructionIsReadPerRequest(t *testing.T) {
	h := newHTTP(t, []event{done()}, []event{done()})
	p := &provider{client: h.responses(), model: "m", instruction: "one"}
	for range p.ModelStream(context.Background(), nil, p.TurnRequest(nil, voice.ToolChoice{})) {
	}
	p.setSystemInstruction("two")
	if p.systemInstruction() != "two" {
		t.Fatal("setSystemInstruction")
	}
	for range p.ModelStream(context.Background(), nil, p.TurnRequest(nil, voice.ToolChoice{})) {
	}
	reqs := h.requests(t)
	if reqs[0]["instructions"] != "one" || reqs[1]["instructions"] != "two" {
		t.Fatalf("instructions %v, %v", reqs[0]["instructions"], reqs[1]["instructions"])
	}
}

// The request is built when ModelStream is called: the core may edit its
// history while the stream is read.
func TestRequestIsBuiltWhenAsked(t *testing.T) {
	h := newHTTP(t, []event{done()})
	p := &provider{client: h.responses(), model: "m"}
	u := p.NewUserTurn("hello")
	seq := p.ModelStream(context.Background(), []*turn{u}, p.TurnRequest(nil, voice.ToolChoice{}))
	p.SetPartText(u.parts[0], "changed")
	for range seq {
	}
	in := h.requests(t)[0]["input"].([]any)[0].(map[string]any)
	if in["content"] != "hello" {
		t.Fatalf("sent %v", in)
	}
}

// ─── The stream ──────────────────────────────────────────────────────────────

func TestStreamEvents(t *testing.T) {
	chunk, ok, err := chunkOf(ev(t, say("Hi")))
	if err != nil || !ok || len(chunk.Parts) != 1 || chunk.Parts[0].Kind != voice.KindText || chunk.Parts[0].Text != "Hi" {
		t.Fatalf("text: %+v %v %v", chunk, ok, err)
	}
	if raw := chunk.Parts[0].Raw.(*part); raw.kind != kindText || raw.text != "Hi" {
		t.Fatalf("text raw %+v", raw)
	}
	chunk, ok, _ = chunkOf(ev(t, refuse("No.")))
	if !ok || chunk.Parts[0].Kind != voice.KindText || chunk.Parts[0].Text != "No." {
		t.Fatalf("refusal: %+v", chunk)
	}
	if _, ok, _ := chunkOf(ev(t, say(""))); ok {
		t.Fatal("an empty delta made a part")
	}
	chunk, ok, _ = chunkOf(ev(t, callEv("open_section", `{"section": "pricing"}`, "c7")))
	c := chunk.Parts[0]
	if !ok || c.Kind != voice.KindCall || c.Call != c.Raw {
		t.Fatalf("call: %+v", chunk)
	}
	if cp := c.Call.(*part); cp.kind != kindCall || cp.callID != "c7" || cp.name != "open_section" || cp.arguments != `{"section": "pricing"}` {
		t.Fatalf("call part %+v", cp)
	}
	chunk, ok, _ = chunkOf(ev(t, thought()))
	if !ok || chunk.Parts[0].Kind != voice.KindThought || chunk.Parts[0].Call != nil {
		t.Fatalf("thought: %+v", chunk)
	}
	if got := string(chunk.Parts[0].Raw.(*part).raw); got != `{"id":"rs_1","summary":[],"type":"reasoning","encrypted_content":"opaque"}` {
		t.Fatalf("reasoning kept as %s", got)
	}
	for _, other := range []event{
		{"type": "response.created", "response": map[string]any{}},
		{"type": "response.output_item.added", "item": map[string]any{"type": "function_call"}},
		{"type": "response.output_item.done", "item": map[string]any{"type": "message", "content": []any{}}},
		{"type": "response.output_text.done", "text": "Hi"},
		{"type": "response.function_call_arguments.delta", "delta": "{"},
	} {
		if chunk, ok, err := chunkOf(ev(t, other)); ok || err != nil {
			t.Errorf("%v read as %+v, %v", other["type"], chunk, err)
		}
	}
	for _, typ := range []string{"response.completed", "response.incomplete"} {
		e := done()
		e["type"] = typ
		chunk, ok, _ := chunkOf(ev(t, e))
		if !ok || !chunk.Finished || chunk.Malformed || len(chunk.Parts) != 0 || chunk.Usage == nil {
			t.Errorf("%s: %+v", typ, chunk)
		}
	}
}

// Python's test_usage_counts_reasoning_apart_from_output.
func TestUsageCountsReasoningApartFromOutput(t *testing.T) {
	e := doneWith(5000, 4096, 900, 60, 20)
	chunk, _, _ := chunkOf(ev(t, e))
	u := chunk.Usage
	if u == nil {
		t.Fatal("no usage")
	}
	want := voice.ModelUsage{Input: ptr(5000), CachedInput: ptr(4096), CacheWrite: ptr(900), Output: ptr(40), Reasoning: ptr(20)}
	if !reflect.DeepEqual(*u, want) {
		t.Fatalf("usage %s", fmtUsage(*u))
	}
}

func fmtUsage(u voice.ModelUsage) string {
	f := func(p *int64) string {
		if p == nil {
			return "nil"
		}
		b, _ := json.Marshal(*p)
		return string(b)
	}
	return strings.Join([]string{f(u.Input), f(u.CachedInput), f(u.CacheWrite), f(u.Output), f(u.Reasoning)}, " ")
}

func TestUsageAbsentParts(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{``, "-"},
		{`null`, "-"},
		{`{"input_tokens": 7, "output_tokens": 3}`, "7 nil nil 3 nil"},
		{`{"input_tokens": 7, "input_tokens_details": null, "output_tokens": 3, "output_tokens_details": {}}`, "7 nil nil 3 nil"},
		{`{"input_tokens": 7, "input_tokens_details": {"cached_tokens": 2}, "output_tokens_details": {"reasoning_tokens": 5}}`, "7 2 nil nil 5"},
	}
	for _, c := range cases {
		u := usageOf(c.raw)
		got := "-"
		if u != nil {
			got = fmtUsage(*u)
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.raw, got, c.want)
		}
	}
}

// The reasoning item goes back as Python's model_dump(exclude_none=True,
// mode="json") keeps it, less "status": declared fields first, in the
// model's order, nulls left out of the models but not out of a value the
// model does not declare.
func TestReasoningItemAsPythonDumpsIt(t *testing.T) {
	raw := `{"type":"reasoning","status":"completed","encrypted_content":"opaque","summary":[{"type":"summary_text","text":"t","zz":null}],"id":"rs","x":null,"y":{"a":null},"content":null}`
	got, err := reasoningItem(raw)
	if err != nil {
		t.Fatal(err)
	}
	// parity/.venv: construct_type(ResponseOutputItem, …).model_dump(exclude_none=True, mode="json")
	want := `{"id":"rs","summary":[{"text":"t","type":"summary_text"}],"type":"reasoning","encrypted_content":"opaque","y":{"a":null}}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	// The fixture's own item, in Python's key order.
	for _, sc := range loadScenarios(t) {
		if sc.Name != "context_back_in" {
			continue
		}
		var body struct{ Input []json.RawMessage }
		if err := json.Unmarshal(sc.Requests[1].Body, &body); err != nil {
			t.Fatal(err)
		}
		var item struct{ Item json.RawMessage }
		_ = json.Unmarshal(sc.Requests[0].Events[0], &item)
		got, err := reasoningItem(string(item.Item))
		if err != nil {
			t.Fatal(err)
		}
		tree, _ := pyjson.Parse(body.Input[1])
		want, _ := pyjson.DumpWith(tree, pyjson.DumpOptions{Compact: true, NoASCII: true})
		if string(got) != string(want) {
			t.Fatalf("got  %s\nwant %s", got, want)
		}
	}
}

// Python's test_a_failed_response_raises, and the error event. The texts
// are str() of the openai package's ResponseError, from parity/.venv.
func TestFailedResponseAndErrorEvent(t *testing.T) {
	cases := []struct {
		err  any
		want string
	}{
		{map[string]any{"code": "server_error", "message": "x"},
			"ResponseError(code='server_error', message='x', misalignment=None, param=None, type=None)"},
		{map[string]any{"message": "m", "code": "c", "zz": []any{1, 2.0, map[string]any{"a": nil}}, "misalignment": map[string]any{"steer": map[string]any{"message": "s"}, "extra": true}},
			"ResponseError(code='c', message='m', misalignment=Misalignment(detailed_explanation=None, error_type=None, review_target=None, steer=MisalignmentSteer(message='s'), extra=True), param=None, type=None, zz=[1, 2.0, {'a': None}])"},
		{map[string]any{"message": "only"}, "ResponseError(code=None, message='only', misalignment=None, param=None, type=None)"},
		{nil, "None"},
	}
	for _, c := range cases {
		// json.Marshal sorts a map's keys; the order Python saw is the
		// fixture's: write it by hand for the one case where it matters.
		raw := eventJSON(t, event{"type": "response.failed", "sequence_number": 1, "response": map[string]any{"error": c.err}})
		if m, ok := c.err.(map[string]any); ok && m["zz"] != nil {
			raw = []byte(`{"type":"response.failed","sequence_number":1,"response":{"error":{"message":"m","code":"c","zz":[1,2.0,{"a":null}],"misalignment":{"steer":{"message":"s"},"extra":true}}}}`)
		}
		var u responses.ResponseStreamEventUnion
		if err := json.Unmarshal(raw, &u); err != nil {
			t.Fatal(err)
		}
		_, _, err := chunkOf(u)
		if err == nil || err.Error() != "OpenAI response failed: "+c.want {
			t.Errorf("got %v\nwant OpenAI response failed: %s", err, c.want)
		}
	}
	_, _, err := chunkOf(ev(t, event{"type": "error", "code": "x", "message": "rate limited", "param": nil, "sequence_number": 1}))
	if err == nil || err.Error() != "OpenAI stream error: rate limited" {
		t.Fatalf("error event: %v", err)
	}
}

// A failed response ends the stream with the error, through a real client.
func TestFailedResponseEndsTheStream(t *testing.T) {
	failed := event{"type": "response.failed", "sequence_number": 1, "response": map[string]any{"error": map[string]any{"code": "server_error", "message": "boom"}}}
	h := newHTTP(t, []event{say("Hi"), failed, say("never")})
	p := &provider{client: h.responses(), model: "m"}
	var texts []string
	var got error
	for chunk, err := range p.ModelStream(context.Background(), nil, p.TurnRequest(nil, voice.ToolChoice{})) {
		if err != nil {
			got = err
			break
		}
		for _, pt := range chunk.Parts {
			texts = append(texts, pt.Text)
		}
	}
	if got == nil || !strings.Contains(got.Error(), "server_error") || !strings.HasPrefix(got.Error(), "OpenAI response failed: ") {
		t.Fatalf("error %v", got)
	}
	if !reflect.DeepEqual(texts, []string{"Hi"}) {
		t.Fatalf("read %v", texts)
	}
}

func TestStreamStopsOnCancel(t *testing.T) {
	h := newHTTP(t, []event{say("a"), say("b"), say("c"), done()})
	p := &provider{client: h.responses(), model: "m"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var texts []string
	var got error
	for chunk, err := range p.ModelStream(ctx, nil, p.TurnRequest(nil, voice.ToolChoice{})) {
		if err != nil {
			got = err
			break
		}
		texts = append(texts, chunk.Parts[0].Text)
		cancel()
	}
	if !errors.Is(got, context.Canceled) || !reflect.DeepEqual(texts, []string{"a"}) {
		t.Fatalf("read %v, then %v", texts, got)
	}
}

func TestStreamStopsWhenTheCoreStops(t *testing.T) {
	h := newHTTP(t, []event{say("a"), say("b"), done()})
	p := &provider{client: h.responses(), model: "m"}
	n := 0
	for range p.ModelStream(context.Background(), nil, p.TurnRequest(nil, voice.ToolChoice{})) {
		n++
		break
	}
	if n != 1 {
		t.Fatal(n)
	}
}

func TestTransportErrorEndsTheStream(t *testing.T) {
	h := newHTTP(t) // nothing scripted: the transport fails
	p := &provider{client: h.responses(), model: "m"}
	var got error
	for _, err := range p.ModelStream(context.Background(), nil, p.TurnRequest(nil, voice.ToolChoice{})) {
		got = err
	}
	if got == nil || !strings.Contains(got.Error(), "no scripted response left") {
		t.Fatalf("error %v", got)
	}
}

// ─── Arguments and output ────────────────────────────────────────────────────

// The texts are Python's _portable.arguments errors (parity/.venv).
func TestArguments(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"", "{}"},
		{`{"a": NaN}`, `{"a": NaN}`},
		{"{\"section\": \n \"pri", "Unterminated string starting at: line 2 column 2 (char 14)"},
		{"[1, 2]", "arguments must be a JSON object, got '[1, 2]'"},
		{"nul", "Expecting value: line 1 column 1 (char 0)"},
		{`{"a":1,}`, "Expecting property name enclosed in double quotes: line 1 column 8 (char 7)"},
		{`{"a" 1}`, "Expecting ':' delimiter: line 1 column 6 (char 5)"},
		{`{"a":1} x`, "Extra data: line 1 column 9 (char 8)"},
		{"é{", "Expecting value: line 1 column 1 (char 0)"},
		{`"é"`, `arguments must be a JSON object, got '"é"'`},
		{`{"a":"\x"}`, `Invalid \escape: line 1 column 7 (char 6)`},
		{"{\"a\": \"b\nc\"}", "Invalid control character at: line 1 column 9 (char 8)"},
		{"  ", "Expecting value: line 1 column 3 (char 2)"},
		{"42", "arguments must be a JSON object, got '42'"},
		{"null", "arguments must be a JSON object, got 'null'"},
		{"{\"é\": 1,\n\"b\" 2}", "Expecting ':' delimiter: line 2 column 5 (char 13)"},
		{`{"a":"\u12"}`, `Invalid \uXXXX escape: line 1 column 8 (char 7)`},
		{`{"a":"\u12zz"}`, `Invalid \uXXXX escape: line 1 column 8 (char 7)`},
		{`{"a":"ab`, "Unterminated string starting at: line 1 column 6 (char 5)"},
		{`{"a":"a\"b`, "Unterminated string starting at: line 1 column 6 (char 5)"},
		{`"abc`, "Unterminated string starting at: line 1 column 1 (char 0)"},
		{"{\"a\":\"b\tc\"}", "Invalid control character at: line 1 column 8 (char 7)"},
		{`{"é":"\q"}`, `Invalid \escape: line 1 column 7 (char 6)`},
		{`{"a":[1,2`, "Expecting ',' delimiter: line 1 column 10 (char 9)"},
		{`{"a":{`, "Expecting property name enclosed in double quotes: line 1 column 7 (char 6)"},
		{`{"a":-}`, "Expecting value: line 1 column 6 (char 5)"},
		{`{"a":1.}`, "Expecting ',' delimiter: line 1 column 7 (char 6)"},
		{`{"a":01}`, "Expecting ',' delimiter: line 1 column 7 (char 6)"},
		{`{"a":"\ud800\u12"}`, `Invalid \uXXXX escape: line 1 column 14 (char 13)`},
		{`{"a" : tru}`, "Expecting value: line 1 column 8 (char 7)"},
		{"\ufeff{}", "Unexpected UTF-8 BOM (decode using utf-8-sig): line 1 column 1 (char 0)"},
		{"\ufeff", "Unexpected UTF-8 BOM (decode using utf-8-sig): line 1 column 1 (char 0)"},
		{" \ufeff{}", "Expecting value: line 1 column 2 (char 1)"},
	}
	for _, c := range cases {
		got, err := arguments(c.raw)
		s := string(got)
		if err != nil {
			s = err.Error()
		}
		if s != c.want {
			t.Errorf("%q: %s\n   want %s", c.raw, s, c.want)
		}
	}
}

// A BOM ahead of the arguments reaches the model as json.loads's text, by
// way of Run (the error the tool never sees).
func TestABOMInTheArgumentsReachesTheModelAsPythonsText(t *testing.T) {
	b := New(nil, Options{Model: "m"})
	ran := false
	tool := voice.Tool{Name: "x", Fn: func(context.Context, *voqalize.Session, json.RawMessage) (any, error) {
		ran = true
		return nil, nil
	}}
	got := b.p.Run(context.Background(), nil, &tool, &part{kind: kindCall, callID: "c1", name: "x", arguments: "\ufeff{}"})
	want := `{"error":"Unexpected UTF-8 BOM (decode using utf-8-sig): line 1 column 1 (char 0)"}`
	if out := got.(*part).output; out != want || ran {
		t.Fatalf("output %s (ran %v)\n  want %s", out, ran, want)
	}
}

type outcome struct {
	Name  string   `json:"name"`
	Items []string `json:"items"`
	Score float64  `json:"score"`
}

func TestOutput(t *testing.T) {
	cases := []struct {
		response map[string]any
		want     string
	}{
		// Python: to_json({"result": 'Café <b> & "q"   ☕ \\u2028'}) (the fixture's result_encoding)
		{map[string]any{"result": "Café <b> & \"q\"   ☕ \\u2028"}, "{\"result\":\"Café <b> & \\\"q\\\"   ☕ \\\\u2028\"}"},
		{map[string]any{"result": "ok"}, `{"result":"ok"}`},
		{map[string]any{"error": "there is no tool named 'x'"}, `{"error":"there is no tool named 'x'"}`},
		{map[string]any{"result": outcome{Name: "n", Items: []string{"a"}, Score: 1}}, `{"result":{"name":"n","items":["a"],"score":1.0}}`},
		{map[string]any{"result": nil}, `{"result":null}`},
		{map[string]any{"result": map[string]int{"b": 2, "a": 1}}, `{"result":{"a":1,"b":2}}`},
		{map[string]any{"result": make(chan int)}, ""},
	}
	for _, c := range cases {
		got := output(c.response)
		if c.want == "" {
			// A value JSON cannot hold is written as its text (Python's fallback=str).
			if !strings.HasPrefix(got, `{"result":"0x`) {
				t.Errorf("fallback: %s", got)
			}
			continue
		}
		if got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
	}
	// The fixture's own output text, as Python wrote it.
	for _, sc := range loadScenarios(t) {
		if sc.Name != "result_encoding" {
			continue
		}
		var body struct {
			Input []struct {
				Output string `json:"output"`
			} `json:"input"`
		}
		_ = json.Unmarshal(sc.Requests[1].Body, &body)
		if got := output(map[string]any{"result": "Café <b> & \"q\"   ☕ \\u2028"}); got != body.Input[2].Output {
			t.Fatalf("got  %s\nwant %s", got, body.Input[2].Output)
		}
	}
}

// ─── The context, rendered ───────────────────────────────────────────────────

func TestRenderTurn(t *testing.T) {
	p := &provider{}
	cases := []struct {
		turn *turn
		want []string
	}{
		{p.NewUserTurn("hello"), []string{"user: hello"}},
		{&turn{role: "user"}, []string{"user: "}},
		{&turn{role: "model"}, []string{"model: "}},
		{&turn{role: "results"}, []string{"user: "}},
		{&turn{role: "model", parts: []*part{
			{kind: kindReasoning, raw: json.RawMessage(`{}`)},
			{kind: kindText, text: "Opening "},
			{kind: kindText, text: ""},
			{kind: kindCall, name: "open_section", arguments: `{"section": "pricing", "a": [1, "é"]}`},
			{kind: kindCall, name: "where", arguments: ""},
			{kind: kindCall, name: "bad", arguments: "{oops"},
		}}, []string{"model: Opening ", `call: open_section{"a": [1, "\u00e9"], "section": "pricing"}`, "call: where{}", `call: bad"{oops"`}},
		{&turn{role: "results", parts: []*part{
			{kind: kindCallOutput, name: "open_section", output: `{"result":"ok"}`},
			{kind: kindCallOutput, name: "where", output: `{"error":"boom"}`},
			{kind: kindCallOutput, name: "n", output: `{"result":{"a":[1,true,null]}}`},
			{kind: kindCallOutput, name: "z", output: `{"result":null}`},
		}}, []string{"result: open_section -> ok", "result: where -> boom", "result: n -> {'a': [1, True, None]}", "result: z -> None"}},
	}
	for _, c := range cases {
		if got := p.RenderTurn(c.turn); !reflect.DeepEqual(got, c.want) {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
}
