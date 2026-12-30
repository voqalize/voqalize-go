package voqalize

// How an app event's payload values are read: pydantic's default (lax)
// validation, which is what the Python SDK's AppEvents.parse applies to the
// same JSON. The rules are listed on [AppEvents.Parse]; each was checked
// against the pinned pydantic (2.14, pydantic-core 2.50).
//
// The reader works on the value tree internal/pyjson builds, which is what
// Python's json.loads hands pydantic: NaN, Infinity and -Infinity are numbers,
// a float literal beyond float64 is already ±Infinity, a repeated key keeps
// its first position and its last value, and a lone surrogate in a \u escape
// is kept (as WTF-8).

import (
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/voqalize/voqalize-go/internal/pyjson"
)

var (
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()

	// laxIntText is a string pydantic reads as an int: digits with single
	// underscores between them, then optionally a point and zeros only.
	// Leading zeros are pydantic-core's own: it skips zeros and underscores
	// (any number of them) after a leading 0, so "00__9" is 9 and "0__0" is
	// 0, but "0__" and "1__9" are refused.
	laxIntText = regexp.MustCompile(`^[+-]?(0([0_]*0)?|0[0_]*[1-9](_?[0-9])*|[1-9](_?[0-9])*)(\.0+)?$`)
	// laxFloatText is a string Rust's f64 parser (pydantic's) reads as a
	// float; laxFloatSpecial its inf and nan.
	laxFloatText    = regexp.MustCompile(`^[+-]?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?$`)
	laxFloatSpecial = regexp.MustCompile(`(?i)^([+-]?)(inf|infinity|nan)$`)

	// nestedStructs caches describeStruct for struct-typed fields.
	nestedStructs sync.Map // reflect.Type → structFields

	twoTo63 = math.Ldexp(1, 63)
)

// laxReader reads one payload. set is the AppEvents doing the reading: a
// nested struct that is one of its events is read strictly (see strictType).
// Without one it reads a tool's arguments, where an enum type is a Literal
// and not an Enum. unlimited leaves the limits tags unread: the value is a
// default, which pydantic does not validate. defaults are the defaults being
// set, outermost first.
type laxReader struct {
	set       *AppEvents
	unlimited bool
	defaults  []*int
	// defaultKey: the value is a map's key in a default, which JSON can only
	// write as text; Python's default holds the member itself.
	defaultKey bool
}

// strictType reports whether a nested struct of type t refuses unknown keys,
// as a nested pydantic model whose class is an AppEvent or an Action (both
// extra="forbid") does; any other nested model ignores them (pydantic's
// default, extra="ignore"). Go has no base class to tell, so a struct is an
// event or an action here when the set was handed it, or when it pins its
// wire name with an EventName or ActionName method.
func (r laxReader) strictType(t reflect.Type) bool {
	if r.set != nil {
		if _, ok := r.set.byType[t]; ok {
			return true
		}
	}
	p := reflect.PointerTo(t) // a pointer's method set holds the value's methods too
	return p.Implements(reflect.TypeFor[appEventNamer]()) || p.Implements(reflect.TypeFor[actionNamer]())
}

// fill sets v (a struct) from an object's members: every required field must
// be present, and each value is read laxly. A key that names no field
// refuses the object when strict, and is ignored otherwise. Keys match
// exactly, case included.
// A missing field with a default takes it, and a value outside its field's
// limits is refused.
func (r laxReader) fill(sf structFields, obj pyjson.Object, v reflect.Value, strict bool) error {
	if sf.err != nil {
		return sf.err
	}
	present := make(map[string]bool, len(obj))
	for _, m := range obj {
		present[m.Key] = true
		if _, ok := sf.fields[m.Key]; !ok && strict {
			return fmt.Errorf("%s: extra inputs are not permitted", pyStrRepr(goString(m.Key)))
		}
	}
	for _, k := range sf.required {
		if !present[k] {
			return fmt.Errorf("%s: field required", pyStrRepr(k))
		}
	}
	for _, m := range obj {
		index, ok := sf.fields[m.Key]
		if !ok {
			continue
		}
		f, err := fieldByIndexAlloc(v, index)
		if err != nil {
			return err
		}
		if pyjson.IsMillis(v.Type().FieldByIndex(index)) {
			if err := millis(m.Value, f); err != nil {
				return fmt.Errorf("%s: %w", pyStrRepr(m.Key), err)
			}
			continue
		}
		if err := r.value(m.Value, f); err != nil {
			return fmt.Errorf("%s: %w", pyStrRepr(m.Key), err)
		}
	}
	for _, rf := range sf.ruled {
		if present[rf.name] && (r.unlimited || len(rf.limits) == 0) || !present[rf.name] && !rf.optional {
			continue
		}
		f, err := fieldByIndexAlloc(v, rf.index)
		if err != nil {
			return err
		}
		if present[rf.name] {
			err = checkLimits(rf.limits, f, pyjson.IsMillis(rf.field))
		} else {
			err = rf.setDefault(rf.field, f, r)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", pyStrRepr(rf.name), err)
		}
	}
	return nil
}

