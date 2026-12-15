package stage

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/voqalize/voqalize-go/internal/pystr"

	"github.com/voqalize/voqalize-go/internal/pyjson"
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
	return !a.Optional && a.Default == nil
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
	var args []string // nil when there are none, as the generated code writes it
	for _, a := range m.Args {
		args = append(args, a.Name)
	}
	return Move{
		ID:      m.ID,
		Verb:    m.Verb,
		Class:   m.Class,
		Args:    args,
		Say:     m.Say,
		Claims:  cloneOrNil(m.Claims),
		Objects: cloneOrNil(m.Objects),
	}
}

// cloneOrNil copies s, giving nil for an empty list, as generated code
// writes a move with no claims or objects.
func cloneOrNil(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return slices.Clone(s)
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
	return !f.Private && f.Type != "array" && f.Type != "object"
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

	// eventOrder is Events' keys in the document's order (Python's dict
	// keeps it); nil for a literal, whose keys are then written sorted.
	eventOrder []string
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
	for _, sl := range s.Slices {
		if sl.ID == id {
			return sl, true
		}
	}
	return SliceSpec{}, false
}

// Event returns the event with this id, if there is one.
func (s *StageSpec) Event(id string) (EventSpec, bool) {
	for _, e := range s.Events {
		if e.ID == id {
			return e, true
		}
	}
	return EventSpec{}, false
}

// Get returns the move with this id, if there is one.
func (s *StageSpec) Get(moveID string) (MoveSpec, bool) {
	for _, m := range s.Moves {
		if m.ID == moveID {
			return m, true
		}
	}
	return MoveSpec{}, false
}

// MoveSet returns its moves as the director runs them. A spec LoadSpec
// returned always yields a set; a StageSpec literal whose moves break a rule
// yields the moves up to the first that does.
func (s *StageSpec) MoveSet() *MoveSet {
	set, _ := s.moveSet()
	return set
}

// moveSet is Python's move_set(): the set, or the first move's error.
func (s *StageSpec) moveSet() (*MoveSet, error) {
	set := &MoveSet{}
	for _, m := range s.Moves {
		if err := set.Add(m.Move()); err != nil {
			return set, err
		}
	}
	return set, nil
}

// PromptLines returns the line each cue is taught with, in the spec's order:
// the Say of every move with a verb and a Say.
func (s *StageSpec) PromptLines() []string {
	lines := []string{}
	for _, m := range s.Moves {
		if m.Verb != "" && m.Say != "" {
			lines = append(lines, m.Say)
		}
	}
	return lines
}

// Canonical returns the spec as one stable JSON text: what is hashed and
// what is generated from. It is Python's json.dumps(ensure_ascii=False,
// sort_keys=True, separators=(",", ":")) of the spec as pydantic dumps it
// (by alias, defaults left out, "$schema" removed), byte for byte.
func (s *StageSpec) Canonical() string {
	tree := s.tree()
	tree = slices.DeleteFunc(tree, func(m pyjson.Member) bool { return m.Key == "$schema" })
	b, err := pyjson.DumpWith(tree, pyjson.DumpOptions{Compact: true, NoASCII: true, SortKeys: true})
	if err != nil {
		// Only a string that is not UTF-8 gets here: a literal's, never a
		// loaded spec's.
		panic("stage: Canonical: " + err.Error())
	}
	return string(b)
}

// SHA256 returns the hash a page and a brain compare, to know they read one
// spec: the lowercase hex SHA-256 of Canonical's UTF-8 bytes.
func (s *StageSpec) SHA256() string {
	sum := sha256.Sum256([]byte(s.Canonical()))
	return hex.EncodeToString(sum[:])
}

// LoadSpec reads a spec from its JSON text, checks every rule, and merges in
// the kits it names. The text is read as pydantic's model_validate_json
// reads it: an unknown key, or a key in another case, is refused; since
// Python's spec merges its kits in a before-validator, pydantic then checks
// the fields in its lax mode, and so does LoadSpec ("5" and 5.0 are the int
// 5, "yes" and 1 are true, 1.0 and true are the literal 1, "cls" stands for
// "class"). The error lists every error as pydantic's ValidationError does
// (the JSON path, then pydantic's message, or "Value error, " and Python's
// ValueError message for a rule a validator checks), without pydantic's
// [type=...] and URL lines.
//
// Differences from Python: an integer outside int64 is refused where Python
// takes any int (a default, a major); a JSON syntax error is worded
// otherwise; of two unknown placeholders in an event's note, the error names
// the first in sorted order (Python's names the first in its set's hash
// order); "$schema": "" reads as no $schema (it is never hashed).
func LoadSpec(data []byte) (*StageSpec, error) {
	tree, err := pyjson.Parse(data)
	if err == nil {
		err = noSurrogates(tree)
	}
	if err != nil {
		return nil, &specError{title: "StageSpec", errs: []verr{{msg: "Invalid JSON: " + strings.TrimPrefix(err.Error(), "pyjson: ")}}}
	}
	if obj, ok := tree.(pyjson.Object); ok {
		merged, errs := withKits(obj)
		if errs != nil {
			return nil, &specError{title: "StageSpec", errs: errs}
		}
		tree = merged
	}
	var c checker
	v, ok := c.model(stageSpecModel, tree, nil)
	if !ok {
		return nil, &specError{title: "StageSpec", errs: c.errs}
	}
	spec := v.(StageSpec)
	return &spec, nil
}

// LoadSpecFile is LoadSpec of the file at path (Python's load_spec(Path)).
func LoadSpecFile(path string) (*StageSpec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return LoadSpec(data)
}

// ─── Reading a spec as pydantic reads it ─────────────────────────────────────
//
// The models below are Python's, field by field (alias, type, default,
// constraint), in a table that drives both the reading (checker) and the
// JSON Schema (SpecSchema). Python's StageSpec has a mode="before" validator
// (the kit merge), so pydantic validates the document as Python input in lax
// mode even from model_validate_json: a JSON string of digits is an int, "yes"
// is a bool, 1.0 and true are the literal 1. The checker keeps those rules.

// kind is a field type's shape.
type kind int

