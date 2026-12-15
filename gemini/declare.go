package gemini

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/pystr"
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
// the one parameter is "args" here, its schema voqalize.JSONSchema(Tool.Args)
// and the response's voqalize.JSONSchema of Tool.Result.

// argsParam is the name of a tool's one parameter on Gemini.
const argsParam = "args"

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
		params, err := argsSchema(reflect.TypeOf(t.Args))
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
	argsCache   sync.Map // reflect.Type → json.RawMessage
	resultCache sync.Map // reflect.Type → json.RawMessage
)

// argsSchema is parameters_json_schema for a function whose one parameter,
// args, is the model rt: {"type": "object", "properties": {"args": <schema
// without $defs>}, "$defs": <its $defs>, "required": ["args"]}, members in
// google-genai's order.
func argsSchema(rt reflect.Type) (json.RawMessage, error) {
	if v, ok := argsCache.Load(rt); ok {
		return v.(json.RawMessage), nil
	}
	tree, err := schemaTree(reflect.New(rt).Elem().Interface())
	if err != nil {
		return nil, err
	}
	tree = asPydantic(tree, rt)
	defs, tree := takeDefs(tree)
	out := pyjson.Object{
		{Key: "type", Value: "object"},
		{Key: "properties", Value: pyjson.Object{{Key: argsParam, Value: tree}}},
	}
	if defs != nil {
		out = append(out, pyjson.Member{Key: "$defs", Value: defs})
	}
	// _get_required_fields_from_json_schema: a parameter without a
	// "default" is required, and a model parameter has none.
	out = append(out, pyjson.Member{Key: "required", Value: []any{argsParam}})
	raw, err := dump(out)
	if err != nil {
		return nil, err
	}
	argsCache.Store(rt, raw)
	return raw, nil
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
		t, err := schemaTree(reflect.New(rt).Elem().Interface())
		if err != nil {
			return nil, err
		}
		tree = asPydantic(t, rt)
	default:
		// One field of type rt, read back out: the schema a TypeAdapter
		// gives rt is the schema pydantic gives a field of that type, less
		// the field's title.
		wrap := reflect.StructOf([]reflect.StructField{{
			Name: "V", Type: rt, Tag: `json:"v"`,
		}})
		t, err := schemaTree(reflect.New(wrap).Elem().Interface())
		if err != nil {
			return nil, err
		}
		obj, _ := asPydantic(t, wrap).(pyjson.Object)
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

// asPydantic turns voqalize.JSONSchema's schema of rt into the schema
// pydantic writes for the model a Voqalize tool takes, under the mapping
// package voice documents for tool arguments:
//
//   - A named type with a JSONSchemaEnum method is a Python Literal
//     (voice.NewTool), which pydantic writes in place — {"enum": [...],
//     "type": ...} with the field's own title — where JSONSchema writes an
//     Enum's {"$ref"} to a $defs entry. Every such $ref is written out and
//     the enum's $defs entry dropped (and $defs with it, when nothing else
//     is left there).
//   - A struct is a pydantic BaseModel, which allows extra keys: JSONSchema's
//     top-level "additionalProperties": false (Python's Action and AppEvent
//     forbid them) stays only on a type that is one (an ActionName or
//     EventName method); nested types already follow that rule.
func asPydantic(tree any, rt reflect.Type) any {
	obj, ok := tree.(pyjson.Object)
	if !ok {
		return tree
	}
	if !isActionOrEvent(rt) {
		if v, ok := obj.Get("additionalProperties"); ok && v == false {
			obj = without(obj, "additionalProperties")
		}
	}
	defs, _ := get(obj, "$defs").(pyjson.Object)
	enums := map[string]pyjson.Object{}
	for _, m := range defs {
		if d, ok := m.Value.(pyjson.Object); ok {
			if _, isEnum := d.Get("enum"); isEnum {
				enums["#/$defs/"+m.Key] = d
			}
		}
	}
	if len(enums) == 0 {
		return obj
	}
	out := inlineEnums(obj, enums).(pyjson.Object)
	if defs != nil {
		var kept pyjson.Object
		for _, m := range defs {
			if _, isEnum := enums["#/$defs/"+m.Key]; !isEnum {
				kept = append(kept, pyjson.Member{Key: m.Key, Value: inlineEnums(m.Value, enums)})
			}
		}
		out = without(out, "$defs")
		if len(kept) > 0 {
			out = append(pyjson.Object{{Key: "$defs", Value: kept}}, out...)
		}
	}
	return out
}

func isActionOrEvent(rt reflect.Type) bool {
	for _, t := range []reflect.Type{rt, reflect.PointerTo(rt)} {
		if _, ok := t.MethodByName("ActionName"); ok {
			return true
		}
		if _, ok := t.MethodByName("EventName"); ok {
			return true
		}
	}
	return false
}

// inlineEnums writes out every $ref to an enum def below node (the $defs
// member excepted), and titles a property whose schema it wrote out as
// pydantic titles a Literal field.
func inlineEnums(node any, enums map[string]pyjson.Object) any {
	switch x := node.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = inlineEnums(e, enums)
		}
		return out
	case pyjson.Object:
		if ref, ok := x.Get("$ref"); ok {
			if def, ok := enums[fmt.Sprint(ref)]; ok {
				return literal(def, without(x, "$ref"))
			}
		}
		out := make(pyjson.Object, 0, len(x))
		for _, m := range x {
			v := m.Value
			switch {
			case m.Key == "$defs":
			case m.Key == "properties":
				if props, ok := v.(pyjson.Object); ok {
					np := make(pyjson.Object, 0, len(props))
					for _, p := range props {
						ps := inlineEnums(p.Value, enums)
						if po, ok := ps.(pyjson.Object); ok && refersToEnum(p.Value, enums) {
							if _, titled := po.Get("title"); !titled {
								po = sortedObject(append(po, pyjson.Member{Key: "title", Value: pystr.FieldTitle(p.Key)}))
							}
							ps = po
						}
						np = append(np, pyjson.Member{Key: p.Key, Value: ps})
					}
					v = np
				}
			default:
				v = inlineEnums(v, enums)
			}
			out = append(out, pyjson.Member{Key: m.Key, Value: v})
		}
		return out
	}
	return node
}

