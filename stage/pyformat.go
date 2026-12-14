package stage

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// formatMap is Python's str.format_map(values) where values is the
// mirror's _Blank (a dict of str whose missing keys are ""), for a note or
// an ask: "{name}" is the value, "{{" and "}}" are braces, "{name!r}" (!s,
// !a) converts, "{name:spec}" formats the str as Python's str.__format__
// does (fill, align, zero, width, precision, type s; a {name} inside spec
// first), and "{name[3]}" indexes it by code point. What Python refuses is an
// error with Python's message: a lone brace, a positional field ("{}",
// "{0}"), an attribute ("{name.x}": a str has none worth saying), a str index
// that is not an integer, and a format spec a str does not take.
func formatMap(template string, values map[string]string) (string, error) {
	return formatDepth(template, values, 2)
}

func formatDepth(template string, values map[string]string, depth int) (string, error) {
	if depth < 0 {
		return "", errors.New("Max string recursion exceeded")
	}
	var b strings.Builder
	rs := []rune(template)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch c {
		case '}':
			if i+1 < len(rs) && rs[i+1] == '}' {
				b.WriteRune('}')
				i++
				continue
			}
			return "", errors.New("Single '}' encountered in format string")
		case '{':
			if i+1 < len(rs) && rs[i+1] == '{' {
				b.WriteRune('{')
				i++
				continue
			}
			// The field runs to its matching brace (nested ones count).
			level, j := 1, i+1
			for ; j < len(rs); j++ {
				if rs[j] == '{' {
					level++
				} else if rs[j] == '}' {
					level--
					if level == 0 {
						break
					}
				}
			}
			if j >= len(rs) {
				if level > 1 {
					return "", errors.New("expected '}' before end of string")
				}
				return "", errors.New("Single '{' encountered in format string")
			}
			out, err := formatField(string(rs[i+1:j]), values, depth)
			if err != nil {
				return "", err
			}
			b.WriteString(out)
			i = j
		default:
			b.WriteRune(c)
		}
	}
	return b.String(), nil
}

// formatField formats one replacement field (the text between its braces).
func formatField(field string, values map[string]string, depth int) (string, error) {
	// The field name runs to the first ! or : outside brackets.
	name, rest := field, ""
	inBracket := false
	for i, c := range field {
		if c == '[' {
			inBracket = true
		} else if c == ']' {
			inBracket = false
		} else if !inBracket && (c == '!' || c == ':') {
			name, rest = field[:i], field[i:]
			break
		}
	}
	conv := byte(0)
	if strings.HasPrefix(rest, "!") {
		if len(rest) < 2 {
			return "", errors.New("end of string while looking for conversion specifier")
		}
		conv = rest[1]
		rest = rest[2:]
		if rest != "" && rest[0] != ':' {
			return "", errors.New("expected ':' after conversion specifier")
		}
	}
	spec := strings.TrimPrefix(rest, ":")

	// The argument name: up to the first . or [.
	arg, access := name, ""
	if i := strings.IndexAny(name, ".["); i >= 0 {
		arg, access = name[:i], name[i:]
	}
	if arg == "" || strings.Trim(arg, "0123456789") == "" {
		return "", errors.New("Format string contains positional fields")
	}
	value := values[arg]
	for access != "" {
		switch access[0] {
		case '.':
			end := strings.IndexAny(access[1:], ".[")
			attr := access[1:]
			if end >= 0 {
				attr = access[1 : end+1]
			}
			if attr == "" {
				return "", errors.New("Empty attribute in format string")
			}
			return "", fmt.Errorf("'str' object has no attribute %s", pyRepr(attr))
		case '[':
			end := strings.IndexByte(access, ']')
			if end < 0 {
				return "", errors.New("Missing ']' in format string")
			}
			key := access[1:end]
			if key == "" {
				return "", errors.New("Empty attribute in format string")
			}
			if strings.Trim(key, "0123456789") != "" {
				return "", errors.New("string indices must be integers, not 'str'")
			}
			n, err := strconv.Atoi(key)
			rs := []rune(value)
			if err != nil || n >= len(rs) {
				return "", errors.New("string index out of range")
			}
			value = string(rs[n])
			access = access[end+1:]
			if access != "" && access[0] != '.' && access[0] != '[' {
				return "", errors.New("Only '.' or '[' may follow ']' in format field specifier")
			}
		}
	}
	switch conv {
	case 0, 's':
	case 'r':
		value = pyRepr(value)
	case 'a':
		value = pyASCII(pyRepr(value))
	default:
		return "", fmt.Errorf("Unknown conversion specifier %c", conv)
	}
	if strings.Contains(spec, "{") {
		s, err := formatDepth(spec, values, depth-1)
		if err != nil {
			return "", err
		}
		spec = s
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

// formatStr is Python's str.__format__(spec): [[fill]align][0][width]
// [.precision][s]; a sign, #, a grouping option or another type is refused.
func formatStr(value, spec string) (string, error) {
	if spec == "" {
		return value, nil
	}
	rs := []rune(spec)
	i := 0
	fill, align := ' ', rune(0)
	isAlign := func(r rune) bool { return r == '<' || r == '>' || r == '^' || r == '=' }
	if len(rs) >= 2 && isAlign(rs[1]) {
		fill, align, i = rs[0], rs[1], 2
	} else if len(rs) >= 1 && isAlign(rs[0]) {
		align, i = rs[0], 1
	}
	bad := func() (string, error) {
		return "", fmt.Errorf("Invalid format specifier %s for object of type 'str'", pyRepr(spec))
	}
	if i < len(rs) && (rs[i] == '+' || rs[i] == '-' || rs[i] == ' ') {
		return "", errors.New("Sign not allowed in string format specifier")
	}
	if i < len(rs) && rs[i] == 'z' {
		return "", errors.New("Negative zero coercion (z) not allowed in format specifier")
	}
	if i < len(rs) && rs[i] == '#' {
		return "", errors.New("Alternate form (#) not allowed in string format specifier")
	}
	if i < len(rs) && rs[i] == '0' {
		if align == 0 {
			fill = '0'
		}
		i++
	}
	width := 0
	for i < len(rs) && rs[i] >= '0' && rs[i] <= '9' {
		width = width*10 + int(rs[i]-'0')
		i++
	}
	if i < len(rs) && (rs[i] == ',' || rs[i] == '_') {
		return "", errors.New("Cannot specify ',' with 's'.")
	}
	precision := -1
	if i < len(rs) && rs[i] == '.' {
		i++
		start := i
		precision = 0
		for i < len(rs) && rs[i] >= '0' && rs[i] <= '9' {
			precision = precision*10 + int(rs[i]-'0')
			i++
		}
		if i == start {
			return "", errors.New("Format specifier missing precision")
		}
	}
	if i < len(rs) {
		if i == len(rs)-1 && rs[i] != 's' {
			return "", fmt.Errorf("Unknown format code '%c' for object of type 'str'", rs[i])
		}
		if i != len(rs)-1 {
			return bad()
		}
	}
	if align == '=' {
		return "", errors.New("'=' alignment not allowed in string format specifier")
	}
	if precision >= 0 && utf8.RuneCountInString(value) > precision {
		value = string([]rune(value)[:precision])
	}
	n := utf8.RuneCountInString(value)
	if n >= width {
		return value, nil
	}
	pad := width - n
	switch align {
	case '>':
		return strings.Repeat(string(fill), pad) + value, nil
	case '^':
		left := pad / 2
		return strings.Repeat(string(fill), left) + value + strings.Repeat(string(fill), pad-left), nil
	default:
		return value + strings.Repeat(string(fill), pad), nil
	}
}
