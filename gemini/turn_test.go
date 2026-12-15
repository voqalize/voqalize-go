package gemini

// Ports of the Python SDK's tests/unit/test_gemini_turn.py: GeminiBrain owns
// its tool loop — it speaks first, and a result waits. The tests that run a
// turn need the voice core (VC) and skip while it is the skeleton's stub
// (needCore); the declaration tests run now.
//
// Not ported, with the reason:
//
// test_the_brain_is_not_handed_to_google_genai: not ported: Python-only.
// google-genai deep-copies the config, cloning a bound method's __self__; Go
// declares a tool as a genai.FunctionDeclaration (data), and genai's Go client
// never holds or calls a tool, so there is nothing to clone.
//
// test_the_declared_tool_is_the_method_and_the_method_is_untouched: not
// ported: Python-only. It pins that _ready resolves postponed annotations
// onto a wrapper without touching the method; Go declares from Tool.Args and
// Tool.Result, types fixed at compile time, and wraps nothing.
//
// test_the_mark_is_an_attribute_and_nothing_else: not ported here: the mark
// is voice.NeedsResultNow's (an unexported field of voice.Tool), tested by
// VC's port of test_portable_tools.py; what Gemini owes it — the declared
// tool is the voice.Tool, mark and all — is
// TestTheDeclaredToolCarriesTheMark, and its effect is
// TestACallThatNeedsItsResultNowAsksAgainWithEveryResult.
//
// test_automatic_function_calling_is_off: not ported: genai's Go client has no
// automatic function calling (GenerateContentConfig has no such field; it never
// runs a tool), so there is nothing to switch off.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/voice"
	"github.com/voqalize/voqalize-go/wire"
)

