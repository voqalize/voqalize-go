package conformance

// Python value semantics for the JSON the kit reads back from a brain.
//
// The Python kit holds a brain's RTVI data and backchannel state as json.loads
// output (dict, list, str, int, float, bool, None), compares it with ==,
// formats it into failure messages with repr()/str(), and calls .get on it. The
// report text has to match Python's byte for byte, so the Go kit keeps the same
// values (an ordered tree: nil, bool, pyjson.Number, string, []any,
// pyjson.Object) and implements those operations here: parseValue (json.loads
// for wire.JSON), dumpValue (json.dumps), pyRepr, pyStr, pyEqual, pyTruthy,
// pyGet, pyIter, pyContains. The operations that raise in Python
// (AttributeError, TypeError) return a *pyError carrying the same class and
// message.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// pyError is an error the Python kit would raise as a Python exception of
// class Class; the report shows it as "<Class>: <Msg>".
type pyError struct {
	Class string
	Msg   string
}

func (e *pyError) Error() string { return e.Msg }

// parseValue reads JSON text as json.loads does into the ordered tree. nil or
// empty text is None. A repeated key keeps its first position and its last
// value. NaN and Infinity are read as numbers.
func parseValue(j wire.JSON) (any, error) {
	if len(bytes.TrimSpace(j)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(nonStandardNumbers(j)))
	dec.UseNumber()
	v, err := readValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("conformance: trailing data after JSON value")
	}
	return v, nil
}

// The sentinel strings NaN/Infinity are rewritten to before encoding/json
// reads the text, and read back as numbers.
const (
	nanSentinel    = "\x00pyjson:NaN"
	infSentinel    = "\x00pyjson:Infinity"
	negInfSentinel = "\x00pyjson:-Infinity"
)

// nonStandardNumbers rewrites the bare NaN, Infinity and -Infinity tokens
// json.loads accepts (outside strings) into sentinel strings.
func nonStandardNumbers(j []byte) []byte {
	if !bytes.Contains(j, []byte("NaN")) && !bytes.Contains(j, []byte("Infinity")) {
		return j
	}
	var out bytes.Buffer
	inStr, esc := false, false
	for i := 0; i < len(j); i++ {
		c := j[i]
		if inStr {
			out.WriteByte(c)
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch {
		case c == '"':
			inStr = true
			out.WriteByte(c)
		case bytes.HasPrefix(j[i:], []byte("NaN")):
			out.WriteString(`"\u0000` + nanSentinel[1:] + `"`)
			i += 2
		case bytes.HasPrefix(j[i:], []byte("-Infinity")):
			out.WriteString(`"\u0000` + negInfSentinel[1:] + `"`)
			i += 8
		case bytes.HasPrefix(j[i:], []byte("Infinity")):
			out.WriteString(`"\u0000` + infSentinel[1:] + `"`)
			i += 7
		default:
			out.WriteByte(c)
		}
	}
	return out.Bytes()
}

func readValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			var obj pyjson.Object
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, _ := kt.(string)
				v, err := readValue(dec)
				if err != nil {
					return nil, err
				}
				replaced := false
				for i := range obj {
					if obj[i].Key == key {
						obj[i].Value = v
						replaced = true
						break
					}
				}
				if !replaced {
					obj = append(obj, pyjson.Member{Key: key, Value: v})
				}
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			if obj == nil {
				obj = pyjson.Object{}
			}
			return obj, nil
		case '[':
			arr := []any{}
			for dec.More() {
				v, err := readValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return arr, nil
		}
		return nil, fmt.Errorf("conformance: unexpected %v", t)
	case json.Number:
		return normNumber(string(t)), nil
	case string:
		switch t {
		case nanSentinel:
			return pyjson.Number("NaN"), nil
		case infSentinel:
			return pyjson.Number("Infinity"), nil
		case negInfSentinel:
			return pyjson.Number("-Infinity"), nil
		}
		return t, nil
	case bool:
		return t, nil
	case nil:
		return nil, nil
	}
	return nil, fmt.Errorf("conformance: unexpected token %v", tok)
}

