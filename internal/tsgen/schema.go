package tsgen

import (
	"fmt"
	"go/constant"
	"go/types"
	"reflect"
	"slices"
	"strings"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/pystr"
)

// node is one JSON Schema node, holding the keywords pydantic writes for the
// equivalent Python type that cli.py's renderer reads.
type node struct {
	ref   string // "$ref" target name
	enum  []any  // "enum" values (string, int64, pyjson.Number, float64)
	anyOf []*node
	typ   string // "type": string integer number boolean null object array; "" = none
	items *node  // "items" of an array
	addl  *node  // "additionalProperties" of an object
	desc  string // "description"

	model bool   // a struct: "properties" present (possibly empty)
	props []prop // in order
}

// prop is one property of a model.
type prop struct {
	name     string
	schema   *node
	required bool
	// defaulted: a default or default_factory tag, so an app may leave it out
	// of an event; an action always sends it.
	defaulted bool
	// unfilled: tagged jsonschema:"-", so an action sends it and no event may
	// carry it (Python's computed_field).
	unfilled bool
}

// converter turns Go types into schema nodes, collecting named shapes in defs
// (pydantic's $defs).
type converter struct {
	l     *loaded
	defs  map[string]*node
	owner map[string]types.Type // def name -> the type it was made for
}

func newConverter(l *loaded) *converter {
	return &converter{l: l, defs: map[string]*node{}, owner: map[string]types.Type{}}
}

func isPkgType(t types.Type, pkg, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == pkg && n.Obj().Name() == name
}

// implements reports whether t or *t has a method name with no parameters.
func implements(t types.Type, name string) bool {
	ms := types.NewMethodSet(types.NewPointer(t))
	sel := ms.Lookup(nil, name)
	if sel == nil {
		return false
	}
	return sel.Obj().(*types.Func).Type().(*types.Signature).Params().Len() == 0
}

// defName is pydantic's def key for a named type: its name, or for an
// instantiated generic the normalized Name[A,B] with each type argument
// named as Python names the equivalent type (Box[string] is Box_str_,
// Box[[]int] Box_list_int__: pyName).
func (c *converter) defName(n *types.Named) string {
	args := n.TypeArgs()
	if args.Len() == 0 {
		return n.Obj().Name()
	}
	return pystr.DefKey(n.Obj().Name(), c.pyArgs(n))
}

func (c *converter) pyArgs(n *types.Named) []string {
	args := n.TypeArgs()
	out := make([]string, args.Len())
	for i := range args.Len() {
		out[i] = c.pyName(args.At(i))
	}
	return out
}

// pyName is the Python name of the type pydantic would see for t, as a
// generic model's name spells its type arguments: str, int, float, bool,
// bytes, Any, datetime, list[T], dict[K, V], Union[T, NoneType], a model's
// or an enum's own name.
func (c *converter) pyName(t types.Type) string {
	t = types.Unalias(t)
	switch x := t.(type) {
	case *types.Named:
		switch {
		case isPkgType(x, "time", "Time"):
			return pystr.Datetime
		case isPkgType(x, "time", "Duration"):
			return pystr.Int
		case isPkgType(x, "encoding/json", "Number"):
			return pystr.Float
		case isPkgType(x, "encoding/json", "RawMessage"), isPkgType(x, sdkPath+"/wire", "JSON"):
			return pystr.Any
		case implements(x, "MarshalJSON"):
			return pystr.Any
		case implements(x, "MarshalText"):
			return pystr.Str
		}
		if isStruct(x) {
			if x.TypeArgs().Len() == 0 {
				return x.Obj().Name()
			}
			return pystr.GenericTitle(x.Obj().Name(), c.pyArgs(x))
		}
		if len(c.enumValues(x)) > 0 {
			return x.Obj().Name()
		}
		return c.pyName(x.Underlying())
	case *types.Pointer:
		return pystr.Optional(c.pyName(x.Elem()))
	case *types.Slice:
		if b, ok := types.Unalias(x.Elem()).(*types.Basic); ok && b.Kind() == types.Byte &&
			!implements(x.Elem(), "MarshalJSON") && !implements(x.Elem(), "MarshalText") {
			return pystr.Bytes
		}
		return pystr.List(c.pyName(x.Elem()))
	case *types.Array:
		return pystr.List(c.pyName(x.Elem()))
	case *types.Map:
		return pystr.Dict(c.pyName(x.Key()), c.pyName(x.Elem()))
	case *types.Interface:
		return pystr.Any
	case *types.Struct:
		return pystr.Dict(pystr.Str, pystr.Any)
	case *types.Basic:
		switch {
		case x.Info()&types.IsBoolean != 0:
			return pystr.Bool
		case x.Info()&types.IsInteger != 0:
			return pystr.Int
		case x.Info()&types.IsFloat != 0:
			return pystr.Float
		case x.Info()&types.IsString != 0:
			return pystr.Str
		}
	}
	return types.TypeString(t, func(*types.Package) string { return "" })
}

