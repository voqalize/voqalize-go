package voqalize

import (
	"bytes"
	"encoding/json"
	"fmt"
	"iter"
	"log/slog"
	"reflect"
	"strings"
	"sync/atomic"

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
// Reading is strict, as Python's extra="forbid" model is: a key the struct
// does not declare refuses the event, and so does a key in another case
// (encoding/json alone would match "Item_ID" to item_id). Every field is
// required unless its json tag says omitempty or omitzero, which makes it
// optional (Python's field with a default); a pointer field without either is
// required and may be null (Python's "X | None" with no default).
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
}

// appEventType is one event a set was handed: the value it was declared with
// (what All yields), its struct type, whether Parse returns a pointer, and its
// fields as the wire names them.
type appEventType struct {
	witness  AppEvent
	name     string
	typ      reflect.Type // the struct type
	pointer  bool
	keys     map[string]bool // every wire key the struct declares
	required []string        // the keys a payload must hold, in field order
}

// NewAppEvents declares a set of app events. Hand it one value of each event
// type (its zero value will do: QuantitySet{} or &QuantitySet{}); Parse
// returns events of the same kind, a value for a value and a pointer for a
// pointer.
//
// It fails when an event is not a struct or a pointer to one, and when two
// events answer to one wire name (pin one with an EventName method).
func NewAppEvents(events ...AppEvent) (*AppEvents, error) {
	set := &AppEvents{byName: map[string]int{}}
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
	et.name = appEventName(et.typ)
	et.keys = map[string]bool{}
	collectKeys(et.typ, &et, map[reflect.Type]bool{})
	return et, nil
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

// collectKeys lists the wire keys of t's fields as encoding/json names them,
// including those promoted from embedded structs without a json name.
func collectKeys(t reflect.Type, et *appEventType, seen map[reflect.Type]bool) {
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
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				collectKeys(ft, et, seen)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if et.keys[name] {
			continue
		}
		et.keys[name] = true
		optional := false
		for o := range strings.SplitSeq(opts, ",") {
			if o == "omitempty" || o == "omitzero" {
				optional = true
			}
		}
		if !optional {
			et.required = append(et.required, name)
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

// Parse returns the event msg names, and true; or nil and false.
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
func (s *AppEvents) Parse(msg RTVIMessage) (AppEvent, bool) {
	if s == nil {
		return nil, false
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(msg.Data, &data); err != nil || data == nil {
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
	var kind string
	if raw, ok := data[kindKey]; !ok || json.Unmarshal(raw, &kind) != nil || !isJSONString(raw) {
		return nil, false
	}
	i, ok := s.byName[kind]
	if !ok {
		log := slog.Debug
		if dedicated {
			log = slog.Warn
		}
		log("voqalize: no app event answers to this name; the app knows an act this brain does not",
			"event", kind)
		return nil, false
	}
	et := s.events[i]
	ev, err := et.decode(data[payloadKey])
	if err != nil {
		slog.Warn("voqalize: app event did not fit", "event", kind, "type", et.typ.Name(), "err", err)
		return nil, false
	}
	if !dedicated && clientMessageWarned.CompareAndSwap(false, true) {
		slog.Warn(pyStrRepr(kind) + " arrived on the deprecated 'client-message' envelope. Send it with " +
			"client.sendUIEvent(name, payload) instead — it parses to the same typed event, " +
			"and this path will be removed.")
	}
	return ev, true
}

// isJSONString reports whether raw is a JSON string (not null).
func isJSONString(raw json.RawMessage) bool {
	raw = bytes.TrimLeft(raw, " \t\r\n")
	return len(raw) > 0 && raw[0] == '"'
}

// decode reads a payload into a new event, strictly: an object whose keys are
// exactly the struct's (in case too), every required one present. A payload
// that is not an object is read as {}.
func (et appEventType) decode(raw json.RawMessage) (AppEvent, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		raw, fields = json.RawMessage("{}"), map[string]json.RawMessage{}
	}
	for k := range fields {
		if !et.keys[k] {
			return nil, fmt.Errorf("%s: extra inputs are not permitted", pyStrRepr(k))
		}
	}
	for _, k := range et.required {
		if _, ok := fields[k]; !ok {
			return nil, fmt.Errorf("%s: field required", pyStrRepr(k))
		}
	}
	p := reflect.New(et.typ)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(p.Interface()); err != nil {
		return nil, err
	}
	if et.pointer {
		return p.Interface(), nil
	}
	return p.Elem().Interface(), nil
}
