package voice

// ─── What a provider layer hands the core ────────────────────────────────────

// PartKind is what one [ModelPart] is, the only thing the core reads of it
// (Python's Literal['text', 'thought', 'call', 'other']).
type PartKind string

// The kinds of a model part.
const (
	// KindText is words for the user; ModelPart.Text holds them.
	KindText PartKind = "text"
	// KindThought is reasoning, never spoken, kept in the context.
	KindThought PartKind = "thought"
	// KindCall is a function call; ModelPart.Call is what the layer's
	// Provider.Run takes.
	KindCall PartKind = "call"
	// KindOther is anything else the provider sent, kept in the context.
	KindOther PartKind = "other"
)

// ModelPart is one piece of a model's response, as the layer read it off the
// stream.
//
// Raw is the provider's own object and is what goes into the context,
// verbatim, so whatever the provider needs handed back (a thought signature,
// an encrypted reasoning item) survives. Kind is the only thing the core
// reads (see [PartKind]).
type ModelPart struct {
	Kind PartKind
	Raw  any
	// Text is the words of a KindText part; "" otherwise.
	Text string
	// Call is the function call of a KindCall part, as the layer's
	// Provider.CallName and Provider.Run take it; nil otherwise.
	Call any
}

// ModelUsage is what one model request cost, as its API reported it. nil is
// "not reported", never zero. Input includes CachedInput; Output is text and
// tool calls, with Reasoning counted apart.
type ModelUsage struct {
	Input       *int64
	CachedInput *int64
	CacheWrite  *int64
	Output      *int64
	Reasoning   *int64
}

// Counts returns the reported counts under their wire names (input_tokens,
// cached_input_tokens, cache_write_tokens, output_tokens, reasoning_tokens),
// leaving out the rest.
func (u ModelUsage) Counts() map[string]int64 {
	panic("voqalize: not implemented")
}

// Add returns u + o (Python's __add__): each count the sum of the two, nil
// only when both are nil (a nil beside a number counts as 0).
func (u ModelUsage) Add(o ModelUsage) ModelUsage {
	panic("voqalize: not implemented")
}

// ModelChunk is one step of a model's stream: the parts it carried, whether
// the response ended here (Finished), whether it ended because its output did
// not parse (Malformed), and the request's usage if it arrived on this step.
// Usage is the request's running total, so a later chunk's replaces an
// earlier one's.
type ModelChunk struct {
	Parts     []ModelPart
	Finished  bool
	Malformed bool
	Usage     *ModelUsage
}

// ─── Which tools a request may call ──────────────────────────────────────────

// ChoiceMode is how a [ToolChoice] limits the tools (Python's
// Literal['auto', 'none', 'only']). The zero value reads as ChoiceAuto.
type ChoiceMode string

// The modes of a tool choice.
const (
	// ChoiceAuto lets the model choose.
	ChoiceAuto ChoiceMode = "auto"
	// ChoiceNone takes every tool away, so the model has to speak.
	ChoiceNone ChoiceMode = "none"
	// ChoiceOnly makes it call ToolChoice.Name, and no other tool.
	ChoiceOnly ChoiceMode = "only"
)

// ToolChoice is which tools one [VoiceCore.RespondWith] may call.
//
// [ToolChoiceAuto] (the default, and the zero value) lets the model choose;
// [ToolChoiceNone] takes every tool away, so the model has to speak;
// [ToolChoiceOnly](name) makes it call that one tool. The tools stay declared
// either way, so the calls already in the context still read. A ToolChoice is
// a comparable value.
type ToolChoice struct {
	Mode ChoiceMode
	// Name is the one tool a ChoiceOnly choice must call; "" otherwise
	// (Python's None).
	Name string
}

// ToolChoiceAuto lets the model choose (Python's ToolChoice.AUTO).
var ToolChoiceAuto = ToolChoice{Mode: ChoiceAuto}

// ToolChoiceNone takes every tool away, so the model has to speak (Python's
// ToolChoice.NONE).
var ToolChoiceNone = ToolChoice{Mode: ChoiceNone}

// ToolChoiceOnly returns the choice under which the model must call name, and
// no other tool (Python's ToolChoice.only).
func ToolChoiceOnly(name string) ToolChoice {
	return ToolChoice{Mode: ChoiceOnly, Name: name}
}