const (
	kStr   kind = iota // str
	kInt               // int (lax)
	kBool              // bool (lax)
	kLit               // a Literal of strings, or a union of them (groups)
	kOne               // Literal[1]
	kEnum              // MoveClass
	kOpt               // X | None
	kTuple             // tuple[X, ...]
	kDict              // dict[str, X]
	kModel             // a model
	kValue             // str | int | float | bool | None
)

// ftype is one field type.
type ftype struct {
	kind  kind
	lits  [][]string // kLit: one group per Literal of the union
	elem  *ftype
	model func() *model // kModel; a func, since FieldSpec holds itself
}

// field is one model field.
type field struct {
	key     string // the JSON key (the alias)
	name    string // the Python name when it differs (populate_by_name)
	t       *ftype
	def     any // the default, as the checker yields it
	hasDef  bool
	factory bool // default_factory: no "default" in the schema
	pattern string
	re      *regexp.Regexp
	ge, le  *int64
}

// model is one pydantic model.
type model struct {
	name, doc string
	fields    []field
	// build makes the Go value from the checked fields (absent ones hold
	// their default) and runs the model's after-validator.
	build func(v map[string]any) (any, error)
}

var (
	tStr    = &ftype{kind: kStr}
	tInt    = &ftype{kind: kInt}
	tBool   = &ftype{kind: kBool}
	tOne    = &ftype{kind: kOne}
	tEnum   = &ftype{kind: kEnum}
	tValue  = &ftype{kind: kValue}
	tStrs   = tuple(tStr)
	scalars = []string{"string", "integer", "number", "boolean"}
	reacts  = []string{"silent", "note", "speak"}
)

func lit(groups ...[]string) *ftype { return &ftype{kind: kLit, lits: groups} }
func opt(t *ftype) *ftype           { return &ftype{kind: kOpt, elem: t} }
func tuple(t *ftype) *ftype         { return &ftype{kind: kTuple, elem: t} }
func dict(t *ftype) *ftype          { return &ftype{kind: kDict, elem: t} }
func ref(m func() *model) *ftype    { return &ftype{kind: kModel, model: m} }
func i64(n int64) *int64            { return &n }

func req(key string, t *ftype) field { return field{key: key, t: t} }
func dflt(key string, t *ftype, def any) field {
	return field{key: key, t: t, def: def, hasDef: true}
}
func (f field) match(pattern string) field {
	f.pattern, f.re = pattern, regexp.MustCompile(pattern)
	return f
}
func (f field) min(n int64) field { f.ge = i64(n); return f }
func (f field) max(n int64) field { f.le = i64(n); return f }
func (f field) as(n string) field { f.name = n; return f }
func (f field) factoryDict() field {
	f.def, f.hasDef, f.factory = pyjson.Object{}, true, true
	return f
}

const (
	identPattern  = `^[a-z][a-z0-9_]*$`
	moveIDPattern = `^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`
	// Python's \d in a pydantic (Rust regex) pattern is any decimal digit.
	semverPattern = `^\p{Nd}+\.\p{Nd}+\.\p{Nd}+$`
)

// The schema writes the version pattern as Python declares it.
const semverPatternPython = `^\d+\.\d+\.\d+$`

var (
	empty = []any{}

	itemSpecModel, argSpecModel, moveSpecModel, fieldSpecModel, sliceSpecModel,
	eventSpecModel, kitSpecModel, kitUseModel, reactionModel, pluginSpecModel,
	stageSpecModel *model
)

func init() {
	itemSpecModel = &model{name: "ItemSpec", doc: "What an array argument holds.", fields: []field{
		dflt("type", lit(scalars), "string"),
		dflt("enum", opt(tStrs), nil),
	}, build: buildItemSpec}
	argSpecModel = &model{name: "ArgSpec", doc: "One argument of a move, in the order a cue gives them.", fields: []field{
		req("name", tStr).match(identPattern),
		dflt("type", lit(scalars, []string{"array"}), "string"),
		dflt("items", opt(ref(func() *model { return itemSpecModel })), nil),
		dflt("enum", opt(tStrs), nil),
		dflt("optional", tBool, false),
		dflt("default", tValue, nil),
		dflt("doc", tStr, ""),
	}, build: buildArgSpec}
	moveSpecModel = &model{name: "MoveSpec", doc: "One move: what :class:`~voqalize.sdk.stage.Move` holds, plus its\narguments' types and a line of documentation for each generated copy.", fields: []field{
		req("id", tStr).match(moveIDPattern),
		dflt("verb", opt(tStr), nil),
		req("class", tEnum).as("cls"),
		dflt("args", tuple(ref(func() *model { return argSpecModel })), empty),
		dflt("say", tStr, ""),
		dflt("claims", tStrs, empty),
		dflt("objects", tStrs, empty),
		dflt("doc", tStr, ""),
		dflt("notes", tStrs, empty),
	}, build: buildMoveSpec}
	fieldSpecModel = &model{name: "FieldSpec", doc: "One field of a slice. A field the brain must never see is ``private``:\nthe page strips it before anything is sent.", fields: []field{
		req("name", tStr).match(identPattern),
		dflt("type", lit(scalars, []string{"array", "object"}), "string"),
		dflt("items", opt(ref(func() *model { return itemSpecModel })), nil),
		dflt("fields", opt(tuple(ref(func() *model { return fieldSpecModel }))), nil),
		dflt("enum", opt(tStrs), nil),
		dflt("optional", tBool, false),
		dflt("private", tBool, false),
		dflt("doc", tStr, ""),
	}, build: buildFieldSpec}
	sliceSpecModel = &model{name: "SliceSpec", doc: "A named, typed piece of the page's state (``cart``, ``listing``), kept\nin the brain's mirror and read by the model on demand.", fields: []field{
		req("id", tStr).match(identPattern),
		req("fields", tuple(ref(func() *model { return fieldSpecModel }))),
		dflt("window", tInt, int64(Window)).min(1).max(100),
		dflt("doc", tStr, ""),
	}, build: buildSliceSpec}
	eventSpecModel = &model{name: "EventSpec", doc: "A named act that changes one slice: ``cart.changed``.", fields: []field{
		req("id", tStr).match(moveIDPattern),
		req("slice", tStr),
		dflt("op", lit([]string{"set", "merge", "clear"}), "merge"),
		dflt("note", tStr, ""),
		dflt("react", lit(reacts), "note"),
		dflt("ask", tStr, ""),
		dflt("doc", tStr, ""),
	}, build: buildEventSpec}
	kitSpecModel = &model{name: "KitSpec", doc: "A kit: moves, slices and events many apps share, as data\n(``kits/commerce.json``). An app takes it by naming it in ``kits``.", fields: []field{
		req("kit", tOne),
		req("id", tStr).match(identPattern),
		req("version", tStr).match(semverPattern),
		dflt("doc", tStr, ""),
		dflt("moves", tuple(ref(func() *model { return moveSpecModel })), empty),
		dflt("slices", tuple(ref(func() *model { return sliceSpecModel })), empty),
		dflt("events", tuple(ref(func() *model { return eventSpecModel })), empty),
	}, build: buildKitSpec}
	reactionModel = &model{name: "Reaction", doc: "An app's choice for one of a kit's events (``EventSpec.react``, ``ask``).", fields: []field{
		req("react", lit(reacts)),
		dflt("ask", tStr, ""),
	}, build: buildReaction}
	kitUseModel = &model{name: "KitUse", doc: "An app taking a kit: all of it, or the moves it names.", fields: []field{
		req("id", tStr).match(identPattern),
		req("major", tInt).min(1),
		dflt("moves", opt(tStrs), nil),
		dflt("events", dict(ref(func() *model { return reactionModel })), nil).factoryDict(),
	}, build: buildKitUse}
	pluginSpecModel = &model{name: "PluginSpec", doc: "A plugin: code of ours compiled into the runtime that does one typed\nthing the steps cannot (``magento.prices``: a same-origin read of live\nprices). Never fetched at run time; named here so a pack can require it and\na review can see what it may reach.", fields: []field{
		req("name", tStr).match(moveIDPattern),
		req("major", tInt).min(1),
		req("side", lit([]string{"brain", "page"})),
		req("class", tEnum).as("cls"),
		dflt("args", tuple(ref(func() *model { return argSpecModel })), empty),
		dflt("output", tuple(ref(func() *model { return fieldSpecModel })), empty),
		dflt("egress", tStrs, empty),
		req("deadline_ms", tInt).min(1),
		dflt("pii", tBool, false),
		dflt("doc", tStr, ""),
	}, build: buildPluginSpec}
	stageSpecModel = &model{name: "StageSpec", doc: "An app's Stage Spec.", fields: []field{
		dflt("$schema", opt(tStr), nil).as("schema_"),
		req("stage", tOne),
		req("id", tStr).match(identPattern),
		dflt("languages", tStrs, empty),
		dflt("kits", tuple(ref(func() *model { return kitUseModel })), empty),
		dflt("moves", tuple(ref(func() *model { return moveSpecModel })), empty),
		dflt("slices", tuple(ref(func() *model { return sliceSpecModel })), empty),
		dflt("events", tuple(ref(func() *model { return eventSpecModel })), empty),
		dflt("plugins", tuple(ref(func() *model { return pluginSpecModel })), empty),
	}, build: buildStageSpec}
}

