package pyjson

import (
	"cmp"
	"encoding"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Marshal writes any Go value encoding/json can marshal (structs by their json
// tags in declaration order, maps with keys sorted, json.Marshaler and
// json.RawMessage values parsed as JSON) as Python's json.dumps writes the
// equivalent Python value. Floats (float32/float64) are written as Python
// floats (repr), integer types as integers, NaN/±Inf as NaN/Infinity. A
// time.Duration (or *time.Duration) struct field tagged unit:"ms" is written
// as whole milliseconds, truncated toward zero (Python's int field of ms).
func Marshal(v any) ([]byte, error) {
	tree, err := ToTree(v)
	if err != nil {
		return nil, err
	}
	return Dump(tree)
}

// ToTree converts a Go value as [Marshal] reads it into the value tree.
func ToTree(v any) (any, error) {
	return toTree(reflect.ValueOf(v), 0)
}

// TreeOptions change how [ToTreeWith] reads a Go value, for the pydantic
// serializations a struct (Python's model) takes part in.
type TreeOptions struct {
	// ModelNonFiniteNull writes NaN and ±Inf found anywhere below a struct
	// as null: a model's fields serialize with its ser_json_inf_nan
	// ("null"), while a float outside any model keeps to_json's constants.
	ModelNonFiniteNull bool
	// NonFiniteNull writes every NaN and ±Inf as null.
	NonFiniteNull bool
	// ExcludeNoneFields leaves out a struct field whose value is null
	// (model_dump(exclude_none=True): a model's None fields go, a dict's or
	// a list's None items stay).
	ExcludeNoneFields bool
}

// ToTreeWith is [ToTree] with o.
func ToTreeWith(v any, o TreeOptions) (any, error) {
	return treeWriter{o: o}.tree(reflect.ValueOf(v), 0, false)
}

// treeWriter is toTree with options; inModel says the value is below a
// struct.
type treeWriter struct{ o TreeOptions }

func (w treeWriter) nonFiniteNull(inModel bool) bool {
	return w.o.NonFiniteNull || (w.o.ModelNonFiniteNull && inModel)
}

// parsed is a tree read from JSON text inside a Go value, its non-finite
// numbers null where w writes them so.
func (w treeWriter) parsed(inModel bool) func(tree any, err error) (any, error) {
	return func(tree any, err error) (any, error) {
		if err != nil || !w.nonFiniteNull(inModel) {
			return tree, err
		}
		return nullNonFinite(tree), nil
	}
}

func nullNonFinite(tree any) any {
	switch x := tree.(type) {
	case Number:
		if x == "NaN" || x == "Infinity" || x == "-Infinity" {
			return nil
		}
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = nullNonFinite(e)
		}
		return out
	case Object:
		out := make(Object, len(x))
		for i, m := range x {
			out[i] = Member{Key: m.Key, Value: nullNonFinite(m.Value)}
		}
		return out
	}
	return tree
}

var (
	rawTypesMu sync.RWMutex
	rawTypes   = map[reflect.Type]bool{}
)

// RegisterRaw makes Marshal read values of t (a named []byte type holding
// JSON text, such as wire.JSON) by parsing their bytes as Python does, NaN
// and Infinity included, rather than through their MarshalJSON. A nil value
// is null.
func RegisterRaw(t reflect.Type) {
	rawTypesMu.Lock()
	defer rawTypesMu.Unlock()
	rawTypes[t] = true
}

// IsRaw reports whether t was registered with RegisterRaw.
func IsRaw(t reflect.Type) bool { return isRaw(t) }

func isRaw(t reflect.Type) bool {
	rawTypesMu.RLock()
	defer rawTypesMu.RUnlock()
	return rawTypes[t]
}

var (
	marshalerType     = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
	jsonNumberType    = reflect.TypeFor[json.Number]()
	numberType        = reflect.TypeFor[Number]()
	objectType        = reflect.TypeFor[Object]()
	rawMessageType    = reflect.TypeFor[json.RawMessage]()
	durationType      = reflect.TypeFor[time.Duration]()
)

// IsMillis reports whether a struct field travels as whole milliseconds: a
// time.Duration or *time.Duration tagged unit:"ms".
func IsMillis(sf reflect.StructField) bool {
	if sf.Tag.Get("unit") != "ms" {
		return false
	}
	t := sf.Type
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t == durationType
}

// millisTree is a unit:"ms" field's value: the duration truncated toward
// zero to whole milliseconds, an integer; nil for a nil pointer.
func millisTree(v reflect.Value) any {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	return Number(strconv.FormatInt(time.Duration(v.Int()).Milliseconds(), 10))
}

func toTree(v reflect.Value, depth int) (any, error) {
	return treeWriter{}.tree(v, depth, false)
}

func (w treeWriter) tree(v reflect.Value, depth int, inModel bool) (any, error) {
	if depth > MaxDepth {
		return nil, errors.New("pyjson: maximum nesting depth exceeded (a cycle?)")
	}
	if !v.IsValid() {
		return nil, nil
	}
	t := v.Type()
	switch t {
	case objectType:
		// A value tree inside a Go value: its members in order, each value
		// read the same way.
		obj := make(Object, v.Len())
		for i := range obj {
			m := v.Index(i).Interface().(Member)
			e, err := w.tree(reflect.ValueOf(m.Value), depth+1, inModel)
			if err != nil {
				return nil, err
			}
			obj[i] = Member{Key: validString(m.Key), Value: e}
		}
		return obj, nil
	case numberType:
		n := Number(v.String())
		if _, err := n.canonical(); err != nil {
			return nil, err
		}
		return n, nil
	}
	if isRaw(t) {
		if v.IsNil() {
			return nil, nil
		}
		return w.parsed(inModel)(Parse(v.Bytes()))
	}
	if t == rawMessageType {
		if v.IsNil() {
			return nil, nil
		}
		return w.parsed(inModel)(Parse(v.Bytes()))
	}
	if t == jsonNumberType {
		s := v.String()
		if s == "" {
			s = "0" // encoding/json writes an empty Number as 0
		}
		return Parse([]byte(s))
	}
	// Marshalers, as encoding/json finds them: on the value, or on its
	// address when it is addressable.
	if t.Kind() != reflect.Pointer || !v.IsNil() {
		if t.Implements(marshalerType) {
			if t.Kind() == reflect.Interface && v.IsNil() {
				return nil, nil
			}
			return w.parsed(inModel)(fromMarshaler(v.Interface().(json.Marshaler)))
		}
		if t.Kind() != reflect.Pointer && v.CanAddr() && reflect.PointerTo(t).Implements(marshalerType) {
			return w.parsed(inModel)(fromMarshaler(v.Addr().Interface().(json.Marshaler)))
		}
		if t.Implements(textMarshalerType) {
			return fromTextMarshaler(v.Interface().(encoding.TextMarshaler))
		}
		if t.Kind() != reflect.Pointer && v.CanAddr() && reflect.PointerTo(t).Implements(textMarshalerType) {
			return fromTextMarshaler(v.Addr().Interface().(encoding.TextMarshaler))
		}
	}
	switch t.Kind() {
	case reflect.Bool:
		return v.Bool(), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return Number(strconv.FormatInt(v.Int(), 10)), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return Number(strconv.FormatUint(v.Uint(), 10)), nil
	case reflect.Float32:
		f := v.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			if w.nonFiniteNull(inModel) {
				return nil, nil
			}
			return Number(FormatFloat(f)), nil
		}
		// The float32's shortest digits, read back as a Python float: what
		// Python gets from the text encoding/json writes.
		g, _ := strconv.ParseFloat(strconv.FormatFloat(f, 'g', -1, 32), 64)
		return Number(FormatFloat(g)), nil
	case reflect.Float64:
		if f := v.Float(); (math.IsNaN(f) || math.IsInf(f, 0)) && w.nonFiniteNull(inModel) {
			return nil, nil
		}
		return Number(FormatFloat(v.Float())), nil
	case reflect.String:
		return validString(v.String()), nil
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			return nil, nil
		}
		return w.tree(v.Elem(), depth+1, inModel)
	case reflect.Slice:
		if v.IsNil() {
			return nil, nil
		}
		if t.Elem().Kind() == reflect.Uint8 && !reflect.PointerTo(t.Elem()).Implements(marshalerType) &&
			!reflect.PointerTo(t.Elem()).Implements(textMarshalerType) {
			return base64.StdEncoding.EncodeToString(v.Bytes()), nil
		}
		fallthrough
	case reflect.Array:
		out := make([]any, v.Len())
		for i := range out {
			e, err := w.tree(v.Index(i), depth+1, inModel)
			if err != nil {
				return nil, err
			}
			out[i] = e
		}
		return out, nil
	case reflect.Map:
		if v.IsNil() {
			return nil, nil
		}
		type kv struct {
			k string
			v reflect.Value
		}
		var members []kv
		iter := v.MapRange()
		for iter.Next() {
			k, err := mapKey(iter.Key())
			if err != nil {
				return nil, err
			}
			members = append(members, kv{k, iter.Value()})
		}
		slices.SortFunc(members, func(a, b kv) int { return strings.Compare(a.k, b.k) })
		obj := make(Object, 0, len(members))
		for _, m := range members {
			e, err := w.tree(m.v, depth+1, inModel)
			if err != nil {
				return nil, err
			}
			obj = append(obj, Member{Key: m.k, Value: e})
		}
		return obj, nil
	case reflect.Struct:
		obj := Object{}
		for _, f := range cachedFields(t) {
			fv, ok := fieldByIndex(v, f.index)
			if !ok {
				continue // through a nil embedded pointer
			}
			if f.omitEmpty && isEmpty(fv) {
				continue
			}
			if f.omitZero && isZero(fv) {
				continue
			}
			var e any
			var err error
			if f.millis {
				obj = append(obj, Member{Key: f.name, Value: millisTree(fv)})
				continue
			}
			if f.quoted {
				e, err = quotedTree(fv)
			} else {
				e, err = w.tree(fv, depth+1, true)
			}
			if err != nil {
				return nil, err
			}
			if e == nil && w.o.ExcludeNoneFields {
				continue
			}
			obj = append(obj, Member{Key: f.name, Value: e})
		}
		return obj, nil
	}
	return nil, fmt.Errorf("pyjson: cannot marshal a %s", t)
}

