package voqalize

import (
	"encoding"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// JSONSchema returns the JSON Schema of an Action or AppEvent type: the
// schema Python's Model.model_json_schema() returns for the equivalent
// pydantic model, byte for byte as json.dumps writes it. Pass a value of the
// type (its zero value will do: ShowTable{} or (*ShowTable)(nil)). Use it to
// describe your app contract to other tools, or an action as an LLM tool's
// parameters.
//
// The type is read at run time (reflect), the way encoding/json reads it:
//
//   - The schema is an object: "title" the type name, "properties" its JSON
//     fields in encoding/json's order and names (json tags; embedded structs
//     flattened), "required" every field whose json tag says neither
//     omitempty nor omitzero (the rule NewAppEvents reads events by), and
//     "additionalProperties": false, as Python's Action and AppEvent forbid
//     extra keys. A field that may be left out has a "default": the value a
//     decoded event holds when the key is missing (null for a pointer or an
//     interface, [] and {} for a slice and a map, its zero value otherwise;
//     none for a struct, as pydantic writes none for a default_factory).
//   - A field's "title" is pydantic's: its JSON name in Python's str.title()
//     with _ as a space (by_id → "By Id"), left out when the field is a named
//     struct or an enum, possibly a pointer to one (the def has its title).
//   - Named structs (and enums) a field reaches are "$defs" entries, keyed by
//     type name ("Box_Row_" for the generic Box[Row], titled "Box[Row]"),
//     referenced as {"$ref": "#/$defs/<name>"}; a type that reaches itself
//     makes the whole schema {"$defs": {...}, "$ref": ...}, as pydantic does.
//     Two types of one name are an error.
//   - *T is {"anyOf": [<T>, {"type": "null"}]}. string, bool, integer and
//     float kinds are "string", "boolean", "integer" and "number"; []T and
//     [N]T an array of T; []byte a string of format base64 (Base64Bytes);
//     map[K]V an object whose additionalProperties are V's schema (true for
//     any); any, json.RawMessage, wire.JSON and other json.Marshalers {};
//     encoding.TextMarshalers and ",string" fields "string"; time.Time a
//     string of format date-time; time.Duration "integer" (nanoseconds, as
//     encoding/json writes it); an anonymous struct an object with
//     additionalProperties true.
//   - Keys are sorted, as pydantic sorts them, except a "properties"' fields.
//
// Go has no run-time doc comments or constant lists, so two things the
// Python class says in its body are said with methods and a tag here (the
// static `voqalize types` reads doc comments and constants instead):
//
//   - A "description" comes from a JSONSchemaDescription() string method on
//     a struct or enum type (Python's docstring) and from a field's
//     `jsonschema:"..."` tag, its whole text (Field(description=...); the
//     convention of the MCP Go SDK's jsonschema package).
//   - An enum (Python's Enum) is a named string or number type with a
//     JSONSchemaEnum() []any method returning its values in order; it becomes
//     a def {"enum": [...], "title": <name>, "type": ...}.
//
// It fails when v is not a struct or a pointer to one, or reaches a type
// encoding/json cannot write (a channel, a func, a complex number).
func JSONSchema(v any) (wire.JSON, error) {
	t := reflect.TypeOf(v)
	if t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("voqalize: JSONSchema takes a struct or a pointer to one; got %T", v)
	}
	g := &schemaGen{top: t, defs: schemaDefs{}, owner: map[string]reflect.Type{}}
	top, err := g.structSchema(t, true)
	if err != nil {
		return nil, err
	}
	if g.topRef {
		g.defs[g.name(t)] = top
		top = map[string]any{"$ref": "#/$defs/" + g.name(t)}
	}
	if len(g.defs) > 0 {
		top["$defs"] = g.defs
	}
	b, err := pyjson.Dump(sortedTree(top))
	if err != nil {
		return nil, err
	}
	return wire.JSON(b), nil
}

