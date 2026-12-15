// Package pyjson reads JSON the way Python's json.loads does and writes it
// byte-for-byte the way Python's json.dumps does with default settings
// (separators ", " and ": ", ensure_ascii=True, allow_nan=True), so the Go SDK
// puts the same bytes on the wire as the Python SDK for SessionStart.init and
// RTVIFrame.data (wire.JSON), and the golden test can render decoded values in
// the parity bench's expect convention.
//
// Values are an ordered tree, so key order and exact numbers survive:
//
//	nil            JSON null
//	bool           true / false
//	Number         a number, as text (see Number)
//	string         a string
//	[]any          an array
//	Object         an object, members in order
//
// Reading follows json.loads: a repeated key keeps the position of its first
// occurrence and the value of its last; NaN, Infinity and -Infinity are
// numbers; lone surrogates in \u escapes are kept (as Python keeps them);
// leading/trailing whitespace is allowed; anything else json.loads refuses is
// an error. Writing follows json.dumps: integers as written (any size), floats
// as Python's repr writes them (shortest round-trip digits, "1.0", "1e+16",
// "1e-07", "inf" as Infinity), strings with every non-ASCII code point as a
// \uXXXX escape (surrogate pairs above U+FFFF) and the short escapes \" \\ \n
// \r \t \b \f.
//
// Strings in the tree are UTF-8, except that a lone surrogate (which Python
// strings can hold and Go strings cannot) is stored as its three-byte
// generalized UTF-8 form (WTF-8: 0xED 0xA0-0xBF 0x80-0xBF), which no valid
// UTF-8 text contains; Dump writes it back as its \udXXX escape.
package pyjson

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxDepth is how deeply arrays and objects may nest: the deepest nesting the
// pinned Python SDK's serializer reads and writes before Python's recursion
// guard refuses it (measured with CPython 3.12 inside WireSerializer; Python's
// exact limit moves a little with the caller's stack depth).
const MaxDepth = 9993

// maxIntDigits is CPython's default int_max_str_digits: json.loads refuses an
// integer with more digits, and json.dumps cannot write one.
const maxIntDigits = 4300

// Number is a JSON number as text, in the form json.dumps writes it: an
// integer's digits ("-7", "9007199254740993"), a float's repr ("1.0",
// "1e+20"), or "NaN", "Infinity", "-Infinity". Parse converts a float's
// source text ("1.50", "1E5") to repr form, since Python reads it as a float.
type Number string

// IsInt reports whether n is an integer (Python int), not a float.
func (n Number) IsInt() bool {
	s := string(n)
	if s == "" || s == "NaN" || s == "Infinity" || s == "-Infinity" {
		return false
	}
	return !strings.ContainsAny(s, ".eE")
}

// Float64 returns n as a float64 (an integer converted, possibly rounding;
// NaN and ±Inf for the non-finite names).
func (n Number) Float64() (float64, error) {
	switch n {
	case "NaN":
		return math.NaN(), nil
	case "Infinity":
		return math.Inf(1), nil
	case "-Infinity":
		return math.Inf(-1), nil
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, fmt.Errorf("pyjson: bad number %q", string(n))
	}
	return f, nil
}

// canonical returns n as json.dumps writes the Python value it names.
func (n Number) canonical() (string, error) {
	s := string(n)
	switch s {
	case "NaN", "Infinity", "-Infinity":
		return s, nil
	}
	if n.IsInt() {
		digits := strings.TrimPrefix(s, "-")
		if digits == "" || strings.Trim(digits, "0123456789") != "" {
			return "", fmt.Errorf("pyjson: bad integer %q", s)
		}
		digits = strings.TrimLeft(digits, "0")
		if digits == "" {
			return "0", nil
		}
		if len(digits) > maxIntDigits {
			return "", fmt.Errorf("pyjson: integer has %d digits, more than Python's limit of %d", len(digits), maxIntDigits)
		}
		if strings.HasPrefix(s, "-") {
			return "-" + digits, nil
		}
		return digits, nil
	}
	if !validNumberText(s) {
		return "", fmt.Errorf("pyjson: bad number %q", s)
	}
	f, err := n.Float64()
	if err != nil {
		return "", err
	}
	return FormatFloat(f), nil
}

