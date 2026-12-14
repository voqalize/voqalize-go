package stage

import (
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// The Stage Spec: an app's moves, written down once, as data (Python's
// stage.spec).
//
// A spec is one JSON document. The brain and the page both read it, so a
// move's id, class and arguments have one author instead of a Go copy and a
// TypeScript copy that drift:
//
//	{
//	  "stage": 1,
//	  "id": "explora",
//	  "languages": ["en", "es"],
//	  "moves": [
//	    {"id": "core.show", "verb": "show", "class": "look",
//	     "args": [{"name": "target"}],
//	     "say": "{show: Heading} scrolls to a heading."},
//	    {"id": "explora.check_availability", "class": "reversible",
//	     "args": [{"name": "hotel_code"}, {"name": "nights", "type": "integer", "optional": true}]}
//	  ]
//	}
//
// [StageSpec] is the one definition of that document: [LoadSpec] validates
// it, strictly (an unknown key, a key in another case or a value of the wrong
// type is refused, as pydantic's extra="forbid" model refuses it), and
// stage.schema.json is generated from it ([SpecSchema]), never written by
// hand. [StageSpec.MoveSet] turns a spec into the [Move] set the director
// runs. Every rule a Move keeps is kept here too, because a spec builds its
// moves through it: a bad verb fails when the spec is loaded, not in the
// middle of a call.
//
// The spec types carry json tags with the document's key names for
// reference; encoding/json does not read or write a spec as Python does
// (defaults, durations, strictness). Use [LoadSpec] and
// [StageSpec.Canonical].

// SpecVersion is the spec format this SDK reads and writes.
const SpecVersion = 1

// Window is the most entries of a list a read gives by default; the rest are
// counted.
const Window = 20

// ReactGap is the least time between two things the agent says of its own
// accord about what the visitor did: a live conversation, not a commentary.
const ReactGap = 30 * time.Second

// ReactQuiet is how long the visitor is quiet before the agent speaks up
// about what they did.
const ReactQuiet = 1500 * time.Millisecond

// Scalar is the type of a plain value: an array's items, or a scalar
// argument or field.
type Scalar string

const (
	// ScalarString is a string.
	ScalarString Scalar = "string"
	// ScalarInteger is an integer.
	ScalarInteger Scalar = "integer"
	// ScalarNumber is a number.
	ScalarNumber Scalar = "number"
	// ScalarBoolean is true or false.
	ScalarBoolean Scalar = "boolean"
)

// Value is one plain value of a spec (an argument's default): nil (Python's
// None), string, bool, int64 (a JSON integer) or float64 (a JSON number with
// a fraction or an exponent). The integer/float distinction is Python's and
// is kept: 2 and 2.0 hash and generate differently.
type Value = any

// ItemSpec is what an array argument or field holds.
type ItemSpec struct {
	// Type is the items' type. Default ScalarString ("" reads as it).
	Type Scalar `json:"type"`
	// Enum is the only values it takes, when the set is fixed (a sort order,
	// a tab); nil when it is not (Python's None; a non-nil empty slice is an
	// enum that allows nothing).
	Enum []string `json:"enum"`
}

// ArgSpec is one argument of a move, in the order a cue gives them.
type ArgSpec struct {
	// Name matches ^[a-z][a-z0-9_]*$.
	Name string `json:"name"`
	// Type is "string", "integer", "number", "boolean" or "array". Default
	// "string" ("" reads as it).
	Type string `json:"type"`
	// Items is what an array holds; strings when it is not said (nil). Only
	// an array has items.
	Items *ItemSpec `json:"items"`
	// Enum is the only values it takes, when the set is fixed; nil when it is
	// not (a non-nil empty slice allows nothing). Only a string takes one.
	Enum []string `json:"enum"`
	// Optional: it may be left out, or null.
	Optional bool `json:"optional"`
	// Default is what it is when left out; nil for none. An argument with a
	// default is never null, and is not also Optional.
	Default Value `json:"default"`
	// Doc documents it.
	Doc string `json:"doc"`
}

// Required reports whether every message carries it with a value: not
// Optional and no Default.
func (a ArgSpec) Required() bool {
	panic("voqalize: not implemented")
}

// MoveSpec is one move: what a [Move] holds, plus its arguments' types and a
// line of documentation for each generated copy.
type MoveSpec struct {
	// ID matches ^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$.
	ID string `json:"id"`
	// Verb is the word a cue writes; "" for a move only a tool makes
	// (Python's None).
	Verb string `json:"verb"`
	// Class is the move's class (the document's "class" key).
	Class MoveClass `json:"class"`
	// Args are its arguments, in cue order. A cue's are words: no array, at
	// most MaxArgs.
	Args []ArgSpec `json:"args"`
	// Say is the line the prompt teaches a cue with.
	Say string `json:"say"`
	// Claims are as [Move.Claims].
	Claims []string `json:"claims"`
	// Objects are as [Move.Objects].
	Objects []string `json:"objects"`
	// Doc is what the move does, for whoever writes its performer.
	Doc string `json:"doc"`
	// Notes are why it is as it is (the calls that taught it), kept beside
	// it.
	Notes []string `json:"notes"`
}

// Move returns this move as the director runs it.
func (m MoveSpec) Move() Move {
	panic("voqalize: not implemented")
}

// FieldSpec is one field of a slice. A field the brain must never see is
// Private: the page strips it before anything is sent, and the brain's
// [Mirror] drops it too.
type FieldSpec struct {
	// Name matches ^[a-z][a-z0-9_]*$.
	Name string `json:"name"`
	// Type is "string", "integer", "number", "boolean", "array" or
	// "object". Default "string" ("" reads as it).
	Type string `json:"type"`
	// Items is what an array of plain values holds; strings when it is not
	// said (nil).
	Items *ItemSpec `json:"items"`
	// Fields are an object's fields, or the fields of each entry of an array
	// of objects; nil for none (Python's None; a non-nil empty slice is
	// refused where fields are allowed only by type).
	Fields []FieldSpec `json:"fields"`
	// Enum is as [ArgSpec.Enum].
	Enum []string `json:"enum"`
	// Optional: it may be null.
	Optional bool `json:"optional"`
	// Private: the brain never sees it.
	Private bool `json:"private"`
	// Doc documents it.
	Doc string `json:"doc"`
}

// Sayable reports whether a note may print it: a plain value nobody marked
// private.
func (f FieldSpec) Sayable() bool {
	panic("voqalize: not implemented")
}

// SliceSpec is a named, typed piece of the page's state (cart, listing), kept
// in the brain's [Mirror] and read by the model on demand.
type SliceSpec struct {
	// ID matches ^[a-z][a-z0-9_]*$.
	ID string `json:"id"`
	// Fields are what it holds.
	Fields []FieldSpec `json:"fields"`
	// Window is how many entries of a list a read gives; the rest are
	// counted. 1 to 100; default [Window] (0 reads as it).
	Window int `json:"window"`
	// Doc is what it holds, for the read tool's description.
	Doc string `json:"doc"`
}

// EventSpec is a named act that changes one slice: cart.changed.
type EventSpec struct {
	// ID matches ^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$.
	ID string `json:"id"`
	// Slice is the id of the slice it changes.
	Slice string `json:"slice"`
	// Op is "set" (replace the slice with the event's data), "merge" (change
	// the fields it carries) or "clear" (empty it). Default "merge" (""
	// reads as it).
	Op string `json:"op"`
	// Note is the one line the model hears, a verb phrase: "{by} added to
	// the cart: {count} items". {by} is who did it; any other placeholder
	// must be a plain, public field of the slice, read after the event is
	// folded. Empty: folded in silence.
	Note string `json:"note"`
	// React is what the agent does when the visitor does it (the agent's own
	// moves report through their results): "silent" keeps it in the mirror
	// only; "note" gives the model its line for the next turn; "speak" also
	// lets the agent say something short of its own accord once the visitor
	// is quiet, as Ask says, at most once a while ([ReactGap]). Default
	// "note" ("" reads as it).
	React string `json:"react"`
	// Ask is, for "speak", what the agent should do, as an instruction to
	// the model. Placeholders as in Note. Only for "speak", and required
	// there.
	Ask string `json:"ask"`
	// Doc documents it.
	Doc string `json:"doc"`
}

// KitSpec is a kit: moves, slices and events many apps share, as data
// (kits/commerce.json). An app takes it by naming it in [StageSpec.Kits].
type KitSpec struct {
	// Kit is the kit format: 1.
	Kit int `json:"kit"`
	// ID matches ^[a-z][a-z0-9_]*$; every move of the kit is named
	// <id>.<name>.
	ID string `json:"id"`
	// Version is semver (^\d+\.\d+\.\d+$). A minor version only adds;
	// lowering a class or renaming is a major.
	Version string `json:"version"`
	// Doc documents it.
	Doc string `json:"doc"`
	// Moves are its moves.
	Moves []MoveSpec `json:"moves"`
	// Slices are its slices.
	Slices []SliceSpec `json:"slices"`
	// Events are its events.
	Events []EventSpec `json:"events"`
}

// KitUse is an app taking a kit: all of it, or the moves it names.
type KitUse struct {
	// ID is the kit's id.
	ID string `json:"id"`
	// Major is the kit's major version the app was written against (≥ 1).
	Major int `json:"major"`
	// Moves are the kit's moves to take; all of them when nil (Python's
	// None; a non-nil empty slice takes none). Its slices and events always
	// come, since moves report into them.
	Moves []string `json:"moves"`
	// Events is how much the agent makes of each of the kit's events, where
	// this app wants other than the kit's default: {"form.changed":
	// {"react": "speak", "ask": "…"}}. The only part of a kit an app may set.
	Events map[string]Reaction `json:"events"`
}

// Reaction is an app's choice for one of a kit's events ([EventSpec.React],
// [EventSpec.Ask]).
type Reaction struct {
	// React is "silent", "note" or "speak" (required).
	React string `json:"react"`
	// Ask is as [EventSpec.Ask].
	Ask string `json:"ask"`
}

// PluginSide is where a plugin runs.
type PluginSide string

const (
	// PluginSideBrain runs in the brain.
	PluginSideBrain PluginSide = "brain"
	// PluginSidePage runs on the page.
	PluginSidePage PluginSide = "page"
)

// PluginClasses is the most a plugin may change, by where it runs: a brain
// plugin only reads; a page plugin at most makes a change that can be undone.
// Each list is sorted. Read it; never change it.
var PluginClasses = map[PluginSide][]MoveClass{
	PluginSideBrain: {MoveClassLook},
	PluginSidePage:  {MoveClassLook, MoveClassNavigate, MoveClassReversible},
}

// PluginDeadlines is the longest a plugin may run, by where it runs. Read
// it; never change it.
var PluginDeadlines = map[PluginSide]time.Duration{
	PluginSideBrain: 20 * time.Millisecond,
	PluginSidePage:  5000 * time.Millisecond,
}

// PluginSpec is a plugin: code of ours compiled into the runtime that does
// one typed thing the steps cannot (magento.prices: a same-origin read of
// live prices). Never fetched at run time; named here so a pack can require
// it and a review can see what it may reach.
type PluginSpec struct {
	// Name matches ^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$.
	Name string `json:"name"`
	// Major is its major version (≥ 1).
	Major int `json:"major"`
	// Side is where it runs.
	Side PluginSide `json:"side"`
	// Class is the most it changes (the document's "class" key); within
	// PluginClasses[Side].
	Class MoveClass `json:"class"`
	// Args are its arguments.
	Args []ArgSpec `json:"args"`
	// Output is what it returns: only these fields leave it, private ones
	// never.
	Output []FieldSpec `json:"output"`
	// Egress is the only origins it may request (https://host); empty: none.
	// A brain plugin has none.
	Egress []string `json:"egress"`
	// Deadline is how long it may run (the document's deadline_ms, whole
	// milliseconds, ≥ 1), within PluginDeadlines[Side].
	Deadline time.Duration `json:"deadline_ms" unit:"ms"`
	// PII is whether what it reads may hold personal data: its output is
	// then kept out of logs.
	PII bool `json:"pii"`
	// Doc documents it.
	Doc string `json:"doc"`
}

// StageSpec is an app's Stage Spec. Build one with [LoadSpec] or
// [LoadSpecFile], which check every rule and merge in the kits it names; a
// StageSpec literal is not checked, and its methods assume a valid spec.
type StageSpec struct {
	// Schema is the document's "$schema", if any ("" for none; Python's
	// None). It is not part of the spec's hash.
	Schema string `json:"$schema"`
	// Stage is the spec format: [SpecVersion].
	Stage int `json:"stage"`
	// ID is the app, as one lowercase word (^[a-z][a-z0-9_]*$).
	ID string `json:"id"`
	// Languages are the languages its labels and claims are written in
	// (BCP-47).
	Languages []string `json:"languages"`
	// Kits are the kits it takes: their moves, slices and events are merged
	// in when it loads.
	Kits []KitUse `json:"kits"`
	// Moves are its moves, kits' included.
	Moves []MoveSpec `json:"moves"`
	// Slices are its slices, kits' included.
	Slices []SliceSpec `json:"slices"`
	// Events are its events, kits' included.
	Events []EventSpec `json:"events"`
	// Plugins are the plugins it requires.
	Plugins []PluginSpec `json:"plugins"`
}

// Slice returns the slice with this id, if there is one.
func (s *StageSpec) Slice(id string) (SliceSpec, bool) {
	panic("voqalize: not implemented")
}

// Event returns the event with this id, if there is one.
func (s *StageSpec) Event(id string) (EventSpec, bool) {
	panic("voqalize: not implemented")
}

// Get returns the move with this id, if there is one.
func (s *StageSpec) Get(moveID string) (MoveSpec, bool) {
	panic("voqalize: not implemented")
}

// MoveSet returns its moves as the director runs them. A spec LoadSpec
// returned always yields a set; a StageSpec literal whose moves break a rule
// yields the moves up to the first that does.
func (s *StageSpec) MoveSet() *MoveSet {
	panic("voqalize: not implemented")
}

// PromptLines returns the line each cue is taught with, in the spec's order:
// the Say of every move with a verb and a Say.
func (s *StageSpec) PromptLines() []string {
	panic("voqalize: not implemented")
}

// Canonical returns the spec as one stable JSON text: what is hashed and
// what is generated from. It is Python's json.dumps(ensure_ascii=False,
// sort_keys=True, separators=(",", ":")) of the spec as pydantic dumps it
// (by alias, defaults left out, "$schema" removed), byte for byte.
func (s *StageSpec) Canonical() string {
	panic("voqalize: not implemented")
}

// SHA256 returns the hash a page and a brain compare, to know they read one
// spec: the lowercase hex SHA-256 of Canonical's UTF-8 bytes.
func (s *StageSpec) SHA256() string {
	panic("voqalize: not implemented")
}

// LoadSpec reads a spec from its JSON text, checks every rule, and merges in
// the kits it names. The text is read strictly, as pydantic's
// model_validate_json reads it; the error names what is wrong and where, and
// holds Python's ValueError message for a rule a validator checks.
func LoadSpec(data []byte) (*StageSpec, error) {
	panic("voqalize: not implemented")
}

// LoadSpecFile is LoadSpec of the file at path (Python's load_spec(Path)).
func LoadSpecFile(path string) (*StageSpec, error) {
	panic("voqalize: not implemented")
}

// SpecSchema returns stage.schema.json: the JSON Schema of a spec, as
// Python's spec_schema() builds it from pydantic's model_json_schema (by
// alias, validation mode), with "$schema" and "title" first. The keys are in
// Python's order; `voqalize stage schema` writes it with
// json.dumps(indent=2, ensure_ascii=False).
func SpecSchema() wire.JSON {
	panic("voqalize: not implemented")
}