// fieldByIndexAlloc is v.FieldByIndex(index), allocating nil embedded
// pointers on the way.
func fieldByIndexAlloc(v reflect.Value, index []int) (reflect.Value, error) {
	for i, x := range index {
		if i > 0 && v.Kind() == reflect.Pointer {
			if v.IsNil() {
				if !v.CanSet() {
					return reflect.Value{}, errors.New("cannot set an embedded pointer to an unexported struct")
				}
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}
		v = v.Field(x)
	}
	return v, nil
}

// jsonToken is the kind of a JSON value, as Python's json.loads reads it.
type jsonToken int

const (
	tokOther jsonToken = iota // an array or an object
	tokNull
	tokBool
	tokString
	tokInt   // a number written without a point or an exponent (Python's int)
	tokFloat // any other number, NaN and ±Infinity included (Python's float)
)

func tokenOf(x any) jsonToken {
	switch n := x.(type) {
	case nil:
		return tokNull
	case bool:
		return tokBool
	case string:
		return tokString
	case pyjson.Number:
		if n.IsInt() {
			return tokInt
		}
		return tokFloat
	}
	return tokOther
}

// goString is a tree string as a Go string: a lone surrogate (kept by the
// tree as WTF-8, as Python keeps it) becomes U+FFFD, as encoding/json makes
// it.
func goString(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 {
			b.WriteRune(utf8.RuneError)
			if s[i] == 0xED && i+2 < len(s) {
				n = 3 // a WTF-8 surrogate is one code point
			}
		} else {
			b.WriteString(s[i : i+n])
		}
		i += n
	}
	return b.String()
}

// value reads x (a tree value) into v (settable) as pydantic's lax mode reads
// it into the equivalent Python type.
func (r laxReader) value(x any, v reflect.Value) error {
	t := v.Type()
	tok := tokenOf(x)
	if t.Kind() == reflect.Pointer {
		if tok == tokNull {
			v.SetZero()
			return nil
		}
		p := reflect.New(t.Elem())
		if err := r.value(x, p.Elem()); err != nil {
			return err
		}
		v.Set(p)
		return nil
	}
	if t.Kind() == reflect.Interface && t.NumMethod() == 0 {
		if x == nil {
			v.SetZero()
		} else {
			v.Set(reflect.ValueOf(natives(x)))
		}
		return nil
	}
	if t.Kind() != reflect.Struct && reflect.PointerTo(t).Implements(enumType) {
		return r.enum(x, v)
	}
	return r.plain(x, v)
}