// normNumber puts a JSON number in the form json.dumps writes it after
// json.loads read it: integers in canonical digits ("-0" is 0), floats as
// Python's repr (an overflow is Infinity, an underflow 0.0).
func normNumber(s string) pyjson.Number {
	if isIntText(s) {
		var b big.Int
		if _, ok := b.SetString(s, 10); ok {
			return pyjson.Number(b.String())
		}
		return pyjson.Number(s)
	}
	f, err := strconv.ParseFloat(s, 64)
	if ne, ok := err.(*strconv.NumError); err != nil && (!ok || ne.Err != strconv.ErrRange) {
		return pyjson.Number(s)
	}
	return pyjson.Number(floatJSON(f))
}

func isIntText(s string) bool {
	return !strings.ContainsAny(s, ".eEIN")
}

// floatRepr is Python's repr(float).
func floatRepr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	if f == 0 {
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	// Shortest round-trip digits, then Python's 'r' layout: scientific when
	// the decimal exponent is < -4 or >= 16.
	sci := strconv.FormatFloat(f, 'e', -1, 64) // d.ddde±XX
	neg := strings.HasPrefix(sci, "-")
	if neg {
		sci = sci[1:]
	}
	mant, expText, _ := strings.Cut(sci, "e")
	exp, _ := strconv.Atoi(expText)
	digits := strings.Replace(mant, ".", "", 1)
	decpt := exp + 1
	var out string
	if decpt <= -4 || decpt > 16 {
		m := digits[:1]
		if len(digits) > 1 {
			m += "." + digits[1:]
		}
		e := decpt - 1
		sign := "+"
		if e < 0 {
			sign = "-"
			e = -e
		}
		out = fmt.Sprintf("%se%s%02d", m, sign, e)
	} else if decpt <= 0 {
		out = "0." + strings.Repeat("0", -decpt) + digits
	} else if decpt >= len(digits) {
		out = digits + strings.Repeat("0", decpt-len(digits)) + ".0"
	} else {
		out = digits[:decpt] + "." + digits[decpt:]
	}
	if neg {
		out = "-" + out
	}
	return out
}

// floatJSON is how json.dumps writes a float: repr, with NaN/Infinity.
func floatJSON(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return floatRepr(f)
}

func numberFloat(n pyjson.Number) float64 {
	switch n {
	case "NaN":
		return math.NaN()
	case "Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	f, _ := strconv.ParseFloat(string(n), 64)
	return f
}

// dumpValue writes the tree as json.dumps does (", "/": " separators,
// ensure_ascii).
func dumpValue(v any) wire.JSON {
	var b strings.Builder
	dumpTo(&b, v)
	return wire.JSON(b.String())
}

func dumpTo(b *strings.Builder, v any) {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if t {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case pyjson.Number:
		b.WriteString(string(t))
	case int:
		b.WriteString(strconv.Itoa(t))
	case uint64:
		b.WriteString(strconv.FormatUint(t, 10))
	case string:
		dumpString(b, t)
	case []any:
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteString(", ")
			}
			dumpTo(b, e)
		}
		b.WriteByte(']')
	case pyjson.Object:
		b.WriteByte('{')
		for i, m := range t {
			if i > 0 {
				b.WriteString(", ")
			}
			dumpString(b, m.Key)
			b.WriteString(": ")
			dumpTo(b, m.Value)
		}
		b.WriteByte('}')
	default:
		panic(fmt.Sprintf("conformance: dumpValue of %T", v))
	}
}

func dumpString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			switch {
			case r < 0x20 || r == 0x7f:
				fmt.Fprintf(b, `\u%04x`, r)
			case r < 0x7f:
				b.WriteRune(r)
			case r > 0xffff:
				r -= 0x10000
				fmt.Fprintf(b, `\u%04x\u%04x`, 0xd800+(r>>10), 0xdc00+(r&0x3ff))
			default:
				fmt.Fprintf(b, `\u%04x`, r)
			}
		}
	}
	b.WriteByte('"')
}

