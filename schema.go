package voqalize

import (
	"cmp"
	"encoding"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/voqalize/voqalize-go/internal/laxhook"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/pystr"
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
//     omitempty nor omitzero and that has no default or default_factory tag
//     (the rule NewAppEvents reads events by), and
//     "additionalProperties": false, as Python's Action and AppEvent forbid
//     extra keys. A field that may be left out has a "default": the value a
//     decoded event holds when the key is missing (null for a pointer or an
//     interface, [] and {} for a slice and a map, its zero value otherwise;
//     none for a struct, as pydantic writes none for a default_factory).
//   - A field's "title" is pydantic's: name.title().replace('_', ' ').strip()
//     of its JSON name, with Python's str.title() (by_id → "By Id", _u → "U",
//     x2y → "X2Y"), left out when the field is a named struct or an enum,
//     possibly a pointer to one (the def has its title).
//   - Named structs (and enums) a field reaches are "$defs" entries, keyed by
//     type name, referenced as {"$ref": "#/$defs/<name>"}; a type that
//     reaches itself makes the whole schema {"$defs": {...}, "$ref": ...}, as
//     pydantic does. Two types of one name are an error. An instantiated
//     generic is named as pydantic names the Python generic model, its type
//     arguments in Python's names: Box[string] is "Box[str]" (key
//     "Box_str_"), Box[[]int] "Box[list[int]]" ("Box_list_int__"),
//     Pair[int, *Row] "Pair[int, Union[Row, NoneType]]"; float64 is float,
//     map[string]V dict[str, V], []byte bytes, any Any, time.Time datetime.
//   - A nested struct that is itself an action or an event (it has an
//     ActionName or EventName method) has "additionalProperties": false in
//     its def, as a nested Python Action or AppEvent forbids extra keys; any
//     other nested struct allows them, as a plain BaseModel does.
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
//     convention of the MCP Go SDK's jsonschema package) or a method, below.
//   - An enum (Python's Enum) is a named string or number type with a
//     JSONSchemaEnum() []any method returning its values in order; it becomes
//     a def {"enum": [...], "title": <name>, "type": ...}. In a tool's
//     arguments (voice.NewTool) it is Python's Literal instead: written in
//     the field, under the field's title.
//
// # What a field's tags say
//
// Everything pydantic's Field(...) adds to a field is a struct tag, in
// Python's words. JSONSchema and voice.NewTool declare it, and
// [AppEvents.Parse] and a tool's arguments are read by it:
//
//		type AddToOrder struct {
//			Dish     string   `json:"dish" jsonschema:"The dish, as the menu names it."`
//			Quantity int      `json:"quantity" default:"1" limits:"ge=1,le=20"`
//			Course   Course   `json:"course" default:"main"`
//			Note     *string  `json:"note" default:"null"`
//			Extras   []string `json:"extras" default_factory:"[]" limits:"max_length=3"`
//			Total    int      `json:"total" jsonschema:"-"`
//		}
//
//	  - default:"…" makes a field optional for the sender and gives its value
//	    when it is left out: the text itself for a string field (a named one
//	    included), JSON for any other, null for a pointer's nil (so a *string
//	    cannot default to the text "null"). Without omitempty in the json tag,
//	    the field is still always written when the struct is dispatched: an
//	    action that is also a tool's arguments needs one type only.
//	  - default_factory:"…" is the same with nothing in the schema about the
//	    value, as pydantic writes Field(default_factory=list): [], {}, or any
//	    other JSON.
//	  - limits:"…" is a comma-separated list of ge, gt, le and lt for a
//	    number, min_length and max_length for a string (in characters), a
//	    []byte, a slice or a map. On a pointer they apply to a value that is
//	    not null. As in Python, a default is not checked against them.
//	  - jsonschema:"-" keeps a field out of the schema and out of what a sender
//	    may fill: the brain sets it (Python's computed_field).
//
// The tags act on what is decoded and declared, not on a struct built in Go,
// whose fields start at Go's zero values. A tag that cannot be read (a
// default its type cannot hold, an unknown limit) is an error here and from
// [NewAppEvents], and a panic from voice.NewTool.
//
// A description that has to be computed comes from a method instead of the
// tag, by JSON name, which wins over the tag:
//
//	func (Search) JSONSchemaFieldDescriptions() map[string]string {
//		return map[string]string{"brand": "One of: " + strings.Join(brands, ", ") + "."}
//	}
//
// It fails when v is not a struct or a pointer to one, or reaches a type
// encoding/json cannot write (a channel, a func, a complex number).
//
// # Differences from Python
//
// Equivalent types give the same schema except where Go cannot say what the
// Python class says:
//
//   - A float field's default:"1" is declared as 1 and sent as 1.0, where
//     Python keeps the int its default was written as and sends 1.
//   - time.Duration is "integer" nanoseconds, as encoding/json writes it,
//     where Python's timedelta is {"format": "duration", "type": "string"}
//     (ISO 8601). Send a duration as an integer number of seconds or
//     milliseconds in both SDKs to keep them alike.
//   - "additionalProperties": false is on the top type and on nested types
//     with an ActionName or EventName method only. A Go type marked an action
//     only statically (passed to Dispatch, or a //voqalize:action directive,
//     which `voqalize types` reads) is not known to be one at run time, so
//     as a nested type it allows extra keys.
//   - A named type argument of a generic is resolved through the types the
//     top type reaches; one no field reaches (a phantom type parameter) keeps
//     its Go name, so a named string type there is not written as str.
func JSONSchema(v any) (wire.JSON, error) {
	t := reflect.TypeOf(v)
	if t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("voqalize: JSONSchema takes a struct or a pointer to one; got %T", v)
	}
	return schemaText(&schemaGen{top: t})
}

