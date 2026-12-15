package stage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// The messages between a brain and a page running Stage (Python's
// stage.wire).
//
// They ride the same two channels every typed action and app event already
// does — ui-command down ([voqalize.Session.Dispatch]), ui-event up
// ([voqalize.AppEvents.Parse]) — so a page keeps an unmodified pipecat
// client. [StageCue] and [StageMove] are actions (their payloads are
// [voqalize.ActionPayload]'s, byte for byte Python's); [StageResult],
// [StageProgress], [StageHello] and [StageEvent] are app events, read
// strictly: an unknown key, a key in another case, or a value outside a
// field's type or its literal set is refused, as pydantic refuses it.
//
// The wire carries no acknowledgement of its own, so every move has a
// call_ref the brain mints, and every move gets exactly one StageResult back
// with it — or, when none comes in time, the brain records the outcome as
// unknown itself.
//
// Fields with a Python default are optional on the wire (json tag omitzero):
// a page may leave them out, and they then hold the default, which is Go's
// zero value except where a field says otherwise. Durations travel as
// Python's whole milliseconds (tag unit:"ms").

// StageContract is the version of these messages and of the page runtime's
// contract. A page and a brain that disagree on it say so at hello, before
// any move is sent.
const StageContract = 1

// Outcome is what happened to a move.
type Outcome string

const (
	OutcomeApplied Outcome = "applied"
	OutcomePartial Outcome = "partial"
	OutcomeRefused Outcome = "refused"
	OutcomeFailed  Outcome = "failed"
	OutcomeUndone  Outcome = "undone"
	OutcomeUnknown Outcome = "unknown"
)

// UnmarshalText accepts exactly the six outcomes, as pydantic's Literal
// does.
func (o *Outcome) UnmarshalText(text []byte) error {
	return literal(o, text, OutcomeApplied, OutcomePartial, OutcomeRefused, OutcomeFailed, OutcomeUndone, OutcomeUnknown)
}

// Fired is how a move was set off: a cue by its words (anchor; fuzzy, two
// words of three), by the clock (clock), or when the voice stopped (end); a
// tool's move at once (now) or once the voice was quiet (quiet).
type Fired string

const (
	FiredAnchor Fired = "anchor"
	FiredFuzzy  Fired = "fuzzy"
	FiredClock  Fired = "clock"
	FiredEnd    Fired = "end"
	FiredNow    Fired = "now"
	FiredQuiet  Fired = "quiet"
)

// UnmarshalText accepts exactly the six values, as pydantic's Literal does.
func (f *Fired) UnmarshalText(text []byte) error {
	return literal(f, text, FiredAnchor, FiredFuzzy, FiredClock, FiredEnd, FiredNow, FiredQuiet)
}

// Phase is where a move is, before its result: waiting its turn (queued),
// waiting for a page to load (loading), waiting for the site's own scripts
// (waiting_site), ringing its target (ringing), acting (acting), or checking
// that what it did took (confirming).
type Phase string

const (
	PhaseQueued      Phase = "queued"
	PhaseLoading     Phase = "loading"
	PhaseWaitingSite Phase = "waiting_site"
	PhaseRinging     Phase = "ringing"
	PhaseActing      Phase = "acting"
	PhaseConfirming  Phase = "confirming"
)

// UnmarshalText accepts exactly the six phases, as pydantic's Literal does.
func (p *Phase) UnmarshalText(text []byte) error {
	return literal(p, text, PhaseQueued, PhaseLoading, PhaseWaitingSite, PhaseRinging, PhaseActing, PhaseConfirming)
}

// By is who did an act: the person at the screen, or the agent through a
// move.
type By string

const (
	ByVisitor By = "visitor"
	ByAgent   By = "agent"
)

// UnmarshalText accepts exactly visitor and agent, as pydantic's Literal
// does.
func (b *By) UnmarshalText(text []byte) error {
	return literal(b, text, ByVisitor, ByAgent)
}

// literal sets *dst to text when it is one of values (pydantic's Literal),
// and otherwise fails with pydantic's message: "input should be 'a', 'b' or
// 'c'".
func literal[T ~string](dst *T, text []byte, values ...T) error {
	if i := slices.Index(values, T(text)); i >= 0 {
		*dst = values[i]
		return nil
	}
	return errors.New("input should be " + expected(values))
}

