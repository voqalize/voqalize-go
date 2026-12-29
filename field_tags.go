package voqalize

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// The struct tags that say what pydantic's Field(...) says and Go's types
// cannot: default, default_factory, limits, and jsonschema:"-". JSONSchema
// writes them and the lax reader (app events, tool arguments) obeys them. The
// author's rules are on [JSONSchema].

const (
	tagDefault = "default"
	tagFactory = "default_factory"
	tagLimits  = "limits"
)

// fieldRules is what a field's tags say.
type fieldRules struct {
	// optional: the field has a default or a default_factory, so it may be
	// left out; def is the value it then takes, as a tree.
	optional bool
	def      any
	// factory: the schema does not show def.
	factory bool
	limits  []limit
}

// limit is one bound of a limits tag: Python's word for it and its number.
type limit struct {
	op  string // ge, gt, le, lt, min_length, max_length
	num pyjson.Number
	val *big.Rat
}

// notFilled reports a field tagged jsonschema:"-": the brain sets it and the
// page gets it, and no sender may fill it (Python's computed_field).
func notFilled(f reflect.StructField) bool { return f.Tag.Get("jsonschema") == "-" }

// rulesOf reads a field's tags. It fails on a default its type cannot hold
// and on a limit that does not apply to it, which are mistakes in the program.
func rulesOf(f reflect.StructField) (fieldRules, error) {
	var r fieldRules
	fail := func(tag string, err error) (fieldRules, error) {
		return r, fmt.Errorf("voqalize: field %s, tag %s:%q: %w", f.Name, tag, f.Tag.Get(tag), err)
	}
	if text, ok := f.Tag.Lookup(tagLimits); ok {
		var err error
		if r.limits, err = parseLimits(text, f.Type); err != nil {
			return fail(tagLimits, err)
		}
	}
	tag := tagDefault
	text, ok := f.Tag.Lookup(tagDefault)
	if made, both := f.Tag.Lookup(tagFactory); both {
		if ok {
			return fail(tagFactory, errors.New("a field has a default or a default_factory, not both"))
		}
		tag, text, ok, r.factory = tagFactory, made, true, true
	}
	if !ok {
		return r, nil
	}
	r.optional = true
	var err error
	if r.def, err = parseDefault(text, f.Type); err != nil {
		return fail(tag, err)
	}
	if err := r.setDefault(f, reflect.New(f.Type).Elem(), laxReader{}); err != nil {
		return fail(tag, err)
	}
	return r, nil
}

// parseDefault reads a default's text: for a string field (or a pointer to
// one) the string itself, for any other JSON; null is a pointer's nil.
func parseDefault(text string, t reflect.Type) (any, error) {
	if t.Kind() == reflect.Pointer {
		if text == "null" {
			return nil, nil
		}
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
	}
	if t.Kind() == reflect.String && t != jsonNumberType {
		return text, nil
	}
	tree, err := pyjson.Parse([]byte(text))
	if err != nil {
		return nil, errors.New("not JSON (only a string field's default is written without quotes)")
	}
	return tree, nil
}

// setDefault puts the default in v, a new value each time, so two decoded
// structs never share a slice or a map. Python does not validate a default,
// so no limit applies to it.
func (r fieldRules) setDefault(f reflect.StructField, v reflect.Value, lr laxReader) error {
	lr.unlimited = true
	if pyjson.IsMillis(f) {
		return millis(r.def, v)
	}
	return lr.value(r.def, v)
}

// limitWords are each kind's words in the schema.
var limitWords = map[string]map[string]string{
	"number": {"ge": "minimum", "gt": "exclusiveMinimum", "le": "maximum", "lt": "exclusiveMaximum"},
	"string": {"min_length": "minLength", "max_length": "maxLength"},
	"list":   {"min_length": "minItems", "max_length": "maxItems"},
	"dict":   {"min_length": "minProperties", "max_length": "maxProperties"},
}

// limitKind is the kind of limits t takes ("" for none).
func limitKind(t reflect.Type) string {
	if t == rawMessageType || t == wireJSONType || t == jsonNumberType || implementsEither(t, enumType) ||
		implementsEither(t, jsonUnmarshalerType) || implementsEither(t, textUnmarshalerType) {
		return ""
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64:
		return "number"
	case reflect.String:
		return "string"
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return "string"
		}
		return "list"
	case reflect.Map:
		return "dict"
	}
	return ""
}

