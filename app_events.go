package voqalize

import (
	"context"
	"fmt"
	"iter"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// AppEvent is one thing the person did to your app, named: the mirror of
// [Action]. An Action is the brain telling the app what to render; an
// AppEvent is the app telling the brain what the person did.
//
// An AppEvent is a struct (or a pointer to one) whose exported fields are the
// payload, named by their json tags:
//
//	type QuantitySet struct {
//		ItemID   string `json:"item_id"`
//		Quantity int    `json:"quantity"`
//	}
//
// Its wire name is the type name in snake_case, exactly as an action's is
// (QuantitySet → quantity_set), so the type name is part of your app
// contract. Pin it with an EventName method when you don't want that
// coupling:
//
//	func (OrderConfirmed) EventName() string { return "confirmed" }
//
// Keys are read strictly, as Python's extra="forbid" model reads them: a key
// the struct does not declare refuses the event, and so does a key in another
// case (encoding/json alone would match "Item_ID" to item_id). A nested
// struct ignores keys it does not declare, as a nested plain pydantic model
// does, unless it is itself an event or an action ([AppEvents.Parse] says
// which). Values are read as pydantic reads them by default, so "2" and 2.0
// fill an int field and 2.5 does not: [AppEvents.Parse] lists the rules.
// Every field is required unless its json tag says omitempty or omitzero,
// which makes it optional (Python's field with a zero default), or it has a
// default or default_factory tag ([JSONSchema] describes them); a pointer field
// without either is required and may be null (Python's "X | None" with no
// default). A time.Duration (or *time.Duration) field tagged unit:"ms"
// travels as a whole number of milliseconds (Python's int field of ms).
type AppEvent any

// appEventNamer is an app event that pins its wire name.
type appEventNamer interface{ EventName() string }

// AppEvents is the app→brain vocabulary of one brain, and the only thing that
// reads it. Build it once with NewAppEvents and ask it to Parse every RTVI
// message.
//
// There is no global registry: a set reads only the events it was handed, so
// two brains in one process may both declare a RowRemoved. It is safe for
// concurrent use.
type AppEvents struct {
	events []appEventType
	byName map[string]int
	byType map[reflect.Type]struct{} // the events' struct types
}

// appEventType is one event a set was handed: the value it was declared with
// (what All yields), its struct type, whether Parse returns a pointer, and its
// fields as the wire names them.
type appEventType struct {
	witness AppEvent
	name    string
	typ     reflect.Type // the struct type
	pointer bool
	structFields
}

// structFields is a struct's fields as the wire names them.
type structFields struct {
	fields   map[string][]int // every wire key the struct declares → its field's index path
	required []string         // the keys a payload must hold, in field order
	ruled    []ruledField     // the fields with tags to obey, in field order
	err      error            // a tag that cannot be read
}

// ruledField is a field with a default or limits.
type ruledField struct {
	name  string
	field reflect.StructField
	index []int
	fieldRules
}

// NewAppEvents declares a set of app events. Hand it one value of each event
// type (its zero value will do: QuantitySet{} or &QuantitySet{}); Parse
// returns events of the same kind, a value for a value and a pointer for a
// pointer.
//
// It fails when an event is not a struct or a pointer to one, and when two
// events answer to one wire name (pin one with an EventName method).
func NewAppEvents(events ...AppEvent) (*AppEvents, error) {
	set := &AppEvents{byName: map[string]int{}, byType: map[reflect.Type]struct{}{}}
	for _, e := range events {
		et, err := describeAppEvent(e)
		if err != nil {
			return nil, err
		}
		if i, ok := set.byName[et.name]; ok {
			return nil, fmt.Errorf(
				"voqalize: two events answer to %s: %s and %s. Pin one with an EventName method.",
				pyStrRepr(et.name), set.events[i].typ.Name(), et.typ.Name())
		}
		set.byName[et.name] = len(set.events)
		set.byType[et.typ] = struct{}{}
		set.events = append(set.events, et)
	}
	return set, nil
}

func describeAppEvent(e AppEvent) (appEventType, error) {
	v := reflect.ValueOf(e)
	et := appEventType{witness: e}
	switch {
	case v.Kind() == reflect.Struct:
		et.typ = v.Type()
	case v.Kind() == reflect.Pointer && v.Type().Elem().Kind() == reflect.Struct:
		et.typ, et.pointer = v.Type().Elem(), true
	default:
		return et, fmt.Errorf("voqalize: an app event is a struct or a pointer to one; got %T", e)
	}
	if err := checkTags(et.typ, map[reflect.Type]bool{}); err != nil {
		return et, err
	}
	et.name = appEventName(et.typ)
	et.structFields = describeStruct(et.typ)
	return et, et.err
}

// appEventName is an event's wire name: its EventName method (on the value or
// on a pointer to it) when it has one, else its type name in snake_case.
func appEventName(t reflect.Type) string {
	// A pointer's method set holds the value's methods too.
	if n, ok := reflect.New(t).Interface().(appEventNamer); ok {
		return n.EventName()
	}
	return snakeCase(t.Name())
}

// describeStruct lists the wire keys of t's fields as encoding/json names
// them, including those promoted from embedded structs without a json name.
func describeStruct(t reflect.Type) structFields {
	sf := structFields{fields: map[string][]int{}}
	collectKeys(t, nil, &sf, map[reflect.Type]bool{})
	for k, index := range sf.fields {
		if index == nil { // jsonschema:"-", kept until now to hide a promoted field of its name
			delete(sf.fields, k)
		}
	}
	return sf
}

func collectKeys(t reflect.Type, path []int, sf *structFields, seen map[reflect.Type]bool) {
	if seen[t] {
		return
	}
	seen[t] = true
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		index := append(slices.Clone(path), i)
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				collectKeys(ft, index, sf, seen)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if _, ok := sf.fields[name]; ok {
			continue
		}
		if notFilled(f) {
			sf.fields[name] = nil
			continue
		}
		sf.fields[name] = index
		rules, err := rulesOf(f)
		if err != nil && sf.err == nil {
			sf.err = err
		}
		if rules.optional || len(rules.limits) > 0 {
			sf.ruled = append(sf.ruled, ruledField{name: name, field: f, index: index, fieldRules: rules})
		}
		optional := rules.optional
		for o := range strings.SplitSeq(opts, ",") {
			if o == "omitempty" || o == "omitzero" {
				optional = true
			}
		}
		if !optional {
			sf.required = append(sf.required, name)
		}
	}
}