// refersToEnum reports whether a property's schema is an enum $ref, or an
// anyOf holding one (an optional Literal): the cases JSONSchema leaves the
// field's title off.
func refersToEnum(node any, enums map[string]pyjson.Object) bool {
	obj, ok := node.(pyjson.Object)
	if !ok {
		return false
	}
	if ref, ok := obj.Get("$ref"); ok {
		_, isEnum := enums[fmt.Sprint(ref)]
		return isEnum
	}
	if alts, ok := obj.Get("anyOf"); ok {
		if list, ok := alts.([]any); ok {
			for _, e := range list {
				if refersToEnum(e, enums) {
					return true
				}
			}
		}
	}
	return false
}

// literal is an enum def written in place of a $ref: pydantic's Literal
// schema (the def's values and type, no title of its own), the $ref node's
// other keys on top, keys sorted as pydantic sorts them.
func literal(def, siblings pyjson.Object) pyjson.Object {
	out := pyjson.Object{}
	for _, m := range without(def, "title") {
		if _, over := siblings.Get(m.Key); !over {
			out = append(out, m)
		}
	}
	return sortedObject(append(out, siblings...))
}

func sortedObject(o pyjson.Object) pyjson.Object {
	out := slices.Clone(o)
	slices.SortStableFunc(out, func(a, b pyjson.Member) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// schemaTree is voqalize.JSONSchema(v) as an ordered tree.
func schemaTree(v any) (any, error) {
	raw, err := voqalize.JSONSchema(v)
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