// schemaGen converts Go types into schema nodes: map[string]any (keys sorted
// on output), a "properties" value being a pyjson.Object (order kept).
type schemaGen struct {
	top    reflect.Type
	topRef bool // the top type reaches itself
	defs   schemaDefs
	owner  map[string]reflect.Type // def name -> its type
}

// schemaDefs is "$defs": keyed by def name, so no key is a keyword.
type schemaDefs map[string]any

type schemaDescriber interface{ JSONSchemaDescription() string }

type schemaEnum interface{ JSONSchemaEnum() []any }

var (
	timeType        = reflect.TypeFor[time.Time]()
	durationType    = reflect.TypeFor[time.Duration]()
	jsonNumberType  = reflect.TypeFor[json.Number]()
	rawMessageType  = reflect.TypeFor[json.RawMessage]()
	wireJSONType    = reflect.TypeFor[wire.JSON]()
	marshalerType   = reflect.TypeFor[json.Marshaler]()
	textMarshalType = reflect.TypeFor[encoding.TextMarshaler]()
)

// method returns t's (or *t's) implementation of interface I, if any.
func method[I any](t reflect.Type) (I, bool) {
	i, ok := reflect.New(t).Interface().(I)
	return i, ok
}

func implementsEither(t, iface reflect.Type) bool {
	return t.Implements(iface) || reflect.PointerTo(t).Implements(iface)
}

// schema converts t.
func (g *schemaGen) schema(t reflect.Type) (map[string]any, error) {
	switch t {
	case timeType:
		return map[string]any{"format": "date-time", "type": "string"}, nil
	case durationType:
		return map[string]any{"type": "integer"}, nil
	case jsonNumberType:
		return map[string]any{"type": "number"}, nil
	case rawMessageType, wireJSONType:
		return map[string]any{}, nil
	}
	if t.Name() != "" && t.Kind() != reflect.Struct {
		if e, ok := method[schemaEnum](t); ok {
			return g.enumDef(t, e)
		}
	}
	switch {
	case t.Kind() != reflect.Pointer && t.Kind() != reflect.Interface && implementsEither(t, marshalerType):
		return map[string]any{}, nil
	case t.Kind() != reflect.Pointer && t.Kind() != reflect.Interface && implementsEither(t, textMarshalType):
		return map[string]any{"type": "string"}, nil
	}
	switch t.Kind() {
	case reflect.Bool:
		return map[string]any{"type": "boolean"}, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return map[string]any{"type": "integer"}, nil
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}, nil
	case reflect.String:
		return map[string]any{"type": "string"}, nil
	case reflect.Interface:
		return map[string]any{}, nil
	case reflect.Pointer:
		inner, err := g.schema(t.Elem())
		if err != nil {
			return nil, err
		}
		return nullable(inner), nil
	case reflect.Slice:
		if e := t.Elem(); e.Kind() == reflect.Uint8 && !implementsEither(e, marshalerType) && !implementsEither(e, textMarshalType) {
			return map[string]any{"format": "base64", "type": "string"}, nil
		}
		fallthrough
	case reflect.Array:
		items, err := g.schema(t.Elem())
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": items, "type": "array"}, nil
	case reflect.Map:
		v, err := g.schema(t.Elem())
		if err != nil {
			return nil, err
		}
		var addl any = v
		if len(v) == 0 {
			addl = true
		}
		return map[string]any{"additionalProperties": addl, "type": "object"}, nil
	case reflect.Struct:
		if t.Name() == "" {
			return map[string]any{"additionalProperties": true, "type": "object"}, nil
		}
		if err := g.def(t, func() (map[string]any, error) { return g.structSchema(t, false) }); err != nil {
			return nil, err
		}
		return g.ref(t), nil
	}
	return nil, fmt.Errorf("voqalize: JSONSchema: %s cannot be sent as JSON", t)
}