// WritesItself reports whether t or *t is a json.Marshaler or an
// encoding.TextMarshaler, so that its fields say nothing of what is written.
func WritesItself(t reflect.Type) bool {
	p := reflect.PointerTo(t)
	return t.Implements(marshalerType) || p.Implements(marshalerType) ||
		t.Implements(textMarshalerType) || p.Implements(textMarshalerType)
}

// CanWrite fails for a type no value of which [Marshal] can write: a channel, a
// func, a complex number, and a struct or an array that always holds one. A
// type that holds one below a pointer, a slice, a map or an interface, or in a
// field that omitzero leaves out, has values that can be written.
func CanWrite(t reflect.Type) error {
	switch t.Kind() {
	case reflect.Chan, reflect.Func, reflect.Complex64, reflect.Complex128, reflect.UnsafePointer:
		if !WritesItself(t) {
			return fmt.Errorf("%s cannot be sent as JSON", t)
		}
	case reflect.Array:
		if t.Len() > 0 && !WritesItself(t) {
			return CanWrite(t.Elem())
		}
	case reflect.Struct:
		if WritesItself(t) {
			return nil
		}
		for _, f := range cachedFields(t) {
			if f.omitZero {
				continue
			}
			if ft, always := fieldType(t, f.index); always {
				if err := CanWrite(ft); err != nil {
					return fmt.Errorf("%w (field %s.%s)", err, t.Name(), f.name)
				}
			}
		}
	}
	return nil
}