// verr is one validation error: where (the JSON path) and what.
type verr struct {
	loc []string
	msg string
}

// specError is a spec that does not validate, written as pydantic writes a
// ValidationError, without its [type=...] and URL lines: "N validation
// errors for StageSpec", then each error's path and message.
type specError struct {
	title string
	errs  []verr
}

func (e *specError) Error() string {
	var b strings.Builder
	n := len(e.errs)
	if n == 1 {
		fmt.Fprintf(&b, "1 validation error for %s", e.title)
	} else {
		fmt.Fprintf(&b, "%d validation errors for %s", n, e.title)
	}
	for _, v := range e.errs {
		if len(v.loc) > 0 {
			// pydantic writes a path part that holds a dot in backticks:
			// events.`form.changed`.react.
			parts := make([]string, len(v.loc))
			for i, p := range v.loc {
				parts[i] = p
				if strings.Contains(p, ".") {
					parts[i] = "`" + p + "`"
				}
			}
			b.WriteString("\n" + strings.Join(parts, "."))
		}
		b.WriteString("\n  " + v.msg)
	}
	return b.String()
}

// checker collects every error of one validation, as pydantic does.
type checker struct{ errs []verr }

func (c *checker) fail(loc []string, msg string) {
	c.errs = append(c.errs, verr{loc: slices.Clone(loc), msg: msg})
}

func at(loc []string, key string) []string {
	return append(slices.Clone(loc), key)
}

// model checks v as model m: every field (by alias, or by Python name when
// the alias is absent), no other key, then the model's after-validator when
// its fields are valid.
func (c *checker) model(m *model, v any, loc []string) (any, bool) {
	obj, ok := v.(pyjson.Object)
	if !ok {
		c.fail(loc, "Input should be an object")
		return nil, false
	}
	before := len(c.errs)
	used := map[string]bool{}
	vals := make(map[string]any, len(m.fields))
	for _, f := range m.fields {
		key := f.key
		raw, present := obj.Get(key)
		if !present && f.name != "" {
			if raw, present = obj.Get(f.name); present {
				key = f.name
			}
		}
		if !present {
			if f.hasDef {
				vals[f.key] = f.def
			} else {
				c.fail(at(loc, f.key), "Field required")
			}
			continue
		}
		used[key] = true
		if got, ok := c.field(f, raw, at(loc, key)); ok {
			vals[f.key] = got
		}
	}
	for _, mem := range obj {
		if !used[mem.Key] {
			c.fail(at(loc, mem.Key), "Extra inputs are not permitted")
		}
	}
	if len(c.errs) > before {
		return nil, false
	}
	out, err := m.build(vals)
	if err != nil {
		c.fail(loc, "Value error, "+err.Error())
		return nil, false
	}
	return out, true
}

