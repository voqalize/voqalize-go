package voice

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/callguard"
)

// Ports of the Python SDK's tests/unit/test_gemini_leaked_call.py: a function
// call the model writes out as text is never spoken, and the turn recovers;
// ordinary speech never waits. The guard and the retry are the core's, so
// they run here against the in-package provider whose parts mirror Gemini's
// (its retry note is one shared turn, as gemini.py's _RETRY_NOTE). The
// ordering tests interleave the model's chunks ("model:…") with what the
// core speaks ("spoke:…"), so a piece held back for even one chunk shows as a
// reordering.

// leakedText is what the model wrote on the failing smoke run, verbatim.
const leakedText = "certain_tool_call\n  \"name\": \"default_api:read_screen\",\n  \"arguments\": {}\n}"

// run plays one user turn over scripts (one per request, in order).
func run(t *testing.T, scripts ...[]fChunk) (*rig, []string) {
	t.Helper()
	r := newRig(join(scripts...))
	return r, r.turn(t)
}

func noReadScreen(t *testing.T, lines []string) {
	t.Helper()
	if anyContains(lines, "read_screen") {
		t.Fatalf("model output reached the log: %q", lines)
	}
}

// ─── A call written as text ───────────────────────────────────────────────────

// The smoke-run failure, replayed: the leaked text never reaches the wire, the
// request goes once more, and the second answer runs the tool and speaks.
func TestACallWrittenAsTextIsNotSpokenAndTheTurnAsksAgain(t *testing.T) {
	logs := captureLogs(t, slog.LevelWarn)
	r, said := run(t, text(strings.Split(leakedText, " ")...), sayAndCall("Opening it.", "ping"))

	equal(t, "said", said, []string{"[", "Opening it.", "]"})
	equal(t, "ran", r.coach.Ran(), []string{"ping"})
	equal(t, "requests", len(r.model.requests), 2)
	if !r.model.lastIsNote[1] {
		t.Fatal("the retry carries no note")
	}
	// The leaked unit left the context, and the note was never in it.
	equal(t, "history", r.history(), []string{"user: hello", "model: Opening it.|call:ping", "user: resp:ping"})
	if !anyContains(logs(), "function call as text") {
		t.Fatalf("logs %q", logs())
	}
	noReadScreen(t, logs())
}

// MALFORMED_FUNCTION_CALL ends the response with nothing to run, and the turn
// would be silent: the same failure without the text.
func TestAMalformedFunctionCallAsksAgain(t *testing.T) {
	r, said := run(t, []fChunk{malformedChunk("MALFORMED_FUNCTION_CALL")}, text("Here it is."))
	equal(t, "said", said, []string{"[", "Here it is.", "]"})
	equal(t, "requests", len(r.model.requests), 2)
	equal(t, "history", r.history(), []string{"user: hello", "model: Here it is."})
}

// MALFORMED_RESPONSE is the same dead end under a newer name.
func TestAMalformedResponseAsksAgain(t *testing.T) {
	r, said := run(t,
		[]fChunk{{parts: []*fPart{{text: "Let me get the details."}}}, malformedChunk("MALFORMED_RESPONSE")},
		sayAndCall("Here's the price breakup.", "ping"))
	equal(t, "said", said, []string{"[", "Let me get the details.", "]", "[", "Here's the price breakup.", "]"})
	equal(t, "requests", len(r.model.requests), 2)
	if !r.model.lastIsNote[1] {
		t.Fatal("the retry carries no note")
	}
}

// What went out was heard, so it stays in the context; the call after it did
// not run, so the turn asks again from there.
func TestSpeechBeforeAMalformedCallStaysSpokenAndHeard(t *testing.T) {
	r, said := run(t,
		[]fChunk{{parts: []*fPart{{text: "Sure, opening it."}}}, malformedChunk("MALFORMED_FUNCTION_CALL")},
		sayAndCall("Done.", "ping"))
	equal(t, "said", said, []string{"[", "Sure, opening it.", "]", "[", "Done.", "]"})
	equal(t, "requests", len(r.model.requests), 2)
	equal(t, "history", r.history()[:2], []string{"user: hello", "model: Sure, opening it."})
}

