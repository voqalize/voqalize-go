package stage

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// State without a screen dump: the brain's mirror of the page (Python's
// stage.state).
//
// The page never sends its state whole. It sends named acts — [StageEvent]
// cart.changed — and the brain folds each into a slice of its [Mirror],
// versioned, so the mirror is what the page shows without the page ever
// pushing it. The model hears one short line naming the act (the event's
// note), never the values, and reads the values when it needs them through
// one tool that answers from the mirror ([Mirror.Read]).
//
// What a slice holds is an allowlist: only the fields its spec declares are
// kept, whatever the page sent, each of the type it declares, and a field
// marked private is dropped here even if a page sent it.
//
// A session starts from first principles, not from a screen: a slice nothing
// has reported yet reads as unknown, never as empty.

// Folded is what one event did to the mirror.
type Folded struct {
	// Slice is the id of the slice it folded into.
	Slice string
	// Version is the slice's version after it.
	Version int
	// Note is the line for the model, in square brackets; "" when the event
	// is folded in silence (Python's None; a note is never empty).
	Note string
	// Changed is whether the slice is different for it. A page that reports
	// the same state again (a cart re-read on every page load) changed
	// nothing: no new version, and no line. Python's default is true; the
	// Mirror always sets it.
	Changed bool
	// Ask is, for an event the spec lets the agent speak about (react
	// speak), done by the visitor and changing something, what the agent
	// should say, as an instruction for the model; "" otherwise (Python's
	// None, and an ask whose placeholders were all blank, which Python's
	// director treats as none too).
	Ask string
}

// Mirror is the page's state as the brain knows it, one versioned slice at a
// time. It is safe for concurrent use.
type Mirror struct {
	spec *StageSpec
	mu   sync.Mutex
	// slices are the spec's slices by id, order their ids in the spec's
	// order.
	slices   map[string]SliceSpec
	order    []string
	values   map[string]pyjson.Object
	versions map[string]int
}

// who is how a note names who did an act (Python's _WHO).
var who = map[By]string{ByVisitor: "The visitor", ByAgent: "You"}

// NewMirror returns an empty mirror of the slices spec declares.
func NewMirror(spec *StageSpec) *Mirror {
	m := &Mirror{spec: spec, slices: map[string]SliceSpec{}, values: map[string]pyjson.Object{}, versions: map[string]int{}}
	if spec != nil {
		for _, sl := range spec.Slices {
			if _, ok := m.slices[sl.ID]; !ok {
				m.order = append(m.order, sl.ID)
			}
			m.slices[sl.ID] = sl
			m.versions[sl.ID] = 0
		}
	}
	return m
}

// Slices returns the slice ids the spec declares, in its order.
func (m *Mirror) Slices() []string {
	return slices.Clone(m.order)
}

// Version returns how many events have changed this slice: 0 before the
// first, and for a slice the spec does not declare (Python raises KeyError).
func (m *Mirror) Version(sliceID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.versions[sliceID]
}

// Value returns the slice as the page last reported it, as JSON (the object
// Python's json.dumps writes for the slice's dict, keys in Python's order,
// numbers as the page sent them), and true; false when nothing has.
func (m *Mirror) Value(sliceID string) (wire.JSON, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.values[sliceID]
	if !ok {
		return nil, false
	}
	b, err := pyjson.Dump(v)
	if err != nil {
		return nil, false
	}
	return wire.JSON(b), true
}