func eq[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

// coachBubble runs f on a coach over the scripted hops, with an open
// session, in a synctest bubble.
func coachBubble(t *testing.T, hops [][]*genai.GenerateContentResponse, opts Options, f func(t *testing.T, b *coach, c *call), edit ...func(*coach)) {
	t.Helper()
	needCore(t)
	inBubble(t, func(t *testing.T) {
		b := newCoach(newModels(hops...), opts, edit...)
		c := open(t, b)
		f(t, b, c)
	})
}

// ─── The two rules ───────────────────────────────────────────────────────────

func TestAThoughtIsNotSpoken(t *testing.T) {
	hops := [][]*genai.GenerateContentResponse{{
		chunk([]*genai.Part{{Text: "weighing it up", Thought: true}}, false),
		chunk([]*genai.Part{{Text: "Good evening."}}, false),
		chunk(nil, true),
	}}
	coachBubble(t, hops, Options{}, func(t *testing.T, b *coach, _ *call) {
		eq(t, "speech", drain(t, b), []string{"[", "Good evening.", "]"})
		if h := b.history(t); len(h) < 2 || !strings.Contains(h[1], "weighing it up") {
			t.Errorf("history %q: the thought is not kept", h)
		}
	})
}

func TestAStreamThatEndsWithoutAFinishReasonStillClosesTheUnit(t *testing.T) {
	coachBubble(t, [][]*genai.GenerateContentResponse{text(false, "Cut short")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		eq(t, "speech", drain(t, b), []string{"[", "Cut short", "]"})
	})
}

// ─── The loop ────────────────────────────────────────────────────────────────

func TestATurnThatOnlyAcksEndsAfterOneRequest(t *testing.T) {
	coachBubble(t, [][]*genai.GenerateContentResponse{calls("ping"), text(true, "never asked for")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		drain(t, b)
		eq(t, "ran", b.ranList(), []string{"ping"})
		reqs, _ := b.models.all()
		eq(t, "requests", len(reqs), 1)
		eq(t, "history", b.history(t), []string{"user: hello", "model: call:ping", "user: resp:ping"})
	})
}

func TestAResultThatWaitedReachesTheModelWithTheNextMessage(t *testing.T) {
	coachBubble(t, [][]*genai.GenerateContentResponse{calls("ping"), text(true, "It was pong.")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		drain(t, b)
		drain(t, b)
		reqs, _ := b.models.all()
		second := reqs[1]
		var roles []string
		for _, c := range second {
			roles = append(roles, c.Role)
		}
		eq(t, "roles", roles, []string{"user", "model", "user", "user"})
		eq(t, "said", said(second), []string{"resp:ping"})
		h := b.history(t)
		eq(t, "last", h[len(h)-1], "model: It was pong.")
	})
}

func TestACallThatNeedsItsResultNowAsksAgainWithEveryResult(t *testing.T) {
	coachBubble(t, [][]*genai.GenerateContentResponse{calls("ping", "lookup"), text(true, "It's 42.")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		eq(t, "speech", drain(t, b), []string{"[", "It's 42.", "]"})
		reqs, _ := b.models.all()
		eq(t, "requests", len(reqs), 2)
		eq(t, "said", said(reqs[1]), []string{"resp:ping", "resp:lookup"})
		eq(t, "history", b.history(t), []string{
			"user: hello",
			"model: call:ping|call:lookup",
			"user: resp:ping|resp:lookup",
			"model: It's 42.",
		})
	})
}

func TestMaxToolHopsStopsAChainOfMarkedCalls(t *testing.T) {
	needCore(t)
	lines := captureLogs(t, slog.LevelWarn)
	hops := [][]*genai.GenerateContentResponse{
		calls("lookup"), calls("lookup"),
		{chunk([]*genai.Part{callPart("lookup")}, false)},
		text(true, "It's 42."),
	}
	coachBubble(t, hops, Options{SystemInstruction: "x", MaxToolHops: 2}, func(t *testing.T, b *coach, _ *call) {
		events := drain(t, b)
		_, may := b.models.all()
		eq(t, "may call", may, []bool{true, true, false})
		eq(t, "ran", b.ranList(), []string{"lookup", "lookup"})
		eq(t, "speech", events, []string{"[", "It's 42.", "]"})
		if !slices.ContainsFunc(lines.all(), func(l string) bool { return strings.Contains(l, "max_tool_hops=2") }) {
			t.Errorf("no max_tool_hops=2 warning in %q", lines.all())
		}
	})
}

func TestSpeechBeforeACallIsHeardBeforeTheToolRuns(t *testing.T) {
	var order []string
	hops := [][]*genai.GenerateContentResponse{{
		chunk([]*genai.Part{{Text: "Opening it now."}}, false),
		chunk([]*genai.Part{callPart("ping")}, false),
		chunk(nil, true),
	}}
	coachBubble(t, hops, Options{}, func(t *testing.T, b *coach, _ *call) {
		out, ctx := newSpeaker(context.Background())
		out.onEvent = func(ev string) { order = append(order, ev) }
		if err := b.OnUserMessage(ctx, b.session(), voqalize.UserMessage{Text: "hello"}, out); err != nil {
			t.Fatal(err)
		}
		eq(t, "order", order, []string{"[", "Opening it now.", "tool", "]"})
		eq(t, "history", b.history(t), []string{"user: hello", "model: Opening it now.|call:ping", "user: resp:ping"})
	}, func(c *coach) {
		c.ping = func(context.Context, *voqalize.Session) (string, error) {
			order = append(order, "tool")
			return "pong", nil
		}
	})
}

func TestAResponseCarriesTheIDOfTheCallItAnswers(t *testing.T) {
	hops := [][]*genai.GenerateContentResponse{{
		chunk([]*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "ping", Args: map[string]any{}, ID: "call-7"}}}, true),
	}}
	coachBubble(t, hops, Options{}, func(t *testing.T, b *coach, _ *call) {
		drain(t, b)
		cs := b.contents(t)
		r := cs[len(cs)-1].Parts[0].FunctionResponse
		if r == nil {
			t.Fatal("no function response last")
		}
		eq(t, "response", []any{r.ID, r.Name, r.Response}, []any{"call-7", "ping", map[string]any{"result": "pong"}})
	})
}

