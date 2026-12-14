package stage

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Python's tests/unit/stage/test_check.py. The CLI test
// (test_the_cli_fails_on_an_error_and_on_a_warning_when_strict) is
// cmd/voqalize's TestStageCheckExitCodes.

// goodSpec is test_check.py's GOOD.
func goodSpec() map[string]any {
	return map[string]any{
		"stage": 1,
		"id":    "shop",
		"moves": []any{
			map[string]any{"id": "core.show", "verb": "show", "class": "look",
				"args": []any{map[string]any{"name": "target"}}, "say": "{show: Heading} rings it."},
			map[string]any{"id": "listing.sort", "verb": "sort", "class": "reversible",
				"args": []any{map[string]any{"name": "order", "enum": []any{"price_asc"}}}, "say": "{sort: price_asc} sorts it."},
			map[string]any{"id": "cart.add", "class": "confirmed", "args": []any{map[string]any{"name": "path"}}, "objects": []any{"cart"}},
		},
		"slices": []any{map[string]any{"id": "cart", "fields": []any{map[string]any{"name": "count", "type": "integer"}}}},
		"events": []any{map[string]any{"id": "cart.changed", "slice": "cart"}},
	}
}

func withMoves(moves ...any) map[string]any {
	spec := goodSpec()
	spec["moves"] = moves
	return spec
}

func goodMove(i int) map[string]any {
	m := map[string]any{}
	for k, v := range goodSpec()["moves"].([]any)[i].(map[string]any) {
		m[k] = v
	}
	return m
}

func messages(t *testing.T, doc map[string]any, budget int) []string {
	t.Helper()
	text, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	needsSP(t, func() {
		spec, err := LoadSpec(text)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range CheckSpec(spec, budget) {
			out = append(out, f.String())
		}
	})
	return out
}

func TestAGoodSpecHasNothingToSay(t *testing.T) {
	if got := messages(t, goodSpec(), PromptBudgetTokens); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

// test_the_real_guard_runs_on_every_cue: a guard that took a cue for a call
// would hold the reply back; the check asks the SDK's own guard.
func TestTheRealGuardRunsOnEveryCue(t *testing.T) {
	if !strings.Contains(sampleCue(MoveSpec{Verb: "sort", Args: []ArgSpec{{Name: "o", Enum: []string{"price_asc"}}}}), "{sort: price_asc}") {
		t.Fatal("sampleCue")
	}
	defer func(f func(string) (bool, bool)) { looksLikeCall = f }(looksLikeCall)
	// Python: lambda text: "{sort" in text or None.
	looksLikeCall = func(text string) (bool, bool) {
		if strings.Contains(text, "{sort") {
			return true, true
		}
		return false, false
	}
	found := messages(t, goodSpec(), PromptBudgetTokens)
	if !slices.ContainsFunc(found, func(m string) bool {
		return strings.Contains(m, "error: listing.sort: a reply opening with '{sort: price_asc}'")
	}) {
		t.Errorf("no sort finding: %q", found)
	}
	if !slices.ContainsFunc(found, func(m string) bool {
		return strings.Contains(m, "core.show") && strings.Contains(m, "held until more comes")
	}) {
		t.Errorf("no held finding: %q", found)
	}
}

func TestACueNobodyIsTaughtOrTaughtWrong(t *testing.T) {
	show := goodMove(0)
	show["say"] = ""
	untaught := messages(t, withMoves(show), PromptBudgetTokens)
	if want := []string{"warning: core.show: no say line: the model is never taught {show: …}"}; !slices.Equal(untaught, want) {
		t.Errorf("untaught %q", untaught)
	}
	show["say"] = "{ring: Heading} rings it."
	elsewhere := messages(t, withMoves(show), PromptBudgetTokens)
	if len(elsewhere) < 2 ||
		!strings.Contains(elsewhere[0], "warning: core.show: its say line never writes {show: …}") ||
		!strings.Contains(elsewhere[1], "error: core.show: its say line teaches {ring: …}, which no move declares") {
		t.Errorf("elsewhere %q", elsewhere)
	}
}

func TestAChangeWithNothingToCatchItsPromise(t *testing.T) {
	bare := map[string]any{"id": "cart.add", "class": "confirmed"}
	want := []string{"warning: cart.add: a move that changes the page with no claims or objects: a reply " +
		"promising it and never sending it goes unnoticed"}
	if got := messages(t, withMoves(bare), PromptBudgetTokens); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if got := messages(t, withMoves(map[string]any{"id": "tab.focus", "class": "look"}), PromptBudgetTokens); len(got) != 0 {
		t.Errorf("look: %q", got)
	}
}

func TestThePromptBudgetAndAnUnfilledSlice(t *testing.T) {
	long := goodMove(0)
	long["say"] = "{show: Heading} " + strings.Repeat("x", 4000)
	spec := withMoves(long)
	spec["events"] = []any{}
	found := messages(t, spec, 500)
	for _, want := range []string{
		"warning: spec: the cue lines take about 1004 tokens in every request; the budget is 500",
		"warning: cart: no event changes this slice: it always reads unknown",
	} {
		if !slices.Contains(found, want) {
			t.Errorf("no %q in %q", want, found)
		}
	}
}

func TestFindingString(t *testing.T) {
	if got := (Finding{"error", "spec", "x"}).String(); got != "error: spec: x" {
		t.Error(got)
	}
}

// TestCheckRepr pins checkRepr against Python's repr of the same strings.
func TestCheckRepr(t *testing.T) {
	for in, want := range map[string]string{
		`{a: b}`:                 `'{a: b}'`,
		`it's`:                   `"it's"`,
		`it's "q"`:               `'it\'s "q"'`,
		"a\\b\t\n\r\x1b":         `'a\\b\t\n\r\x1b'`,
		"\x7f\u0085\u00a0\u00e9": `'\x7f\x85\xa0` + "\u00e9" + `'`,
		"\u200b\u0378\U0001F600": `'\u200b\u0378` + "\U0001F600" + `'`,
		"\U000E0001":             `'\U000e0001'`,
		"\u2028 \u3000":          `'\u2028 \u3000'`,
	} {
		if got := checkRepr(in); got != want {
			t.Errorf("checkRepr(%q) = %s, want %s", in, got, want)
		}
	}
}