// fieldType is the type of the field at index, and whether every t has it: not
// one below an embedded pointer.
func fieldType(t reflect.Type, index []int) (reflect.Type, bool) {
	for i, x := range index {
		if i > 0 && t.Kind() == reflect.Pointer {
			return nil, false
		}
		t = t.Field(x).Type
	}
	return t, true
}

func fromMarshaler(m json.Marshaler) (any, error) {
	b, err := m.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

func fromTextMarshaler(m encoding.TextMarshaler) (any, error) {
	b, err := m.MarshalText()
	if err != nil {
		return nil, err
	}
	return validString(string(b)), nil
}

// validString replaces each invalid UTF-8 byte with U+FFFD, as encoding/json
// does.
func validString(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
		} else {
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

func mapKey(k reflect.Value) (string, error) {
	if k.Kind() == reflect.String && !k.Type().Implements(textMarshalerType) {
		return validString(k.String()), nil
	}
	if k.Type().Implements(textMarshalerType) {
		if k.Kind() == reflect.Pointer && k.IsNil() {
			return "", nil
		}
		b, err := k.Interface().(encoding.TextMarshaler).MarshalText()
		if err != nil {
			return "", err
		}
		return validString(string(b)), nil
	}
	switch k.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(k.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(k.Uint(), 10), nil
	}
	return "", fmt.Errorf("pyjson: unsupported map key type %s", k.Type())
}

// quotedTree is a field with the ",string" option: its encoding/json text as
// a string, for the kinds the option applies to.
func quotedTree(v reflect.Value) (any, error) {
	b, err := json.Marshal(v.Interface())
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

func fieldByIndex(v reflect.Value, index []int) (reflect.Value, bool) {
	for i, x := range index {
		if i > 0 && v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return reflect.Value{}, false
			}
			v = v.Elem()
		}
		v = v.Field(x)
	}
	return v, true
}

func isEmpty(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return v.Len() == 0
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Interface, reflect.Pointer:
		return v.IsZero()
	}
	return false
}