// Once. A model that writes the call as text twice ends the turn without a
// word, and with a context that holds nothing it did not say.
func TestItAsksOnceAndASecondLeakEndsTheTurnSilent(t *testing.T) {
	r, said := run(t, text(leakedText), text("```tool_code\nping()\n```"))
	equal(t, "said", said, []string(nil))
	equal(t, "requests", len(r.model.requests), 2)
	equal(t, "history", r.history(), []string{"user: hello"})
}

// A response that leaks text and also makes a real call has nothing to
// recover: the text is dropped, the call runs, and the turn goes on as that
// call says, with no note.
func TestALeakTheModelRecoversFromItselfIsNotAskedAgain(t *testing.T) {
	r, said := run(t, []fChunk{
		{parts: []*fPart{{text: `{"name": "lookup"}`}}},
		{parts: []*fPart{callPart("lookup")}},
		{finish: "STOP"},
	}, text("Pong."))
	equal(t, "said", said, []string{"[", "Pong.", "]"})
	equal(t, "requests", len(r.model.requests), 2)
	if r.model.lastIsNote[1] {
		t.Fatal("the second request carries the note")
	}
	equal(t, "history", r.history(), []string{"user: hello", "model: call:lookup", "user: resp:lookup", "model: Pong."})
}

// ─── Speech is not held ───────────────────────────────────────────────────────

// Each piece reaches the wire before the model hands over the next one —
// zero added delay — whatever it goes on to say mid-sentence.
func TestSpeechIsSpokenTheMomentItArrives(t *testing.T) {
	for name, pieces := range map[string][]string{
		"english":    {"Sure, the tool ", "is {ready} ", "and default_api is fine."},
		"devanagari": {"दुबई वाली ट्रिप ", "खोल रही हूँ, ", "{एक पल}।"},
		"digit":      {"3 options: ", "tool_call is a word here."},
	} {
		t.Run(name, func(t *testing.T) {
			r, said := run(t, text(pieces...))
			equal(t, "said", said, append(append([]string{"["}, pieces...), "]"))
			var want []string
			for _, p := range pieces {
				want = append(want, "model:"+p, "spoke:"+p)
			}
			equal(t, "log", r.log, append(want, "model:"))
		})
	}
}

// A unit that opens with "{" waits for its first word, and speaks it: the held
// piece and the one that settled it, in order, with nothing lost.
func TestAnOpeningBraceThatIsSpeechIsReleased(t *testing.T) {
	r, said := run(t, text("{", "Dubai} is open, ", "shall I continue?"))
	equal(t, "said", said, []string{"[", "{", "Dubai} is open, ", "shall I continue?", "]"})
	equal(t, "log", r.log[:4], []string{"model:{", "model:Dubai} is open, ", "spoke:{", "spoke:Dubai} is open, "})
	equal(t, "requests", len(r.model.requests), 1)
	h := r.history()
	equal(t, "last", h[len(h)-1], "model: {|Dubai} is open, |shall I continue?")
}

// An opening still undecided when the hop ends is speech: nothing it wrote is
// a call.
func TestAnOpeningHeldToTheEndOfItsHopIsSpoken(t *testing.T) {
	r, said := run(t, text("Default"))
	equal(t, "said", said, []string{"[", "Default", "]"})
	equal(t, "requests", len(r.model.requests), 1)
}

// ─── A call written as text after speech began ────────────────────────────────