// plain is value for a type that is no pointer, any or enum.
func (r laxReader) plain(x any, v reflect.Value) error {
	t, tok := v.Type(), tokenOf(x)
	if pyjson.IsRaw(t) {
		// JSON text (wire.JSON): the value as Python's json.dumps writes it,
		// NaN and Infinity included, which encoding/json would refuse.
		raw, err := pyjson.Dump(x)
		if err != nil {
			return err
		}
		v.SetBytes(raw)
		return nil
	}
	if tok == tokNull && t.Kind() != reflect.Interface && !reflect.PointerTo(t).Implements(jsonUnmarshalerType) &&
		reflect.PointerTo(t).Implements(textUnmarshalerType) {
		// encoding/json leaves a TextUnmarshaler alone on null; Python
		// refuses None for a required str-like choice (a Literal) with the
		// same message as any value not among the choices, which is what
		// UnmarshalText gives for the empty text it cannot hold.
		scratch := reflect.New(t).Interface().(encoding.TextUnmarshaler)
		if err := scratch.UnmarshalText(nil); err != nil {
			return err
		}
		return fmt.Errorf("input should be a valid %s, not null", t)
	}
	if t.Kind() == reflect.Interface || reflect.PointerTo(t).Implements(jsonUnmarshalerType) ||
		reflect.PointerTo(t).Implements(textUnmarshalerType) {
		raw, err := pyjson.Dump(x)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, v.Addr().Interface())
	}
	if tok == tokNull {
		return fmt.Errorf("input should be a valid %s, not null", t)
	}
	switch t.Kind() {
	case reflect.String:
		s, ok := x.(string)
		if !ok {
			return errors.New("input should be a valid string")
		}
		v.SetString(goString(s))
	case reflect.Bool:
		b, err := laxBool(x)
		if err != nil {
			return err
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := laxInt(x)
		if err != nil {
			return err
		}
		if !n.IsInt64() || v.OverflowInt(n.Int64()) {
			return fmt.Errorf("%s is out of range for %s", n, t)
		}
		v.SetInt(n.Int64())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		n, err := laxInt(x)
		if err != nil {
			return err
		}
		if !n.IsUint64() || v.OverflowUint(n.Uint64()) {
			return fmt.Errorf("%s is out of range for %s", n, t)
		}
		v.SetUint(n.Uint64())
	case reflect.Float32, reflect.Float64:
		f, err := laxFloat(x)
		if err != nil {
			return err
		}
		if !math.IsInf(f, 0) && v.OverflowFloat(f) {
			return fmt.Errorf("%v is out of range for %s", f, t)
		}
		v.SetFloat(f)
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			// Python's bytes field reads a str as its UTF-8 bytes (a lone
			// surrogate has none) and refuses a list.
			s, ok := x.(string)
			if !ok {
				return errors.New("input should be a valid bytes")
			}
			if !utf8.ValidString(s) {
				return errors.New("input should be a valid bytes: a lone surrogate has no UTF-8 bytes")
			}
			v.SetBytes([]byte(s))
			return nil
		}
		items, ok := x.([]any)
		if !ok {
			return errors.New("input should be a valid list")
		}
		out := reflect.MakeSlice(t, len(items), len(items))
		for i, item := range items {
			if err := r.value(item, out.Index(i)); err != nil {
				return fmt.Errorf("%d: %w", i, err)
			}
		}
		v.Set(out)
	case reflect.Array:
		items, ok := x.([]any)
		if !ok {
			return errors.New("input should be a valid tuple")
		}
		if len(items) != t.Len() {
			return fmt.Errorf("input should have %d items, not %d", t.Len(), len(items))
		}
		for i, item := range items {
			if err := r.value(item, v.Index(i)); err != nil {
				return fmt.Errorf("%d: %w", i, err)
			}
		}
	case reflect.Map:
		obj, ok := x.(pyjson.Object)
		if !ok {
			return errors.New("input should be a valid dictionary")
		}
		// In source order (each key at its first position): two keys that
		// read as one (an int key "1" and "01") keep the later one's value,
		// as the Python dict pydantic builds does.
		out := reflect.MakeMapWithSize(t, len(obj))
		for _, m := range obj {
			key := reflect.New(t.Key()).Elem()
			kr := r
			kr.defaultKey = r.unlimited
			if err := kr.value(m.Key, key); err != nil {
				return fmt.Errorf("%s (key): %w", pyStrRepr(goString(m.Key)), err)
			}
			val := reflect.New(t.Elem()).Elem()
			if err := r.value(m.Value, val); err != nil {
				return fmt.Errorf("%s: %w", pyStrRepr(goString(m.Key)), err)
			}
			out.SetMapIndex(key, val)
		}
		v.Set(out)
	case reflect.Struct:
		obj, ok := x.(pyjson.Object)
		if !ok {
			return errors.New("input should be an object")
		}
		sf, ok := nestedStructs.Load(t)
		if !ok {
			sf, _ = nestedStructs.LoadOrStore(t, describeStruct(t))
		}
		return r.fill(sf.(structFields), obj, v, r.strictType(t))
	default:
		return fmt.Errorf("an app event field cannot be a %s", t)
	}
	return nil
}

// millis reads a time.Duration field tagged unit:"ms" (or a pointer to
// one): the wire's whole milliseconds, read by Python's lax int rules (null
// for a pointer is nil), times time.Millisecond. A count of milliseconds a
// Duration cannot hold is refused.
func millis(x any, v reflect.Value) error {
	if v.Kind() == reflect.Pointer {
		if tokenOf(x) == tokNull {
			v.SetZero()
			return nil
		}
		p := reflect.New(v.Type().Elem())
		if err := millis(x, p.Elem()); err != nil {
			return err
		}
		v.Set(p)
		return nil
	}
	if tokenOf(x) == tokNull {
		return errors.New("input should be a valid integer, not null")
	}
	n, err := laxInt(x)
	if err != nil {
		return err
	}
	const most = math.MaxInt64 / int64(time.Millisecond)
	if !n.IsInt64() || n.Int64() > most || n.Int64() < -most {
		return fmt.Errorf("%s ms is out of range for a time.Duration", n)
	}
	v.SetInt(n.Int64() * int64(time.Millisecond))
	return nil
}