func isZero(v reflect.Value) bool {
	type zeroer interface{ IsZero() bool }
	if z, ok := v.Interface().(zeroer); ok {
		if v.Kind() == reflect.Pointer && v.IsNil() {
			return true
		}
		return z.IsZero()
	}
	if v.CanAddr() {
		if z, ok := v.Addr().Interface().(zeroer); ok {
			return z.IsZero()
		}
	}
	return v.IsZero()
}

// ─── Struct fields, as encoding/json resolves them ───────────────────────────

type field struct {
	name      string
	tagged    bool
	index     []int
	typ       reflect.Type
	omitEmpty bool
	omitZero  bool
	quoted    bool
	millis    bool
}

var fieldCache sync.Map // reflect.Type -> []field

// Field is one field of a struct as encoding/json resolves it.
type Field struct {
	Name      string // the JSON key
	Index     []int  // for reflect's FieldByIndex
	OmitEmpty bool   // json:",omitempty"
	OmitZero  bool   // json:",omitzero"
	Quoted    bool   // json:",string" on a bool, number or string
	Millis    bool   // a time.Duration tagged unit:"ms": whole milliseconds
}

// Fields is the JSON fields of struct type t in the order encoding/json (and
// Marshal) writes them: embedded structs flattened, the dominant field per
// name kept.
func Fields(t reflect.Type) []Field {
	fs := cachedFields(t)
	out := make([]Field, len(fs))
	for i, f := range fs {
		out[i] = Field{Name: f.name, Index: slices.Clone(f.index), OmitEmpty: f.omitEmpty, OmitZero: f.omitZero, Quoted: f.quoted, Millis: f.millis}
	}
	return out
}

func cachedFields(t reflect.Type) []field {
	if f, ok := fieldCache.Load(t); ok {
		return f.([]field)
	}
	f, _ := fieldCache.LoadOrStore(t, typeFields(t))
	return f.([]field)
}