// schema converts t.
func (c *converter) schema(t types.Type) (*node, error) {
	t = types.Unalias(t)
	switch x := t.(type) {
	case *types.Named:
		return c.named(x)
	case *types.Pointer:
		inner, err := c.schema(x.Elem())
		if err != nil {
			return nil, err
		}
		if isNullable(inner) { // **T: still T | null
			return inner, nil
		}
		return &node{anyOf: []*node{inner, {typ: "null"}}}, nil
	case *types.Slice:
		if b, ok := types.Unalias(x.Elem()).(*types.Basic); ok && b.Kind() == types.Byte &&
			!implements(x.Elem(), "MarshalJSON") && !implements(x.Elem(), "MarshalText") {
			return &node{typ: "string"}, nil // base64, as encoding/json writes []byte
		}
		return c.array(x.Elem())
	case *types.Array:
		return c.array(x.Elem())
	case *types.Map:
		v, err := c.schema(x.Elem())
		if err != nil {
			return nil, err
		}
		return &node{typ: "object", addl: v}, nil
	case *types.Interface:
		return &node{}, nil
	case *types.Struct:
		return &node{typ: "object"}, nil
	case *types.Basic:
		switch {
		case x.Info()&types.IsBoolean != 0:
			return &node{typ: "boolean"}, nil
		case x.Info()&types.IsInteger != 0:
			return &node{typ: "integer"}, nil
		case x.Info()&types.IsFloat != 0:
			return &node{typ: "number"}, nil
		case x.Info()&types.IsString != 0:
			return &node{typ: "string"}, nil
		}
	}
	return nil, fmt.Errorf("%s cannot be sent as JSON", t)
}

func isNullable(n *node) bool {
	for _, m := range n.anyOf {
		if m.typ == "null" && m.ref == "" {
			return true
		}
	}
	return false
}

func (c *converter) array(elem types.Type) (*node, error) {
	items, err := c.schema(elem)
	if err != nil {
		return nil, err
	}
	return &node{typ: "array", items: items}, nil
}

// named converts a named type: the special cases, a struct (a def), an enum
// (a def), or its underlying type.
func (c *converter) named(n *types.Named) (*node, error) {
	switch {
	case isPkgType(n, "time", "Time"):
		return &node{typ: "string"}, nil
	case isPkgType(n, "time", "Duration"):
		return &node{typ: "integer"}, nil
	case isPkgType(n, "encoding/json", "Number"):
		return &node{typ: "number"}, nil
	case isPkgType(n, "encoding/json", "RawMessage"), isPkgType(n, sdkPath+"/wire", "JSON"):
		return &node{}, nil
	case implements(n, "MarshalJSON"):
		return &node{}, nil
	case implements(n, "MarshalText"):
		return &node{typ: "string"}, nil
	}
	if isStruct(n) {
		return c.def(n, c.structDef)
	}
	if values := c.enumValues(n); len(values) > 0 {
		return c.def(n, func(n *types.Named) (*node, error) {
			e := &node{enum: values, desc: c.l.typeDesc(n)}
			if b := n.Underlying().(*types.Basic); b.Info()&types.IsString != 0 {
				e.typ = "string"
			} else if b.Info()&types.IsInteger != 0 {
				e.typ = "integer"
			} else {
				e.typ = "number"
			}
			return e, nil
		})
	}
	return c.schema(n.Underlying())
}

