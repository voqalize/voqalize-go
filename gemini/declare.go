package gemini

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go/internal/laxhook"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/voicehook"
	"github.com/voqalize/voqalize-go/voice"
)

// ─── Declarations ────────────────────────────────────────────────────────────
//
// Python hands google-genai each tool as a function and google-genai declares
// it with FunctionDeclaration.from_callable(use_json_schema=True)
// (_automatic_function_calling_util.parse_function_declaration_json_schema):
//
//   - name and description (the docstring, cleandoc'ed; "" without one);
//   - a function with parameters: parameters_json_schema = {"type": "object",
//     "properties": {<param>: <its schema>}, "$defs": <every param's $defs,
//     lifted>, "required": <the params with no "default">}, and
//     response_json_schema = the return annotation's schema (pydantic's
//     model_json_schema for a model, TypeAdapter(...).json_schema() for
//     anything else);
//   - a function with no parameters: neither schema.
//
// and merges every function into one types.Tool. A Voqalize tool takes one
// pydantic model, named args by every example; Go has no parameter names, so
// the one parameter is "args" here unless Tool.Param names it, its schema
// voqalize.JSONSchema(Tool.Args) and the response's voqalize.JSONSchema of
// Tool.Result. With voice.FlatParams each field of the model is a parameter.
//
// A model with no fields is an argument type that embeds voice.EmptyModel. One
// signature has no Go form: see package voice's known differences.

// paramOf is the name of a tool's one parameter on Gemini.
func paramOf(t voice.Tool) string { return cmp.Or(t.Param, "args") }

// takesArgs reports whether t is declared with the args parameter: a tool
// NewTool built whose argument type has fields. A tool of struct{} declares
// no parameters (Python's method with no parameter); a Tool built by hand
// (Args nil) is declared with its Parameters as they are.
func takesArgs(t voice.Tool) bool {
	if t.Args == nil {
		return false
	}
	rt := reflect.TypeOf(t.Args)
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	return !(rt.Kind() == reflect.Struct && rt.NumField() == 0)
}

// declare returns t as google-genai declares the equivalent Python tool.
func declare(t voice.Tool) (*genai.FunctionDeclaration, error) {
	d := &genai.FunctionDeclaration{Name: t.Name, Description: t.Description}
	switch {
	case takesArgs(t):
		params, err := argsSchema(t)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", t.Name, err)
		}
		d.ParametersJsonSchema = params
		d.ResponseJsonSchema = responseSchema(t)
	case t.Args == nil && len(t.Parameters) > 0:
		d.ParametersJsonSchema = json.RawMessage(t.Parameters)
	}
	return d, nil
}

// argsSchema is t's parameters_json_schema: what voice.NewTool read of the
// argument type, put in a declaration once per tool.
func argsSchema(t voice.Tool) (json.RawMessage, error) {
	param := paramOf(t)
	rt := reflect.TypeOf(t.Args)
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	if d := voicehook.DeclaredOf(t); d != nil && d.ArgsSchema() != nil {
		return d.Once("args "+param, func() (json.RawMessage, error) { return parameters(rt, d.ArgsSchema(), param) })
	}
	raw, err := laxhook.ToolSchema(rt, false)
	if err != nil {
		return nil, err
	}
	return parameters(rt, raw, param)
}

// parameters is parameters_json_schema for a function whose one parameter,
// param, is the model of schema raw (type rt): {"type": "object",
// "properties": {param: <schema without $defs>}, "$defs": <its $defs>,
// "required": [param]}, members in google-genai's order. For voice.FlatParams
// the properties are the model's own, as flatParams writes them.
func parameters(rt reflect.Type, raw []byte, param string) (json.RawMessage, error) {
	return rewritten(rt, "arg "+param, raw, func(tree any) (json.RawMessage, error) { return parametersOf(tree, param) })
}