// nullable is s | null: pydantic's anyOf for X | None.
func nullable(s map[string]any) map[string]any {
	if any_, ok := s["anyOf"].([]any); ok {
		for _, m := range any_ {
			if mm, ok := m.(map[string]any); ok && len(mm) == 1 && mm["type"] == "null" {
				return s // **T: still T | null
			}
		}
	}
	return map[string]any{"anyOf": []any{s, map[string]any{"type": "null"}}}
}

var genericQualifier = regexp.MustCompile(`[\w./-]*\.`)
var defNameSanitizer = regexp.MustCompile(`[^A-Za-z0-9_]+`)

// title is a named type's title: its name, a generic's type arguments
// without their package paths (Box[Row]).
func (g *schemaGen) title(t reflect.Type) string {
	name := t.Name()
	if i := strings.IndexByte(name, '['); i >= 0 {
		name = name[:i] + genericQualifier.ReplaceAllString(name[i:], "")
	}
	return name
}

// name is a named type's def key: its title with every run of characters
// other than letters, digits and _ as one _ (pydantic's Box_Row_).
func (g *schemaGen) name(t reflect.Type) string {
	return defNameSanitizer.ReplaceAllString(g.title(t), "_")
}

func (g *schemaGen) ref(t reflect.Type) map[string]any {
	return map[string]any{"$ref": "#/$defs/" + g.name(t)}
}

// def builds t's def on first use; a reference to the top type marks it
// recursive instead.
func (g *schemaGen) def(t reflect.Type, build func() (map[string]any, error)) error {
	if t == g.top {
		g.topRef = true
		return nil
	}
	name := g.name(t)
	if prev, ok := g.owner[name]; ok {
		if prev != t {
			return fmt.Errorf("voqalize: JSONSchema: two types are named %s (%s and %s); a schema needs one name per shape",
				name, prev, t)
		}
		return nil
	}
	g.owner[name] = t
	g.defs[name] = map[string]any{} // a placeholder, so a type can reach itself
	d, err := build()
	if err != nil {
		return err
	}
	g.defs[name] = d
	return nil
}

func (g *schemaGen) enumDef(t reflect.Type, e schemaEnum) (map[string]any, error) {
	err := g.def(t, func() (map[string]any, error) {
		var values []any
		for _, v := range e.JSONSchemaEnum() {
			tv, err := pyjson.ToTree(v)
			if err != nil {
				return nil, fmt.Errorf("voqalize: JSONSchema: %s's enum value %v: %w", t, v, err)
			}
			values = append(values, tv)
		}
		d := map[string]any{"enum": values, "title": g.title(t)}
		switch t.Kind() {
		case reflect.String:
			d["type"] = "string"
		case reflect.Float32, reflect.Float64:
			d["type"] = "number"
		case reflect.Bool:
			d["type"] = "boolean"
		default:
			d["type"] = "integer"
		}
		if desc, ok := method[schemaDescriber](t); ok {
			d["description"] = desc.JSONSchemaDescription()
		}
		return d, nil
	})
	if err != nil {
		return nil, err
	}
	return g.ref(t), nil
}

// structSchema is a named struct's model schema; top adds
// additionalProperties false (Python's Action and AppEvent forbid extras).
func (g *schemaGen) structSchema(t reflect.Type, top bool) (map[string]any, error) {
	props := pyjson.Object{}
	var required []any
	for _, f := range pyjson.Fields(t) {
		sf := t.FieldByIndex(f.Index)
		s, err := g.fieldSchema(sf.Type, f.Quoted)
		if err != nil {
			return nil, fmt.Errorf("%w (field %s.%s)", err, t.Name(), sf.Name)
		}
		if !refersToDef(s) {
			s["title"] = pyTitle(f.Name)
		}
		if desc := sf.Tag.Get("jsonschema"); desc != "" {
			s["description"] = desc
		}
		if f.OmitEmpty || f.OmitZero {
			if def, ok := zeroDefault(sf.Type, f.Quoted); ok {
				s["default"] = def
			}
		} else {
			required = append(required, f.Name)
		}
		props = append(props, pyjson.Member{Key: f.Name, Value: s})
	}
	d := map[string]any{"properties": props, "title": g.title(t), "type": "object"}
	if len(required) > 0 {
		d["required"] = required
	}
	if top {
		d["additionalProperties"] = false
	}
	if desc, ok := method[schemaDescriber](t); ok {
		d["description"] = desc.JSONSchemaDescription()
	}
	return d, nil
}

