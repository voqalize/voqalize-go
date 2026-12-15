package stage

import (
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// Ported from Python's tests/unit/stage/test_cues.py, test for test.

var testVerbs = []string{"page", "show", "faq", "pick"}

var quiet = slog.New(slog.DiscardHandler)

func runCues(auto AutoCues, chunks ...string) (string, []RawCue) {
	p := NewCueParser(testVerbs, CueParserOptions{Auto: auto, Logger: quiet})
	var spoken strings.Builder
	var cues []RawCue
	for _, c := range chunks {
		text, got := p.Feed(c)
		spoken.WriteString(text)
		cues = append(cues, got...)
	}
	text, got := p.Flush()
	spoken.WriteString(text)
	return spoken.String(), append(cues, got...)
}

type vaab struct {
	Verb   string
	Args   []string
	At     string
	Before int
}

func vaabs(cues []RawCue) []vaab {
	out := []vaab{}
	for _, c := range cues {
		out = append(out, vaab{c.Verb, c.Args, c.At, c.Before})
	}
	return out
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
}

func runeIndex(s, sub string) int {
	return len([]rune(s[:strings.Index(s, sub)]))
}

// ─── grammar ───

func TestCuesLeaveTheSpeechAndAnchorToTheWordsAfterThem(t *testing.T) {
	spoken, cues := runCues(nil, "{page: /}{show: How Potion works} It takes three steps. "+
		"{show: Train video AI} First, you train the AI on you.")
	eq(t, spoken, " It takes three steps. First, you train the AI on you.")
	eq(t, vaabs(cues), []vaab{
		{"page", []string{"/"}, "It takes three steps. First, you train the AI on", 0},
		{"show", []string{"How Potion works"}, "It takes three steps. First, you train the AI on", 0},
		{"show", []string{"Train video AI"}, "First, you train the AI on", 23},
	})
	if !strings.HasPrefix(string([]rune(spoken)[23:]), "First") {
		t.Error("before does not count the spoken text")
	}
}

func TestSeveralArgsSplitOnPipesAndTrimmed(t *testing.T) {
	spoken, cues := runCues(nil, "{pick: Size |  Large|Blue } Done, it's large and blue.")
	eq(t, spoken, " Done, it's large and blue.")
	eq(t, len(cues), 1)
	eq(t, cues[0].Args, []string{"Size", "Large", "Blue"})
}

func TestACueWithoutArgs(t *testing.T) {
	spoken, cues := runCues(nil, "Here. {faq} We go.")
	eq(t, spoken, "Here. We go.")
	eq(t, len(cues), 1)
	eq(t, [3]any{cues[0].Verb, cues[0].Args, cues[0].At}, [3]any{"faq", []string{}, "We go."})
}

func TestTooManyOrEmptyOrLongArgsAreNotCuesAndNotSpoken(t *testing.T) {
	long := strings.Repeat("x", 81)
	spoken, cues := runCues(nil, "A {pick: a|b|c|d|e} B {pick: a||b} C {show: "+long+"} D.")
	eq(t, spoken, "A B C D.")
	eq(t, len(cues), 0)
}

func TestUnknownVerbsAndOtherBracesAreDroppedNeverSpoken(t *testing.T) {
	spoken, cues := runCues(nil, `Hello {mood: happy} there {"name": "x"} friend.`)
	eq(t, spoken, "Hello there friend.")
	eq(t, len(cues), 0)
}

func TestAStrayBracePastMaxCueIsSpoken(t *testing.T) {
	long := strings.Repeat("word ", MaxCue/4)
	spoken, cues := runCues(nil, "Open { "+long, "and on.")
	if strings.Contains(spoken, "{") || !strings.HasPrefix(spoken, "Open ") || len(cues) != 0 || !strings.HasSuffix(spoken, "and on.") {
		t.Errorf("spoken %q cues %v", spoken, cues)
	}
}

func TestAnUnclosedBraceAtTheEndOfTheUnitIsSpoken(t *testing.T) {
	spoken, cues := runCues(nil, "Ends with {sho")
	eq(t, spoken, "Ends with sho")
	eq(t, len(cues), 0)
}

func TestCueFreeTextIsByteIdentical(t *testing.T) {
	chunks := []string{"Hola, ", "¿cómo estás?  Bien.\n", "Sí. $39.99 total…"}
	spoken, cues := runCues(nil, chunks...)
	eq(t, spoken, strings.Join(chunks, ""))
	eq(t, len(cues), 0)
}

func TestSeveralCuesBeforeOneSentenceShareItsAnchorInOrder(t *testing.T) {
	_, cues := runCues(nil, "{show: A}{faq: B} {show: C} One two three four.")
	var got [][3]any
	for _, c := range cues {
		got = append(got, [3]any{c.Args[0], c.At, c.Before})
	}
	eq(t, got, [][3]any{{"A", "One two three", 0}, {"B", "One two three", 0}, {"C", "One two three", 1}})
}

func TestTheVerbIsMatchedCaseInsensitively(t *testing.T) {
	_, cues := runCues(nil, "{Show: Rooms} Here they are now.")
	eq(t, len(cues), 1)
	eq(t, cues[0].Verb, "show")
}

// ─── anchors ───

func TestACueAtTheEndFiresWhenTheVoiceStops(t *testing.T) {
	spoken, cues := runCues(nil, "Here is the FAQ. {faq: Can I cancel anytime?}")
	eq(t, spoken, "Here is the FAQ. ")
	eq(t, len(cues), 1)
	eq(t, [3]any{cues[0].Verb, cues[0].At, cues[0].Before}, [3]any{"faq", "", 17})
}

func TestAtIsCutTo48CharsOnASpace(t *testing.T) {
	_, cues := runCues(nil, "{show: Rooms} Every one of our rooms looks out across the bay to the mountains.")
	eq(t, cues[0].At, "Every one of our rooms looks out across the bay")
}

func TestAtCollapsesWhitespace(t *testing.T) {
	_, cues := runCues(nil, "{show: Rooms}  Every\n room   here.")
	eq(t, cues[0].At, "Every room here.")
}

func TestSpanishKeepsItsAccentsRaw(t *testing.T) {
	spoken, cues := runCues(nil, "{show: Exámenes de Resonancia} Así se agenda tu exámen.")
	eq(t, spoken, " Así se agenda tu exámen.")
	eq(t, len(cues), 1)
	eq(t, [2]any{cues[0].Args, cues[0].At}, [2]any{[]string{"Exámenes de Resonancia"}, "Así se agenda tu"})
}

func seeing(seen *[]string) AutoCues {
	return func(sentence string, _ int, _ []PlacedCue) []AutoCue {
		*seen = append(*seen, sentence)
		return nil
	}
}

func TestHindiWithDandaSentenceEnds(t *testing.T) {
	var seen []string
	spoken, cues := runCues(seeing(&seen), "{show: कमरे} यह हमारा सबसे अच्छा कमरा है। {show: कीमत} कीमत यहाँ है।")
	eq(t, spoken, " यह हमारा सबसे अच्छा कमरा है। कीमत यहाँ है।")
	eq(t, seen, []string{"यह हमारा सबसे अच्छा कमरा है।", "कीमत यहाँ है।"})
	var got [][3]any
	for _, c := range cues {
		got = append(got, [3]any{c.Args[0], c.At, c.Before})
	}
	eq(t, got, [][3]any{
		{"कमरे", "यह हमारा सबसे अच्छा कमरा है। कीमत यहाँ", 0},
		{"कीमत", "कीमत यहाँ है।", runeIndex(spoken, "कीमत")},
	})
}

func TestJapaneseWithoutSpaces(t *testing.T) {
	var seen []string
	p := NewCueParser(testVerbs, CueParserOptions{Auto: seeing(&seen), Logger: quiet})
	text, got := p.Feed("{show: 客室}ここが一番人気のお部屋です。")
	// Twelve characters of a spaceless script release it without a space.
	eq(t, text, "ここが一番人気のお部屋です。")
	eq(t, vaabs(got), []vaab{{"show", []string{"客室"}, "ここが一番人気のお部屋です。", 0}})
	_, got = p.Feed("{show: 料金}料金はこちら。")
	eq(t, len(got), 0) // Only six characters follow it so far.
	_, got = p.Flush()
	eq(t, len(got), 1)
	eq(t, [2]any{got[0].At, got[0].Before}, [2]any{"料金はこちら。", 14})
	// A full-width stop ends a sentence with no space after it.
	eq(t, seen, []string{"ここが一番人気のお部屋です。", "料金はこちら。"})
}

// ─── streaming ───

func TestACueSplitAcrossChunksStillParses(t *testing.T) {
	spoken, cues := runCues(nil, "Plans start low. {sh", "ow: Pricing pl", "ans} Thirty-nine dol", "lars a month.")
	eq(t, spoken, "Plans start low. Thirty-nine dollars a month.")
	// Released once three whole tokens follow it; the fourth may still grow.
	eq(t, vaabs(cues), []vaab{{"show", []string{"Pricing plans"}, "Thirty-nine dollars a", 17}})
}

func TestACueWaitsForThreeWholeTokens(t *testing.T) {
	p := NewCueParser(testVerbs, CueParserOptions{})
	text, got := p.Feed("{show: Rooms} One two thr")
	eq(t, text, " One two thr")
	eq(t, len(got), 0)
	text, got = p.Feed("ee")
	eq(t, text, "ee")
	eq(t, len(got), 0)
	text, got = p.Feed(" four")
	eq(t, text, " four")
	eq(t, len(got), 1)
	eq(t, got[0].At, "One two three")
}

func TestTheSpaceAfterARemovedCueIsNotSaidTwiceAcrossChunks(t *testing.T) {
	spoken, _ := runCues(nil, "Look here. ", "{show: Rooms}", " The rooms.")
	eq(t, spoken, "Look here. The rooms.")
}

func TestUnitIsCarried(t *testing.T) {
	p := NewCueParser(testVerbs, CueParserOptions{Unit: 2})
	p.Feed("{show: Rooms} Here.")
	_, got := p.Flush()
	eq(t, len(got), 1)
	eq(t, got[0].Unit, 2)
}

// ─── backstop ───

func TestEachSentenceIsOfferedForTheMovesItDidNotBring(t *testing.T) {
	type call struct {
		Sentence string
		Index    int
		Placed   []PlacedCue
	}
	var seen []call
	auto := func(sentence string, index int, placed []PlacedCue) []AutoCue {
		seen = append(seen, call{sentence, index, placed})
		if strings.Contains(sentence, "dormant") {
			return []AutoCue{{Verb: "show", Args: []string{"Re-engage dormant leads"}}}
		}
		return nil
	}
	spoken, cues := runCues(auto, "{page: /sales} Hi. Reps wake up dor", "mant leads, too. Want pricing?")
	eq(t, seen, []call{
		{"Hi.", 0, []PlacedCue{{"page", []string{"/sales"}}}},
		{"Reps wake up dormant leads, too.", 1, []PlacedCue{}},
		{"Want pricing?", 2, []PlacedCue{}},
	})
	var got [][5]any
	for _, c := range cues {
		got = append(got, [5]any{c.Verb, c.Args, c.At, c.Before, c.Auto})
	}
	eq(t, got, [][5]any{
		{"page", []string{"/sales"}, "Hi. Reps wake up", 0, false},
		{"show", []string{"Re-engage dormant leads"}, "Reps wake up dormant leads, too. Want", 5, true},
	})
	if !strings.HasPrefix(string([]rune(spoken)[5:]), "Reps") {
		t.Error("before")
	}
}

func TestBackstopCuesWithUnknownVerbsAreDropped(t *testing.T) {
	auto := func(string, int, []PlacedCue) []AutoCue {
		return []AutoCue{{Verb: "wave", Args: []string{}}, {Verb: "show", Args: []string{"Rooms"}}}
	}
	_, cues := runCues(auto, "Our rooms are lovely.")
	eq(t, len(cues), 1)
	eq(t, [3]any{cues[0].Verb, cues[0].Args, cues[0].At}, [3]any{"show", []string{"Rooms"}, "Our rooms are lovely."})
}

func TestABackstopCueKeepsTheOrderOfTheModelCues(t *testing.T) {
	auto := func(sentence string, _ int, _ []PlacedCue) []AutoCue {
		return []AutoCue{{Verb: "show", Args: []string{string([]rune(sentence)[:3])}}}
	}
	// The model's cue sits mid-sentence and is placed first; the backstop's
	// belongs at the sentence's start, so it fires first.
	_, cues := runCues(auto, "Our rooms {faq: Q} are lovely to see now.")
	var got [][3]any
	for _, c := range cues {
		got = append(got, [3]any{c.Verb, c.Auto, c.Before})
	}
	eq(t, got, [][3]any{{"show", true, 0}, {"faq", false, 10}})
}

// ─── Go-only: the seam's rules ───

func TestCheckResolvesAndDrops(t *testing.T) {
	var checked []RawCue
	check := func(raw RawCue) (RawCue, bool) {
		checked = append(checked, raw)
		if raw.Args[0] == "Gone" {
			return RawCue{}, false
		}
		if raw.Verb == "faq" {
			return raw, true // Resolved nil: the args are taken as they are.
		}
		raw.Resolved = []string{}
		return raw, true
	}
	auto := func(string, int, []PlacedCue) []AutoCue { return nil }
	p := NewCueParser(testVerbs, CueParserOptions{Auto: auto, Check: check, Logger: quiet})
	_, got := p.Feed("{show: Gone} {show: Here} {faq: Q} One two three four. ")
	_, rest := p.Flush()
	got = append(got, rest...)
	eq(t, len(checked), 3)
	eq(t, checked[0].Sentence, "One two three four.")
	eq(t, len(got), 2)
	if got[0].Resolved == nil || len(got[0].Resolved) != 0 {
		t.Errorf("resolved to no arguments must stay non-nil: %#v", got[0].Resolved)
	}
	eq(t, got[1].Resolved, []string{"Q"})
}

func TestOnUnknownAndWordStartClamp(t *testing.T) {
	var unknown []RawCue
	p := NewCueParser(testVerbs, CueParserOptions{OnUnknown: func(r RawCue) { unknown = append(unknown, r) }, Unit: 1, Logger: quiet})
	p.Feed("Hi {wave: x} there.")
	eq(t, unknown, []RawCue{{Verb: "wave", Args: []string{"x"}, Before: 3, Unit: 1}})
	text := []rune("one two")
	for _, c := range [][2]int{{-5, 0}, {0, 0}, {2, 0}, {5, 4}, {99, 4}} {
		eq(t, wordStart(text, c[0]), c[1])
	}
}

func TestSentences(t *testing.T) {
	eq(t, Sentences("It costs $39.99. Done!\nNext… ok 料金。はい"), []string{"It costs $39.99.", "Done!", "Next…", "ok 料金。", "はい"})
	eq(t, Sentences(" \n "), []string{})
	if !slices.Equal(Sentences("a.\x1cb"), []string{"a.", "b"}) {
		t.Error("Python's whitespace after a stop ends a sentence")
	}
}

// A code point split between two chunks is held back until the next one
// completes it: streaming a text a byte at a time says and cues what
// streaming it whole does. A byte no later byte can complete, or an
// incomplete one at the end, reads as U+FFFD.
func TestFeedHoldsBackASplitCodePoint(t *testing.T) {
	run := func(chunks []string) (string, []RawCue) {
		p := NewCueParser([]string{"show"}, CueParserOptions{})
		var said strings.Builder
		var cues []RawCue
		for _, c := range chunks {
			s, r := p.Feed(c)
			said.WriteString(s)
			cues = append(cues, r...)
		}
		s, r := p.Flush()
		said.WriteString(s)
		return said.String(), append(cues, r...)
	}
	for _, text := range []string{
		"{show: कमरे} यह कमरा है। ok", "Mira 😀 {show: Sábana} aquí. Fin", "é", "a\xffb", "x\xe0\xa4",
	} {
		wantSaid, wantCues := run([]string{text})
		var bytes []string
		for i := range len(text) {
			bytes = append(bytes, text[i:i+1])
		}
		said, cues := run(bytes)
		if said != wantSaid || !reflect.DeepEqual(cues, wantCues) {
			t.Errorf("%q byte by byte: %q %v, whole: %q %v", text, said, cues, wantSaid, wantCues)
		}
		if !utf8.ValidString(said) {
			t.Errorf("%q: said %q is not UTF-8", text, said)
		}
	}
}