func parametersOf(tree any, param string) (json.RawMessage, error) {
	defs, tree := takeDefs(tree)
	// _get_required_fields_from_json_schema: a parameter without a
	// "default" is required, and a model parameter has none.
	props, required := pyjson.Object{{Key: param, Value: tree}}, []any{param}
	if param == voice.FlatParams {
		props, defs, required = flatParams(tree, defs)
	}
	out := pyjson.Object{
		{Key: "type", Value: "object"},
		{Key: "properties", Value: props},
	}
	if len(defs) > 0 {
		out = append(out, pyjson.Member{Key: "$defs", Value: defs})
	}
	return dump(append(out, pyjson.Member{Key: "required", Value: required}))
}

// flatParams is a model's fields as google-genai declares plain parameters,
// each with a schema of its own: a TypeAdapter's, which has no title, or for a
// parameter that is a model the model's, in place. Its "default" is added last.
// Then the $defs those schemas still refer to, parameter by parameter, and the
// names google-genai requires: those with a schema that says anything, and no
// default (a parameter of type Any is left out, though Python's call fails
// without it).
func flatParams(model any, defs pyjson.Object) (props, used pyjson.Object, required []any) {
	obj, _ := model.(pyjson.Object)
	if ref, ok := get(obj, "$ref").(string); ok { // a model that reaches itself
		obj, _ = get(defs, strings.TrimPrefix(ref, defsPrefix)).(pyjson.Object)
	}
	fields, _ := get(obj, "properties").(pyjson.Object)
	props, required = pyjson.Object{}, []any{}
	for _, f := range fields {
		s, _ := f.Value.(pyjson.Object)
		def, optional := s.Get("default")
		s = without(without(s, "title"), "default")
		if ref, ok := get(s, "$ref").(string); ok {
			name := strings.TrimPrefix(ref, defsPrefix)
			model, _ := get(defs, name).(pyjson.Object)
			if !slices.Contains(refs(model, defs, nil), name) {
				s = merged(model, without(s, "$ref"))
			}
		}
		below := refs(s, defs, nil)
		slices.Sort(below)
		for _, name := range below {
			if _, ok := used.Get(name); !ok {
				used = append(used, pyjson.Member{Key: name, Value: get(defs, name)})
			}
		}
		if optional {
			s = append(s, pyjson.Member{Key: "default", Value: def})
		} else if len(s) > 0 {
			required = append(required, f.Key)
		}
		props = append(props, pyjson.Member{Key: f.Key, Value: s})
	}
	return props, used, required
}

const defsPrefix = "#/$defs/"

// refs adds to found the $defs that schema node n reaches.
func refs(n any, defs pyjson.Object, found []string) []string {
	switch n := n.(type) {
	case []any:
		for _, v := range n {
			found = refs(v, defs, found)
		}
	case pyjson.Object:
		for _, m := range n {
			ref, ok := m.Value.(string)
			if m.Key != "$ref" || !ok || !strings.HasPrefix(ref, defsPrefix) {
				if m.Key != "default" {
					found = refs(m.Value, defs, found)
				}
				continue
			}
			if name := strings.TrimPrefix(ref, defsPrefix); !slices.Contains(found, name) {
				found = refs(get(defs, name), defs, append(found, name))
			}
		}
	}
	return found
}