func TestAToolThatRaisesAnswersWithTheError(t *testing.T) {
	needCore(t)
	lines := captureLogs(t, slog.LevelWarn)
	coachBubble(t, [][]*genai.GenerateContentResponse{calls("boom")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		drain(t, b)
		cs := b.contents(t)
		r := cs[len(cs)-1].Parts[0].FunctionResponse
		if r == nil || !strings.Contains(stringOf(r.Response["error"]), "kaboom") {
			t.Errorf("response %#v, want an error naming kaboom", r)
		}
		if firstWith(lines.all(), "tool boom failed") == "" {
			t.Errorf("no 'tool boom failed' warning in %q", lines.all())
		}
	})
}

func stringOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func TestACallToAToolNotDeclaredAnswersWithAnError(t *testing.T) {
	coachBubble(t, [][]*genai.GenerateContentResponse{calls("nonesuch")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		drain(t, b)
		cs := b.contents(t)
		r := cs[len(cs)-1].Parts[0].FunctionResponse
		if r == nil || !strings.Contains(stringOf(r.Response["error"]), "nonesuch") {
			t.Errorf("response %#v, want an error naming nonesuch", r)
		}
	})
}

func TestASlowToolIsLoggedAndStillCounts(t *testing.T) {
	needCore(t)
	lines := captureLogs(t, slog.LevelWarn)
	coachBubble(t, [][]*genai.GenerateContentResponse{calls("slow")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		drain(t, b)
		eq(t, "ran", b.ranList(), []string{"slow"})
		h := b.history(t)
		eq(t, "last", h[len(h)-1], "user: resp:slow")
		var slow []string
		for _, l := range lines.all() {
			if strings.Contains(l, "over the") {
				slow = append(slow, l)
			}
		}
		// Python names the brain's class (_Coach); Go's brain type is the
		// layer's (doc/phase4-seams.md, section 3).
		if len(slow) != 1 || !strings.HasPrefix(slow[0], "tool GeminiBrain.slow took ") {
			t.Errorf("slow-tool warnings %q", slow)
		}
	})
}

func TestAFastToolIsNotLogged(t *testing.T) {
	needCore(t)
	lines := captureLogs(t, slog.LevelWarn)
	coachBubble(t, [][]*genai.GenerateContentResponse{calls("ping")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		drain(t, b)
		eq(t, "warnings", lines.all(), []string(nil))
	})
}

func TestABargeInDuringAToolDropsThatCallAndKeepsTheOnesThatRan(t *testing.T) {
	coachBubble(t, [][]*genai.GenerateContentResponse{calls("ping", "slow")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		out, ctx := newSpeaker(context.Background())
		done := make(chan error, 1)
		go func() { done <- b.OnUserMessage(ctx, b.session(), voqalize.UserMessage{Text: "hello"}, out) }()
		<-b.started
		out.cancel()
		if err := <-done; err == nil {
			t.Error("a cut turn returned nil")
		}
		eq(t, "history", b.history(t), []string{"user: hello", "model: call:ping", "user: resp:ping"})
	}, func(c *coach) {
		c.started = make(chan struct{})
		c.slow = func(ctx context.Context, _ *voqalize.Session) (string, error) {
			close(c.started)
			<-ctx.Done() // never returns on its own
			return "never", nil
		}
	})
}

func TestABargeInOnTheSpeechBeforeACallLeavesNoCallBehind(t *testing.T) {
	hops := [][]*genai.GenerateContentResponse{{
		chunk([]*genai.Part{{Text: "Opening it now."}, callPart("ping")}, false),
		chunk(nil, true),
	}}
	coachBubble(t, hops, Options{}, func(t *testing.T, b *coach, _ *call) {
		out, ctx := newSpeaker(context.Background())
		out.cutAt = func(ev string) bool { return ev != "[" && ev != "]" }
		_ = b.OnUserMessage(ctx, b.session(), voqalize.UserMessage{Text: "hello"}, out)
		eq(t, "ran", b.ranList(), []string(nil))
		eq(t, "history", b.history(t), []string{"user: hello", "model: Opening it now."})
	})
}

