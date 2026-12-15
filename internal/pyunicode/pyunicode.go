// Package pyunicode is Python's Unicode string rules, from tables generated
// from the Python the parity bench pins (CPython 3.12, Unicode 15.0.0), so Go
// agrees with Python code point for code point whatever Unicode version Go's
// own unicode package carries (Go 1.27: 17.0.0) and without
// golang.org/x/text: str.isspace and str.split()'s whitespace,
// unicodedata.category, unicodedata.normalize (NFC, NFD, NFKC, NFKD),
// str.casefold, str.isprintable and repr(str).
//
// tables.go is written by gen/gen.py (see there); TestTablesAreCurrent
// reruns it when PARITY_PYTHON names the bench's Python. A code point Python
// 15.0.0 leaves unassigned is Cn here, as in Python, even where Go's newer
// tables assign it.
package pyunicode

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

type catRange struct {
	lo, hi rune
	cat    uint8
}

// IsSpace is Python's str.isspace() for one character: what str.split(),
// str.strip() and re's \s (in a str pattern) treat as whitespace. It holds
// U+001C..U+001F, which Go's unicode.IsSpace leaves out (both hold U+0085).
func IsSpace(r rune) bool {
	if r < 0x80 {
		return r == ' ' || (r >= '\t' && r <= '\r') || (r >= 0x1c && r <= 0x1f)
	}
	_, ok := slices.BinarySearch(spaces[:], r)
	return ok
}

// Category is unicodedata.category(r): two letters, "Cn" for a code point
// Unicode 15.0.0 does not assign (and for anything outside 0..0x10FFFF).
func Category(r rune) string {
	if r < 0 || r > 0x10FFFF {
		return "Cn"
	}
	i := sort.Search(len(categoryRanges), func(i int) bool { return categoryRanges[i].hi >= r })
	return categoryNames[categoryRanges[i].cat]
}

// IsPrintable is Python's str.isprintable() for one character: false for
// the categories Cc, Cf, Cs, Co, Cn, Zl, Zp and Zs, except the space.
func IsPrintable(r rune) bool {
	if r == ' ' {
		return true
	}
	switch Category(r) {
	case "Cc", "Cf", "Cs", "Co", "Cn", "Zl", "Zp", "Zs":
		return false
	}
	return true
}

// Fields is Python's str.split() with no argument: s split on runs of
// IsSpace, with no empty strings.
func Fields(s string) []string {
	return strings.FieldsFunc(s, IsSpace)
}

// Strip is Python's str.strip() with no argument.
func Strip(s string) string { return strings.TrimFunc(s, IsSpace) }

// LStrip is Python's str.lstrip() with no argument.
func LStrip(s string) string { return strings.TrimLeftFunc(s, IsSpace) }

// CaseFold is Python's str.casefold(): full case folding, character by
// character.
func CaseFold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if f, ok := caseFolds[r]; ok {
			b.WriteString(f)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Hangul syllables (Unicode 15.0 chapter 3.12): decomposed and composed by
// arithmetic, as Python does.
const (
	sBase  = 0xAC00
	lBase  = 0x1100
	vBase  = 0x1161
	tBase  = 0x11A7
	lCount = 19
	vCount = 21
	tCount = 28
	nCount = vCount * tCount
	sCount = lCount * nCount
)

// CombiningClass is unicodedata.combining(r).
func CombiningClass(r rune) int { return int(combiningClasses[r]) }

func decompose(s string, compat bool) []rune {
	table := nfd
	if compat {
		table = nfkd
	}
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= sBase && r < sBase+sCount:
			i := r - sBase
			out = append(out, lBase+i/nCount, vBase+(i%nCount)/tCount)
			if t := i % tCount; t != 0 {
				out = append(out, tBase+t)
			}
		default:
			if d, ok := table[r]; ok {
				out = append(out, []rune(d)...)
			} else {
				out = append(out, r)
			}
		}
	}
	// Canonical ordering: every run of non-starters sorted by class, stably.
	for i := 1; i < len(out); i++ {
		c := combiningClasses[out[i]]
		if c == 0 {
			continue
		}
		for j := i; j > 0; j-- {
			p := combiningClasses[out[j-1]]
			if p == 0 || p <= c {
				break
			}
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}

func compose(rs []rune) []rune {
	if len(rs) == 0 {
		return rs
	}
	out := make([]rune, 0, len(rs))
	starter := -1
	var last uint8
	for _, r := range rs {
		c := combiningClasses[r]
		if starter >= 0 && (len(out)-1 == starter || (last != 0 && last < c)) {
			if comp, ok := pair(out[starter], r); ok {
				out[starter] = comp
				continue
			}
		}
		if c == 0 {
			starter = len(out)
		}
		last = c
		out = append(out, r)
	}
	return out
}

func pair(a, b rune) (rune, bool) {
	switch {
	case a >= lBase && a < lBase+lCount && b >= vBase && b < vBase+vCount:
		return sBase + ((a-lBase)*vCount+(b-vBase))*tCount, true
	case a >= sBase && a < sBase+sCount && (a-sBase)%tCount == 0 && b > tBase && b < tBase+tCount:
		return a + (b - tBase), true
	}
	r, ok := composites[[2]rune{a, b}]
	return r, ok
}

// NFD is unicodedata.normalize("NFD", s).
func NFD(s string) string { return string(decompose(s, false)) }

// NFKD is unicodedata.normalize("NFKD", s).
func NFKD(s string) string { return string(decompose(s, true)) }

// NFC is unicodedata.normalize("NFC", s).
func NFC(s string) string { return string(compose(decompose(s, false))) }

// NFKC is unicodedata.normalize("NFKC", s).
func NFKC(s string) string { return string(compose(decompose(s, true))) }

// Repr is Python's repr() of a str: single quotes unless the text holds a
// single quote and no double quote; the backslash, the quote, \t \n \r
// escaped; every other character IsPrintable leaves out as \xNN, \uNNNN or
// \UNNNNNNNN.
func Repr(s string) string {
	q := '\''
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		q = '"'
	}
	var b strings.Builder
	b.WriteRune(q)
	for _, r := range s {
		switch {
		case r == '\\' || r == q:
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x7f && r >= 0x20:
			b.WriteRune(r)
		case r < 0x80:
			fmt.Fprintf(&b, `\x%02x`, r)
		case IsPrintable(r):
			b.WriteRune(r)
		case r <= 0xff:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
	}
	b.WriteRune(q)
	return b.String()
}