// natives is a tree value as encoding/json decodes into an any (nil, bool,
// float64, string, []any, map[string]any), except that NaN and ±Infinity are
// read too, as Python's Any field holds them.
func natives(x any) any {
	switch x := x.(type) {
	case pyjson.Number:
		f, _ := x.Float64()
		return f
	case string:
		return goString(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = natives(item)
		}
		return out
	case pyjson.Object:
		out := make(map[string]any, len(x))
		for _, m := range x {
			out[goString(m.Key)] = natives(m.Value)
		}
		return out
	}
	return x
}

// laxInt is pydantic's lax int: an int; a bool (0 or 1); a float with no
// fraction, strictly between -2⁶³ and 2⁶³; a string of digits (surrounding
// whitespace ignored, single underscores between digits, optionally ".0…").
func laxInt(x any) (*big.Int, error) {
	switch tokenOf(x) {
	case tokBool:
		if x.(bool) {
			return big.NewInt(1), nil
		}
		return big.NewInt(0), nil
	case tokInt:
		n, ok := new(big.Int).SetString(string(x.(pyjson.Number)), 10)
		if !ok {
			return nil, errors.New("input should be a valid integer")
		}
		return n, nil
	case tokFloat:
		f, err := x.(pyjson.Number).Float64()
		if err != nil {
			return nil, err
		}
		switch {
		case math.IsInf(f, 0) || math.IsNaN(f):
			return nil, errors.New("input should be a finite number")
		case f != math.Trunc(f):
			return nil, errors.New("input should be a valid integer, got a number with a fractional part")
		case f <= -twoTo63 || f >= twoTo63:
			return nil, errors.New("unable to parse input string as an integer, exceeded maximum size")
		}
		return big.NewInt(int64(f)), nil
	case tokString:
		s := strings.TrimSpace(x.(string))
		if !laxIntText.MatchString(s) {
			return nil, errors.New("input should be a valid integer, unable to parse string as an integer")
		}
		s, _, _ = strings.Cut(strings.ReplaceAll(s, "_", ""), ".")
		n, _ := new(big.Int).SetString(strings.TrimPrefix(s, "+"), 10)
		return n, nil
	}
	return nil, errors.New("input should be a valid integer")
}

// laxFloat is pydantic's lax float: a number (an integer too large for a
// float is refused; NaN and ±Infinity are read, and so is a float literal
// beyond float64, which Python's json already read as ±Infinity); a bool; a
// string (see laxFloatString).
func laxFloat(x any) (float64, error) {
	switch tokenOf(x) {
	case tokBool:
		if x.(bool) {
			return 1, nil
		}
		return 0, nil
	case tokInt:
		f, err := strconv.ParseFloat(string(x.(pyjson.Number)), 64)
		if err != nil {
			return 0, errors.New("input should be a valid number")
		}
		if f == 0 {
			return 0, nil // Python's int has no -0
		}
		return f, nil
	case tokFloat:
		return x.(pyjson.Number).Float64()
	case tokString:
		if f, ok := laxFloatString(x.(string)); ok {
			return f, nil
		}
		return 0, errors.New("input should be a valid number, unable to parse string as a number")
	}
	return 0, errors.New("input should be a valid number")
}

// laxFloatString is pydantic-core's str_as_float: s with surrounding
// whitespace ignored, read by Rust's f64 parser; failing that, s as it is
// (whitespace included, so " 1_0" is refused) with its underscores removed,
// unless one leads, trails or doubles.
func laxFloatString(s string) (float64, bool) {
	if f, ok := rustF64(strings.TrimSpace(s)); ok {
		return f, true
	}
	if strings.HasPrefix(s, "_") || strings.HasSuffix(s, "_") || strings.Contains(s, "__") {
		return 0, false
	}
	return rustF64(strings.ReplaceAll(s, "_", ""))
}