// validNumberText reports whether s is a JSON number (the grammar Python's
// scanner matches).
func validNumberText(s string) bool {
	p := &parser{s: []byte(s)}
	_, ok := p.matchNumber()
	return ok && p.i == len(s)
}

// FormatFloat writes f as Python's repr(float) does, with json.dumps's names
// for the non-finite values: shortest round-trip digits; positional notation
// with at least one fractional digit ("1.0", "0.0001", "1e+16" is not) when
// the decimal exponent is from -4 to 15, else scientific with a signed,
// at-least-two-digit exponent ("1e+16", "1e-05", "1.5e+300").
func FormatFloat(f float64) string { return formatFloat(f, -4, true) }

// FormatFloatPydantic writes f as pydantic-core's to_json (and
// model_dump_json) writes a float: Python's repr, except that scientific
// notation starts one decade lower (1e-05 is "0.00001", 1e-06 is "1e-6") and
// the exponent is not padded ("1e-7", "1e+16"); NaN and ±Inf by json.dumps's
// names, as to_json's default inf_nan_mode="constants" writes them.
func FormatFloatPydantic(f float64) string { return formatFloat(f, -5, false) }

// formatFloat: scientific when the decimal point position (value =
// 0.digits × 10^decpt) is at most sciAt or above 16; padExp pads a one-digit
// exponent with a zero.
func formatFloat(f float64, sciAt int, padExp bool) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	e := strconv.FormatFloat(f, 'e', -1, 64) // [-]d[.ddd]e±dd
	neg := strings.HasPrefix(e, "-")
	e = strings.TrimPrefix(e, "-")
	mant, expText, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	exp, _ := strconv.Atoi(expText)
	decpt := exp + 1 // value = 0.digits × 10^decpt
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	if decpt <= sciAt || decpt > 16 {
		b.WriteByte(digits[0])
		if len(digits) > 1 {
			b.WriteByte('.')
			b.WriteString(digits[1:])
		}
		b.WriteByte('e')
		x := decpt - 1
		if x < 0 {
			b.WriteByte('-')
			x = -x
		} else {
			b.WriteByte('+')
		}
		if x < 10 && padExp {
			b.WriteByte('0')
		}
		b.WriteString(strconv.Itoa(x))
		return b.String()
	}
	switch {
	case decpt <= 0:
		b.WriteString("0.")
		b.WriteString(strings.Repeat("0", -decpt))
		b.WriteString(digits)
	case decpt < len(digits):
		b.WriteString(digits[:decpt])
		b.WriteByte('.')
		b.WriteString(digits[decpt:])
	default:
		b.WriteString(digits)
		b.WriteString(strings.Repeat("0", decpt-len(digits)))
		b.WriteString(".0")
	}
	return b.String()
}

// Member is one key of an Object, with its value.
type Member struct {
	Key   string
	Value any
}

// Object is a JSON object: its members in order, each key once.
type Object []Member

// Get returns the value of key, and whether it is present.
func (o Object) Get(key string) (any, bool) {
	for _, m := range o {
		if m.Key == key {
			return m.Value, true
		}
	}
	return nil, false
}

// Parse reads text as Python's json.loads does and returns the value tree.
// Text json.loads refuses is an error (the codec turns it into a
// MalformedFrameError).
func Parse(text []byte) (any, error) {
	if !utf8.Valid(text) {
		return nil, errors.New("pyjson: text is not valid UTF-8")
	}
	if len(text) >= 3 && text[0] == 0xEF && text[1] == 0xBB && text[2] == 0xBF {
		// json.loads's own text, at char 0.
		return nil, errors.New("pyjson: Unexpected UTF-8 BOM (decode using utf-8-sig): char 0")
	}
	p := &parser{s: text}
	p.skipSpace()
	v, err := p.value()
	if err != nil {
		return nil, err
	}
	p.skipSpace()
	if p.i != len(p.s) {
		return nil, p.errorf("Extra data")
	}
	return v, nil
}

