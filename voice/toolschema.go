package voice

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/laxhook"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// A tool's declaration and its arguments (Python's _portable.declare,
// _schema and Tool.call).

// emptyParameters is the schema of a tool that takes no arguments, as Python's
// declare writes it.
var emptyParameters = wire.JSON(`{"type": "object", "properties": {}, "additionalProperties": false}`)

// toolParameters returns the parameters schema of argument type t, as
// Python's _portable._schema writes the schema of the equivalent pydantic
// model, and whether the tool takes arguments at all. A struct with no JSON
// fields is Python's tool with no parameter: the empty object, and its
// arguments are never read.
func toolParameters(t reflect.Type) (wire.JSON, bool, error) {
	st := t
	if st.Kind() == reflect.Pointer {
		st = st.Elem()
	}
	if st.Kind() != reflect.Struct {
		return nil, false, fmt.Errorf("the argument type must be a struct; got %s", t)
	}
	if len(pyjson.Fields(st)) == 0 {
		return emptyParameters, false, nil
	}
	raw, err := voqalize.JSONSchema(reflect.Zero(t).Interface())
	if err != nil {
		return nil, false, err
	}
	tree, err := pyjson.Parse(raw)
	if err != nil {
		return nil, false, err
	}
	top, _ := tree.(pyjson.Object)
	var defs pyjson.Object
	if d, ok := top.Get("$defs"); ok {
		defs, _ = d.(pyjson.Object)
		top = without(top, "$defs")
	}
	in := inliner{defs: defs}
	out, err := in.inline(top)
	if err != nil {
		return nil, false, err
	}
	obj, _ := out.(pyjson.Object)
	obj = without(obj, "title")
	// pydantic's BaseModel allows extra keys, so its schema says nothing
	// about them; voqalize.JSONSchema writes "additionalProperties": false on
	// the top type as Python's Action and AppEvent do. A tool's argument
	// model is a plain BaseModel unless it is an action or an event.
	if !isActionOrEvent(st) {
		obj = without(obj, "additionalProperties")
	}
	if _, ok := obj.Get("properties"); !ok {
		obj = append(obj, pyjson.Member{Key: "properties", Value: pyjson.Object{}})
	}
	b, err := pyjson.Dump(obj)
	if err != nil {
		return nil, false, err
	}
	return wire.JSON(b), true, nil
}

func isActionOrEvent(t reflect.Type) bool {
	p := reflect.PointerTo(t)
	_, a := p.MethodByName("ActionName")
	_, e := p.MethodByName("EventName")
	return a || e
}

func without(o pyjson.Object, key string) pyjson.Object {
	return slices.DeleteFunc(slices.Clone(o), func(m pyjson.Member) bool { return m.Key == key })
}

// inliner writes every {"$ref": "#/$defs/X"} out in place: the def's keys,
// then the ref node's other keys on top ({**target, **rest}: a key both
// have keeps the def's position and takes the node's value).
type inliner struct {
	defs  pyjson.Object
	stack []string
}

func (in *inliner) inline(node any) (any, error) {
	switch n := node.(type) {
	case pyjson.Object:
		if ref, ok := n.Get("$ref"); ok {
			if s, ok := ref.(string); ok && strings.HasPrefix(s, "#/$defs/") {
				name := strings.TrimPrefix(s, "#/$defs/")
				if slices.Contains(in.stack, name) {
					return nil, fmt.Errorf("the argument type reaches %s from itself, and a schema with every $ref written out cannot hold it", name)
				}
				target, ok := in.defs.Get(name)
				if !ok {
					return nil, fmt.Errorf("no $defs entry %s", name)
				}
				merged := slices.Clone(target.(pyjson.Object))
				for _, m := range n {
					if m.Key == "$ref" {
						continue
					}
					if i := slices.IndexFunc(merged, func(t pyjson.Member) bool { return t.Key == m.Key }); i >= 0 {
						merged[i].Value = m.Value
					} else {
						merged = append(merged, m)
					}
				}
				in.stack = append(in.stack, name)
				out, err := in.inline(merged)
				in.stack = in.stack[:len(in.stack)-1]
				return out, err
			}
		}
		out := make(pyjson.Object, len(n))
		for i, m := range n {
			v, err := in.inline(m.Value)
			if err != nil {
				return nil, err
			}
			out[i] = pyjson.Member{Key: m.Key, Value: v}
		}
		return out, nil
	case []any:
		out := make([]any, len(n))
		for i, v := range n {
			w, err := in.inline(v)
			if err != nil {
				return nil, err
			}
			out[i] = w
		}
		return out, nil
	}
	return node, nil
}

// ─── Arguments ───────────────────────────────────────────────────────────────

// decodeArguments reads a call's arguments (a JSON object; nil or empty is
// {}) into ptr as pydantic's model_validate reads the dict json.loads makes
// of them: pydantic's lax mode, by the root package's reader (the rules
// voqalize.AppEvents.Parse lists: "2" is 2, 2.0 is 2, "true" is true, …), a
// required field (no omitempty, no omitzero) present, a value of a type with
// a JSONSchemaEnum method one of its values (Python's Literal), keys matched
// exactly (case included), an unknown key ignored (a plain BaseModel; an
// Action or AppEvent argument type refuses it, extra="forbid"). A refusal is
// an *ArgumentsError.
func decodeArguments(raw json.RawMessage, ptr any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage("{}")
	}
	t := reflect.TypeOf(ptr).Elem()
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	tree, err := pyjson.Parse(raw)
	if err != nil {
		return &ArgumentsError{Type: t, Err: fmt.Errorf("arguments are not JSON: %w", err), notObject: true}
	}
	if _, ok := tree.(pyjson.Object); !ok {
		return &ArgumentsError{Type: t, Err: fmt.Errorf("arguments must be a JSON object, got %s", raw), notObject: true}
	}
	if err := laxhook.Decode(raw, ptr); err != nil {
		return &ArgumentsError{Type: t, Err: err}
	}
	return nil
}