// def returns a $ref to n's def, building it on first use.
func (c *converter) def(n *types.Named, build func(*types.Named) (*node, error)) (*node, error) {
	name := c.defName(n)
	if prev, ok := c.owner[name]; ok {
		if !types.Identical(prev, n) {
			return nil, fmt.Errorf("two types are named %s (%s and %s); TypeScript needs one name per shape",
				name, prev, n)
		}
		return &node{ref: name}, nil
	}
	c.owner[name] = n
	c.defs[name] = &node{} // a placeholder, so a type can reach itself
	d, err := build(n)
	if err != nil {
		return nil, err
	}
	c.defs[name] = d
	return &node{ref: name}, nil
}

// enumValues are the constants of type n its package declares, in source
// order, when n is a string or numeric type outside the standard library.
func (c *converter) enumValues(n *types.Named) []any {
	b, ok := n.Underlying().(*types.Basic)
	if !ok || b.Info()&(types.IsString|types.IsInteger|types.IsFloat) == 0 {
		return nil
	}
	pkg := n.Obj().Pkg()
	if pkg == nil || c.l.isStandard(pkg.Path()) {
		return nil
	}
	var consts []*types.Const
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		if k, ok := scope.Lookup(name).(*types.Const); ok && types.Identical(k.Type(), n) {
			consts = append(consts, k)
		}
	}
	slices.SortFunc(consts, func(a, b *types.Const) int {
		pa, pb := c.l.fset.Position(a.Pos()), c.l.fset.Position(b.Pos())
		if pa.Filename != pb.Filename {
			return strings.Compare(pa.Filename, pb.Filename)
		}
		if pa.Line != pb.Line {
			return pa.Line - pb.Line
		}
		return pa.Column - pb.Column
	})
	var values []any
	for _, k := range consts {
		v := k.Val()
		switch v.Kind() {
		case constant.String:
			values = append(values, constant.StringVal(v))
		case constant.Int:
			if i, ok := constant.Int64Val(v); ok {
				values = append(values, i)
			} else {
				values = append(values, pyjson.Number(v.ExactString()))
			}
		case constant.Float:
			f, _ := constant.Float64Val(v)
			values = append(values, f)
		}
	}
	return values
}

// jsonField is one field as encoding/json sees it.
type jsonField struct {
	name     string
	tagged   bool
	depth    int
	index    []int
	v        *types.Var
	owner    *types.Named // the struct declaring it (for its doc)
	optional bool         // omitempty / omitzero
	asString bool         // ,string

	defaulted bool // a default or default_factory tag
	unfilled  bool // jsonschema:"-"
}

// structDef builds the def of a named struct.
func (c *converter) structDef(n *types.Named) (*node, error) {
	fields := typeFields(n)
	d := &node{model: true, typ: "object", desc: c.l.typeDesc(n.Origin())}
	docs := map[*types.TypeName]map[string]string{}
	for _, f := range fields {
		s, err := c.fieldSchema(f)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", n.Obj().Name(), f.v.Name(), err)
		}
		obj := f.owner.Origin().Obj()
		if docs[obj] == nil {
			docs[obj] = map[string]string{}
			if !c.l.hasDirective(obj, nodocDirective) {
				docs[obj] = c.l.fieldDocs(obj)
			}
		}
		if doc := docs[obj][f.v.Name()]; doc != "" {
			s = withDesc(s, doc)
		}
		d.props = append(d.props, prop{name: f.name, schema: s, required: !f.optional, defaulted: f.defaulted, unfilled: f.unfilled})
	}
	return d, nil
}

// withDesc is s with a description; a shared $ref node is copied first.
func withDesc(s *node, desc string) *node {
	cp := *s
	cp.desc = desc
	return &cp
}