// Fold folds one event into its slice and returns what it did. An event the
// spec does not declare is logged and ignored: false.
//
// A note or ask whose template Python's str.format_map refuses (a lone
// brace, a positional field: see [LoadSpec]'s placeholder check, which lets
// a few through) folds the event all the same, logs the error and leaves the
// line out, where Python raises after folding.
func (m *Mirror) Fold(ev StageEvent) (Folded, bool) {
	spec, ok := m.event(ev.Name)
	if !ok {
		slog.Warn(fmt.Sprintf("stage: no event %s in the spec; ignored", pyRepr(ev.Name)))
		return Folded{}, false
	}
	by := ev.By
	if by == "" {
		by = ByVisitor
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sl, ok := m.slices[spec.Slice]
	if !ok {
		slog.Warn(fmt.Sprintf("stage: event %s changes slice %s, which is not declared; ignored", pyRepr(ev.Name), pyRepr(spec.Slice)))
		return Folded{}, false
	}
	data := make(map[string]any, len(ev.Data))
	for k, raw := range ev.Data {
		if raw == nil {
			data[k] = nil
			continue
		}
		v, err := pyjson.Parse(raw)
		if err != nil {
			continue // not JSON: nothing a page could have sent
		}
		data[k] = v
	}
	kept := keep(sl.Fields, func(name string) (any, bool) { v, ok := data[name]; return v, ok })
	before, had := m.values[sl.ID]
	var after pyjson.Object
	carried := map[string]bool{}
	switch spec.Op {
	case "set":
		after = kept
	case "clear":
		after = pyjson.Object{}
	default: // "merge", Python's default
		after = slices.Clone(before)
		for _, b := range before {
			carried[b.Key] = true
		}
		for _, k := range kept {
			if i := slices.IndexFunc(after, func(x pyjson.Member) bool { return x.Key == k.Key }); i >= 0 {
				after[i].Value = k.Value
				delete(carried, k.Key)
			} else {
				after = append(after, k)
			}
		}
		if after == nil {
			after = pyjson.Object{}
		}
	}
	if had && sameSlice(before, after, carried) {
		slog.Info(fmt.Sprintf("stage: %s by %s -> %s unchanged", ev.Name, by, sl.ID))
		return Folded{Slice: sl.ID, Version: m.versions[sl.ID], Changed: false}, true
	}
	m.values[sl.ID] = after
	m.versions[sl.ID]++
	version := m.versions[sl.ID]
	values := make(map[string]string, len(after)+1)
	for _, x := range after {
		values[goStr(x.Key)] = say(x.Value)
	}
	values["by"] = who[by]
	react := spec.React
	if react == "" {
		react = "note"
	}
	out := Folded{Slice: sl.ID, Version: version, Changed: true}
	if spec.Note != "" && react != "silent" {
		text, err := formatMap(spec.Note, values)
		if err != nil {
			slog.Error(fmt.Sprintf("stage: %s: its note cannot be written: %v", ev.Name, err))
		} else {
			rs := []rune(text)
			if len(rs) > 0 {
				text = pyUpper(string(rs[:1])) + string(rs[1:])
			}
			out.Note = "[" + text + "]"
		}
	}
	if react == "speak" && by == ByVisitor {
		ask, err := formatMap(spec.Ask, values)
		if err != nil {
			slog.Error(fmt.Sprintf("stage: %s: its ask cannot be written: %v", ev.Name, err))
		} else {
			out.Ask = ask
		}
	}
	slog.Info(fmt.Sprintf("stage: %s by %s -> %s v%d", ev.Name, by, sl.ID, version))
	return out, true
}

// event is the spec's event with this id (Python's spec.event).
func (m *Mirror) event(id string) (EventSpec, bool) {
	if m.spec == nil {
		return EventSpec{}, false
	}
	for _, e := range m.spec.Events {
		if e.ID == id {
			return e, true
		}
	}
	return EventSpec{}, false
}

// sameSlice is Python's after == before for two slices' dicts: the same
// keys in any order, each value equal. A value carried over from before
// unchanged is the same Python object, so it is equal even when it is NaN.
func sameSlice(before, after pyjson.Object, carried map[string]bool) bool {
	if len(before) != len(after) {
		return false
	}
	for _, a := range after {
		b, ok := before.Get(a.Key)
		if !ok {
			return false
		}
		if carried[a.Key] {
			continue
		}
		if !treeEqual(a.Value, b) {
			return false
		}
	}
	return true
}

// keep is data with only the declared, public fields, nested ones too, each
// of the type its spec declares: a value of another shape is dropped,
// whatever it holds. The result is in the fields' order (Python's _keep).
func keep(fields []FieldSpec, get func(string) (any, bool)) pyjson.Object {
	out := pyjson.Object{}
	for _, f := range fields {
		if f.Private {
			continue
		}
		value, ok := get(f.Name)
		if !ok {
			continue
		}
		if value == nil {
			if f.Optional {
				out = append(out, pyjson.Member{Key: f.Name, Value: nil})
			}
			continue
		}
		switch fieldType(f) {
		case "object":
			obj, isObj := value.(pyjson.Object)
			if f.Fields == nil || !isObj {
				continue
			}
			value = keep(f.Fields, objGetter(obj))
		case "array":
			items, isList := value.([]any)
			if !isList {
				continue
			}
			list := []any{}
			if f.Fields != nil {
				for _, item := range items {
					if obj, ok := item.(pyjson.Object); ok {
						list = append(list, keep(f.Fields, objGetter(obj)))
					}
				}
			} else {
				kind := string(ScalarString)
				if f.Items != nil && f.Items.Type != "" {
					kind = string(f.Items.Type)
				}
				for _, item := range items {
					if plain(kind, item) {
						list = append(list, item)
					}
				}
			}
			value = list
		default:
			if !plain(fieldType(f), value) {
				continue
			}
		}
		out = append(out, pyjson.Member{Key: f.Name, Value: value})
	}
	return out
}

// objGetter looks a key up in a JSON object (its last value, as Python's
// dict keeps it; Parse keeps one member per key).
func objGetter(obj pyjson.Object) func(string) (any, bool) {
	return obj.Get
}

// fieldType is a field's type, "" read as Python's default "string".
func fieldType(f FieldSpec) string {
	if f.Type == "" {
		return string(ScalarString)
	}
	return f.Type
}

// plain reports whether value is a plain value of kind, as Python's
// isinstance sees it: a bool is not a number, an int is a number, a float is
// not an integer.
func plain(kind string, value any) bool {
	switch v := value.(type) {
	case bool:
		return kind == string(ScalarBoolean)
	case string:
		return kind == string(ScalarString)
	case pyjson.Number:
		switch kind {
		case string(ScalarNumber):
			return true
		case string(ScalarInteger):
			return v.IsInt()
		}
	}
	return false
}

// say is Python's _say: yes/no for a bool, none for None, str() otherwise.
func say(value any) string {
	switch v := value.(type) {
	case bool:
		if v {
			return "yes"
		}
		return "no"
	case nil:
		return "none"
	case string:
		return goStr(v)
	case pyjson.Number:
		return pyNumberStr(v)
	}
	return pyTreeRepr(value)
}

// Read returns the slice in plain lines, for the model: at most the slice's
// window of any list, the rest counted. A slice nothing has reported reads
// as unknown; one the spec does not declare names the ones it does.
func (m *Mirror) Read(sliceID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	sl, ok := m.slices[sliceID]
	if !ok {
		return fmt.Sprintf("There is no %s to read; there are: %s.", pyRepr(sliceID), strings.Join(m.order, ", "))
	}
	value, ok := m.values[sliceID]
	if !ok {
		return fmt.Sprintf("Nothing is known yet about the %s: the page has not reported it.", sliceID)
	}
	window := sl.Window
	if window == 0 {
		window = Window
	}
	lines := render(sl.Fields, value, window, "")
	if len(lines) == 0 {
		return fmt.Sprintf("The %s is empty.", sliceID)
	}
	head := fmt.Sprintf("The %s, as the page last reported it (version %d):", sliceID, m.versions[sliceID])
	return strings.Join(append([]string{head}, lines...), "\n")
}

// render is Python's _render.
func render(fields []FieldSpec, data pyjson.Object, window int, indent string) []string {
	var lines []string
	for _, f := range fields {
		value, ok := data.Get(f.Name)
		if !ok {
			continue
		}
		if items, isList := value.([]any); isList {
			lines = append(lines, fmt.Sprintf("%s%s (%d):", indent, f.Name, len(items)))
			for _, item := range items[:min(window, len(items))] {
				entry, isObj := item.(pyjson.Object)
				if f.Fields != nil && isObj {
					var parts []string
					for _, g := range f.Fields {
						v, ok := entry.Get(g.Name)
						if !ok {
							continue
						}
						switch v.(type) {
						case []any, pyjson.Object:
							continue
						}
						parts = append(parts, g.Name+": "+say(v))
					}
					lines = append(lines, indent+"  - "+strings.Join(parts, "; "))
				} else {
					lines = append(lines, indent+"  - "+say(item))
				}
			}
			if len(items) > window {
				lines = append(lines, fmt.Sprintf("%s  … and %d more", indent, len(items)-window))
			}
		} else if obj, isObj := value.(pyjson.Object); f.Fields != nil && isObj {
			lines = append(lines, indent+f.Name+":")
			lines = append(lines, render(f.Fields, obj, window, indent+"  ")...)
		} else {
			lines = append(lines, indent+f.Name+": "+say(value))
		}
	}
	return lines
}