func TestABargeInMidTurnClosesTheTurnCleanly(t *testing.T) {
	hops := [][]*genai.GenerateContentResponse{
		{chunk([]*genai.Part{callPart("ping")}, false)},
		text(true, "One ", "two ", "three"),
	}
	coachBubble(t, hops, Options{}, func(t *testing.T, b *coach, _ *call) {
		out, ctx := newSpeaker(context.Background())
		out.cutAt = func(ev string) bool { return ev != "[" && ev != "]" }
		_ = b.OnUserMessage(ctx, b.session(), voqalize.UserMessage{Text: "hello"}, out)
		eq(t, "speech", out.shape(), []string{"[", "One "})
		// The tool ran and was answered before the cut, so both stay.
		eq(t, "history", b.history(t)[:3], []string{"user: hello", "model: call:ping|One ", "user: resp:ping"})
	})
}

// ─── Appending ───────────────────────────────────────────────────────────────

func TestAppendToContextLandsWhereItWasCalled(t *testing.T) {
	coachBubble(t, [][]*genai.GenerateContentResponse{text(true, "Sure.")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		if err := b.AppendToContext(userTurn("the caller is looking at the meals tab")); err != nil {
			t.Fatal(err)
		}
		drain(t, b)
		reqs, _ := b.models.all()
		var sent []string
		for _, c := range reqs[len(reqs)-1] {
			for _, p := range c.Parts {
				sent = append(sent, p.Text)
			}
		}
		eq(t, "sent", sent, []string{"the caller is looking at the meals tab", "hello"})
		eq(t, "history", b.history(t)[:2], []string{"user: the caller is looking at the meals tab", "user: hello"})
	})
}

func TestAppendingMidTurnLandsInTheTurnThatIsRunning(t *testing.T) {
	var b *coach
	coachBubble(t, [][]*genai.GenerateContentResponse{calls("ping")}, Options{}, func(t *testing.T, bb *coach, _ *call) {
		b = bb
		drain(t, b)
		eq(t, "history", b.history(t), []string{
			"user: hello",
			"model: call:ping",
			"user: resp:ping",
			"user: now on the meals tab",
		})
	}, func(c *coach) {
		c.ping = func(context.Context, *voqalize.Session) (string, error) {
			if err := c.AppendToContext(userTurn("now on the meals tab")); err != nil {
				return "", err
			}
			return "pong", nil
		}
	})
}

func TestAppendToContextRejectsTheModelSide(t *testing.T) {
	coachBubble(t, [][]*genai.GenerateContentResponse{text(true, "Sure.")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		err := b.AppendToContext(&genai.Content{Role: "model", Parts: []*genai.Part{{Text: "of course, doctor"}}})
		if err == nil || !strings.Contains(err.Error(), "user content") {
			t.Errorf("AppendToContext(model) = %v, want an error naming user content", err)
		}
		eq(t, "history", b.history(t), []string(nil))
	})
}

// ─── Declarations ────────────────────────────────────────────────────────────