// pyTypeName is type(v).__name__ for a tree value.
func pyTypeName(v any) string {
	switch t := v.(type) {
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case pyjson.Number:
		if isIntText(string(t)) {
			return "int"
		}
		return "float"
	case int, uint64:
		return "int"
	case string:
		return "str"
	case []any:
		return "list"
	case pyjson.Object:
		return "dict"
	}
	return fmt.Sprintf("%T", v)
}

// pyRepr is Python's repr() of a tree value.
func pyRepr(v any) string {
	var b strings.Builder
	reprTo(&b, v)
	return b.String()
}

// pyStr is Python's str() (what an f-string's {x} writes): a str as itself,
// anything else as repr.
func pyStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return pyRepr(v)
}

// reprOpt is repr of an optional string: None for nil.
func reprOpt(s *string) string {
	if s == nil {
		return "None"
	}
	return pyRepr(*s)
}

func reprTo(b *strings.Builder, v any) {
	switch t := v.(type) {
	case nil:
		b.WriteString("None")
	case bool:
		if t {
			b.WriteString("True")
		} else {
			b.WriteString("False")
		}
	case pyjson.Number:
		if isIntText(string(t)) {
			b.WriteString(string(t))
		} else {
			b.WriteString(floatRepr(numberFloat(t)))
		}
	case int:
		b.WriteString(strconv.Itoa(t))
	case uint64:
		b.WriteString(strconv.FormatUint(t, 10))
	case string:
		reprString(b, t)
	case []any:
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteString(", ")
			}
			reprTo(b, e)
		}
		b.WriteByte(']')
	case []string:
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteString(", ")
			}
			reprString(b, e)
		}
		b.WriteByte(']')
	case []uint64:
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(strconv.FormatUint(e, 10))
		}
		b.WriteByte(']')
	case pyjson.Object:
		b.WriteByte('{')
		for i, m := range t {
			if i > 0 {
				b.WriteString(", ")
			}
			reprString(b, m.Key)
			b.WriteString(": ")
			reprTo(b, m.Value)
		}
		b.WriteByte('}')
	default:
		fmt.Fprintf(b, "%v", v)
	}
}

// reprString is Python 3's repr(str).
func reprString(b *strings.Builder, s string) {
	quote := byte('\'')
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		quote = '"'
	}
	b.WriteByte(quote)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == rune(quote) || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(b, `\x%02x`, r)
		case r < 0x7f:
			b.WriteRune(r)
		case isPrintable(r):
			b.WriteRune(r)
		case r <= 0xff:
			fmt.Fprintf(b, `\x%02x`, r)
		case r <= 0xffff:
			fmt.Fprintf(b, `\u%04x`, r)
		default:
			fmt.Fprintf(b, `\U%08x`, r)
		}
	}
	b.WriteByte(quote)
}

// isPrintable approximates Python's str.isprintable for one code point: not
// in categories Cc, Cf, Cs, Co, Cn, Zl, Zp, Zs (space excepted).
func isPrintable(r rune) bool {
	if r == utf8.RuneError {
		return true // U+FFFD itself (So) is printable
	}
	return unicode.IsPrint(r)
}

// pyIsSpace is str.isspace for one code point (str.strip's whitespace).
func pyIsSpace(r rune) bool {
	switch r {
	case 0x1c, 0x1d, 0x1e, 0x1f:
		return true
	}
	return unicode.IsSpace(r)
}

// pyStrip is Python's str.strip().
func pyStrip(s string) string { return strings.TrimFunc(s, pyIsSpace) }

// pyRStrip is Python's str.rstrip().
func pyRStrip(s string) string { return strings.TrimRightFunc(s, pyIsSpace) }

// pyTruthy is Python's bool(v).
func pyTruthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case pyjson.Number:
		if isIntText(string(t)) {
			return strings.Trim(strings.TrimPrefix(string(t), "-"), "0") != ""
		}
		return numberFloat(t) != 0
	case int:
		return t != 0
	case uint64:
		return t != 0
	case string:
		return t != ""
	case []any:
		return len(t) > 0
	case pyjson.Object:
		return len(t) > 0
	}
	return true
}

