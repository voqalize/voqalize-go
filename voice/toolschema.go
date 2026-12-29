package voice

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/voqalize/voqalize-go/internal/laxhook"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/voicehook"
	"github.com/voqalize/voqalize-go/wire"
)

// A tool's declaration and its arguments (Python's _portable.declare,
// _schema and Tool.call).

// emptyParameters is the schema of a tool that takes no arguments, as Python's
// declare writes it.
var emptyParameters = wire.JSON(`{"type": "object", "properties": {}, "additionalProperties": false}`)

// toolParameters returns the parameters schema of argument type t, as
// Python's _portable._schema writes the schema of the equivalent pydantic
// model, and that schema as it was before its $defs were written out. The
// latter is nil when the tool takes no arguments at all: a struct with no JSON
// fields is Python's tool with no parameter: the empty object, and its
// arguments are never read; one that embeds EmptyModel is a model with no fields.
func toolParameters(t reflect.Type) (wire.JSON, []byte, error) {
	st := t
	if st.Kind() == reflect.Pointer {
		st = st.Elem()
	}
	if st.Kind() != reflect.Struct {
		return nil, nil, fmt.Errorf("the argument type must be a struct; got %s", t)
	}
	if len(pyjson.Fields(st)) == 0 && !embedsEmptyModel(st) {
		return emptyParameters, nil, nil
	}
	raw, err := laxhook.ToolSchema(st, false)
	if err != nil {
		return nil, nil, err
	}
	tree, err := pyjson.Parse(raw)
	if err != nil {
		return nil, nil, err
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
		return nil, nil, err
	}
	obj, _ := out.(pyjson.Object)
	obj = without(obj, "title")
	if _, ok := obj.Get("properties"); !ok {
		obj = append(obj, pyjson.Member{Key: "properties", Value: pyjson.Object{}})
	}
	b, err := pyjson.Dump(obj)
	if err != nil {
		return nil, nil, err
	}
	return wire.JSON(b), raw, nil
}

// declared is voicehook.Declared.
type declared struct {
	argsType, resultType reflect.Type
	args                 []byte

	mu   sync.Mutex
	made map[string]json.RawMessage
}

func (d *declared) ArgsSchema() json.RawMessage { return d.args }

func (d *declared) Once(key string, make func() (json.RawMessage, error)) (json.RawMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if raw, ok := d.made[key]; ok {
		return raw, nil
	}
	raw, err := make()
	if err != nil {
		return nil, err
	}
	if d.made == nil {
		d.made = map[string]json.RawMessage{}
	}
	d.made[key] = raw
	return raw, nil
}

func init() {
	voicehook.DeclaredOf = func(tool any) voicehook.Declared {
		if t, ok := tool.(Tool); ok && t.declared != nil && reflect.TypeOf(t.Args) == t.declared.argsType &&
			reflect.TypeOf(t.Result) == t.declared.resultType {
			return t.declared
		}
		return nil
	}
}

// resultChecks are the result types already checked: reflect.Type → error.
var resultChecks sync.Map

// checkResult fails for a result type that no provider can declare.
func checkResult(t reflect.Type) error {
	if done, ok := resultChecks.Load(t); ok {
		err, _ := done.(error)
		return err
	}
	_, err := voicehook.ResultSchema(t)
	resultChecks.Store(t, err)
	return err
}

func embedsEmptyModel(st reflect.Type) bool {
	for i := range st.NumField() {
		if f := st.Field(i); f.Anonymous && f.Type == reflect.TypeFor[EmptyModel]() {
			return true
		}
	}
	return false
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
// required field (no omitempty, omitzero or default) present, a missing one
// with a default given it, a value within its limits tag, a value of a type with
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