// expected lists values as pydantic's literal_error does: 'a', 'b' or 'c'.
func expected[T ~string](values []T) string {
	var b bytes.Buffer
	for i, v := range values {
		switch {
		case i == 0:
		case i == len(values)-1:
			b.WriteString(" or ")
		default:
			b.WriteString(", ")
		}
		b.WriteString(pyRepr(string(v)))
	}
	return b.String()
}

// StageCue is a move written inside the agent's reply, to make when the
// voice reaches it (action stage_cue).
//
// At is the spoken text that follows the cue, as written, up to a few dozen
// characters: the page compares it with the words it hears, after segmenting
// both the same way, in whatever language the call is in. At is empty for a
// cue at the very end of a reply, which fires when the voice stops. Before
// counts the code points of the reply said before the cue, for a page that
// has to time cues by the clock.
//
// Every field is sent; Args is never nil in a cue the Stage builds (nil
// would be sent as null).
type StageCue struct {
	CallRef string `json:"call_ref"`
	// Move is the move's id, e.g. core.show.
	Move string `json:"move"`
	// Verb is the word the model wrote, e.g. show.
	Verb string `json:"verb"`
	// Args are the cue's arguments, resolved to what the page offers.
	Args   []string `json:"args"`
	At     string   `json:"at"`
	Before int      `json:"before"`
	// Unit is which stretch of speech of this turn the cue belongs to.
	Unit int `json:"unit"`
}

// ActionName pins the action's wire name: stage_cue.
func (StageCue) ActionName() string { return "stage_cue" }

// StageMove is a move made because a tool was called (action stage_move):
// the page makes it now, or, with When "quiet", once the voice has finished
// what it is saying.
type StageMove struct {
	CallRef string `json:"call_ref"`
	Move    string `json:"move"`
	// Args are the tool's arguments, each an [ArgValue], in the order the
	// tool gave them, which is the order they are written in (as Python
	// writes its dict). Never nil in a move the Stage builds.
	Args ToolArgs `json:"args"`
	// When is "now" or "quiet". Python's default is "now"; every field is
	// sent, so set it (the Stage always does).
	When string `json:"when"`
}

// ActionName pins the action's wire name: stage_move.
func (StageMove) ActionName() string { return "stage_move" }

// Refusal is one argument the page could not use, and what it offers
// instead. It is read strictly wherever it appears (Python's extra="forbid").
type Refusal struct {
	Arg string `json:"arg"`
	Why string `json:"why"`
	// Options are what the page offers instead; optional (default empty).
	Options []string `json:"options,omitzero"`
}

// UnmarshalJSON reads a Refusal strictly, as pydantic reads Python's: the
// keys arg and why required and options optional, no other key (case
// included), strings only.
func (r *Refusal) UnmarshalJSON(data []byte) error {
	tree, err := pyjson.Parse(data)
	if err != nil {
		return err
	}
	obj, ok := tree.(pyjson.Object)
	if !ok {
		return errors.New("input should be an object")
	}
	var out Refusal
	seen := map[string]bool{}
	for _, m := range obj {
		seen[m.Key] = true
		switch m.Key {
		case "arg", "why":
			s, ok := m.Value.(string)
			if !ok {
				return fmt.Errorf("%s: input should be a valid string", pyRepr(m.Key))
			}
			if m.Key == "arg" {
				out.Arg = s
			} else {
				out.Why = s
			}
		case "options":
			items, ok := m.Value.([]any)
			if !ok {
				return fmt.Errorf("'options': input should be a valid list")
			}
			out.Options = make([]string, len(items))
			for i, item := range items {
				s, ok := item.(string)
				if !ok {
					return fmt.Errorf("'options': %d: input should be a valid string", i)
				}
				out.Options[i] = s
			}
		default:
			return fmt.Errorf("%s: extra inputs are not permitted", pyRepr(m.Key))
		}
	}
	for _, k := range []string{"arg", "why"} {
		if !seen[k] {
			return fmt.Errorf("%s: field required", pyRepr(k))
		}
	}
	*r = out
	return nil
}

// ToolArg is one argument of a tool move: its name and its [ArgValue].
type ToolArg struct {
	Name  string
	Value ArgValue
}

