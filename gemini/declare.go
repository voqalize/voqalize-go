package gemini

import (
	"cmp"
	"encoding/json"
	"fmt"
	"reflect"
	"sync"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go/internal/laxhook"
	"github.com/voqalize/voqalize-go/internal/pyjson"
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
// Two signatures have no Go form: a model parameter that itself has a default
// (args: SayArgs = NO_SAY), which Python does not list as required, is
// required here; and a model with no fields is declared as no parameter.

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
		params, err := argsSchema(reflect.TypeOf(t.Args), paramOf(t))
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", t.Name, err)
		}
		d.ParametersJsonSchema = params
		if t.Result == nil {
			// NewTool's Result is *new(R), nil only for an interface R:
			// Python's -> Any, whose schema is {}.
			d.ResponseJsonSchema = json.RawMessage(`{}`)
			break
		}
		resp, err := resultSchema(reflect.TypeOf(t.Result))
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", t.Name, err)
		}
		d.ResponseJsonSchema = resp
	case t.Args == nil && len(t.Parameters) > 0:
		d.ParametersJsonSchema = json.RawMessage(t.Parameters)
	}
	return d, nil
}

// schemaCache keeps each type's schema: a tool is declared on every turn, and
// a type's schema never changes.
var (
	argsCache   sync.Map // argsKey → json.RawMessage
	resultCache sync.Map // reflect.Type → json.RawMessage
)

type argsKey struct {
	rt    reflect.Type
	param string
}

// argsSchema is parameters_json_schema for a function whose one parameter,
// param, is the model rt: {"type": "object", "properties": {param: <schema
// without $defs>}, "$defs": <its $defs>, "required": [param]}, members in
// google-genai's order. For voice.FlatParams the properties are rt's own, as
// flatParams writes them.
func argsSchema(rt reflect.Type, param string) (json.RawMessage, error) {
	if v, ok := argsCache.Load(argsKey{rt, param}); ok {
		return v.(json.RawMessage), nil
	}
	tree, err := schemaTree(rt)
	if err != nil {
		return nil, err
	}
	defs, tree := takeDefs(tree)
	// _get_required_fields_from_json_schema: a parameter without a
	// "default" is required, and a model parameter has none.
	props, required := pyjson.Object{{Key: param, Value: tree}}, []any{param}
	if param == voice.FlatParams {
		props, required = flatParams(tree)
	}
	out := pyjson.Object{
		{Key: "type", Value: "object"},
		{Key: "properties", Value: props},
	}
	if defs != nil {
		out = append(out, pyjson.Member{Key: "$defs", Value: defs})
	}
	out = append(out, pyjson.Member{Key: "required", Value: required})
	raw, err := dump(out)
	if err != nil {
		return nil, err
	}
	argsCache.Store(argsKey{rt, param}, raw)
	return raw, nil
}

// flatParams is a model's fields as google-genai declares plain parameters: a
// TypeAdapter's schema of each, which has no title, its "default" added last;
// and the names of those without one.
func flatParams(model any) (pyjson.Object, []any) {
	obj, _ := model.(pyjson.Object)
	fields, _ := get(obj, "properties").(pyjson.Object)
	props, required := pyjson.Object{}, []any{}
	for _, f := range fields {
		s, _ := f.Value.(pyjson.Object)
		def, optional := s.Get("default")
		s = without(without(s, "title"), "default")
		if optional {
			s = append(s, pyjson.Member{Key: "default", Value: def})
		} else {
			required = append(required, f.Key)
		}
		props = append(props, pyjson.Member{Key: f.Key, Value: s})
	}
	return props, required
}

// resultSchema is response_json_schema for a function returning rt:
// pydantic's model_json_schema() for a struct (a model), {"type": "null"} for
// struct{} (Python's -> None), and TypeAdapter(rt).json_schema() for
// anything else — the schema JSONSchema gives a field of that type, without
// the field's title, its $defs on top.
func resultSchema(rt reflect.Type) (json.RawMessage, error) {
	if v, ok := resultCache.Load(rt); ok {
		return v.(json.RawMessage), nil
	}
	var tree any
	base := rt
	for base.Kind() == reflect.Pointer {
		base = base.Elem()
	}
	switch {
	case base.Kind() == reflect.Struct && base.NumField() == 0:
		tree = pyjson.Object{{Key: "type", Value: "null"}}
	case rt.Kind() == reflect.Struct && rt.Name() != "":
		t, err := schemaTree(rt)
		if err != nil {
			return nil, err
		}
		tree = t
	default:
		// One field of type rt, read back out: the schema a TypeAdapter
		// gives rt is the schema pydantic gives a field of that type, less
		// the field's title.
		wrap := reflect.StructOf([]reflect.StructField{{
			Name: "V", Type: rt, Tag: `json:"v"`,
		}})
		t, err := schemaTree(wrap)
		if err != nil {
			return nil, err
		}
		obj, _ := t.(pyjson.Object)
		props, _ := get(obj, "properties").(pyjson.Object)
		field, _ := get(props, "v").(pyjson.Object)
		if field == nil {
			return nil, fmt.Errorf("no schema for %s", rt)
		}
		field = without(field, "title")
		if defs := get(obj, "$defs"); defs != nil {
			field = append(pyjson.Object{{Key: "$defs", Value: defs}}, field...)
		}
		tree = field
	}
	raw, err := dump(tree)
	if err != nil {
		return nil, err
	}
	resultCache.Store(rt, raw)
	return raw, nil
}

// schemaTree is the schema pydantic writes for the model a tool takes, as an
// ordered tree: voqalize.JSONSchema's, with a type that has a JSONSchemaEnum
// method a Literal and extra keys refused only by an action or an event.
func schemaTree(rt reflect.Type) (any, error) {
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	raw, err := laxhook.ToolSchema(rt)
	if err != nil {
		return nil, err
	}
	return pyjson.Parse(raw)
}

// takeDefs splits a schema's $defs off (google-genai lifts a parameter's $defs
// to the top of parameters_json_schema).
func takeDefs(tree any) (defs, rest any) {
	obj, ok := tree.(pyjson.Object)
	if !ok {
		return nil, tree
	}
	d := get(obj, "$defs")
	if d == nil {
		return nil, tree
	}
	return d, without(obj, "$defs")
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