// field checks one field's value, then its pattern and bounds.
func (c *checker) field(f field, raw any, loc []string) (any, bool) {
	v, ok := c.value(f.t, raw, loc)
	if !ok {
		return nil, false
	}
	if f.re != nil {
		if s, isStr := v.(string); isStr && !f.re.MatchString(s) {
			pattern := f.pattern
			if pattern == semverPattern {
				pattern = semverPatternPython
			}
			c.fail(loc, "String should match pattern '"+pattern+"'")
			return nil, false
		}
	}
	if big, isBig := v.(bigInt); isBig {
		switch {
		case f.ge != nil && big < 0:
			c.fail(loc, fmt.Sprintf("Input should be greater than or equal to %d", *f.ge))
		case f.le != nil && big > 0:
			c.fail(loc, fmt.Sprintf("Input should be less than or equal to %d", *f.le))
		default:
			c.fail(loc, tooBig)
		}
		return nil, false
	}
	if n, isInt := v.(int64); isInt {
		if f.ge != nil && n < *f.ge {
			c.fail(loc, fmt.Sprintf("Input should be greater than or equal to %d", *f.ge))
			return nil, false
		}
		if f.le != nil && n > *f.le {
			c.fail(loc, fmt.Sprintf("Input should be less than or equal to %d", *f.le))
			return nil, false
		}
	}
	return v, true
}

// value checks raw (a pyjson tree value) as type t, with pydantic's lax
// rules for Python input.
func (c *checker) value(t *ftype, raw any, loc []string) (any, bool) {
	switch t.kind {
	case kStr:
		if s, ok := raw.(string); ok {
			return s, true
		}
		c.fail(loc, "Input should be a valid string")
	case kInt:
		n, msg := laxInt(raw)
		switch msg {
		case "":
			return n, true
		case tooBig:
			// Beyond int64: the bounds decide first, as for Python's int.
			return bigInt(n), true
		}
		c.fail(loc, msg)
	case kBool:
		b, ok, parsing := laxBool(raw)
		if ok {
			return b, true
		}
		if parsing {
			c.fail(loc, "Input should be a valid boolean, unable to interpret input")
		} else {
			c.fail(loc, "Input should be a valid boolean")
		}
	case kLit:
		if s, ok := raw.(string); ok {
			for _, g := range t.lits {
				if slices.Contains(g, s) {
					return s, true
				}
			}
		}
		if len(t.lits) == 1 {
			c.fail(loc, "Input should be "+orList(t.lits[0]))
			break
		}
		// A union of Literals: one error per member, as pydantic's
		// smart union reports them.
		for _, g := range t.lits {
			quoted := make([]string, len(g))
			for i, v := range g {
				quoted[i] = repr(v)
			}
			c.fail(at(loc, "literal["+strings.Join(quoted, ",")+"]"), "Input should be "+orList(g))
		}
	case kOne:
		if isOne(raw) {
			return int64(1), true
		}
		if beyondInt64(raw) {
			c.fail(loc, "Unable to parse input string as an integer, exceeded maximum size")
			break
		}
		c.fail(loc, "Input should be 1")
	case kEnum:
		if s, ok := raw.(string); ok {
			if _, known := Policies[MoveClass(s)]; known {
				return MoveClass(s), true
			}
		}
		c.fail(loc, "Input should be "+orList(moveClassValues))
	case kOpt:
		if raw == nil {
			return nil, true
		}
		return c.value(t.elem, raw, loc)
	case kTuple:
		list, ok := raw.([]any)
		if !ok {
			c.fail(loc, "Input should be a valid array")
			return nil, false
		}
		out := make([]any, len(list))
		good := true
		for i, e := range list {
			v, ok := c.value(t.elem, e, at(loc, strconv.Itoa(i)))
			out[i], good = v, good && ok
		}
		return out, good
	case kDict:
		obj, ok := raw.(pyjson.Object)
		if !ok {
			c.fail(loc, "Input should be an object")
			return nil, false
		}
		out := make(pyjson.Object, len(obj))
		good := true
		for i, m := range obj {
			v, ok := c.value(t.elem, m.Value, at(loc, m.Key))
			out[i], good = pyjson.Member{Key: m.Key, Value: v}, good && ok
		}
		return out, good
	case kModel:
		return c.model(t.model(), raw, loc)
	case kValue:
		switch x := raw.(type) {
		case nil, string, bool:
			return x, true
		case pyjson.Number:
			if x.IsInt() {
				n, err := strconv.ParseInt(string(x), 10, 64)
				if err != nil {
					// Python takes any int; Go's Value holds an int64.
					c.fail(loc, "Input should be an integer that fits in 64 bits (a Go SDK limit)")
					return nil, false
				}
				return n, true
			}
			f, err := x.Float64()
			if err != nil {
				c.fail(loc, "Input should be a valid number")
				return nil, false
			}
			return f, true
		}
		c.fail(at(loc, "str"), "Input should be a valid string")
		c.fail(at(loc, "int"), "Input should be a valid integer")
		c.fail(at(loc, "float"), "Input should be a valid number")
		c.fail(at(loc, "bool"), "Input should be a valid boolean")
	}
	return nil, false
}

var moveClassValues = []string{"look", "navigate", "reversible", "confirmed"}

// orList is pydantic's expected-values list: 'a', 'b' or 'c'.
func orList(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = repr(v)
	}
	if len(quoted) == 1 {
		return quoted[0]
	}
	return strings.Join(quoted[:len(quoted)-1], ", ") + " or " + quoted[len(quoted)-1]
}

// isOne is Literal[1] in lax mode: 1, 1.0 or true (Python's 1 == 1.0 ==
// True), never "1".
//
// beyondInt64 is a JSON int pydantic cannot read as an int at all, which
// it refuses with its own message rather than "Input should be 1".
func beyondInt64(raw any) bool {
	x, ok := raw.(pyjson.Number)
	if !ok || !x.IsInt() {
		return false
	}
	_, err := strconv.ParseInt(string(x), 10, 64)
	return err != nil
}

func isOne(raw any) bool {
	switch x := raw.(type) {
	case bool:
		return x
	case pyjson.Number:
		f, err := x.Float64()
		return err == nil && f == 1
	}
	return false
}