// ToolArgs are a tool move's arguments in the order the tool gave them
// (Python's dict, which keeps the order its keys were given in). The order
// is the wire's: a [StageMove] writes them in it, byte for byte Python's
// payload. A name given twice counts once, at its first place with its last
// value, as Python's dict(pairs) builds it.
//
// Decode a tool call's JSON arguments straight into it
// (json.Unmarshal(raw, &args)) to keep the model's order: a JSON integer is
// an int64, any other number a float64, an array of strings a []string.
type ToolArgs []ToolArg

// Get returns the value of the argument name, and true; false when there is
// none.
func (a ToolArgs) Get(name string) (ArgValue, bool) {
	for i := len(a) - 1; i >= 0; i-- {
		if a[i].Name == name {
			return a[i].Value, true
		}
	}
	return nil, false
}

// dict is a with each name once: at its first place, with its last value.
func (a ToolArgs) dict() ToolArgs {
	if a == nil {
		return ToolArgs{}
	}
	out := make(ToolArgs, 0, len(a))
	at := make(map[string]int, len(a))
	for _, x := range a {
		if i, ok := at[x.Name]; ok {
			out[i].Value = x.Value
			continue
		}
		at[x.Name] = len(out)
		out = append(out, x)
	}
	return out
}

// MarshalJSON writes the arguments as a JSON object in their order, each
// value as Python's json.dumps writes it. It fails on a value that is not an
// [ArgValue]. nil is written as null.
func (a ToolArgs) MarshalJSON() ([]byte, error) {
	if a == nil {
		return []byte("null"), nil
	}
	if err := checkArgs(a); err != nil {
		return nil, err
	}
	d := a.dict()
	obj := make(pyjson.Object, len(d))
	for i, x := range d {
		v, err := pyjson.ToTree(x.Value)
		if err != nil {
			return nil, err
		}
		obj[i] = pyjson.Member{Key: x.Name, Value: v}
	}
	return pyjson.Dump(obj)
}

// UnmarshalJSON reads a JSON object of ArgValues, keeping its order (a key
// given twice counts once, at its first place with its last value, as
// Python's json.loads keeps it). null reads as nil.
func (a *ToolArgs) UnmarshalJSON(data []byte) error {
	tree, err := pyjson.Parse(data)
	if err != nil {
		return err
	}
	if tree == nil {
		*a = nil
		return nil
	}
	obj, ok := tree.(pyjson.Object)
	if !ok {
		return errors.New("stage: tool arguments should be a JSON object")
	}
	out := make(ToolArgs, 0, len(obj))
	for _, m := range obj {
		v, err := argFromTree(m.Value)
		if err != nil {
			return fmt.Errorf("stage: argument %s: %w", pyRepr(m.Key), err)
		}
		out = append(out, ToolArg{Name: m.Key, Value: v})
	}
	*a = out
	return nil
}

func argFromTree(x any) (ArgValue, error) {
	switch x := x.(type) {
	case nil, bool, string:
		return x, nil
	case pyjson.Number:
		if x.IsInt() {
			var n int64
			if err := json.Unmarshal([]byte(x), &n); err != nil {
				return nil, fmt.Errorf("the integer %s does not fit an int64", string(x))
			}
			return n, nil
		}
		return x.Float64()
	case []any:
		out := make([]string, len(x))
		for i, item := range x {
			s, ok := item.(string)
			if !ok {
				return nil, errors.New("a list argument holds strings only")
			}
			out[i] = s
		}
		return out, nil
	}
	return nil, errors.New("an argument is a string, a number, a bool, a list of strings or null")
}