// pyEqual is Python's == between tree values: dicts compare by key set, not
// order; bools are the ints 0 and 1; ints and floats compare by value.
func pyEqual(a, b any) bool {
	an, aNum := asNumber(a)
	bn, bNum := asNumber(b)
	if aNum || bNum {
		if !aNum || !bNum {
			return false
		}
		return numEqual(an, bn)
	}
	switch x := a.(type) {
	case nil:
		return b == nil
	case string:
		y, ok := b.(string)
		return ok && x == y
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !pyEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	case pyjson.Object:
		y, ok := b.(pyjson.Object)
		if !ok || len(x) != len(y) {
			return false
		}
		for _, m := range x {
			w, ok := y.Get(m.Key)
			if !ok || !pyEqual(m.Value, w) {
				return false
			}
		}
		return true
	}
	return false
}

func asNumber(v any) (pyjson.Number, bool) {
	switch t := v.(type) {
	case bool:
		if t {
			return "1", true
		}
		return "0", true
	case pyjson.Number:
		return t, true
	case int:
		return pyjson.Number(strconv.Itoa(t)), true
	case uint64:
		return pyjson.Number(strconv.FormatUint(t, 10)), true
	}
	return "", false
}

func numEqual(a, b pyjson.Number) bool {
	if isIntText(string(a)) && isIntText(string(b)) {
		var x, y big.Int
		x.SetString(string(a), 10)
		y.SetString(string(b), 10)
		return x.Cmp(&y) == 0
	}
	fa, fb := numberFloat(a), numberFloat(b)
	if math.IsNaN(fa) || math.IsNaN(fb) || math.IsInf(fa, 0) || math.IsInf(fb, 0) {
		return fa == fb
	}
	// Exact comparison of an int with a float, as Python does.
	x, _ := new(big.Float).SetPrec(0).SetString(string(a))
	y, _ := new(big.Float).SetPrec(0).SetString(string(b))
	if x == nil || y == nil {
		return fa == fb
	}
	if !isIntText(string(a)) {
		x = new(big.Float).SetFloat64(fa)
	}
	if !isIntText(string(b)) {
		y = new(big.Float).SetFloat64(fb)
	}
	return x.Cmp(y) == 0
}

// pyGet is v.get(key) (def when absent): an AttributeError unless v is a dict.
func pyGet(v any, key string, def any) (any, error) {
	obj, ok := v.(pyjson.Object)
	if !ok {
		return nil, &pyError{"AttributeError", fmt.Sprintf("'%s' object has no attribute 'get'", pyTypeName(v))}
	}
	if w, ok := obj.Get(key); ok {
		return w, nil
	}
	return def, nil
}

// pyIter is iter(v) as a list: a list's items, a dict's keys, a str's
// characters; a TypeError for anything else.
func pyIter(v any) ([]any, error) {
	switch t := v.(type) {
	case []any:
		return t, nil
	case pyjson.Object:
		out := make([]any, len(t))
		for i, m := range t {
			out[i] = m.Key
		}
		return out, nil
	case string:
		var out []any
		for _, r := range t {
			out = append(out, string(r))
		}
		return out, nil
	}
	return nil, &pyError{"TypeError", fmt.Sprintf("'%s' object is not iterable", pyTypeName(v))}
}

// pyContains is `needle in container` for a str needle.
func pyContains(container any, needle string) (bool, error) {
	switch t := container.(type) {
	case string:
		return strings.Contains(t, needle), nil
	case []any:
		for _, e := range t {
			if pyEqual(e, needle) {
				return true, nil
			}
		}
		return false, nil
	case pyjson.Object:
		_, ok := t.Get(needle)
		return ok, nil
	}
	return false, &pyError{"TypeError", fmt.Sprintf("argument of type '%s' is not iterable", pyTypeName(container))}
}

// obj builds a dict literal from key, value pairs.
func obj(kv ...any) pyjson.Object {
	o := pyjson.Object{}
	for i := 0; i+1 < len(kv); i += 2 {
		o = append(o, pyjson.Member{Key: kv[i].(string), Value: kv[i+1]})
	}
	return o
}

// optString is a *string as a tree value (None for nil).
func optString(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}