// Dump writes a value tree (the types listed in the package doc) as Python's
// json.dumps does. For convenience it also takes float64 (a Python float),
// and int, int64 and uint64 (a Python int).
func Dump(v any) ([]byte, error) {
	var b []byte
	return appendValue(b, v, 0)
}

// Canonical is Dump(Parse(text)): the bytes Python writes after reading text.
func Canonical(text []byte) ([]byte, error) {
	v, err := Parse(text)
	if err != nil {
		return nil, err
	}
	return Dump(v)
}

// ─── Reading ─────────────────────────────────────────────────────────────────

type parser struct {
	s     []byte
	i     int
	depth int
}

func (p *parser) errorf(msg string) error {
	return fmt.Errorf("pyjson: %s: char %d", msg, p.i)
}

func (p *parser) skipSpace() {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
		default:
			return
		}
	}
}

func (p *parser) hasPrefix(lit string) bool {
	return len(p.s)-p.i >= len(lit) && string(p.s[p.i:p.i+len(lit)]) == lit
}

func (p *parser) value() (any, error) {
	if p.i >= len(p.s) {
		return nil, p.errorf("Expecting value")
	}
	switch c := p.s[p.i]; {
	case c == '"':
		p.i++
		return p.str()
	case c == '{':
		return p.object()
	case c == '[':
		return p.array()
	case c == 'n' && p.hasPrefix("null"):
		p.i += 4
		return nil, nil
	case c == 't' && p.hasPrefix("true"):
		p.i += 4
		return true, nil
	case c == 'f' && p.hasPrefix("false"):
		p.i += 5
		return false, nil
	case c == 'N' && p.hasPrefix("NaN"):
		p.i += 3
		return Number("NaN"), nil
	case c == 'I' && p.hasPrefix("Infinity"):
		p.i += 8
		return Number("Infinity"), nil
	case c == '-' && p.hasPrefix("-Infinity"):
		p.i += 9
		return Number("-Infinity"), nil
	}
	start := p.i
	isFloat, ok := p.matchNumber()
	if !ok {
		p.i = start
		return nil, p.errorf("Expecting value")
	}
	n := Number(p.s[start:p.i])
	if isFloat {
		f, err := n.Float64()
		if err != nil {
			return nil, err
		}
		return Number(FormatFloat(f)), nil
	}
	c, err := n.canonical()
	if err != nil {
		return nil, err
	}
	return Number(c), nil
}