// laxBool is pydantic's lax bool: true/false; the ints 0 and 1; the floats
// 0.0 and 1.0; and the strings 0, off, f, false, n, no, 1, on, t, true, y,
// yes in any case. parsing reports a refusal pydantic calls bool_parsing (a
// string or an int it cannot read) rather than bool_type.
func laxBool(raw any) (value, ok, parsing bool) {
	switch x := raw.(type) {
	case bool:
		return x, true, false
	case pyjson.Number:
		if x.IsInt() {
			// An int beyond int64 is pydantic's BigInt: bool_type.
			n, err := strconv.ParseInt(string(x), 10, 64)
			if err != nil {
				return false, false, false
			}
			return n == 1, n == 0 || n == 1, n != 0 && n != 1
		}
		f, err := x.Float64()
		if err == nil && (f == 0 || f == 1) {
			return f == 1, true, false
		}
		// A whole float strictly within ±2**63 is read as an int, then
		// refused as one (bool_parsing); a fraction, NaN, ±inf or a float
		// beyond is bool_type.
		whole := err == nil && f == math.Trunc(f) && f > -9223372036854775808.0 && f < 9223372036854775808.0
		return false, false, whole
	case string:
		switch strings.ToLower(x) {
		case "0", "off", "f", "false", "n", "no":
			return false, true, false
		case "1", "on", "t", "true", "y", "yes":
			return true, true, false
		}
		return false, false, true
	}
	return false, false, false
}

// laxInt is pydantic's lax int, or the error message: an int; true or false;
// a finite float with no fraction, within int64; a string of digits (a sign,
// single underscores between digits, Unicode whitespace around, and a
// fraction of zeros allowed). An int beyond int64 is refused (Python takes
// it: a documented difference).
func laxInt(raw any) (int64, string) {
	switch x := raw.(type) {
	case bool:
		if x {
			return 1, ""
		}
		return 0, ""
	case pyjson.Number:
		if x.IsInt() {
			n, err := strconv.ParseInt(string(x), 10, 64)
			if err != nil {
				return overflowSign(string(x)), tooBig
			}
			return n, ""
		}
		f, err := x.Float64()
		switch {
		case err != nil || math.IsNaN(f) || math.IsInf(f, 0):
			return 0, "Input should be a finite number"
		case f != math.Trunc(f):
			return 0, "Input should be a valid integer, got a number with a fractional part"
		case f < -9223372036854775808.0 || f >= 9223372036854775808.0:
			return 0, "Unable to parse input string as an integer, exceeded maximum size"
		}
		return int64(f), ""
	case string:
		s := strings.TrimFunc(x, unicode.IsSpace)
		if whole, frac, ok := strings.Cut(s, "."); ok {
			if frac == "" || strings.Trim(frac, "0") != "" {
				return 0, "Input should be a valid integer, unable to parse string as an integer"
			}
			s = whole
		}
		digits := s
		if strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-") {
			digits = s[1:]
		}
		if validDigits(digits) {
			n, err := strconv.ParseInt(strings.ReplaceAll(s, "_", ""), 10, 64)
			if err != nil {
				return overflowSign(s), tooBig
			}
			return n, ""
		}
		return 0, "Input should be a valid integer, unable to parse string as an integer"
	}
	return 0, "Input should be a valid integer"
}

// tooBig is the refusal of an int beyond int64, which Python would take.
const tooBig = "Input should be an integer that fits in 64 bits (a Go SDK limit)"

// bigInt is an int beyond int64, by its sign (+1 or -1), until the field's
// bounds have judged it.
type bigInt int64

func overflowSign(digits string) int64 {
	if strings.HasPrefix(digits, "-") {
		return -1
	}
	return 1
}

// validDigits reports whether s is ASCII digits with single underscores
// between them.
func validDigits(s string) bool {
	if s == "" || s[0] == '_' || s[len(s)-1] == '_' {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] >= '0' && s[i] <= '9':
		case s[i] == '_' && s[i-1] != '_':
		default:
			return false
		}
	}
	return true
}

// noSurrogates refuses a string holding a lone surrogate, as pydantic's JSON
// parser does (json.loads would keep it).
func noSurrogates(v any) error {
	bad := func(s string) bool {
		for i := 0; i+2 < len(s); i++ {
			if s[i] == 0xED && s[i+1] >= 0xA0 && s[i+1] <= 0xBF {
				return true
			}
		}
		return false
	}
	switch x := v.(type) {
	case string:
		if bad(x) {
			return errors.New("a lone surrogate in a \\u escape")
		}
	case []any:
		for _, e := range x {
			if err := noSurrogates(e); err != nil {
				return err
			}
		}
	case pyjson.Object:
		for _, m := range x {
			if bad(m.Key) {
				return errors.New("a lone surrogate in a \\u escape")
			}
			if err := noSurrogates(m.Value); err != nil {
				return err
			}
		}
	}
	return nil
}

// ─── The models' Go values and after-validators ─────────────────────────────

// strs is a checked tuple[str] or tuple[str] | None: nil stays nil (None),
// any list a non-nil slice.
func strs(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, len(list))
	for i, e := range list {
		out[i] = e.(string)
	}
	return out
}

func each[T any](v any) []T {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]T, len(list))
	for i, e := range list {
		out[i] = e.(T)
	}
	return out
}

func itemsOf(v any) *ItemSpec {
	if v == nil {
		return nil
	}
	it := v.(ItemSpec)
	return &it
}

func buildItemSpec(v map[string]any) (any, error) {
	return ItemSpec{Type: Scalar(v["type"].(string)), Enum: strs(v["enum"])}, nil
}

func buildArgSpec(v map[string]any) (any, error) {
	a := ArgSpec{
		Name:     v["name"].(string),
		Type:     v["type"].(string),
		Items:    itemsOf(v["items"]),
		Enum:     strs(v["enum"]),
		Optional: v["optional"].(bool),
		Default:  v["default"],
		Doc:      v["doc"].(string),
	}
	return a, a.check()
}

// check is ArgSpec._shape.
func (a ArgSpec) check() error {
	typ := a.Type
	if typ == "" {
		typ = "string"
	}
	switch {
	case a.Items != nil && typ != "array":
		return fmt.Errorf("argument %s: only an array has items", repr(a.Name))
	case a.Enum != nil && typ != "string":
		return fmt.Errorf("argument %s: only a string takes an enum", repr(a.Name))
	case a.Default != nil && a.Optional:
		return fmt.Errorf("argument %s: a default already makes it optional; drop 'optional'", repr(a.Name))
	}
	return nil
}

func buildMoveSpec(v map[string]any) (any, error) {
	verb, hasVerb := v["verb"].(string)
	m := MoveSpec{
		ID:      v["id"].(string),
		Verb:    verb,
		Class:   v["class"].(MoveClass),
		Args:    each[ArgSpec](v["args"]),
		Say:     v["say"].(string),
		Claims:  strs(v["claims"]),
		Objects: strs(v["objects"]),
		Doc:     v["doc"].(string),
		Notes:   strs(v["notes"]),
	}
	return m, m.check(hasVerb)
}

