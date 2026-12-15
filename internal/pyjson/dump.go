package pyjson

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// DumpOptions are the json.dumps keyword arguments Dump does not take: the
// Stage tools write JSON as Python writes it with these (phase 3).
type DumpOptions struct {
	// Indent is json.dumps' indent: > 0 puts each array item and object
	// member on its own line, indented by Indent spaces per level, with ","
	// between items (no trailing space) and an empty array or object as []
	// or {}. 0 writes everything on one line.
	Indent int
	// Compact is separators=(",", ":"); otherwise the separators are ", "
	// and ": " on one line, and "," and ": " with Indent.
	Compact bool
	// NoASCII is ensure_ascii=False: non-ASCII code points are written as
	// themselves (a lone surrogate still as its \udXXX escape).
	NoASCII bool
	// SortKeys is sort_keys=True: object members by key, as Python sorts
	// str (by code point).
	SortKeys bool
	// PydanticFloats writes each float (a Number with a point or an
	// exponent, NaN and ±Infinity) as pydantic-core's to_json does
	// (FormatFloatPydantic) rather than as Python's repr.
	PydanticFloats bool
}

// DumpWith writes a value tree (as Dump takes it) as Python's json.dumps does
// with these options. Owner: SP (doc/phase3-seams.md).
func DumpWith(v any, o DumpOptions) ([]byte, error) {
	d := dumper{o: o, item: ", ", key: ": "}
	switch {
	case o.Compact:
		d.item, d.key = ",", ":"
	case o.Indent > 0:
		d.item = ","
	}
	return d.value(nil, v, 0)
}

type dumper struct {
	o         DumpOptions
	item, key string
}

// newline starts a line at level (json.dumps' newline_indent).
func (d *dumper) newline(b []byte, level int) []byte {
	b = append(b, '\n')
	return append(b, strings.Repeat(" ", d.o.Indent*level)...)
}

func (d *dumper) value(b []byte, v any, depth int) ([]byte, error) {
	switch x := v.(type) {
	case string:
		if d.o.NoASCII {
			return appendStringNoASCII(b, x)
		}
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
				b = append(b, d.item...)
			}
			if d.o.Indent > 0 {
				b = d.newline(b, depth+1)
			}
			var err error
			if b, err = d.value(b, e, depth+1); err != nil {
				return nil, err
			}
		}
		if d.o.Indent > 0 {
			b = d.newline(b, depth)
		}
		return append(b, ']'), nil
	case Object:
		if depth >= MaxDepth {
			return nil, errors.New("pyjson: maximum nesting depth exceeded")
		}
		if len(x) == 0 {
			return append(b, "{}"...), nil
		}
		if d.o.SortKeys {
			x = slices.Clone(x)
			slices.SortStableFunc(x, func(a, b Member) int { return strings.Compare(a.Key, b.Key) })
		}
		b = append(b, '{')
		for i, m := range x {
			if i > 0 {
				b = append(b, d.item...)
			}
			if d.o.Indent > 0 {
				b = d.newline(b, depth+1)
			}
			var err error
			if b, err = d.value(b, m.Key, depth+1); err != nil {
				return nil, err
			}
			b = append(b, d.key...)
			if b, err = d.value(b, m.Value, depth+1); err != nil {
				return nil, err
			}
		}
		if d.o.Indent > 0 {
			b = d.newline(b, depth)
		}
		return append(b, '}'), nil
	}
	if n, ok := v.(Number); ok && d.o.PydanticFloats && !n.IsInt() {
		f, err := n.Float64()
		if err != nil {
			return nil, err
		}
		return append(b, FormatFloatPydantic(f)...), nil
	}
	return appendValue(b, v, depth)
}

// appendStringNoASCII appends s as json.dumps writes a str with
// ensure_ascii=False: only ", \, the short escapes and the other control
// characters below U+0020 (as \u00XX) are escaped; every other code point,
// DEL included, is written as itself. A WTF-8 lone surrogate is written as
// its \udXXX escape (Python would write the surrogate, which no UTF-8 text
// can hold); any other invalid UTF-8 is an error.
func appendStringNoASCII(b []byte, s string) ([]byte, error) {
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
				if c < 0x20 {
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
				b = appendU(b, 0xD000|rune(s[i+1]&0x3F)<<6|rune(s[i+2]&0x3F))
				i += 3
				continue
			}
			return nil, fmt.Errorf("pyjson: string is not valid UTF-8 at byte %d", i)
		}
		b = append(b, s[i:i+size]...)
		i += size
	}
	return append(b, '"'), nil
}
