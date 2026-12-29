package voicehook

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/voqalize/voqalize-go/internal/laxhook"
	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// Declared is what voice.NewTool read of a tool's types when it was called: the
// schema of its argument model as pydantic writes it, $defs and all
// (Tool.Parameters has them written out in place), and of its result.
type Declared interface {
	// ArgsSchema is the argument type's, nil when it has no JSON fields.
	ArgsSchema() json.RawMessage
	// Once returns what make returned the first time it was asked for key, so
	// that a layer builds its own form of a tool once and not on every turn.
	Once(key string, make func() (json.RawMessage, error)) (json.RawMessage, error)
}

// DeclaredOf returns what NewTool read for tool, a voice.Tool; nil for one
// built by hand, or whose Args or Result is another type's now. Package voice
// sets it.
var DeclaredOf func(tool any) Declared

// ResultSchema is the schema of a function's result type as google-genai writes
// it (response_json_schema): pydantic's model_json_schema() for a struct (a
// model), {"type": "null"} for struct{} (Python's -> None), and
// TypeAdapter(rt).json_schema() for anything else, which is the schema a field
// of that type has, without the field's title, its $defs on top.
func ResultSchema(rt reflect.Type) (any, error) {
	base := rt
	for base.Kind() == reflect.Pointer {
		base = base.Elem()
	}
	switch {
	case base.Kind() == reflect.Struct && base.NumField() == 0:
		return pyjson.Object{{Key: "type", Value: "null"}}, nil
	case rt.Kind() == reflect.Struct && rt.Name() != "":
		return schemaTree(rt)
	}
	tree, err := schemaTree(reflect.StructOf([]reflect.StructField{{Name: "V", Type: rt, Tag: `json:"v"`}}))
	if err != nil {
		return nil, err
	}
	obj, _ := tree.(pyjson.Object)
	props, _ := obj.Get("properties")
	fields, _ := props.(pyjson.Object)
	v, _ := fields.Get("v")
	field, ok := v.(pyjson.Object)
	if !ok {
		return nil, fmt.Errorf("no schema for %s", rt)
	}
	out := pyjson.Object{}
	if defs, ok := obj.Get("$defs"); ok {
		out = append(out, pyjson.Member{Key: "$defs", Value: defs})
	}
	for _, m := range field {
		if m.Key != "title" {
			out = append(out, m)
		}
	}
	return out, nil
}

func schemaTree(rt reflect.Type) (any, error) {
	raw, err := laxhook.ToolSchema(rt, true)
	if err != nil {
		return nil, err
	}
	return pyjson.Parse(raw)
}
