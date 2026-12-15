package stage

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/voqalize/voqalize-go/internal/pyunicode"
)

// formatMap is Python's str.format_map(values) where values is the
// mirror's _Blank (a dict of str whose missing keys are ""), for a note or
// an ask, ported from CPython 3.12's Objects/stringlib/unicode_format.h:
// "{name}" is the value, "{{" and "}}" are braces, "{name!r}" (!s, !a)
// converts, "{name:spec}" formats the str as Python's str.__format__ does
// (fill, align, zero, width, precision, type s; a {name} inside spec first),
// and "{name[3]}" indexes it by code point. What Python refuses is an error
// with Python's message, the first one Python meets: a lone brace, a '{' in
// a field name ("{by{}}"), a positional field ("{}", "{0}"), an attribute
// ("{name.x}": a str has none worth saying), a str index that is not an
// integer, and a format spec a str does not take.
func formatMap(template string, values map[string]string) (string, error) {
	return buildString([]rune(template), values, 2)
}

// buildString is CPython's build_string: the recursion guard, then the
// markup loop (do_markup over MarkupIterator_next).
func buildString(s []rune, values map[string]string, depth int) (string, error) {
	if depth <= 0 {
		return "", errors.New("Max string recursion exceeded")
	}
	var b strings.Builder
	i := 0
	for i < len(s) {
		// Literal text, to the first brace.
		start := i
		var c rune
		markup := false
		for i < len(s) {
			c = s[i]
			i++
			if c == '{' || c == '}' {
				markup = true
				break
			}
		}
		atEnd := i >= len(s)
		n := i - start
		if markup && c == '}' && (atEnd || s[i] != '}') {
			return "", errors.New("Single '}' encountered in format string")
		}
		if markup && atEnd && c == '{' {
			return "", errors.New("Single '{' encountered in format string")
		}
		if markup && !atEnd {
			if s[i] == c {
				i++ // an escaped brace: literal text, no field
				markup = false
			} else {
				n--
			}
		}
		b.WriteString(string(s[start : start+n]))
		if !markup {
			continue
		}
		f, next, err := parseField(s, i)
		if err != nil {
			return "", err
		}
		i = next
		out, err := outputMarkup(f, values, depth)
		if err != nil {
			return "", err
		}
		b.WriteString(out)
	}
	return b.String(), nil
}

// fmtField is one parsed replacement field: CPython's field_name,
// conversion, format_spec and format_spec_needs_expanding.
type fmtField struct {
	name    []rune
	conv    rune
	spec    []rune
	expands bool
}

// parseField is CPython's parse_field: s[i:] follows a field's '{'; it
// returns the field and where the text after its '}' starts.
func parseField(s []rune, i int) (fmtField, int, error) {
	var f fmtField
	start := i
	c := rune(0)
	for i < len(s) {
		c = s[i]
		i++
		if c == '{' {
			return f, 0, errors.New("unexpected '{' in field name")
		}
		if c == '[' {
			for i < len(s) && s[i] != ']' {
				i++
			}
			continue
		}
		if c == '}' || c == ':' || c == '!' {
			break
		}
	}
	f.name = s[start : i-1]
	if c == '!' || c == ':' {
		if c == '!' {
			if i >= len(s) {
				return f, 0, errors.New("end of string while looking for conversion specifier")
			}
			f.conv = s[i]
			i++
			if i < len(s) {
				c = s[i]
				i++
				if c == '}' {
					return f, i, nil
				}
				if c != ':' {
					return f, 0, errors.New("expected ':' after conversion specifier")
				}
			}
		}
		specStart, count := i, 1
		for i < len(s) {
			c = s[i]
			i++
			switch c {
			case '{':
				f.expands = true
				count++
			case '}':
				count--
				if count == 0 {
					f.spec = s[specStart : i-1]
					return f, i, nil
				}
			}
		}
		return f, 0, errors.New("unmatched '{' in format spec")
	}
	if c != '}' {
		return f, 0, errors.New("expected '}' before end of string")
	}
	return f, i, nil
}

// decimal is CPython's Py_UNICODE_TODECIMAL: a Unicode decimal digit's
// value (any script's, category Nd: each runs of ten from its zero), or -1.
func decimal(r rune) int {
	if r >= '0' && r <= '9' {
		return int(r - '0')
	}
	if r < 0x80 || pyunicode.Category(r) != "Nd" {
		return -1
	}
	n := 0
	for pyunicode.Category(r-rune(n)-1) == "Nd" {
		n++
	}
	return n % 10
}