// StageResult is what happened to one move (app event stage_result): sent
// exactly once per call_ref.
type StageResult struct {
	CallRef string  `json:"call_ref"`
	Move    string  `json:"move"`
	Outcome Outcome `json:"outcome"`
	// Detail is what the page did, in words the model can repeat: "King
	// applied; 8 products". nil when the page said nothing.
	Detail  *string   `json:"detail,omitzero"`
	Refused []Refusal `json:"refused,omitzero"`
	// Moved: the move went on to another page, which finishes it and
	// reports again.
	Moved bool `json:"moved,omitzero"`
	// Took is how long the move itself took on the page that finished it
	// (the wire's ms).
	Took time.Duration `json:"ms,omitzero" unit:"ms"`
	// Fired is how the move was set off; nil from a page that does not say.
	Fired *Fired `json:"fired,omitzero"`
	// ResultAfter is the time from the page receiving the move to this
	// result (received_ms); nil when the page does not say.
	ResultAfter *time.Duration `json:"received_ms,omitzero" unit:"ms"`
	// QueuedAfter is the time from receipt to the move being set off (a cue:
	// its words heard; a quiet move: the voice quiet) and queued to run
	// (queued_ms).
	QueuedAfter *time.Duration `json:"queued_ms,omitzero" unit:"ms"`
	// FiredAfter is the time from receipt to the move starting to act
	// (fired_ms).
	FiredAfter *time.Duration `json:"fired_ms,omitzero" unit:"ms"`
	// RingedAfter is the time from receipt to its first ring (ringed_ms);
	// nil when it rang nothing.
	RingedAfter *time.Duration `json:"ringed_ms,omitzero" unit:"ms"`
	// Lag is a cue's start minus when its words were heard: how far the
	// screen ran behind the voice (lag_ms).
	Lag *time.Duration `json:"lag_ms,omitzero" unit:"ms"`
	// Late is set by the brain's director, never the page: this result came
	// after the move had already been reported unknown, and corrects it.
	Late bool `json:"late,omitzero"`
}

// EventName pins the event's wire name: stage_result.
func (StageResult) EventName() string { return "stage_result" }

// StageProgress is where a move is, before its result (app event
// stage_progress): never final, sent as its phase changes. Each one tells
// the brain the move is alive, so a move that is slow is not taken for one
// that failed.
type StageProgress struct {
	CallRef string `json:"call_ref"`
	Move    string `json:"move"`
	Phase   Phase  `json:"phase"`
	// Elapsed is the time since the page received the move (the wire's ms).
	Elapsed time.Duration `json:"ms,omitzero" unit:"ms"`
}

// EventName pins the event's wire name: stage_progress.
func (StageProgress) EventName() string { return "stage_progress" }

// StageHello is a page running Stage, saying what it is — on connect and on
// every load (app event stage_hello).
type StageHello struct {
	Runtime string `json:"runtime"`
	// Contract is the page's StageContract. A contract beyond int64 refuses
	// the whole hello (Python reads any int and then finds it differs from
	// its own): a Go limit, no page sends one.
	Contract int `json:"contract"`
	// URL is the page's origin and path. @voqalize/stage never sends its
	// query or fragment, where a page keeps tokens, order ids and emails; a
	// page that wants the agent told more sends its own hello.
	URL string `json:"url,omitzero"`
	// Title is empty unless the page sends it itself: a title is often the
	// person's own data ("Order #1234 — Jane"), so @voqalize/stage leaves it
	// out.
	Title string `json:"title,omitzero"`
}

// EventName pins the event's wire name: stage_hello.
func (StageHello) EventName() string { return "stage_hello" }

// StageEvent is a named act that changed one slice of the page's state
// (cart.changed, listing.filtered), as the app's Stage Spec declares it (app
// event stage_event). Only the fields the slice declares, and none it marks
// private, are sent; the brain folds them into its [Mirror] and tells the
// model one short line, never the values.
type StageEvent struct {
	// Name is the event's id in the spec.
	Name string `json:"name"`
	// By is who did it. Python's default is "visitor"; "" reads as it.
	By By `json:"by,omitzero"`
	// Data is the slice's new value (set), the fields that changed (merge),
	// or nothing (clear): each value as its JSON text, so a number keeps
	// Python's int/float distinction (2 is an integer, 2.0 is not).
	Data map[string]wire.JSON `json:"data,omitzero"`
	// CallRef is the move that caused it, when the agent did; nil otherwise.
	CallRef *string `json:"call_ref,omitzero"`
}

// EventName pins the event's wire name: stage_event.
func (StageEvent) EventName() string { return "stage_event" }

// StageEvents reads a page's results and hello: what a brain written before
// progress parses. Parse returns a StageResult or a StageHello value.
var StageEvents = mustAppEvents(StageResult{}, StageHello{})

// StagePageEvents reads everything a page running Stage sends: results,
// hello, progress and state events. Parse returns a StageResult,
// StageHello, StageProgress or StageEvent value.
var StagePageEvents = mustAppEvents(StageResult{}, StageHello{}, StageProgress{}, StageEvent{})

func mustAppEvents(events ...voqalize.AppEvent) *voqalize.AppEvents {
	set, err := voqalize.NewAppEvents(events...)
	if err != nil {
		panic(err)
	}
	return set
}