// check is MoveSpec._shape; hasVerb is Python's verb is not None.
func (m MoveSpec) check(hasVerb bool) error {
	seen := map[string]bool{}
	for _, a := range m.Args {
		if seen[a.Name] {
			return fmt.Errorf("move %s names an argument twice", repr(m.ID))
		}
		seen[a.Name] = true
	}
	if hasVerb {
		if len(m.Args) > MaxArgs {
			return fmt.Errorf("move %s is a cue and takes %d arguments; a cue carries at most %d", repr(m.ID), len(m.Args), MaxArgs)
		}
		for _, a := range m.Args {
			if a.Type == "array" {
				return fmt.Errorf("move %s is a cue; a cue's arguments are words", repr(m.ID))
			}
		}
	} else if len(m.Args) > MaxToolArgs {
		return fmt.Errorf("move %s takes %d arguments; at most %d", repr(m.ID), len(m.Args), MaxToolArgs)
	}
	return m.Move().validate(hasVerb)
}

func buildFieldSpec(v map[string]any) (any, error) {
	f := FieldSpec{
		Name:     v["name"].(string),
		Type:     v["type"].(string),
		Items:    itemsOf(v["items"]),
		Fields:   each[FieldSpec](v["fields"]),
		Enum:     strs(v["enum"]),
		Optional: v["optional"].(bool),
		Private:  v["private"].(bool),
		Doc:      v["doc"].(string),
	}
	return f, f.check()
}

// check is FieldSpec._shape.
func (f FieldSpec) check() error {
	typ := f.Type
	if typ == "" {
		typ = "string"
	}
	switch {
	case typ == "object" && len(f.Fields) == 0:
		return fmt.Errorf("field %s: an object needs its fields", repr(f.Name))
	case f.Fields != nil && typ != "object" && typ != "array":
		return fmt.Errorf("field %s: only an object or an array has fields", repr(f.Name))
	case f.Fields != nil && f.Items != nil:
		return fmt.Errorf("field %s: an array holds items or fields, not both", repr(f.Name))
	case f.Items != nil && typ != "array":
		return fmt.Errorf("field %s: only an array has items", repr(f.Name))
	case f.Enum != nil && typ != "string":
		return fmt.Errorf("field %s: only a string takes an enum", repr(f.Name))
	case !uniqueFields(f.Fields):
		return fmt.Errorf("field %s names a field twice", repr(f.Name))
	}
	return nil
}

func uniqueFields(fields []FieldSpec) bool {
	seen := map[string]bool{}
	for _, f := range fields {
		if seen[f.Name] {
			return false
		}
		seen[f.Name] = true
	}
	return true
}

func buildSliceSpec(v map[string]any) (any, error) {
	s := SliceSpec{
		ID:     v["id"].(string),
		Fields: each[FieldSpec](v["fields"]),
		Window: int(v["window"].(int64)),
		Doc:    v["doc"].(string),
	}
	if !uniqueFields(s.Fields) {
		return nil, fmt.Errorf("slice %s names a field twice", repr(s.ID))
	}
	return s, nil
}

func buildEventSpec(v map[string]any) (any, error) {
	e := EventSpec{
		ID:    v["id"].(string),
		Slice: v["slice"].(string),
		Op:    v["op"].(string),
		Note:  v["note"].(string),
		React: v["react"].(string),
		Ask:   v["ask"].(string),
		Doc:   v["doc"].(string),
	}
	return e, e.check()
}

// check is EventSpec._react.
func (e EventSpec) check() error {
	react := e.React
	if react == "" {
		react = "note"
	}
	if react == "speak" && strings.TrimFunc(e.Ask, pystr.IsSpace) == "" {
		return fmt.Errorf("event %s speaks: say what about, in 'ask'", repr(e.ID))
	}
	if react != "speak" && e.Ask != "" {
		return fmt.Errorf("event %s: 'ask' is only for react 'speak'", repr(e.ID))
	}
	return nil
}

func buildKitSpec(v map[string]any) (any, error) {
	k := KitSpec{
		Kit:     int(v["kit"].(int64)),
		ID:      v["id"].(string),
		Version: v["version"].(string),
		Doc:     v["doc"].(string),
		Moves:   each[MoveSpec](v["moves"]),
		Slices:  each[SliceSpec](v["slices"]),
		Events:  each[EventSpec](v["events"]),
	}
	for _, m := range k.Moves {
		if !strings.HasPrefix(m.ID, k.ID+".") {
			return nil, fmt.Errorf("kit %s: move %s must be named %s.…", repr(k.ID), repr(m.ID), k.ID)
		}
	}
	return k, nil
}

func buildReaction(v map[string]any) (any, error) {
	return Reaction{React: v["react"].(string), Ask: v["ask"].(string)}, nil
}

func buildKitUse(v map[string]any) (any, error) {
	u := KitUse{
		ID:     v["id"].(string),
		Major:  int(v["major"].(int64)),
		Moves:  strs(v["moves"]),
		Events: map[string]Reaction{},
	}
	for _, m := range v["events"].(pyjson.Object) {
		u.Events[m.Key] = m.Value.(Reaction)
		u.eventOrder = append(u.eventOrder, m.Key)
	}
	return u, nil
}

// originPattern is Python's _ORIGIN (\d is any decimal digit in Python's re).
var originPattern = regexp.MustCompile(`^https://[a-z0-9.-]+(:\p{Nd}+)?$`)