func init() { laxhook.ToolSchema = toolSchema }

// toolSchema is laxhook.ToolSchema.
func toolSchema(t reflect.Type) ([]byte, error) { return schemaText(&schemaGen{top: t, tool: true}) }

// schemaText runs g on its top type.
func schemaText(g *schemaGen) (wire.JSON, error) {
	t := g.top
	g.defs, g.owner, g.reached = schemaDefs{}, map[string]reflect.Type{}, map[string]reflect.Type{}
	g.reach(t)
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
	// tool writes the schema of a tool's argument model (laxhook.ToolSchema)
	// instead of an action's or an event's.
	tool  bool
	defs  schemaDefs
	owner map[string]reflect.Type // def name -> its type
	// reached are the named types the top type reaches, by package path
	// and name (see generic).
	reached map[string]reflect.Type
}

// schemaDefs is "$defs": keyed by def name, so no key is a keyword.
type schemaDefs map[string]any

type schemaDescriber interface{ JSONSchemaDescription() string }

type schemaFieldDescriber interface {
	JSONSchemaFieldDescriptions() map[string]string
}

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
			if g.tool {
				return g.literalSchema(t, e)
			}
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

// title is a named type's title: its name, or for an instantiated generic
// pydantic's Name[A, B], each type argument named as Python names the
// equivalent type (string str, float64 float, []int list[int], *T
// Union[T, NoneType]: pyName).
func (g *schemaGen) title(t reflect.Type) string {
	base, args := g.generic(t)
	if args == nil {
		return base
	}
	return pystr.GenericTitle(base, args)
}

// name is a named type's def key: pydantic's normalized Name[A,B] (Box_str_,
// Box_list_int__).
func (g *schemaGen) name(t reflect.Type) string {
	base, args := g.generic(t)
	return pystr.DefKey(base, args)
}

// generic splits a named type's name into the name and its type arguments
// as Python names (nil when not generic). reflect gives only the text of
// the arguments, so a named argument is resolved by the types the top type
// reaches (any argument a field uses); others keep their own name.
func (g *schemaGen) generic(t reflect.Type) (string, []string) {
	name := t.Name()
	i := strings.IndexByte(name, '[')
	if i < 0 {
		return name, nil
	}
	p := &typeArgParser{g: g, s: name, i: i + 1}
	var args []string
	for p.i < len(p.s) && p.s[p.i] != ']' {
		args = append(args, p.parse())
		if p.i < len(p.s) && p.s[p.i] == ',' {
			p.i++
		}
	}
	return name[:i], args
}