// The words before the call go out and stay said; the call is never spoken,
// never kept, and the speech ends at the cut. The retry answers without
// repeating what the user already heard.
func TestACallAfterSpeechIsCutWhereItBeginsAndTheTurnAsksAgain(t *testing.T) {
	logs := captureLogs(t, slog.LevelWarn)
	r, said := run(t, text("Sure, opening it. ", "default_api:read_screen()\n{\"x\": 1}"), sayAndCall("It's open.", "ping"))

	equal(t, "said", said, []string{"[", "Sure, opening it. ", "]", "[", "It's open.", "]"})
	equal(t, "ran", r.coach.Ran(), []string{"ping"})
	equal(t, "requests", len(r.model.requests), 2)
	if !r.model.lastIsNote[1] {
		t.Fatal("the retry carries no note")
	}
	equal(t, "history", r.history(), []string{
		"user: hello",
		"model: Sure, opening it. ",
		"model: It's open.|call:ping",
		"user: resp:ping",
	})
	if !anyContains(logs(), "after speech began") {
		t.Fatalf("logs %q", logs())
	}
	noReadScreen(t, logs())
}

// The End goes out on the chunk that carried the marker, before the model
// hands over the rest of its call.
func TestTheSpeechEndsAtTheCutNotAtTheEndOfTheHop(t *testing.T) {
	r := newRig(join(text("Sure. ", "certain_tool_call", ` "name": "ping"`, "}"), text("Ok.")))
	sp := &recSpeaker{ctx: context.Background(), on: func(e string) {
		if e == "]" {
			r.log = append(r.log, "end")
		}
	}}
	if err := r.core.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: "hello"}, sp); err != nil {
		t.Fatal(err)
	}
	var models []string
	for _, l := range r.log {
		if !strings.HasPrefix(l, "spoke:") {
			models = append(models, l)
		}
	}
	equal(t, "log", models[:3], []string{"model:Sure. ", "model:certain_tool_call", "end"})
}

// The start of a marker at the end of a chunk is held — only that — and the
// next chunk decides it.
func TestAMarkerSplitAcrossChunksIsStillCut(t *testing.T) {
	for name, pieces := range map[string][2]string{
		"default_api":       {"Sure. default", "_api:read_screen()"},
		"certain_tool_call": {"Sure. certain_", "tool_call"},
		"fence":             {"Sure. `", "``tool_code\nping()\n```"},
		"json-key":          {`Sure. {"na`, `me": "ping"}`},
		"json-brace":        {"Sure. {", `"name": "ping"}`},
		"tag":               {"Sure. <tool", "_call>ping</tool_call>"},
	} {
		t.Run(name, func(t *testing.T) {
			r, said := run(t, text(pieces[0], pieces[1]), text("Ok."))
			equal(t, "said", said, []string{"[", "Sure. ", "]", "[", "Ok.", "]"})
			equal(t, "log", r.log[:2], []string{"model:" + pieces[0], "spoke:Sure. "})
			equal(t, "history", r.history(), []string{"user: hello", "model: Sure. ", "model: Ok."})
		})
	}
}

// "default" at the end of a chunk could be default_api:; the next chunk says
// it is not, and it is spoken: held for that one chunk, and nothing more than
// that word was.
func TestAHeldTailThatTurnsOutToBeSpeechGoesOutWhole(t *testing.T) {
	r, said := run(t, text("The default", " plan is fine."))
	equal(t, "said", said, []string{"[", "The ", "default", " plan is fine.", "]"})
	equal(t, "log", r.log[:2], []string{"model:The default", "spoke:The "})
	equal(t, "requests", len(r.model.requests), 1)
	h := r.history()
	equal(t, "last", h[len(h)-1], "model: The default| plan is fine.")
}

func TestATailHeldToTheEndOfItsHopIsSpoken(t *testing.T) {
	r, said := run(t, text("Use the default"))
	equal(t, "said", said, []string{"[", "Use the ", "default", "]"})
	equal(t, "requests", len(r.model.requests), 1)
}

// Cut while the leaked call is still streaming: the words before it stay the
// model's own, and none of the call is kept.
func TestABargeInAfterTheCutKeepsWhatWasHeard(t *testing.T) {
	r := newRig(join(text("Sure. ", "default_api:read_screen", "()"), text("Ok.")))
	ctx, cancel := context.WithCancel(context.Background())
	sp := &recSpeaker{ctx: ctx, on: func(e string) {
		if e == "]" {
			cancel()
		}
	}}
	if err := r.core.OnUserMessage(ctx, nil, voqalize.UserMessage{Text: "hello"}, sp); err != context.Canceled {
		t.Fatalf("err %v", err)
	}
	equal(t, "said", sp.shape, []string{"[", "Sure. ", "]"})
	equal(t, "history", r.history(), []string{"user: hello", "model: Sure. "})
}