// getInteger is CPython's get_integer (unicode_format.h): the whole text as
// a decimal integer, -1 when it is empty or not one, or an error past
// Py_ssize_t.
func getInteger(s []rune) (int64, error) {
	if len(s) == 0 {
		return -1, nil
	}
	var acc int64
	for _, r := range s {
		d := decimal(r)
		if d < 0 {
			return -1, nil
		}
		if acc > (math.MaxInt64-int64(d))/10 {
			return 0, errors.New("Too many decimal digits in format string")
		}
		acc = acc*10 + int64(d)
	}
	return acc, nil
}

// outputMarkup is CPython's output_markup for a str value: the field's
// object (get_field_object), its conversion, its spec expanded, formatted.
func outputMarkup(f fmtField, values map[string]string, depth int) (string, error) {
	// field_name_split: the first part runs to the first '.' or '['.
	j := 0
	for j < len(f.name) && f.name[j] != '.' && f.name[j] != '[' {
		j++
	}
	first, rest := f.name[:j], f.name[j:]
	idx, err := getInteger(first)
	if err != nil {
		return "", err
	}
	if len(first) == 0 || idx != -1 {
		return "", errors.New("Format string contains positional fields")
	}
	value := values[string(first)]
	// FieldNameIterator_next over the rest.
	for k := 0; k < len(rest); {
		c := rest[k]
		k++
		var name []rune
		switch c {
		case '.':
			s := k
			for k < len(rest) && rest[k] != '.' && rest[k] != '[' {
				k++
			}
			name = rest[s:k]
			if len(name) == 0 {
				return "", errors.New("Empty attribute in format string")
			}
			return "", fmt.Errorf("'str' object has no attribute %s", pyRepr(string(name)))
		case '[':
			s := k
			for k < len(rest) && rest[k] != ']' {
				k++
			}
			if k >= len(rest) {
				return "", errors.New("Missing ']' in format string")
			}
			name = rest[s:k]
			k++
			n, err := getInteger(name)
			if err != nil {
				return "", err
			}
			if len(name) == 0 {
				return "", errors.New("Empty attribute in format string")
			}
			if n == -1 {
				return "", errors.New("string indices must be integers, not 'str'")
			}
			rs := []rune(value)
			if n >= int64(len(rs)) {
				return "", errors.New("string index out of range")
			}
			value = string(rs[n])
		default:
			return "", errors.New("Only '.' or '[' may follow ']' in format field specifier")
		}
	}
	switch f.conv {
	case 0, 's':
	case 'r':
		value = pyRepr(value)
	case 'a':
		value = pyASCII(pyRepr(value))
	default:
		if f.conv > 32 && f.conv < 127 {
			return "", fmt.Errorf("Unknown conversion specifier %c", f.conv)
		}
		return "", fmt.Errorf("Unknown conversion specifier \\x%x", f.conv)
	}
	spec := string(f.spec)
	if f.expands {
		spec, err = buildString(f.spec, values, depth-1)
		if err != nil {
			return "", err
		}
	}
	return formatStr(value, spec)
}

// pyASCII is Python's ascii() of a repr: every non-ASCII code point escaped.
func pyASCII(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 0x80:
			b.WriteRune(r)
		case r <= 0xff:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
	}
	return b.String()
}

// maxWidth bounds a format spec's width: Python would build a string that
// wide (or run out of memory trying); Go refuses it rather than let a value
// from the page ("{name:{w}}") make the brain allocate without bound.
const maxWidth = 1 << 20

