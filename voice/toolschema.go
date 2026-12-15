package voice

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/voqalize/voqalize-go"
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

var (
	rawMessageType      = reflect.TypeFor[json.RawMessage]()
	wireJSONType        = reflect.TypeFor[wire.JSON]()
	timeType            = reflect.TypeFor[time.Time]()
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
	enumType            = reflect.TypeFor[interface{ JSONSchemaEnum() []any }]()
)

// decodeArguments reads a call's arguments (a JSON object; nil or empty is
// {}) into ptr as pydantic validates a model: a required field (no
// omitempty, no omitzero) must be present, null only where the field takes
// it (a pointer or an interface), a value of an enum type one of its
// JSONSchemaEnum values; a key that names no field is ignored (keys match
// exactly, case included, as pydantic's do). Then encoding/json reads the
// cleaned object, refusing a value of the wrong JSON type.
func decodeArguments(raw json.RawMessage, ptr any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return fmt.Errorf("arguments are not JSON: %w", err)
	}
	if _, ok := tree.(map[string]any); !ok {
		return fmt.Errorf("arguments must be a JSON object, got %s", raw)
	}
	t := reflect.TypeOf(ptr).Elem()
	cleaned, err := clean(tree, t, typeName(t))
	if err != nil {
		return err
	}
	b, err := json.Marshal(cleaned)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, ptr); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) {
			return fmt.Errorf("%s: %s is not valid here, want %s", fieldPath(typeName(t), te.Field), te.Value, te.Type)
		}
		return err
	}
	return nil
}

func typeName(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Name() != "" {
		return t.Name()
	}
	return "arguments"
}

func fieldPath(top, field string) string {
	if field == "" {
		return top
	}
	return top + "." + field
}

// clean checks v (a decoded JSON value) against t and returns it with every
// key that names no field left out.
func clean(v any, t reflect.Type, loc string) (any, error) {
	for t.Kind() == reflect.Pointer {
		if v == nil {
			return nil, nil
		}
		t = t.Elem()
	}
	if v == nil {
		if t.Kind() == reflect.Interface || t == rawMessageType || t == wireJSONType {
			return nil, nil
		}
		return nil, fmt.Errorf("%s: null is not valid here, want %s", loc, t)
	}
	p := reflect.PointerTo(t)
	if p.Implements(enumType) {
		values := reflect.New(t).Interface().(interface{ JSONSchemaEnum() []any }).JSONSchemaEnum()
		got, _ := json.Marshal(v)
		for _, want := range values {
			if w, err := json.Marshal(want); err == nil && bytes.Equal(w, got) {
				return v, nil
			}
		}
		var ws []string
		for _, want := range values {
			w, _ := json.Marshal(want)
			ws = append(ws, string(w))
		}
		return nil, fmt.Errorf("%s: %s is not one of %s", loc, got, strings.Join(ws, ", "))
	}
	if t == timeType || p.Implements(jsonUnmarshalerType) || p.Implements(textUnmarshalerType) {
		return v, nil
	}
	switch t.Kind() {
	case reflect.Struct:
		obj, ok := v.(map[string]any)
		if !ok {
			return v, nil // encoding/json names the wrong type
		}
		out := map[string]any{}
		for _, f := range pyjson.Fields(t) {
			val, present := obj[f.Name]
			if !present {
				if !f.OmitEmpty && !f.OmitZero {
					return nil, fmt.Errorf("%s.%s: field required", loc, f.Name)
				}
				continue
			}
			if f.Quoted {
				out[f.Name] = val
				continue
			}
			c, err := clean(val, t.FieldByIndex(f.Index).Type, loc+"."+f.Name)
			if err != nil {
				return nil, err
			}
			out[f.Name] = c
		}
		return out, nil
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return v, nil
		}
		arr, ok := v.([]any)
		if !ok {
			return v, nil
		}
		out := make([]any, len(arr))
		for i, e := range arr {
			c, err := clean(e, t.Elem(), fmt.Sprintf("%s.%d", loc, i))
			if err != nil {
				return nil, err
			}
			out[i] = c
		}
		return out, nil
	case reflect.Map:
		obj, ok := v.(map[string]any)
		if !ok {
			return v, nil
		}
		out := make(map[string]any, len(obj))
		for k, e := range obj {
			c, err := clean(e, t.Elem(), loc+"."+k)
			if err != nil {
				return nil, err
			}
			out[k] = c
		}
		return out, nil
	}
	return v, nil
}