// typeFields follows encoding/json's typeFields: a breadth-first walk of
// embedded structs, the dominant field per name (shallowest, then tagged),
// in declaration (index) order.
func typeFields(t reflect.Type) []field {
	type queued struct {
		typ   reflect.Type
		index []int
	}
	current := []queued{}
	next := []queued{{typ: t}}
	count := map[reflect.Type]int{}
	nextCount := map[reflect.Type]int{}
	visited := map[reflect.Type]bool{}
	var fields []field

	for len(next) > 0 {
		current, next = next, current[:0]
		count, nextCount = nextCount, map[reflect.Type]int{}
		for _, q := range current {
			if visited[q.typ] {
				continue
			}
			visited[q.typ] = true
			for i := 0; i < q.typ.NumField(); i++ {
				sf := q.typ.Field(i)
				if sf.Anonymous {
					ft := sf.Type
					if ft.Kind() == reflect.Pointer {
						ft = ft.Elem()
					}
					if !sf.IsExported() && ft.Kind() != reflect.Struct {
						continue
					}
				} else if !sf.IsExported() {
					continue
				}
				tag := sf.Tag.Get("json")
				if tag == "-" {
					continue
				}
				name, opts, _ := strings.Cut(tag, ",")
				if !validTag(name) {
					name = ""
				}
				index := make([]int, len(q.index)+1)
				copy(index, q.index)
				index[len(q.index)] = i

				ft := sf.Type
				if ft.Name() == "" && ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				quoted := false
				if hasOpt(opts, "string") {
					switch ft.Kind() {
					case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
						reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
						reflect.Float32, reflect.Float64, reflect.String:
						quoted = true
					}
				}
				if name != "" || !sf.Anonymous || ft.Kind() != reflect.Struct {
					tagged := name != ""
					if name == "" {
						name = sf.Name
					}
					fields = append(fields, field{
						name: name, tagged: tagged, index: index, typ: ft,
						omitEmpty: hasOpt(opts, "omitempty"), omitZero: hasOpt(opts, "omitzero"), quoted: quoted,
						millis: IsMillis(sf),
					})
					if count[q.typ] > 1 {
						// Two copies at the same level annihilate each other.
						fields = append(fields, fields[len(fields)-1])
					}
					continue
				}
				nextCount[ft]++
				if nextCount[ft] == 1 {
					next = append(next, queued{typ: ft, index: index})
				}
			}
		}
	}

	slices.SortFunc(fields, func(a, b field) int {
		if c := strings.Compare(a.name, b.name); c != 0 {
			return c
		}
		if c := cmp.Compare(len(a.index), len(b.index)); c != 0 {
			return c
		}
		if a.tagged != b.tagged {
			if a.tagged {
				return -1
			}
			return 1
		}
		return slices.Compare(a.index, b.index)
	})
	out := fields[:0]
	for advance, i := 0, 0; i < len(fields); i += advance {
		fi := fields[i]
		for advance = 1; i+advance < len(fields); advance++ {
			if fields[i+advance].name != fi.name {
				break
			}
		}
		if advance == 1 {
			out = append(out, fi)
			continue
		}
		if dominant, ok := dominantField(fields[i : i+advance]); ok {
			out = append(out, dominant)
		}
	}
	fields = out
	slices.SortFunc(fields, func(a, b field) int { return slices.Compare(a.index, b.index) })
	return fields
}

func dominantField(fs []field) (field, bool) {
	if len(fs) > 1 && len(fs[0].index) == len(fs[1].index) && fs[0].tagged == fs[1].tagged {
		return field{}, false
	}
	return fs[0], true
}

func hasOpt(opts, want string) bool {
	for opts != "" {
		var o string
		o, opts, _ = strings.Cut(opts, ",")
		if o == want {
			return true
		}
	}
	return false
}

func validTag(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		switch {
		case strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", c):
		case !unicode.IsLetter(c) && !unicode.IsDigit(c):
			return false
		}
	}
	return true
}