func (c *converter) fieldSchema(f jsonField) (*node, error) {
	if f.asString {
		t := types.Unalias(f.v.Type())
		ptr := false
		if p, ok := t.(*types.Pointer); ok {
			t, ptr = types.Unalias(p.Elem()), true
		}
		if b, ok := t.Underlying().(*types.Basic); ok && b.Info()&(types.IsBoolean|types.IsNumeric|types.IsString) != 0 {
			s := &node{typ: "string"}
			if ptr {
				return &node{anyOf: []*node{s, {typ: "null"}}}, nil
			}
			return s, nil
		}
	}
	return c.schema(f.v.Type())
}

// typeFields is encoding/json's field list of a struct: exported fields by
// json name, embedded structs flattened, the shallowest (then the tagged)
// field winning a name, a tie dropping it.
func typeFields(n *types.Named) []jsonField {
	var all []jsonField
	var walk func(owner *types.Named, st *types.Struct, index []int, depth int, seen map[*types.Named]bool)
	walk = func(owner *types.Named, st *types.Struct, index []int, depth int, seen map[*types.Named]bool) {
		for i := range st.NumFields() {
			v := st.Field(i)
			tags := reflect.StructTag(st.Tag(i))
			tag := tags.Get("json")
			if tag == "-" {
				continue
			}
			name, opts, _ := strings.Cut(tag, ",")
			idx := append(index[:len(index):len(index)], i)
			if v.Embedded() && name == "" {
				t := types.Unalias(v.Type())
				if p, ok := t.(*types.Pointer); ok {
					t = types.Unalias(p.Elem())
				}
				if en, ok := t.(*types.Named); ok && isStruct(en) {
					if !seen[en.Origin()] {
						next := map[*types.Named]bool{en.Origin(): true}
						for k := range seen {
							next[k] = true
						}
						walk(en, en.Underlying().(*types.Struct), idx, depth+1, next)
					}
					continue
				}
				if !v.Exported() {
					continue
				}
			} else if !v.Exported() {
				continue
			}
			f := jsonField{name: name, tagged: name != "", depth: depth, index: idx, v: v, owner: owner}
			if f.name == "" {
				f.name = v.Name()
			}
			_, hasDefault := tags.Lookup("default")
			_, hasFactory := tags.Lookup("default_factory")
			f.defaulted = hasDefault || hasFactory
			f.unfilled = tags.Get("jsonschema") == "-"
			for _, o := range strings.Split(opts, ",") {
				switch o {
				case "omitempty", "omitzero":
					f.optional = true
				case "string":
					f.asString = true
				}
			}
			all = append(all, f)
		}
	}
	walk(n, n.Underlying().(*types.Struct), nil, 0, map[*types.Named]bool{n.Origin(): true})

	byName := map[string][]jsonField{}
	for _, f := range all {
		byName[f.name] = append(byName[f.name], f)
	}
	var out []jsonField
	for _, f := range all {
		group := byName[f.name]
		if dominant(group).v == f.v && slices.Equal(dominant(group).index, f.index) {
			out = append(out, f)
		}
	}
	return out
}

// dominant is encoding/json's dominantField: the shallowest field, the
// tagged one among several, or none (zero jsonField) on a tie.
func dominant(fs []jsonField) jsonField {
	minDepth := fs[0].depth
	for _, f := range fs {
		minDepth = min(minDepth, f.depth)
	}
	var top []jsonField
	for _, f := range fs {
		if f.depth == minDepth {
			top = append(top, f)
		}
	}
	if len(top) == 1 {
		return top[0]
	}
	var tagged []jsonField
	for _, f := range top {
		if f.tagged {
			tagged = append(tagged, f)
		}
	}
	if len(tagged) == 1 {
		return tagged[0]
	}
	return jsonField{}
}

// refs are the def names n refers to, anywhere inside it; sent says whether n
// is read as an action sends it or as an event brings it.
func refs(n *node, sent bool) []string {
	if n == nil {
		return nil
	}
	var out []string
	if n.ref != "" {
		out = append(out, n.ref)
	}
	for _, m := range n.anyOf {
		out = append(out, refs(m, sent)...)
	}
	out = append(out, refs(n.items, sent)...)
	out = append(out, refs(n.addl, sent)...)
	for _, p := range n.props {
		if sent || !p.unfilled {
			out = append(out, refs(p.schema, sent)...)
		}
	}
	return out
}
