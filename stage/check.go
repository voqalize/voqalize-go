package stage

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
	panic("voqalize: not implemented")
}

// CheckSpec returns everything wrong with spec that loading it does not
// refuse, in Python's order and words. budgetTokens is the prompt budget:
// pass [PromptBudgetTokens] for Python's default.
func CheckSpec(spec *StageSpec, budgetTokens int) []Finding {
	panic("voqalize: not implemented")
}