// TestTheMethodIsTheDeclaration: one argument type, one description, no
// second copy. A tool with no arguments declares none at all rather than an
// empty object. (The field is a Literal, written in place, as pydantic
// writes it; TestRequestParity pins the rest against Python's own request.)
func TestTheMethodIsTheDeclaration(t *testing.T) {
	tools := []voice.Tool{
		{Name: "show", Description: "Put a section of the screen in front of the caller.", Args: SectionArgs{}, Result: ""},
		{Name: "ping", Description: "Say hello to nothing in particular.", Args: struct{}{}, Result: ""},
	}
	p := newProvider(newModels(), "m", "be brief", &genai.ThinkingConfig{})
	config := p.TurnRequest(tools, voice.ToolChoice{})
	eq(t, "tools", len(config.Tools), 1)
	declared := map[string]*genai.FunctionDeclaration{}
	for _, fd := range config.Tools[0].FunctionDeclarations {
		declared[fd.Name] = fd
	}
	eq(t, "description", declared["show"].Description, "Put a section of the screen in front of the caller.")
	var schema map[string]any
	if err := json.Unmarshal(declared["show"].ParametersJsonSchema.(json.RawMessage), &schema); err != nil {
		t.Fatal(err)
	}
	args := schema["properties"].(map[string]any)["args"].(map[string]any)
	eq(t, "name", args["properties"].(map[string]any)["name"], any(map[string]any{
		"description": "Section to show.", "enum": []any{"glucose", "meals"}, "title": "Name", "type": "string",
	}))
	if _, ok := schema["$defs"]; ok {
		t.Errorf("$defs %v: the Literal is written in place", schema["$defs"])
	}
	if _, ok := args["additionalProperties"]; ok {
		t.Error("a plain model declares additionalProperties")
	}
	eq(t, "required", schema["required"], any([]any{"args"}))
	if declared["ping"].ParametersJsonSchema != nil || declared["ping"].ResponseJsonSchema != nil {
		t.Errorf("ping declares %v / %v, want no schema", declared["ping"].ParametersJsonSchema, declared["ping"].ResponseJsonSchema)
	}
}

// TestNewToolDeclaresAsByHand: the same declaration from voice.NewTool,
// whose Args and Result are what the declaration reads.
func TestNewToolDeclaresAsByHand(t *testing.T) {
	needCore(t)
	b := newCoach(newModels(), Options{})
	byName := map[string]voice.Tool{}
	for _, tool := range b.toolList() {
		byName[tool.Name] = tool
	}
	got, err := declare(byName["show"])
	if err != nil {
		t.Fatal(err)
	}
	want, err := declare(voice.Tool{Name: "show", Description: "Put a section of the screen in front of the caller.", Args: SectionArgs{}, Result: ""})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "show", got, want)
	ping, _ := declare(byName["ping"])
	eq(t, "ping", ping, &genai.FunctionDeclaration{Name: "ping", Description: "Say hello to nothing in particular."})
	lookup, _ := declare(byName["lookup"])
	eq(t, "lookup", lookup, &genai.FunctionDeclaration{Name: "lookup", Description: "Read a number the model needs to answer."})
}

func TestAToolIsCallableTheWayTheLoopCallsIt(t *testing.T) {
	coachBubble(t, nil, Options{}, func(t *testing.T, b *coach, _ *call) {
		tools := b.p.RequestTools(b.p.TurnRequest(b.toolList(), voice.ToolChoice{}))
		show := tools["show"]
		part := b.p.Run(context.Background(), b.session(), &show, &genai.FunctionCall{
			Name: "show", Args: map[string]any{"args": map[string]any{"name": "glucose"}},
		}).(*genai.Part)
		eq(t, "ran", b.ranList(), []string{"show:glucose"})
		eq(t, "response", part.FunctionResponse.Response, map[string]any{"result": "shown"})
	})
}

func TestWholeNumbersGoBackToIntegers(t *testing.T) {
	eq(t, "converted", wholeNumbers(map[string]any{
		"a": 3.0, "b": 3.5, "c": []any{1.0, map[string]any{"d": 2.0}}, "e": "4",
	}), any(map[string]any{
		"a": int64(3), "b": 3.5, "c": []any{int64(1), map[string]any{"d": int64(2)}}, "e": "4",
	}))
}