// matchNumber consumes -?(0|[1-9]\d*)(\.\d+)?([eE][-+]?\d+)? as CPython's
// scanner does: a fraction or exponent without digits is left unconsumed.
func (p *parser) matchNumber() (isFloat, ok bool) {
	s, i := p.s, p.i
	digit := func(j int) bool { return j < len(s) && s[j] >= '0' && s[j] <= '9' }
	if i < len(s) && s[i] == '-' {
		i++
	}
	switch {
	case i < len(s) && s[i] == '0':
		i++
	case i < len(s) && s[i] >= '1' && s[i] <= '9':
		for digit(i) {
			i++
		}
	default:
		return false, false
	}
	if i < len(s) && s[i] == '.' && digit(i+1) {
		isFloat = true
		i++
		for digit(i) {
			i++
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		if digit(j) {
			for digit(j) {
				j++
			}
			i = j
			isFloat = true
		}
	}
	p.i = i
	return isFloat, true
}

func (p *parser) enter() error {
	p.depth++
	if p.depth > MaxDepth {
		return p.errorf("maximum nesting depth exceeded")
	}
	return nil
}

func (p *parser) object() (any, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	p.i++ // '{'
	obj := Object{}
	var index map[string]int
	p.skipSpace()
	if p.i < len(p.s) && p.s[p.i] == '}' {
		p.i++
		return obj, nil
	}
	for {
		if p.i >= len(p.s) || p.s[p.i] != '"' {
			return nil, p.errorf("Expecting property name enclosed in double quotes")
		}
		p.i++
		key, err := p.str()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		if p.i >= len(p.s) || p.s[p.i] != ':' {
			return nil, p.errorf("Expecting ':' delimiter")
		}
		p.i++
		p.skipSpace()
		val, err := p.value()
		if err != nil {
			return nil, err
		}
		if index == nil {
			index = map[string]int{}
		}
		if at, dup := index[key]; dup {
			obj[at].Value = val // Python's dict: first position, last value
		} else {
			index[key] = len(obj)
			obj = append(obj, Member{Key: key, Value: val})
		}
		p.skipSpace()
		if p.i >= len(p.s) {
			return nil, p.errorf("Expecting ',' delimiter")
		}
		switch p.s[p.i] {
		case '}':
			p.i++
			return obj, nil
		case ',':
			p.i++
			p.skipSpace()
		default:
			return nil, p.errorf("Expecting ',' delimiter")
		}
	}
}

func (p *parser) array() (any, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	p.i++ // '['
	arr := []any{}
	p.skipSpace()
	if p.i < len(p.s) && p.s[p.i] == ']' {
		p.i++
		return arr, nil
	}
	for {
		val, err := p.value()
		if err != nil {
			return nil, err
		}
		arr = append(arr, val)
		p.skipSpace()
		if p.i >= len(p.s) {
			return nil, p.errorf("Expecting ',' delimiter")
		}
		switch p.s[p.i] {
		case ']':
			p.i++
			return arr, nil
		case ',':
			p.i++
			p.skipSpace()
		default:
			return nil, p.errorf("Expecting ',' delimiter")
		}
	}
}

// str reads a string body after its opening quote, as CPython's scanstring
// does with strict=True.
func (p *parser) str() (string, error) {
	var b []byte
	for {
		start := p.i
		for p.i < len(p.s) && p.s[p.i] != '"' && p.s[p.i] != '\\' && p.s[p.i] >= 0x20 {
			p.i++
		}
		b = append(b, p.s[start:p.i]...)
		if p.i >= len(p.s) {
			return "", p.errorf("Unterminated string")
		}
		c := p.s[p.i]
		if c == '"' {
			p.i++
			return string(b), nil
		}
		if c < 0x20 {
			return "", p.errorf("Invalid control character")
		}
		// A backslash.
		p.i++
		if p.i >= len(p.s) {
			return "", p.errorf("Unterminated string")
		}
		esc := p.s[p.i]
		p.i++
		switch esc {
		case '"', '\\', '/':
			b = append(b, esc)
		case 'b':
			b = append(b, '\b')
		case 'f':
			b = append(b, '\f')
		case 'n':
			b = append(b, '\n')
		case 'r':
			b = append(b, '\r')
		case 't':
			b = append(b, '\t')
		case 'u':
			cp, ok := p.hex4(p.i)
			if !ok {
				return "", p.errorf("Invalid \\uXXXX escape")
			}
			p.i += 4
			if cp >= 0xD800 && cp <= 0xDBFF && p.hasPrefix(`\u`) {
				lo, ok := p.hex4(p.i + 2)
				if !ok {
					return "", p.errorf("Invalid \\uXXXX escape")
				}
				if lo >= 0xDC00 && lo <= 0xDFFF {
					cp = 0x10000 + (cp-0xD800)<<10 + (lo - 0xDC00)
					p.i += 6
				}
			}
			b = appendCodePoint(b, cp)
		default:
			p.i--
			return "", p.errorf("Invalid \\escape")
		}
	}
}

func (p *parser) hex4(at int) (rune, bool) {
	if at+4 > len(p.s) {
		return 0, false
	}
	var r rune
	for _, c := range p.s[at : at+4] {
		r <<= 4
		switch {
		case c >= '0' && c <= '9':
			r |= rune(c - '0')
		case c >= 'a' && c <= 'f':
			r |= rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			r |= rune(c-'A') + 10
		default:
			return 0, false
		}
	}
	return r, true
}

// appendCodePoint appends cp as UTF-8, or a lone surrogate as WTF-8.
func appendCodePoint(b []byte, cp rune) []byte {
	if cp >= 0xD800 && cp <= 0xDFFF {
		return append(b, 0xE0|byte(cp>>12), 0x80|byte(cp>>6)&0x3F, 0x80|byte(cp)&0x3F)
	}
	return utf8.AppendRune(b, cp)
}

// ─── Writing ─────────────────────────────────────────────────────────────────

func appendValue(b []byte, v any, depth int) ([]byte, error) {
	switch x := v.(type) {
	case nil:
		return append(b, "null"...), nil
	case bool:
		if x {
			return append(b, "true"...), nil
		}
		return append(b, "false"...), nil
	case Number:
		s, err := x.canonical()
		if err != nil {
			return nil, err
		}
		return append(b, s...), nil
	case float64:
		return append(b, FormatFloat(x)...), nil
	case int:
		return strconv.AppendInt(b, int64(x), 10), nil
	case int64:
		return strconv.AppendInt(b, x, 10), nil
	case uint64:
		return strconv.AppendUint(b, x, 10), nil
	case string:
		return AppendString(b, x)
	case []any:
		if depth >= MaxDepth {
			return nil, errors.New("pyjson: maximum nesting depth exceeded")
		}
		if len(x) == 0 {
			return append(b, "[]"...), nil
		}
		b = append(b, '[')
		for i, e := range x {
			if i > 0 {
				b = append(b, ", "...)
			}
			var err error
			if b, err = appendValue(b, e, depth+1); err != nil {
				return nil, err
			}
		}
		return append(b, ']'), nil
	case Object:
		if depth >= MaxDepth {
			return nil, errors.New("pyjson: maximum nesting depth exceeded")
		}
		if len(x) == 0 {
			return append(b, "{}"...), nil
		}
		b = append(b, '{')
		for i, m := range x {
			if i > 0 {
				b = append(b, ", "...)
			}
			var err error
			if b, err = AppendString(b, m.Key); err != nil {
				return nil, err
			}
			b = append(b, ": "...)
			if b, err = appendValue(b, m.Value, depth+1); err != nil {
				return nil, err
			}
		}
		return append(b, '}'), nil
	}
	return nil, fmt.Errorf("pyjson: cannot dump a %T", v)
}

const hexDigits = "0123456789abcdef"

// AppendString appends s as json.dumps writes a str with ensure_ascii: ASCII
// printable characters as they are, the short escapes, and every other code
// point (DEL included) as \uXXXX, lowercase, with a surrogate pair above
// U+FFFF. A WTF-8 lone surrogate is written as its own escape; any other
// invalid UTF-8 is an error.
func AppendString(b []byte, s string) ([]byte, error) {
	b = append(b, '"')
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			i++
			switch c {
			case '"':
				b = append(b, '\\', '"')
			case '\\':
				b = append(b, '\\', '\\')
			case '\n':
				b = append(b, '\\', 'n')
			case '\r':
				b = append(b, '\\', 'r')
			case '\t':
				b = append(b, '\\', 't')
			case '\b':
				b = append(b, '\\', 'b')
			case '\f':
				b = append(b, '\\', 'f')
			default:
				if c < 0x20 || c == 0x7F {
					b = appendU(b, rune(c))
				} else {
					b = append(b, c)
				}
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			if i+3 <= len(s) && s[i] == 0xED && s[i+1] >= 0xA0 && s[i+1] <= 0xBF && s[i+2] >= 0x80 && s[i+2] <= 0xBF {
				r = 0xD000 | rune(s[i+1]&0x3F)<<6 | rune(s[i+2]&0x3F)
				b = appendU(b, r)
				i += 3
				continue
			}
			return nil, fmt.Errorf("pyjson: string is not valid UTF-8 at byte %d", i)
		}
		i += size
		if r >= 0x10000 {
			r -= 0x10000
			b = appendU(b, 0xD800+(r>>10)&0x3FF)
			b = appendU(b, 0xDC00+r&0x3FF)
		} else {
			b = appendU(b, r)
		}
	}
	return append(b, '"'), nil
}

func appendU(b []byte, r rune) []byte {
	return append(b, '\\', 'u', hexDigits[r>>12&0xF], hexDigits[r>>8&0xF], hexDigits[r>>4&0xF], hexDigits[r&0xF])
}
