package stage

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/voqalize/voqalize-go/internal/callguard"
)

// `voqalize stage check`: what a Stage Spec gets wrong before a call does
// (Python's stage.check).
//
// Loading a spec already refuses what can never work (a bad verb, a fifth
// cue argument, a note that prints a private field). This goes further, to
// what loads but fails in a call:
//
//   - The leaked-call guard holds a cue back. The SDK holds back a reply that
//     looks like a function call written as text. Every cue is run through
//     that same guard, at the start of a reply and in the middle of one, so
//     a change to the guard or a new verb that trips it breaks the build,
//     not a call.
//   - A cue nobody is taught. A cue move without a Say line is never written
//     by the model; a Say line that writes another verb, or a verb the spec
//     does not declare, teaches a cue that is dropped.
//   - A promise nobody can catch. A move that changes the page and has
//     neither claims nor objects cannot be heard promised and never sent.
//   - The prompt grows. The cue lines go into every request: their size is
//     counted against a budget.
//   - A slice nothing fills. A slice no event changes always reads as
//     unknown.
//
// Each finding is an error (it will fail in a call) or a warning (it
// probably will). The command exits non-zero on an error, and on a warning
// with --strict.

// PromptBudgetTokens is how many tokens the cue lines may take in every
// request, at about four characters a token.
const PromptBudgetTokens = 800

// Finding is one thing wrong with a spec.
type Finding struct {
	// Level is "error" or "warning".
	Level string
	// Where is the move, slice or event it is about, or "spec".
	Where string
	// Message says what is wrong, in Python's words.
	Message string
}

// String returns "<level>: <where>: <message>".
func (f Finding) String() string {
	return f.Level + ": " + f.Where + ": " + f.Message
}

// CheckSpec returns everything wrong with spec that loading it does not
// refuse, in Python's order and words. budgetTokens is the prompt budget:
// pass [PromptBudgetTokens] for Python's default.
func CheckSpec(spec *StageSpec, budgetTokens int) []Finding {
	verbs := map[string]bool{}
	for _, m := range spec.Moves {
		if m.Verb != "" {
			verbs[m.Verb] = true
		}
	}
	var out []Finding
	for _, move := range spec.Moves {
		if move.Verb != "" {
			out = append(out, guardCue(move)...)
			if move.Say == "" {
				out = append(out, Finding{"warning", move.ID,
					fmt.Sprintf("no say line: the model is never taught {%s: …}", move.Verb)})
			} else {
				taught := map[string]bool{}
				for _, m := range taughtCue.FindAllStringSubmatch(move.Say, -1) {
					taught[m[1]] = true
				}
				if !taught[move.Verb] {
					out = append(out, Finding{"warning", move.ID,
						fmt.Sprintf("its say line never writes {%s: …}, so the model learns no example of it", move.Verb)})
				}
				var others []string
				for v := range taught {
					if !verbs[v] {
						others = append(others, v)
					}
				}
				slices.Sort(others)
				for _, other := range others {
					out = append(out, Finding{"error", move.ID,
						fmt.Sprintf("its say line teaches {%s: …}, which no move declares: the model writes it and it is dropped", other)})
				}
			}
		} else if move.Class != MoveClassLook && len(move.Claims) == 0 && len(move.Objects) == 0 {
			out = append(out, Finding{"warning", move.ID,
				"a move that changes the page with no claims or objects: a reply promising it and never sending it goes unnoticed"})
		}
		for _, arg := range move.Args {
			if arg.Enum != nil && len(arg.Enum) == 0 {
				out = append(out, Finding{"error", move.ID, arg.Name + "'s enum allows nothing"})
			}
		}
	}
	chars := 0
	for _, line := range spec.PromptLines() {
		chars += utf8.RuneCountInString(line)
	}
	if tokens := chars / 4; tokens > budgetTokens {
		out = append(out, Finding{"warning", "spec",
			fmt.Sprintf("the cue lines take about %d tokens in every request; the budget is %d", tokens, budgetTokens)})
	}
	changed := map[string]bool{}
	for _, e := range spec.Events {
		changed[e.Slice] = true
	}
	for _, sl := range spec.Slices {
		if !changed[sl.ID] {
			out = append(out, Finding{"warning", sl.ID, "no event changes this slice: it always reads unknown"})
		}
	}
	return out
}

// taughtCue is Python's _TAUGHT, \{([a-z]{2,12})\s*[:}], with \s as Python's
// re reads it in a str pattern (Unicode whitespace, U+001C..U+001F
// included).
var taughtCue = regexp.MustCompile(`\{([a-z]{2,12})[\t\n\v\f\r\x{1c}-\x{20}\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]*[:}]`)

// The guard's functions, so a test can stand in for them (Python's test
// monkeypatches check._looks_like_call).
var (
	looksLikeCall = callguard.LooksLikeCall
	spokenCall    = callguard.SpokenCall
)

// sampleCue is the cue as a reply would write it, with words for its
// arguments (Python's _sample).
func sampleCue(move MoveSpec) string {
	if len(move.Args) == 0 {
		return "{" + move.Verb + "}"
	}
	words := make([]string, len(move.Args))
	for i, a := range move.Args {
		words[i] = "Rooms"
		if len(a.Enum) > 0 {
			words[i] = a.Enum[0]
		}
	}
	return "{" + move.Verb + ": " + strings.Join(words, " | ") + "}"
}

// guardCue runs the leaked-call guard on a cue at the start of a reply and
// in the middle of one (Python's _guard).
func guardCue(move MoveSpec) []Finding {
	cue := sampleCue(move)
	var out []Finding
	opening := []rune(cue + " Here they are.")
	for end := 1; end <= len(opening); end++ {
		if call, decided := looksLikeCall(string(opening[:end])); decided && call {
			out = append(out, Finding{"error", move.ID,
				fmt.Sprintf("a reply opening with %s is taken for a function call written as text and held back: choose another verb", checkRepr(cue))})
			break
		}
	}
	if _, decided := looksLikeCall(string(opening)); !decided {
		out = append(out, Finding{"error", move.ID,
			fmt.Sprintf("a reply opening with %s is held until more comes: its speech waits", checkRepr(cue))})
	}
	if spokenCall("Of course. " + cue + " Here they are.") {
		out = append(out, Finding{"error", move.ID,
			fmt.Sprintf("%s in the middle of a reply is taken for a function call and cut there", checkRepr(cue))})
	}
	return out
}

// checkRepr is Python's repr of a str, with Python's Unicode tables for
// what is printable.
func checkRepr(s string) string {
	q := byte('\'')
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		q = '"'
	}
	var b strings.Builder
	b.WriteByte(q)
	for _, r := range s {
		switch {
		case r == rune(q) || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r < 0x80 || callguard.IsPrintable(r):
			b.WriteRune(r)
		case r <= 0xff:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
	}
	b.WriteByte(q)
	return b.String()
}