// All yields the events the set was handed, in the order they were handed
// (Python's iter(events), which yields the classes).
func (s *AppEvents) All() iter.Seq[AppEvent] {
	return func(yield func(AppEvent) bool) {
		if s == nil {
			return
		}
		for _, e := range s.events {
			if !yield(e.witness) {
				return
			}
		}
	}
}

// Len is how many events the set was handed.
func (s *AppEvents) Len() int {
	if s == nil {
		return 0
	}
	return len(s.events)
}

// clientMessageWarned makes the client-message deprecation once per process.
var clientMessageWarned atomic.Bool

// Parse returns the event msg names, and true; or nil and false. Pass the
// hook's ctx (OnRTVI's): the lines Parse logs carry its session, as
// Python's parse logs inside the session's session_context.
//
// It reads RTVI's ui-event ({"event": name, "payload": {...}}), which is what
// a stock pipecat client's sendUIEvent sends, and, deprecated, a
// client-message carrying {"t": name, "d": {...}}, which is what apps written
// before ui-event send. That path warns once per process, on the first
// client-message that resolves to an event, and will be removed: move the
// page to sendUIEvent.
//
// It never panics and returns no error, because an app one deploy ahead of
// its brain must not be able to end a call. An unknown name on ui-event is
// logged as a warning (the app knows an act this brain does not); on
// client-message it is a debug line, because the app's own requests share that
// channel. A payload that does not fit the event is logged as a warning. A
// payload that is not a JSON object is read as {}.
//
// The message data is read as Python's json.loads reads it: NaN, Infinity
// and -Infinity are numbers (the wire decoder keeps them, as Python's
// json.dumps writes them), and a repeated key keeps its last value.
//
// Keys are read strictly (see [AppEvent]): at the event's top level every key
// must name a field exactly, case included, and every required field must be
// present. In a nested struct every required field must be present too, but a
// key that names no field is ignored (Python's nested plain BaseModel, whose
// default is extra="ignore"), unless the nested struct is itself an event or
// an action (Python's AppEvent and Action subclasses forbid extra keys
// wherever they appear). Go has no base class to tell, so a nested struct is
// an event or an action when this set was handed it, or when it pins its wire
// name with an EventName or ActionName method. Values are read as Python's
// pydantic reads them by default ("lax" mode), so one payload parses the same
// in both SDKs:
//
//   - string fields take only a JSON string (a number is no string).
//   - int fields (any size) take an integer; true and false as 1 and 0; a
//     number with no fraction strictly between -2⁶³ and 2⁶³ (2.0 is 2, 2.5 is
//     refused, NaN and infinities are refused); and a string of ASCII digits
//     with an optional sign, surrounding whitespace ignored, single
//     underscores allowed between digits, and an optional point followed by
//     zeros only (" 2 ", "+2", "2_000", "2.00" are read; "2.", "2.5",
//     "1e2", "0x10", "two" are not); after a leading 0, any zeros and
//     underscores are skipped, as pydantic-core does ("00__9" is 9).
//   - float fields take any number, NaN, Infinity and -Infinity included (an
//     integer too large for a float64 is refused; a decimal literal beyond
//     it is ±Inf, as Python's json reads it); true and false as 1 and 0; and
//     a string of a decimal number (".5", "5.", "1e2") or of inf, infinity
//     or nan in any case with an optional sign, read with surrounding
//     whitespace ignored or, failing that, as it is with its underscores
//     removed when none leads, trails or doubles ("1_000.5" and "in_f" are
//     read; " 1_0", which has both, is not).
//   - bool fields take true and false; the numbers 0 and 1 (0.0 and 1.0
//     too); and, in any case but with no surrounding whitespace, the strings
//     "0", "off", "f", "false", "n", "no" and "1", "on", "t", "true", "y",
//     "yes".
//   - a time.Duration field tagged unit:"ms" takes what an int field takes,
//     as milliseconds (a count a Duration cannot hold is refused).
//   - a wire.JSON (any type registered as raw JSON) takes any value, kept as
//     the text Python's json.dumps writes for it (NaN and infinities too).
//   - null fills a pointer field with nil and refuses any other field.
//   - slices take an array (each item read by these rules); a []byte takes
//     only a string (its UTF-8 bytes, as Python's bytes field reads a str; an
//     array is refused, and so is a string holding a lone surrogate); arrays
//     an array of exactly their length; maps an object, in the object's key
//     order (an integer key read by the int rule, so when two keys read as
//     one, "1" and "01", the later one's value is kept, as in Python's dict);
//     a nested struct an object, by the key rules above.
//   - a type with a JSONSchemaEnum method takes only one of its values, as a
//     Python Literal or Enum does. Constants alone are not known at run time:
//     without the method any value of the underlying type is read.
//   - the default, default_factory and limits tags are obeyed ([JSONSchema]
//     describes them): a missing field takes its default, and a value outside
//     its limits is refused.
//   - an interface{} field takes any value, as encoding/json decodes it
//     (numbers as float64, NaN and infinities included); a non-empty
//     interface, and a type with its own UnmarshalJSON or UnmarshalText, are
//     read by encoding/json (which refuses NaN and infinities).
//
// Where Go's types are narrower than Python's, a value that does not fit is
// refused: an integer outside the field's range (Python's int has none; a
// uint also refuses a negative one), and a finite float beyond float32's
// range for a float32 field.
func (s *AppEvents) Parse(ctx context.Context, msg RTVIMessage) (AppEvent, bool) {
	if s == nil {
		return nil, false
	}
	// Python's json.loads read the data: NaN and Infinity are numbers.
	tree, err := pyjson.Parse(msg.Data)
	if err != nil {
		return nil, false
	}
	data, ok := tree.(pyjson.Object)
	if !ok {
		return nil, false
	}
	var kindKey, payloadKey string
	dedicated := false
	switch msg.Type {
	case wire.RTVITypeUIEvent:
		kindKey, payloadKey, dedicated = "event", "payload", true
	case wire.RTVITypeClientMessage:
		kindKey, payloadKey = "t", "d"
	default:
		return nil, false
	}
	kindNode, _ := data.Get(kindKey)
	kind, ok := kindNode.(string)
	if !ok {
		return nil, false
	}
	i, ok := s.byName[kind]
	if !ok {
		level := slog.LevelDebug
		if dedicated {
			level = slog.LevelWarn
		}
		slog.Log(ctx, level, "voqalize: no app event answers to this name; the app knows an act this brain does not",
			"event", kind)
		return nil, false
	}
	et := s.events[i]
	payload, _ := data.Get(payloadKey)
	ev, err := s.decode(et, payload)
	if err != nil {
		slog.WarnContext(ctx, "voqalize: app event did not fit", "event", kind, "type", et.typ.Name(), "err", err)
		return nil, false
	}
	if !dedicated && clientMessageWarned.CompareAndSwap(false, true) {
		slog.WarnContext(ctx, pyStrRepr(kind)+" arrived on the deprecated 'client-message' envelope. Send it with "+
			"client.sendUIEvent(name, payload) instead — it parses to the same typed event, "+
			"and this path will be removed.")
	}
	return ev, true
}

// decode reads a payload into a new event, strictly in its keys and laxly in
// its values (see [AppEvents.Parse]). A payload that is not an object is read
// as {}.
func (s *AppEvents) decode(et appEventType, payload any) (AppEvent, error) {
	fields, _ := payload.(pyjson.Object)
	p := reflect.New(et.typ)
	if err := (laxReader{set: s}).fill(et.structFields, fields, p.Elem(), true); err != nil {
		return nil, err
	}
	if et.pointer {
		return p.Interface(), nil
	}
	return p.Elem().Interface(), nil
}
