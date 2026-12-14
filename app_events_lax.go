package voqalize

// How an app event's payload values are read: pydantic's default (lax)
// validation, which is what the Python SDK's AppEvents.parse applies to the
// same JSON. The rules are listed on [AppEvents.Parse]; each was checked
// against the pinned pydantic (2.14, pydantic-core 2.50).

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var (
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()

	// laxIntText is a string pydantic reads as an int: digits with single
	// underscores between them, then optionally a point and zeros only.
	laxIntText = regexp.MustCompile(`^[+-]?[0-9](_?[0-9])*(\.0+)?$`)
	// laxFloatText is a string (underscores removed) pydantic reads as a
	// float, as Rust's f64 parser does; laxFloatSpecial its inf and nan.
	laxFloatText    = regexp.MustCompile(`^[+-]?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?$`)
	laxFloatSpecial = regexp.MustCompile(`(?i)^([+-]?)(inf|infinity|nan)$`)

	// nestedStructs caches describeStruct for struct-typed fields.
	nestedStructs sync.Map // reflect.Type → structFields

	twoTo63 = math.Ldexp(1, 63)
)

// fill sets v (a struct) from an object's fields: every key must name a field
// (exactly, case included), every required field must be present, and each
// value is read laxly.
func (sf structFields) fill(fields map[string]json.RawMessage, v reflect.Value) error {
	for k := range fields {
		if _, ok := sf.fields[k]; !ok {
			return fmt.Errorf("%s: extra inputs are not permitted", pyStrRepr(k))
		}
	}
	for _, k := range sf.required {
		if _, ok := fields[k]; !ok {
			return fmt.Errorf("%s: field required", pyStrRepr(k))
		}
	}
	for k, raw := range fields {
		f, err := fieldByIndexAlloc(v, sf.fields[k])
		if err != nil {
			return err
		}
		if err := laxValue(raw, f); err != nil {
			return fmt.Errorf("%s: %w", pyStrRepr(k), err)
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

// jsonToken is the kind of a JSON value by its first byte.
type jsonToken int

const (
	tokOther jsonToken = iota
	tokNull
	tokBool
	tokString
	tokInt   // a number written without a point or an exponent
	tokFloat // a number written with one (Python's json reads it as a float)
)

func tokenOf(raw []byte) jsonToken {
	if len(raw) == 0 {
		return tokOther
	}
	switch c := raw[0]; {
	case c == 'n':
		return tokNull
	case c == 't' || c == 'f':
		return tokBool
	case c == '"':
		return tokString
	case c == '-' || (c >= '0' && c <= '9'):
		if bytes.ContainsAny(raw, ".eE") {
			return tokFloat
		}
		return tokInt
	}
	return tokOther
}

// laxValue reads raw (one JSON value) into v (settable) as pydantic's lax
// mode reads it into the equivalent Python type.
func laxValue(raw json.RawMessage, v reflect.Value) error {
	raw = bytes.TrimSpace(raw)
	t := v.Type()
	tok := tokenOf(raw)
	if t.Kind() == reflect.Pointer {
		if tok == tokNull {
			v.SetZero()
			return nil
		}
		p := reflect.New(t.Elem())
		if err := laxValue(raw, p.Elem()); err != nil {
			return err
		}
		v.Set(p)
		return nil
	}
	if t.Kind() == reflect.Interface || reflect.PointerTo(t).Implements(jsonUnmarshalerType) ||
		reflect.PointerTo(t).Implements(textUnmarshalerType) {
		return json.Unmarshal(raw, v.Addr().Interface())
	}
	if tok == tokNull {
		return fmt.Errorf("input should be a valid %s, not null", t)
	}
	switch t.Kind() {
	case reflect.String:
		if tok != tokString {
			return errors.New("input should be a valid string")
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		v.SetString(s)
	case reflect.Bool:
		b, err := laxBool(raw, tok)
		if err != nil {
			return err
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := laxInt(raw, tok)
		if err != nil {
			return err
		}
		if !n.IsInt64() || v.OverflowInt(n.Int64()) {
			return fmt.Errorf("%s is out of range for %s", n, t)
		}
		v.SetInt(n.Int64())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		n, err := laxInt(raw, tok)
		if err != nil {
			return err
		}
		if !n.IsUint64() || v.OverflowUint(n.Uint64()) {
			return fmt.Errorf("%s is out of range for %s", n, t)
		}
		v.SetUint(n.Uint64())
	case reflect.Float32, reflect.Float64:
		f, err := laxFloat(raw, tok)
		if err != nil {
			return err
		}
		if !math.IsInf(f, 0) && v.OverflowFloat(f) {
			return fmt.Errorf("%v is out of range for %s", f, t)
		}
		v.SetFloat(f)
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 && tok == tokString {
			// Python's bytes field reads a str as its UTF-8 bytes.
			var s string
			if err := json.Unmarshal(raw, &s); err != nil {
				return err
			}
			v.SetBytes([]byte(s))
			return nil
		}
		var items []json.RawMessage
		if raw[0] != '[' || json.Unmarshal(raw, &items) != nil {
			return errors.New("input should be a valid list")
		}
		out := reflect.MakeSlice(t, len(items), len(items))
		for i, item := range items {
			if err := laxValue(item, out.Index(i)); err != nil {
				return fmt.Errorf("%d: %w", i, err)
			}
		}
		v.Set(out)
	case reflect.Array:
		var items []json.RawMessage
		if raw[0] != '[' || json.Unmarshal(raw, &items) != nil {
			return errors.New("input should be a valid tuple")
		}
		if len(items) != t.Len() {
			return fmt.Errorf("input should have %d items, not %d", t.Len(), len(items))
		}
		for i, item := range items {
			if err := laxValue(item, v.Index(i)); err != nil {
				return fmt.Errorf("%d: %w", i, err)
			}
		}
	case reflect.Map:
		var items map[string]json.RawMessage
		if raw[0] != '{' || json.Unmarshal(raw, &items) != nil {
			return errors.New("input should be a valid dictionary")
		}
		out := reflect.MakeMapWithSize(t, len(items))
		for k, item := range items {
			key := reflect.New(t.Key()).Elem()
			if err := laxValue(json.RawMessage(strconv.Quote(k)), key); err != nil {
				return fmt.Errorf("%s (key): %w", pyStrRepr(k), err)
			}
			val := reflect.New(t.Elem()).Elem()
			if err := laxValue(item, val); err != nil {
				return fmt.Errorf("%s: %w", pyStrRepr(k), err)
			}
			out.SetMapIndex(key, val)
		}
		v.Set(out)
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if raw[0] != '{' || json.Unmarshal(raw, &fields) != nil {
			return errors.New("input should be an object")
		}
		sf, ok := nestedStructs.Load(t)
		if !ok {
			sf, _ = nestedStructs.LoadOrStore(t, describeStruct(t))
		}
		return sf.(structFields).fill(fields, v)
	default:
		return fmt.Errorf("an app event field cannot be a %s", t)
	}
	return nil
}

// jsonString is a JSON string token's text.
func jsonString(raw []byte) (string, error) {
	var s string
	err := json.Unmarshal(raw, &s)
	return s, err
}

// laxInt is pydantic's lax int: an int; a bool (0 or 1); a float with no
// fraction, strictly between -2⁶³ and 2⁶³; a string of digits (surrounding
// whitespace ignored, single underscores between digits, optionally ".0…").
func laxInt(raw []byte, tok jsonToken) (*big.Int, error) {
	switch tok {
	case tokBool:
		if string(raw) == "true" {
			return big.NewInt(1), nil
		}
		return big.NewInt(0), nil
	case tokInt:
		n, ok := new(big.Int).SetString(string(raw), 10)
		if !ok {
			return nil, errors.New("input should be a valid integer")
		}
		return n, nil
	case tokFloat:
		f, err := strconv.ParseFloat(string(raw), 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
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
		s, err := jsonString(raw)
		if err != nil {
			return nil, err
		}
		s = strings.TrimSpace(s)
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
// float is refused; a float literal too large is ±Inf, as Python's json reads
// it); a bool; a string Rust's f64 parser reads once surrounding whitespace is
// ignored and single underscores (not leading or trailing) are removed, inf,
// infinity and nan in any case included.
func laxFloat(raw []byte, tok jsonToken) (float64, error) {
	switch tok {
	case tokBool:
		if string(raw) == "true" {
			return 1, nil
		}
		return 0, nil
	case tokInt, tokFloat:
		f, err := strconv.ParseFloat(string(raw), 64)
		if err != nil {
			if !errors.Is(err, strconv.ErrRange) || tok == tokInt {
				return 0, errors.New("input should be a valid number")
			}
		}
		if tok == tokInt && f == 0 {
			return 0, nil // Python's int has no -0
		}
		return f, nil
	case tokString:
		s, err := jsonString(raw)
		if err != nil {
			return 0, err
		}
		s = strings.TrimSpace(s)
		bad := errors.New("input should be a valid number, unable to parse string as a number")
		if strings.HasPrefix(s, "_") || strings.HasSuffix(s, "_") || strings.Contains(s, "__") {
			return 0, bad
		}
		s = strings.ReplaceAll(s, "_", "")
		if m := laxFloatSpecial.FindStringSubmatch(s); m != nil {
			if strings.EqualFold(m[2], "nan") {
				return math.NaN(), nil
			}
			if m[1] == "-" {
				return math.Inf(-1), nil
			}
			return math.Inf(1), nil
		}
		if !laxFloatText.MatchString(s) {
			return 0, bad
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return 0, bad
		}
		return f, nil
	}
	return 0, errors.New("input should be a valid number")
}

// laxBool is pydantic's lax bool: a bool; the number 0 or 1 (int or float);
// a string that is, in any case and without surrounding whitespace, one of
// 0 off f false n no / 1 on t true y yes.
func laxBool(raw []byte, tok jsonToken) (bool, error) {
	switch tok {
	case tokBool:
		return string(raw) == "true", nil
	case tokInt:
		n, ok := new(big.Int).SetString(string(raw), 10)
		if ok && n.Sign() == 0 {
			return false, nil
		}
		if ok && n.IsInt64() && n.Int64() == 1 {
			return true, nil
		}
	case tokFloat:
		f, err := strconv.ParseFloat(string(raw), 64)
		if err == nil && f == 0 {
			return false, nil
		}
		if err == nil && f == 1 {
			return true, nil
		}
	case tokString:
		s, err := jsonString(raw)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(s) {
		case "0", "off", "f", "false", "n", "no":
			return false, nil
		case "1", "on", "t", "true", "y", "yes":
			return true, nil
		}
		return false, errors.New("input should be a valid boolean, unable to interpret input")
	}
	return false, errors.New("input should be a valid boolean")
}