func buildPluginSpec(v map[string]any) (any, error) {
	ms := v["deadline_ms"].(int64)
	p := PluginSpec{
		Name:   v["name"].(string),
		Major:  int(v["major"].(int64)),
		Side:   PluginSide(v["side"].(string)),
		Class:  v["class"].(MoveClass),
		Args:   each[ArgSpec](v["args"]),
		Output: each[FieldSpec](v["output"]),
		Egress: strs(v["egress"]),
		PII:    v["pii"].(bool),
		Doc:    v["doc"].(string),
	}
	if !slices.Contains(PluginClasses[p.Side], p.Class) {
		most := make([]string, len(PluginClasses[p.Side]))
		for i, c := range PluginClasses[p.Side] {
			most[i] = string(c)
		}
		sort.Strings(most)
		return nil, fmt.Errorf("plugin %s: a %s plugin may be %s, not %s", repr(p.Name), p.Side, strings.Join(most, ", "), p.Class)
	}
	if most := PluginDeadlines[p.Side].Milliseconds(); ms > most {
		return nil, fmt.Errorf("plugin %s: a %s plugin answers within %d ms, not %d", repr(p.Name), p.Side, most, ms)
	}
	p.Deadline = time.Duration(ms) * time.Millisecond
	for _, origin := range p.Egress {
		if !originPattern.MatchString(origin) {
			return nil, fmt.Errorf("plugin %s: egress %s must be an https origin, with no path", repr(p.Name), repr(origin))
		}
	}
	if p.Side == PluginSideBrain && len(p.Egress) > 0 {
		return nil, fmt.Errorf("plugin %s: a brain plugin never reaches a customer's site; a read of the site runs on the page", repr(p.Name))
	}
	return p, nil
}

func buildStageSpec(v map[string]any) (any, error) {
	schema, _ := v["$schema"].(string)
	s := StageSpec{
		Schema:    schema,
		Stage:     int(v["stage"].(int64)),
		ID:        v["id"].(string),
		Languages: strs(v["languages"]),
		Kits:      each[KitUse](v["kits"]),
		Moves:     each[MoveSpec](v["moves"]),
		Slices:    each[SliceSpec](v["slices"]),
		Events:    each[EventSpec](v["events"]),
		Plugins:   each[PluginSpec](v["plugins"]),
	}
	return s, s.unique()
}

// placeholderPattern is Python's _PLACEHOLDER.
var placeholderPattern = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)

// unique is StageSpec._unique.
func (s *StageSpec) unique() error {
	if _, err := s.moveSet(); err != nil {
		return err
	}
	names := map[string]bool{}
	for _, p := range s.Plugins {
		names[p.Name] = true
	}
	if len(names) != len(s.Plugins) {
		return errors.New("two plugins have one name")
	}
	slicesByID := map[string]SliceSpec{}
	for _, sl := range s.Slices {
		slicesByID[sl.ID] = sl
	}
	if len(slicesByID) != len(s.Slices) {
		return errors.New("two slices have one id")
	}
	ids := map[string]bool{}
	for _, e := range s.Events {
		ids[e.ID] = true
	}
	if len(ids) != len(s.Events) {
		return errors.New("two events have one id")
	}
	for _, e := range s.Events {
		got, ok := slicesByID[e.Slice]
		if !ok {
			return fmt.Errorf("event %s changes slice %s, which is not declared", repr(e.ID), repr(e.Slice))
		}
		var sayable []string
		for _, f := range got.Fields {
			if f.Sayable() {
				sayable = append(sayable, f.Name)
			}
		}
		sort.Strings(sayable)
		// Python walks a set here, in hash order; Go names the first
		// missing placeholder in sorted order.
		var named []string
		for _, text := range []string{e.Note, e.Ask} {
			for _, m := range placeholderPattern.FindAllStringSubmatch(text, -1) {
				named = append(named, m[1])
			}
		}
		sort.Strings(named)
		for _, name := range named {
			if name != "by" && !slices.Contains(sayable, name) {
				list := strings.Join(sayable, ", ")
				if list == "" {
					list = "none"
				}
				return fmt.Errorf("event %s: its note names {%s}, which is not one of %s's plain, public fields (%s)", repr(e.ID), name, repr(e.Slice), list)
			}
		}
	}
	return nil
}

// ─── Kits ────────────────────────────────────────────────────────────────────

// withKits is Python's _with_kits on the parsed document: the moves, slices
// and events of the kits it names, each taken once. Its errors are the
// whole validation's, as a ValueError or ValidationError raised in Python's
// before-validator is.
func withKits(data pyjson.Object) (pyjson.Object, []verr) {
	usesRaw, _ := data.Get("kits")
	if pyFalsy(usesRaw) {
		return data, nil
	}
	keys := []string{"moves", "slices", "events"}
	lists := map[string][]any{}
	for _, key := range keys {
		raw, present := data.Get(key)
		if !present {
			lists[key] = []any{}
			continue
		}
		list, err := pyIter(raw)
		if err != nil {
			return nil, []verr{{msg: err.Error()}}
		}
		lists[key] = list
	}
	uses, err := pyIter(usesRaw)
	if err != nil {
		return nil, []verr{{msg: err.Error()}}
	}
	valueError := func(format string, a ...any) []verr {
		return []verr{{msg: "Value error, " + fmt.Sprintf(format, a...)}}
	}
	for _, raw := range uses {
		var c checker
		v, ok := c.model(kitUseModel, raw, nil)
		if !ok {
			return nil, c.errs
		}
		use := v.(KitUse)
		kit, err := LoadKit(use.ID)
		if err != nil {
			return nil, valueError("no kit %s", repr(use.ID))
		}
		if major, _ := strconv.Atoi(strings.SplitN(kit.Version, ".", 2)[0]); major != use.Major {
			return nil, valueError("kit %s is version %s; the spec wants %d.x", repr(use.ID), kit.Version, use.Major)
		}
		known := map[string]bool{}
		for _, m := range kit.Moves {
			known[m.ID] = true
		}
		wanted := known
		if use.Moves != nil {
			wanted = map[string]bool{}
			for _, id := range use.Moves {
				wanted[id] = true
			}
		}
		var unknown []string
		for id := range wanted {
			if !known[id] {
				unknown = append(unknown, id)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return nil, valueError("kit %s has no move %s", repr(use.ID), strings.Join(unknown, ", "))
		}
		var stray []string
		for id := range use.Events {
			if _, ok := kit.eventByID(id); !ok {
				stray = append(stray, id)
			}
		}
		if len(stray) > 0 {
			sort.Strings(stray)
			return nil, valueError("kit %s has no event %s", repr(use.ID), strings.Join(stray, ", "))
		}
		type part struct {
			key   string
			m     *model
			value any
		}
		var parts []part
		for _, m := range kit.Moves {
			if wanted[m.ID] {
				parts = append(parts, part{"moves", moveSpecModel, m})
			}
		}
		for _, s := range kit.Slices {
			parts = append(parts, part{"slices", sliceSpecModel, s})
		}
		for _, e := range kit.Events {
			if choice, ok := use.Events[e.ID]; ok {
				e.React, e.Ask = choice.React, choice.Ask
				if err := e.check(); err != nil {
					return nil, valueError("%s", err.Error())
				}
			}
			parts = append(parts, part{"events", eventSpecModel, e})
		}
		for _, p := range parts {
			mine := numbers(dumpPart(p.value)).(pyjson.Object)
			idv, _ := mine.Get("id")
			id := idv.(string)
			var got []any
			for _, q := range lists[p.key] {
				if obj, ok := q.(pyjson.Object); ok {
					if qid, _ := obj.Get("id"); qid == id {
						got = append(got, q)
					}
				}
			}
			if len(got) == 0 {
				lists[p.key] = append(lists[p.key], mine)
				continue
			}
			for _, q := range got {
				var c checker
				v, ok := c.model(p.m, q, nil)
				if !ok {
					return nil, c.errs
				}
				if !partEqual(v, p.value) {
					return nil, valueError("%s is kit %s's; the spec declares it otherwise", repr(id), repr(use.ID))
				}
			}
		}
	}
	out := slices.Clone(data)
	for _, key := range keys {
		i := slices.IndexFunc(out, func(m pyjson.Member) bool { return m.Key == key })
		if i >= 0 {
			out[i].Value = lists[key]
		} else {
			out = append(out, pyjson.Member{Key: key, Value: lists[key]})
		}
	}
	return out, nil
}

// numbers turns a dumped tree's int64 and float64 into pyjson Numbers, as
// a parsed document holds them.
func numbers(v any) any {
	switch x := v.(type) {
	case int64:
		return pyjson.Number(strconv.FormatInt(x, 10))
	case float64:
		return pyjson.Number(pyjson.FormatFloat(x))
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = numbers(e)
		}
		return out
	case pyjson.Object:
		out := make(pyjson.Object, len(x))
		for i, m := range x {
			out[i] = pyjson.Member{Key: m.Key, Value: numbers(m.Value)}
		}
		return out
	}
	return v
}