func deref(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func parseLimits(text string, t reflect.Type) ([]limit, error) {
	t = deref(t)
	words := limitWords[limitKind(t)]
	if words == nil {
		return nil, fmt.Errorf("a %s has no limits", t)
	}
	whole := t.Kind() != reflect.Float32 && t.Kind() != reflect.Float64
	var out []limit
	for part := range strings.SplitSeq(text, ",") {
		op, num, _ := strings.Cut(strings.TrimSpace(part), "=")
		if words[op] == "" {
			var known []string
			for _, w := range []string{"ge", "gt", "le", "lt", "min_length", "max_length"} {
				if words[w] != "" {
					known = append(known, w)
				}
			}
			return nil, fmt.Errorf("%q is not a limit of a %s (%s)", op, t, strings.Join(known, ", "))
		}
		if slices.ContainsFunc(out, func(l limit) bool { return l.op == op }) {
			return nil, fmt.Errorf("%s twice", op)
		}
		tree, err := pyjson.Parse([]byte(num))
		n, ok := tree.(pyjson.Number)
		if err != nil || !ok {
			return nil, fmt.Errorf("%s wants a number: %s=1", op, op)
		}
		val, ok := literalRat(n)
		if !ok || whole && !n.IsInt() || strings.HasSuffix(op, "_length") && val.Sign() < 0 {
			return nil, fmt.Errorf("%s=%s is not a limit of a %s", op, num, t)
		}
		out = append(out, limit{op: op, num: n, val: val})
	}
	return out, nil
}

// limitSchema writes a field's limits into its schema: pydantic writes an
// optional field's on the value inside the anyOf.
func limitSchema(s map[string]any, limits []limit, t reflect.Type) {
	if t.Kind() == reflect.Pointer {
		if alts, ok := s["anyOf"].([]any); ok {
			s, _ = alts[0].(map[string]any)
		}
	}
	words := limitWords[limitKind(deref(t))]
	for _, l := range limits {
		s[words[l.op]] = l.num
	}
}

// checkLimits refuses a decoded value outside its field's limits, in
// pydantic's words.
func checkLimits(limits []limit, v reflect.Value, ms bool) error {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	for _, l := range limits {
		if strings.HasSuffix(l.op, "_length") {
			if err := checkLength(l, v); err != nil {
				return err
			}
			continue
		}
		cmp, ordered := compare(v, l.val, ms)
		var ok bool
		var words string
		switch l.op {
		case "ge":
			ok, words = cmp >= 0, "greater than or equal to"
		case "gt":
			ok, words = cmp > 0, "greater than"
		case "le":
			ok, words = cmp <= 0, "less than or equal to"
		case "lt":
			ok, words = cmp < 0, "less than"
		}
		if !ok || !ordered {
			return fmt.Errorf("input should be %s %s", words, l.num)
		}
	}
	return nil
}

// compare orders a number field against a limit; false for NaN, which no
// limit admits.
func compare(v reflect.Value, with *big.Rat, ms bool) (int, bool) {
	x := new(big.Rat)
	switch {
	case v.CanInt():
		n := v.Int()
		if ms {
			n /= 1e6
		}
		x.SetInt64(n)
	case v.CanUint():
		x.SetUint64(v.Uint())
	default:
		f := v.Float()
		switch {
		case math.IsNaN(f):
			return 0, false
		case math.IsInf(f, 0):
			return int(math.Copysign(1, f)), true
		}
		x.SetFloat64(f)
	}
	return x.Cmp(with), true
}

func checkLength(l limit, v reflect.Value) error {
	n, what, unit, after := v.Len(), "", "", ""
	switch {
	case v.Kind() == reflect.String:
		n, what, unit = utf8.RuneCountInString(v.String()), "string", "character"
	case v.Kind() == reflect.Map:
		what, unit, after = "dictionary", "item", " after validation, not "+strconv.Itoa(n)
	case v.Type().Elem().Kind() == reflect.Uint8:
		what, unit = "data", "byte"
	default:
		what, unit, after = "list", "item", " after validation, not "+strconv.Itoa(n)
	}
	cmp, bound := big.NewRat(int64(n), 1).Cmp(l.val), "at least"
	if l.op == "max_length" {
		cmp, bound = -cmp, "at most"
	}
	if cmp >= 0 {
		return nil
	}
	if l.num != "1" {
		unit += "s"
	}
	return fmt.Errorf("%s should have %s %s %s%s", what, bound, l.num, unit, after)
}

// checkTags reads the tags of every struct t reaches, so that a mistake in
// one is found when an event set is built and not when a page sends it.
func checkTags(t reflect.Type, seen map[reflect.Type]bool) error {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return checkTags(t.Elem(), seen)
	case reflect.Struct:
	default:
		return nil
	}
	if seen[t] {
		return nil
	}
	seen[t] = true
	for _, f := range pyjson.Fields(t) {
		sf := t.FieldByIndex(f.Index)
		if _, err := rulesOf(sf); err != nil {
			return fmt.Errorf("%w (in %s)", err, t)
		}
		if err := checkTags(sf.Type, seen); err != nil {
			return err
		}
	}
	return nil
}