func (g *schemaGen) fieldSchema(t reflect.Type, quoted bool) (map[string]any, error) {
	if quoted {
		if t.Kind() == reflect.Pointer {
			return nullable(map[string]any{"type": "string"}), nil
		}
		return map[string]any{"type": "string"}, nil
	}
	return g.schema(t)
}

// refersToDef reports whether a field's schema is a def, possibly nullable:
// pydantic gives such a field no title of its own.
func refersToDef(s map[string]any) bool {
	if _, ok := s["$ref"]; ok {
		return true
	}
	any_, ok := s["anyOf"].([]any)
	if !ok || len(any_) != 2 {
		return false
	}
	first, _ := any_[0].(map[string]any)
	_, ok = first["$ref"]
	return ok
}

// zeroDefault is what a decoded value holds for a missing optional field of
// type t; false for a struct (pydantic writes no default_factory).
func zeroDefault(t reflect.Type, quoted bool) (any, bool) {
	switch t.Kind() {
	case reflect.Pointer, reflect.Interface:
		return nil, true
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 && t != rawMessageType && t != wireJSONType {
			return "", true // base64 of no bytes
		}
		if t == rawMessageType || t == wireJSONType {
			return nil, true
		}
		return []any{}, true
	case reflect.Map:
		return pyjson.Object{}, true
	case reflect.Struct:
		if t != timeType {
			return nil, false
		}
	}
	v, err := pyjson.ToTree(reflect.Zero(t).Interface())
	if err != nil {
		return nil, false
	}
	if quoted {
		if _, isString := v.(string); !isString || t.Kind() == reflect.String {
			b, err := pyjson.Dump(v)
			if err != nil {
				return nil, false
			}
			return string(b), true
		}
	}
	return v, true
}

// pyTitle is pydantic's field title: Python's str.title() of the name, each
// _ then a space.
func pyTitle(name string) string {
	var b strings.Builder
	prevCased := false
	for _, r := range name {
		cased := unicode.IsUpper(r) || unicode.IsLower(r) || unicode.IsTitle(r)
		switch {
		case cased && prevCased:
			r = unicode.ToLower(r)
		case cased:
			r = unicode.ToTitle(r)
		}
		prevCased = cased
		b.WriteRune(r)
	}
	return strings.ReplaceAll(b.String(), "_", " ")
}

// sortedTree turns schema nodes into a pyjson tree with every object's keys
// sorted, as pydantic sorts them, except the fields of "properties" and the
// contents of "default" and "enum" values.
func sortedTree(n any) any {
	switch n := n.(type) {
	case map[string]any:
		out := make(pyjson.Object, 0, len(n))
		for _, k := range slices.Sorted(maps.Keys(n)) {
			v := n[k]
			switch k {
			case "default", "enum":
			case "properties":
				props := v.(pyjson.Object)
				kept := make(pyjson.Object, len(props))
				for i, m := range props {
					kept[i] = pyjson.Member{Key: m.Key, Value: sortedTree(m.Value)}
				}
				v = kept
			default:
				v = sortedTree(v)
			}
			out = append(out, pyjson.Member{Key: k, Value: v})
		}
		return out
	case schemaDefs:
		out := make(pyjson.Object, 0, len(n))
		for _, k := range slices.Sorted(maps.Keys(n)) {
			out = append(out, pyjson.Member{Key: k, Value: sortedTree(n[k])})
		}
		return out
	case []any:
		out := make([]any, len(n))
		for i, v := range n {
			out[i] = sortedTree(v)
		}
		return out
	}
	return n
}