// formatStr is Python's str.__format__(spec), ported from CPython 3.12's
// parse_internal_render_format_spec and format_string_internal
// (Python/formatter_unicode.c): [[fill]align][sign][z][#][0][width]
// [,|_][.precision][type]; for a str only fill, align (not '='), 0, width,
// precision and the type s are allowed.
func formatStr(value, spec string) (string, error) {
	if spec == "" {
		return value, nil
	}
	rs := []rune(spec)
	end, pos := len(rs), 0
	fill, align := ' ', '<'
	fillSet := false
	isAlign := func(r rune) bool { return r == '<' || r == '>' || r == '^' || r == '=' }
	if end-pos >= 2 && isAlign(rs[pos+1]) {
		align, fill, fillSet = rs[pos+1], rs[pos], true
		pos += 2
	} else if end-pos >= 1 && isAlign(rs[pos]) {
		align = rs[pos]
		pos++
	}
	sign := rune(0)
	if end-pos >= 1 && (rs[pos] == ' ' || rs[pos] == '+' || rs[pos] == '-') {
		sign = rs[pos]
		pos++
	}
	noNeg0 := end-pos >= 1 && rs[pos] == 'z'
	if noNeg0 {
		pos++
	}
	alternate := end-pos >= 1 && rs[pos] == '#'
	if alternate {
		pos++
	}
	if !fillSet && end-pos >= 1 && rs[pos] == '0' {
		fill = '0'
		pos++
	}
	digits := func() (int64, int, error) {
		var acc int64
		n := 0
		for ; pos < end; pos, n = pos+1, n+1 {
			d := decimal(rs[pos])
			if d < 0 {
				break
			}
			if acc > (math.MaxInt64-int64(d))/10 {
				return 0, 0, errors.New("Too many decimal digits in format string")
			}
			acc = acc*10 + int64(d)
		}
		return acc, n, nil
	}
	width, n, err := digits()
	if err != nil {
		return "", err
	}
	if n == 0 {
		width = -1
	}
	sep := rune(0)
	if end-pos > 0 && rs[pos] == ',' {
		sep = ','
		pos++
	}
	if end-pos > 0 && rs[pos] == '_' {
		if sep != 0 {
			return "", errors.New("Cannot specify both ',' and '_'.")
		}
		sep = '_'
		pos++
	}
	if end-pos > 0 && rs[pos] == ',' && sep == '_' {
		return "", errors.New("Cannot specify both ',' and '_'.")
	}
	precision := int64(-1)
	if end-pos > 0 && rs[pos] == '.' {
		pos++
		precision, n, err = digits()
		if err != nil {
			return "", err
		}
		if n == 0 {
			return "", errors.New("Format specifier missing precision")
		}
	}
	if end-pos > 1 {
		return "", fmt.Errorf("Invalid format specifier '%s' for object of type 'str'", spec)
	}
	typ := 's'
	if end-pos == 1 {
		typ = rs[pos]
	}
	if sep != 0 {
		switch typ {
		case 0, 'd', 'e', 'f', 'g', 'E', 'G', '%', 'F', 'b', 'o', 'x', 'X':
			// Allowed by the spec parser; a str then refuses the type.
			if (typ == 'b' || typ == 'o' || typ == 'x' || typ == 'X') && sep != '_' {
				return "", fmt.Errorf("Cannot specify '%c' with '%c'.", sep, typ)
			}
		default:
			if typ > 32 && typ < 128 {
				return "", fmt.Errorf("Cannot specify '%c' with '%c'.", sep, typ)
			}
			return "", fmt.Errorf("Cannot specify '%c' with '\\x%x'.", sep, typ)
		}
	}
	if typ != 's' {
		if typ > 32 && typ < 128 {
			return "", fmt.Errorf("Unknown format code '%c' for object of type 'str'", typ)
		}
		return "", fmt.Errorf("Unknown format code '\\x%x' for object of type 'str'", typ)
	}
	switch {
	case sign == ' ':
		return "", errors.New("Space not allowed in string format specifier")
	case sign != 0:
		return "", errors.New("Sign not allowed in string format specifier")
	case noNeg0:
		return "", errors.New("Negative zero coercion (z) not allowed in string format specifier")
	case alternate:
		return "", errors.New("Alternate form (#) not allowed in string format specifier")
	case align == '=':
		return "", errors.New("'=' alignment not allowed in string format specifier")
	}
	vs := []rune(value)
	length := int64(len(vs))
	if (width == -1 || width <= length) && (precision == -1 || precision >= length) {
		return value, nil
	}
	if precision >= 0 && length >= precision {
		length = precision
	}
	if width > maxWidth {
		return "", fmt.Errorf("width %d is more than the %d this SDK writes", width, maxWidth)
	}
	total := max(width, length)
	var lpad int64
	switch align {
	case '>':
		lpad = total - length
	case '^':
		lpad = (total - length) / 2
	}
	rpad := total - length - lpad
	return strings.Repeat(string(fill), int(lpad)) + string(vs[:length]) + strings.Repeat(string(fill), int(rpad)), nil
}