// The conversion is Run's, not only wholeNumbers's: the error text the model
// reads shows a whole-number float as an int, as google-genai converts the
// call's arguments before it invokes (and quotes) them.
func TestTheModelReadsWholeNumberArgumentsAsInts(t *testing.T) {
	b := New(nil, Options{Model: "m"})
	var got string
	hand := voice.Tool{Name: "raw", Fn: func(_ context.Context, _ *voqalize.Session, a json.RawMessage) (any, error) {
		got = string(a)
		return nil, errors.New("kaboom")
	}}
	part := b.p.Run(context.Background(), nil, &hand, &genai.FunctionCall{Name: "raw", Args: map[string]any{
		"n": 3.0, "f": 2.5, "l": []any{1.0, map[string]any{"m": 4.0}},
	}}).(*genai.Part)
	eq(t, "arguments", got, `{"f":2.5,"l":[1,{"m":4}],"n":3}`)
	eq(t, "response", part.FunctionResponse.Response, map[string]any{
		"error": "Failed to invoke function raw with converted arguments {'f': 2.5, 'l': [1, {'m': 4}], 'n': 3} " +
			"from model returned function call argument {'f': 2.5, 'l': [1, {'m': 4}], 'n': 3} because of error kaboom",
	})
}

func TestToolsAreNotSharedBetweenBrains(t *testing.T) {
	needCore(t)
	a := newCoach(newModels(text(true, "x")), Options{})
	b := newCoach(newModels(text(true, "x")), Options{})
	for _, tool := range a.Tools() {
		if tool.Name == "ping" {
			if _, err := tool.Call(context.Background(), nil, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	eq(t, "a ran", a.ranList(), []string{"ping"})
	eq(t, "b ran", b.ranList(), []string(nil))
}

func TestAToolThatDrivesTheScreenIsStampedWithTheTurnItRanIn(t *testing.T) {
	hops := [][]*genai.GenerateContentResponse{
		{chunk([]*genai.Part{callPart("show")}, false)},
		text(true, "There."),
	}
	coachBubble(t, hops, Options{}, func(t *testing.T, b *coach, c *call) {
		c.turn("hello")
		frames := c.ch.frames()
		var commands []int
		speech := -1
		for i, f := range frames {
			switch f := f.(type) {
			case *wire.RTVIFrame:
				var data struct {
					Payload map[string]any `json:"payload"`
				}
				if err := json.Unmarshal(f.Data, &data); err != nil {
					t.Fatal(err)
				}
				eq(t, "payload", data.Payload, map[string]any{"name": "glucose"})
				if f.TurnID == nil || *f.TurnID != 2 {
					t.Errorf("command turn %v, want 2", f.TurnID)
				}
				commands = append(commands, i)
			case *wire.SpeechStartFrame:
				if speech < 0 {
					speech = i
				}
			}
		}
		if len(commands) != 1 || speech < 0 || commands[0] > speech {
			t.Errorf("commands at %v, first speech at %d: the screen must move first", commands, speech)
		}
	}, func(c *coach) {
		c.show = func(_ context.Context, s *voqalize.Session, args SectionArgs) (string, error) {
			return "shown", s.Dispatch(showAction{Name: string(args.Name)})
		}
	})
}

// ─── The turn line ───────────────────────────────────────────────────────────

func TestATurnReportsWhatItCostAndNeverWhatWasSaid(t *testing.T) {
	needCore(t)
	lines := captureLogs(t, slog.LevelInfo)
	hops := [][]*genai.GenerateContentResponse{calls("lookup"), text(true, "Pong.")}
	last := hops[1][len(hops[1])-1]
	last.UsageMetadata = &genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount: 1400, CachedContentTokenCount: 1024, CandidatesTokenCount: 17, ThoughtsTokenCount: 42,
	}
	coachBubble(t, hops, Options{}, func(t *testing.T, b *coach, _ *call) {
		drain(t, b)
		turn := firstWith(lines.all(), "turn:")
		for _, want := range []string{"hops=2", "prompt=1400", "calls=1", "awaited=1", "speechless=no", "cached=1024", "output=17", "thoughts=42"} {
			if !strings.Contains(turn, want) {
				t.Errorf("turn line %q lacks %s", turn, want)
			}
		}
		if strings.Contains(turn, "hello") || strings.Contains(turn, "Pong") {
			t.Errorf("speech reached the log: %q", turn)
		}
	})
}

// millis is the value of one field=…ms on the turn line; ok false for none.
func millis(t *testing.T, turn, field string) (int, bool) {
	t.Helper()
	for _, part := range strings.Fields(turn) {
		if v, ok := strings.CutPrefix(part, field+"="); ok {
			if v == "none" {
				return 0, false
			}
			n, err := strconv.Atoi(strings.TrimSuffix(v, "ms"))
			if err != nil {
				t.Fatalf("%s=%s: %v", field, v, err)
			}
			return n, true
		}
	}
	t.Fatalf("no %s= in %q", field, turn)
	return 0, false
}

func TestATurnReportsTheSilenceTheCallerSatThrough(t *testing.T) {
	needCore(t)
	lines := captureLogs(t, slog.LevelInfo)
	coachBubble(t, [][]*genai.GenerateContentResponse{calls("lookup"), text(true, "Pong.")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		drain(t, b)
		turn := firstWith(lines.all(), "turn:")
		openMs, ok1 := millis(t, turn, "open")
		speakMs, ok2 := millis(t, turn, "speak")
		totalMs, ok3 := millis(t, turn, "total")
		if !ok1 || !ok2 || !ok3 || !(0 <= openMs && openMs <= speakMs && speakMs <= totalMs) {
			t.Errorf("turn line %q: want 0 <= open <= speak <= total", turn)
		}
	})
}

func TestATurnThatNeverSpokeReportsNoTimeToSpeech(t *testing.T) {
	needCore(t)
	lines := captureLogs(t, slog.LevelInfo)
	coachBubble(t, [][]*genai.GenerateContentResponse{calls("ping")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		drain(t, b)
		turn := firstWith(lines.all(), "turn:")
		if _, ok := millis(t, turn, "speak"); ok {
			t.Errorf("turn line %q reports a time to speech", turn)
		}
		if _, ok := millis(t, turn, "open"); !ok {
			t.Errorf("turn line %q has no open time", turn)
		}
		if !strings.Contains(turn, "hops=1 calls=1 awaited=0 speechless=yes") {
			t.Errorf("turn line %q", turn)
		}
	})
}

func TestATurnTheModelReportedNoCountsForStillReportsItsTime(t *testing.T) {
	needCore(t)
	lines := captureLogs(t, slog.LevelInfo)
	coachBubble(t, [][]*genai.GenerateContentResponse{text(true, "Hi.")}, Options{}, func(t *testing.T, b *coach, _ *call) {
		drain(t, b)
		turn := firstWith(lines.all(), "turn:")
		if !strings.Contains(turn, "no usage reported") || strings.Contains(turn, "prompt=") || strings.Contains(turn, "cached=") {
			t.Errorf("turn line %q", turn)
		}
		if _, ok := millis(t, turn, "speak"); !ok {
			t.Errorf("turn line %q has no speak time", turn)
		}
		if strings.Contains(turn, "Hi") {
			t.Errorf("speech reached the log: %q", turn)
		}
	})
}

// ─── The mark ────────────────────────────────────────────────────────────────

// TestTheDeclaredToolCarriesTheMark: the loop asks the declared tool, never
// the model, so a model cannot make a tool wait. Gemini's half is to hand the
// core back the very voice.Tool it was given, mark and all.
func TestTheDeclaredToolCarriesTheMark(t *testing.T) {
	balance := voice.NeedsResultNow(voice.Tool{Name: "balance", Description: "A free function tool.", Args: struct{}{}, Result: 0})
	ping := voice.Tool{Name: "ping", Description: "Ping.", Args: struct{}{}, Result: ""}
	p := newProvider(newModels(), "m", "x", &genai.ThinkingConfig{})
	got := p.RequestTools(p.TurnRequest([]voice.Tool{ping, balance}, voice.ToolChoice{}))
	eq(t, "tools", got, map[string]voice.Tool{"ping": ping, "balance": balance})
	if reflect.DeepEqual(got["balance"], voice.Tool{Name: "balance", Description: "A free function tool.", Args: struct{}{}, Result: 0}) {
		t.Error("the mark was lost")
	}
}