// pyName is the Python name of the type pydantic would see for t, as a
// generic model's name spells its type arguments.
func (g *schemaGen) pyName(t reflect.Type) string {
	switch t {
	case timeType:
		return pystr.Datetime
	case durationType:
		return pystr.Int
	case jsonNumberType:
		return pystr.Float
	case rawMessageType, wireJSONType:
		return pystr.Any
	}
	if t.Name() != "" && t.Kind() != reflect.Struct {
		if _, ok := method[schemaEnum](t); ok {
			return g.title(t)
		}
	}
	switch {
	case t.Kind() != reflect.Pointer && t.Kind() != reflect.Interface && implementsEither(t, marshalerType):
		return pystr.Any
	case t.Kind() != reflect.Pointer && t.Kind() != reflect.Interface && implementsEither(t, textMarshalType):
		return pystr.Str
	}
	switch t.Kind() {
	case reflect.Bool:
		return pystr.Bool
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return pystr.Int
	case reflect.Float32, reflect.Float64:
		return pystr.Float
	case reflect.String:
		return pystr.Str
	case reflect.Interface:
		return pystr.Any
	case reflect.Pointer:
		return pystr.Optional(g.pyName(t.Elem()))
	case reflect.Slice:
		if e := t.Elem(); e.Kind() == reflect.Uint8 && !implementsEither(e, marshalerType) && !implementsEither(e, textMarshalType) {
			return pystr.Bytes
		}
		return pystr.List(g.pyName(t.Elem()))
	case reflect.Array:
		return pystr.List(g.pyName(t.Elem()))
	case reflect.Map:
		return pystr.Dict(g.pyName(t.Key()), g.pyName(t.Elem()))
	case reflect.Struct:
		if t.Name() == "" {
			return pystr.Dict(pystr.Str, pystr.Any)
		}
		return g.title(t)
	}
	return t.String()
}

// reach records every named type t reaches (fields, elements, keys), by the
// text reflect writes for it in a type argument: its package path, a dot,
// its name.
func (g *schemaGen) reach(t reflect.Type) {
	if t.Name() != "" {
		key := t.PkgPath() + "." + t.Name()
		if _, ok := g.reached[key]; ok {
			return
		}
		g.reached[key] = t
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		g.reach(t.Elem())
	case reflect.Map:
		g.reach(t.Key())
		g.reach(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			g.reach(t.Field(i).Type)
		}
	}
}

// typeArgParser reads the type arguments reflect writes in a generic type's
// name (Box[[]int], Pair[int,map[string]*example.com/p.Leaf]) as Python
// names.
type typeArgParser struct {
	g *schemaGen
	s string
	i int
}

var builtinPyNames = map[string]string{
	"bool": pystr.Bool, "string": pystr.Str, "float32": pystr.Float, "float64": pystr.Float,
	"int": pystr.Int, "int8": pystr.Int, "int16": pystr.Int, "int32": pystr.Int, "int64": pystr.Int,
	"uint": pystr.Int, "uint8": pystr.Int, "uint16": pystr.Int, "uint32": pystr.Int, "uint64": pystr.Int,
	"uintptr": pystr.Int,
}

func (p *typeArgParser) rest() string { return p.s[p.i:] }

// parse reads one type and returns its Python name.
func (p *typeArgParser) parse() string {
	switch r := p.rest(); {
	case strings.HasPrefix(r, "*"):
		p.i++
		return pystr.Optional(p.parse())
	case strings.HasPrefix(r, "[]uint8") && !p.identContinues(len("[]uint8")):
		p.i += len("[]uint8")
		return pystr.Bytes
	case strings.HasPrefix(r, "["):
		p.i = p.i + strings.IndexByte(r, ']') + 1
		return pystr.List(p.parse())
	case strings.HasPrefix(r, "map["):
		p.i += len("map[")
		k := p.parse()
		p.i++ // ]
		return pystr.Dict(k, p.parse())
	case strings.HasPrefix(r, "interface {"), strings.HasPrefix(r, "struct {"):
		any_ := strings.HasPrefix(r, "interface")
		p.skipBraces()
		if any_ {
			return pystr.Any
		}
		return pystr.Dict(pystr.Str, pystr.Any)
	}
	start := p.i
	for p.i < len(p.s) && !strings.ContainsRune("[],", rune(p.s[p.i])) {
		p.i++
	}
	ident := p.s[start:p.i]
	if py, ok := builtinPyNames[ident]; ok {
		return py
	}
	var args []string
	if p.i < len(p.s) && p.s[p.i] == '[' {
		p.i++
		for p.i < len(p.s) && p.s[p.i] != ']' {
			args = append(args, p.parse())
			if p.i < len(p.s) && p.s[p.i] == ',' {
				p.i++
			}
		}
		p.i++ // ]
	}
	if t, ok := p.g.reached[p.s[start:p.i]]; ok {
		return p.g.pyName(t)
	}
	base := ident[strings.LastIndexByte(ident, '.')+1:]
	if args != nil {
		return pystr.GenericTitle(base, args)
	}
	return base
}