// rustF64 is Rust's str::parse::<f64>: a decimal number, or inf, infinity or
// nan in any case, each with an optional sign; out of range is ±Inf or 0.
func rustF64(s string) (float64, bool) {
	if m := laxFloatSpecial.FindStringSubmatch(s); m != nil {
		if strings.EqualFold(m[2], "nan") {
			return math.NaN(), true
		}
		if m[1] == "-" {
			return math.Inf(-1), true
		}
		return math.Inf(1), true
	}
	if !laxFloatText.MatchString(s) {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	return f, true
}

// laxBool is pydantic's lax bool: a bool; the number 0 or 1 (int or float);
// a string that is, in any case and without surrounding whitespace, one of
// 0 off f false n no / 1 on t true y yes.
func laxBool(x any) (bool, error) {
	switch tokenOf(x) {
	case tokBool:
		return x.(bool), nil
	case tokInt:
		n, ok := new(big.Int).SetString(string(x.(pyjson.Number)), 10)
		if ok && n.Sign() == 0 {
			return false, nil
		}
		if ok && n.IsInt64() && n.Int64() == 1 {
			return true, nil
		}
	case tokFloat:
		f, err := x.(pyjson.Number).Float64()
		if err == nil && f == 0 {
			return false, nil
		}
		if err == nil && f == 1 {
			return true, nil
		}
	case tokString:
		switch strings.ToLower(x.(string)) {
		case "0", "off", "f", "false", "n", "no":
			return false, nil
		case "1", "on", "t", "true", "y", "yes":
			return true, nil
		}
		return false, errors.New("input should be a valid boolean, unable to interpret input")
	}
	return false, errors.New("input should be a valid boolean")
}

var enumType = reflect.TypeFor[schemaEnum]()

// enum reads x into v, whose type has a JSONSchemaEnum method.
//
// In a tool's arguments it is a Python Literal: x itself is one of the
// values, a str an equal str, a number or a bool a number or a bool of equal
// value (Python's 1 == 1.0 == True); a string of digits is no number.
//
// In an event it is a Python Enum over the type (IntEnum, class E(str, Enum)):
// x is read as the type reads it, and what was read is one of the values, so
// "1" is the member 1, as a map's key always is. No bool can be such an Enum;
// a plain Enum of bools takes what a Literal does.
func (r laxReader) enum(x any, v reflect.Value) error {
	t := v.Type()
	values := enumTrees(t)
	if (r.set != nil || r.defaultKey) && t.Kind() != reflect.Bool {
		if err := r.plain(x, v); err != nil {
			return notOneOf(values)
		}
		read, err := pyjson.ToTree(v.Interface())
		if err != nil || !slices.ContainsFunc(values, func(want any) bool { return sameValue(read, want) }) {
			return notOneOf(values)
		}
		return nil
	}
	if !slices.ContainsFunc(values, func(want any) bool { return sameValue(x, want) }) {
		return notOneOf(values)
	}
	return r.plain(x, v)
}

// enumTrees are the JSONSchemaEnum values of t, as they are sent.
func enumTrees(t reflect.Type) []any {
	var trees []any
	for _, value := range reflect.New(t).Interface().(schemaEnum).JSONSchemaEnum() {
		if tree, err := pyjson.ToTree(value); err == nil {
			trees = append(trees, tree)
		}
	}
	return trees
}

// notOneOf is pydantic's refusal of a value outside a closed set.
func notOneOf(values []any) error {
	reprs := make([]string, len(values))
	for i, want := range values {
		reprs[i] = literalRepr(want)
	}
	switch len(reprs) {
	case 0:
		return errors.New("input should be one of no values")
	case 1:
		return fmt.Errorf("input should be %s", reprs[0])
	}
	return fmt.Errorf("input should be %s or %s", strings.Join(reprs[:len(reprs)-1], ", "), reprs[len(reprs)-1])
}

// sameValue is Python's == between two scalar tree values.
func sameValue(a, b any) bool {
	switch b := b.(type) {
	case nil:
		return a == nil
	case string:
		s, ok := a.(string)
		return ok && goString(s) == b
	}
	x, ok := literalRat(a)
	if !ok {
		return false
	}
	y, ok := literalRat(b)
	return ok && x.Cmp(y) == 0
}

// literalRat is a JSON number or bool as an exact value; NaN and ±Infinity
// equal nothing.
func literalRat(x any) (*big.Rat, bool) {
	switch v := x.(type) {
	case bool:
		if v {
			return big.NewRat(1, 1), true
		}
		return new(big.Rat), true
	case pyjson.Number:
		if v.IsInt() {
			return new(big.Rat).SetString(string(v))
		}
		f, err := v.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, false
		}
		// Python compares the float the text reads as, not the text.
		return new(big.Rat).SetFloat64(f), true
	}
	return nil, false
}

func literalRepr(want any) string {
	switch want := want.(type) {
	case nil:
		return "None"
	case string:
		return pyStrRepr(want)
	case bool:
		if want {
			return "True"
		}
		return "False"
	}
	return fmt.Sprint(want)
}