// merged is schema with more's members on top, its keys sorted.
func merged(schema, more pyjson.Object) pyjson.Object {
	for _, m := range more {
		schema = without(schema, m.Key)
	}
	out := append(slices.Clone(schema), more...)
	slices.SortFunc(out, func(a, b pyjson.Member) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// responseSchema is t's response_json_schema. It never fails a turn: NewTool has
// refused a result type that can never be sent, and a Tool built by hand with one
// is declared to return anything.
func responseSchema(t voice.Tool) json.RawMessage {
	rt := reflect.TypeOf(t.Result)
	if rt == nil {
		// NewTool's Result is *new(R), nil only for an interface R:
		// Python's -> Any, whose schema is {}.
		return anything
	}
	read := func() (json.RawMessage, error) { return resultSchema(rt) }
	raw, err := json.RawMessage(nil), error(nil)
	if d := voicehook.DeclaredOf(t); d != nil {
		raw, err = d.Once("result", read)
	} else {
		raw, err = read()
	}
	if err != nil {
		return anything
	}
	return raw
}

// resultSchema is the schema of a function's result type as google-genai writes
// it (response_json_schema): pydantic's model_json_schema() for a struct (a
// model), {"type": "null"} for struct{} (Python's -> None), and
// TypeAdapter(rt).json_schema() for anything else, which is the schema a field
// of that type has, without the field's title, its $defs on top. So is that of
// a struct that writes itself (time.Time, a json.Marshaler).
func resultSchema(rt reflect.Type) (json.RawMessage, error) {
	if err := pyjson.CanWrite(rt); err != nil {
		return nil, err
	}
	base := rt
	for base.Kind() == reflect.Pointer {
		base = base.Elem()
	}
	own := pyjson.WritesItself(base) // whatever its fields are
	if !own && base.Kind() == reflect.Struct && base.NumField() == 0 {
		return json.RawMessage(`{"type":"null"}`), nil
	}
	if !own && rt.Kind() == reflect.Struct && rt.Name() != "" {
		raw, err := laxhook.ToolSchema(rt, true)
		if err != nil {
			return nil, err
		}
		return rewritten(rt, "", raw, func(tree any) (json.RawMessage, error) { return dump(tree) })
	}
	field := reflect.StructOf([]reflect.StructField{{Name: "V", Type: rt, Tag: `json:"v"`}})
	raw, err := laxhook.ToolSchema(field, true)
	if err != nil {
		return nil, err
	}
	return rewritten(rt, "", raw, func(tree any) (json.RawMessage, error) {
		defs, tree := takeDefs(tree)
		obj, _ := tree.(pyjson.Object)
		fields, _ := get(obj, "properties").(pyjson.Object)
		v, ok := get(fields, "v").(pyjson.Object)
		if !ok {
			return nil, fmt.Errorf("no schema for %s", rt)
		}
		out := pyjson.Object{}
		if len(defs) > 0 {
			out = append(out, pyjson.Member{Key: "$defs", Value: defs})
		}
		return dump(append(out, without(v, "title")...))
	})
}

// written is the last declaration made of a type's schema.
type written struct{ from, to []byte }

// writtenKey is that type, and what it was declared as: the result, "", or a
// parameter, "arg " and its name.
type writtenKey struct {
	t     reflect.Type
	param string
}

var lastWritten sync.Map // writtenKey → written

// rewritten returns what write makes of schema raw. A brain that builds its
// tools anew on every turn gets the last answer again as long as the types say
// the same.
func rewritten(t reflect.Type, param string, raw []byte, write func(tree any) (json.RawMessage, error)) (json.RawMessage, error) {
	key := writtenKey{t, param}
	if last, ok := lastWritten.Load(key); ok && bytes.Equal(last.(written).from, raw) {
		return last.(written).to, nil
	}
	tree, err := pyjson.Parse(raw)
	if err != nil {
		return nil, err
	}
	out, err := write(tree)
	if err != nil {
		return nil, err
	}
	lastWritten.Store(key, written{raw, out})
	return out, nil
}

var anything = json.RawMessage(`{}`)

// takeDefs splits a schema's $defs off (google-genai lifts a parameter's $defs
// to the top of parameters_json_schema).
func takeDefs(tree any) (defs pyjson.Object, rest any) {
	obj, ok := tree.(pyjson.Object)
	if !ok {
		return nil, tree
	}
	defs, _ = get(obj, "$defs").(pyjson.Object)
	return defs, without(obj, "$defs")
}

func get(o pyjson.Object, key string) any {
	v, _ := o.Get(key)
	return v
}

func without(o pyjson.Object, key string) pyjson.Object {
	out := make(pyjson.Object, 0, len(o))
	for _, m := range o {
		if m.Key != key {
			out = append(out, m)
		}
	}
	return out
}

// dump writes a tree as JSON text, keeping its member order (the order
// google-genai sends).
func dump(tree any) (json.RawMessage, error) {
	b, err := pyjson.DumpWith(tree, pyjson.DumpOptions{Compact: true, NoASCII: true})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}