// The model made the real call too, so nothing is stranded and no note goes.
func TestACallAfterSpeechInAUnitThatAlsoCalledIsNotAskedAgain(t *testing.T) {
	r, said := run(t, []fChunk{
		{parts: []*fPart{{text: "Sure. default_api:lookup()"}}},
		{parts: []*fPart{callPart("lookup")}},
		{finish: "STOP"},
	}, text("Pong."))
	equal(t, "said", said, []string{"[", "Sure. ", "]", "[", "Pong.", "]"})
	equal(t, "requests", len(r.model.requests), 2)
	if r.model.lastIsNote[1] {
		t.Fatal("the second request carries the note")
	}
	equal(t, "history", r.history(), []string{"user: hello", "model: Sure. |call:lookup", "user: resp:lookup", "model: Pong."})
}

const speechSample = "Sure, the Dubai trip is open; the default plan is fine, tools are ready, " +
	"and a call-back is booked for Tuesday at 4. " +
	"दुबई वाली ट्रिप खोल रही हूँ, {एक पल}। " +
	"Certainly — the <b>best</b> option is `Goa`, or [1, 2] of them."

// The latency bound, as a property: whatever the chunking, nothing past the
// opening is held longer than the longest marker head, and every character
// comes out once, in order.
func TestSpeechHoldsAtMostAMarkerHeadAndLosesNothing(t *testing.T) {
	rs := []rune(speechSample)
	for _, size := range []int{1, 2, 3, 5, 8, 13} {
		u := &unit[*fTurn]{}
		var out []string
		for i := 0; i < len(rs); i += size {
			out = append(out, u.release(string(rs[i:min(i+size, len(rs))]))...)
			if u.leaked == speech && len([]rune(u.tail)) > callguard.MaxSpokenCallHead {
				t.Fatalf("size %d: tail %q", size, u.tail)
			}
		}
		out = append(out, u.settle(false)...)
		if u.leaked != speech {
			t.Fatalf("size %d: leaked %v", size, u.leaked)
		}
		if got := strings.Join(out, ""); got != speechSample {
			t.Fatalf("size %d: %q", size, got)
		}
	}
}

// What a model streams in practice: each piece goes out whole the moment it
// arrives, in English and in Devanagari.
func TestSpeechChunkedAtWordsHoldsNothing(t *testing.T) {
	u := &unit[*fTurn]{}
	for _, word := range strings.Split(speechSample, " ") {
		piece := word + " "
		equal(t, "released", u.release(piece), []string{piece})
	}
}

func TestTheOpeningDecides(t *testing.T) {
	for _, c := range []struct {
		text    string
		verdict any // true, false or nil (undecided)
	}{
		{leakedText, true},
		{"default_api.open_itinerary(id='x')", true},
		{"print(default_api.read_screen())", true},
		{`{"name": "read_screen", "args": {}}`, true},
		{"{\n  \"name\"", true},
		{`[{"function": "x"}]`, true},
		{"<tool_call>", true},
		{"```json\n{", true},
		{"read_screen()", true},
		{"Sure, opening it.", false},
		{"Certainly.", false},
		{"Tools are ready.", false},
		{"दुबई वाली ट्रिप खुल गई।", false},
		{"{Dubai} is open", false},
		{`"Dubai" is open`, false},
		{"<b>bold", false},
		{"[1, 2]", false},
		{"Default", nil},
		{"certain", nil},
		{"{", nil},
		{`{"na`, nil},
		{"", nil},
	} {
		call, decided := callguard.LooksLikeCall(c.text)
		var got any
		if decided {
			got = call
		}
		if got != c.verdict {
			t.Errorf("LooksLikeCall(%q) = %v, want %v", c.text, got, c.verdict)
		}
	}
}