func (p *typeArgParser) identContinues(n int) bool {
	if p.i+n >= len(p.s) {
		return false
	}
	return !strings.ContainsRune("[],", rune(p.s[p.i+n]))
}

// skipBraces moves past an interface { ... } or struct { ... }.
func (p *typeArgParser) skipBraces() {
	depth := 0
	for ; p.i < len(p.s); p.i++ {
		switch p.s[p.i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				p.i++
				return
			}
		}
	}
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
		d, err := enumSchema(t, e)
		if err != nil {
			return nil, err
		}
		d["title"] = g.title(t)
		return d, nil
	})
	if err != nil {
		return nil, err
	}
	return g.ref(t), nil
}

// literalSchema is an enum type as a Python Literal: written in place, the
// title left to the field, a single value a "const".
func (g *schemaGen) literalSchema(t reflect.Type, e schemaEnum) (map[string]any, error) {
	d, err := enumSchema(t, e)
	if err != nil {
		return nil, err
	}
	if values := d["enum"].([]any); len(values) == 1 {
		delete(d, "enum")
		d["const"] = values[0]
	}
	return d, nil
}

// enumSchema is an enum type's values, type and description.
func enumSchema(t reflect.Type, e schemaEnum) (map[string]any, error) {
	values := []any{}
	for _, v := range e.JSONSchemaEnum() {
		tv, err := pyjson.ToTree(v)
		if err != nil {
			return nil, fmt.Errorf("voqalize: JSONSchema: %s's enum value %v: %w", t, v, err)
		}
		values = append(values, tv)
	}
	d := map[string]any{"enum": values}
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
}

// structSchema is a named struct's model schema. The top type, and a nested
// one that is itself an action or an event (isActionOrEvent), get
// additionalProperties false: Python's Action and AppEvent forbid extras.
func (g *schemaGen) structSchema(t reflect.Type, top bool) (map[string]any, error) {
	props := pyjson.Object{}
	var required []any
	computed := map[string]string{}
	if d, ok := method[schemaFieldDescriber](t); ok {
		computed = maps.Clone(d.JSONSchemaFieldDescriptions())
	}
	for _, f := range pyjson.Fields(t) {
		sf := t.FieldByIndex(f.Index)
		if notFilled(sf) {
			continue
		}
		rules, err := rulesOf(sf)
		if err != nil {
			return nil, fmt.Errorf("%w (in %s)", err, t)
		}
		s, err := g.fieldSchema(sf.Type, f.Quoted)
		if err != nil {
			return nil, fmt.Errorf("%w (field %s.%s)", err, t.Name(), sf.Name)
		}
		if !refersToDef(s) {
			s["title"] = pystr.FieldTitle(f.Name)
		}
		if desc := cmp.Or(computed[f.Name], sf.Tag.Get("jsonschema")); desc != "" {
			s["description"] = desc
		}
		delete(computed, f.Name)
		limitSchema(s, rules.limits, sf.Type)
		if rules.optional {
			if !rules.factory {
				s["default"] = rules.def
			}
		} else if f.OmitEmpty || f.OmitZero {
			if def, ok := zeroDefault(sf.Type, f.Quoted); ok {
				s["default"] = def
			}
		} else {
			required = append(required, f.Name)
		}
		props = append(props, pyjson.Member{Key: f.Name, Value: s})
	}
	for name := range computed {
		return nil, fmt.Errorf("voqalize: JSONSchema: %s.JSONSchemaFieldDescriptions names %q, which is not a field", t, name)
	}
	d := map[string]any{"properties": props, "title": g.title(t), "type": "object"}
	if len(required) > 0 {
		d["required"] = required
	}
	if top && !g.tool || isActionOrEvent(t) {
		d["additionalProperties"] = false
	}
	if desc, ok := method[schemaDescriber](t); ok {
		d["description"] = desc.JSONSchemaDescription()
	}
	return d, nil
}

// isActionOrEvent reports whether a struct says it is an action or an event
// at run time: an ActionName or EventName method (on T or *T). The static
// marks `voqalize types` also reads (a Dispatch call, a //voqalize:action
// directive) are not visible to reflect.
func isActionOrEvent(t reflect.Type) bool {
	if _, ok := method[actionNamer](t); ok {
		return true
	}
	_, ok := method[appEventNamer](t)
	return ok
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
			case "default", "enum", "const":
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