// pyFalsy is Python's not v for a JSON value.
func pyFalsy(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case pyjson.Number:
		f, err := x.Float64()
		return err == nil && f == 0
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	case pyjson.Object:
		return len(x) == 0
	}
	return false
}

// pyIter is list(v) for a JSON value: a list's items, a string's
// characters, an object's keys; anything else is Python's TypeError.
func pyIter(v any) ([]any, error) {
	switch x := v.(type) {
	case []any:
		return slices.Clone(x), nil
	case string:
		out := []any{}
		for _, r := range x {
			out = append(out, string(r))
		}
		return out, nil
	case pyjson.Object:
		out := make([]any, len(x))
		for i, m := range x {
			out[i] = m.Key
		}
		return out, nil
	case nil:
		return nil, errors.New("'NoneType' object is not iterable")
	case bool:
		return nil, errors.New("'bool' object is not iterable")
	}
	if n, ok := v.(pyjson.Number); ok && n.IsInt() {
		return nil, errors.New("'int' object is not iterable")
	}
	return nil, errors.New("'float' object is not iterable")
}

// dumpPart is part.model_dump(mode="json", by_alias=True,
// exclude_defaults=True) of a kit's move, slice or event.
func dumpPart(v any) pyjson.Object {
	switch x := v.(type) {
	case MoveSpec:
		return dumpMove(x)
	case SliceSpec:
		return dumpSlice(x)
	case EventSpec:
		return dumpEvent(x)
	}
	panic(fmt.Sprintf("stage: dumpPart of %T", v))
}

// partEqual is Python's == of two models of one type: field by field, an
// argument's default by Python's == (1 == 1.0 == True).
func partEqual(a, b any) bool {
	ma, aMove := a.(MoveSpec)
	mb, bMove := b.(MoveSpec)
	if !aMove || !bMove {
		return reflect.DeepEqual(a, b)
	}
	if len(ma.Args) != len(mb.Args) {
		return false
	}
	ma.Args, mb.Args = slices.Clone(ma.Args), slices.Clone(mb.Args)
	for i := range ma.Args {
		if !valueEqual(ma.Args[i].Default, mb.Args[i].Default) {
			return false
		}
		ma.Args[i].Default, mb.Args[i].Default = nil, nil
	}
	return reflect.DeepEqual(ma, mb)
}

// valueEqual is Python's == of two Values.
func valueEqual(a, b Value) bool {
	num := func(v Value) (float64, int64, bool, bool) { // float, int, isInt, ok
		switch x := v.(type) {
		case bool:
			if x {
				return 1, 1, true, true
			}
			return 0, 0, true, true
		case int64:
			return float64(x), x, true, true
		case float64:
			return x, 0, false, true
		}
		return 0, 0, false, false
	}
	fa, ia, intA, numA := num(a)
	fb, ib, intB, numB := num(b)
	switch {
	case numA && numB:
		if intA && intB {
			return ia == ib
		}
		if intA {
			return float64(ia) == fb && (fb >= 9223372036854775808.0 || int64(fb) == ia)
		}
		if intB {
			return float64(ib) == fa && (fa >= 9223372036854775808.0 || int64(fa) == ib)
		}
		return fa == fb
	case numA || numB:
		return false
	}
	return a == b
}

// LoadKit's reading of a kit file.
func loadKit(data []byte) (*KitSpec, error) {
	tree, err := pyjson.Parse(data)
	if err == nil {
		err = noSurrogates(tree)
	}
	if err != nil {
		return nil, &specError{title: "KitSpec", errs: []verr{{msg: "Invalid JSON: " + strings.TrimPrefix(err.Error(), "pyjson: ")}}}
	}
	var c checker
	v, ok := c.model(kitSpecModel, tree, nil)
	if !ok {
		return nil, &specError{title: "KitSpec", errs: c.errs}
	}
	k := v.(KitSpec)
	return &k, nil
}

// eventByID returns the kit's event with this id.
func (k *KitSpec) eventByID(id string) (EventSpec, bool) {
	for _, e := range k.Events {
		if e.ID == id {
			return e, true
		}
	}
	return EventSpec{}, false
}
