// Package pystr holds the Python string rules pydantic's schema names are
// made with, so Go writes the same titles and $defs keys: str.title() and
// pydantic's field titles, and the names pydantic gives an instantiated
// generic model (Box[list[int]], key Box_list_int__).
package pystr

import (
	"regexp"
	"strings"
	"unicode"
)

// Title is Python's str.title(): every character after a cased one
// lowercased, every other one titlecased, with Python's full case mappings
// (ß → Ss, ﬁ → Fi, İ → i̇) and its final-sigma rule for Σ. A character is
// cased when it has Unicode's Cased property (Lu, Ll, Lt, Other_Lowercase,
// Other_Uppercase), as CPython's _PyUnicode_IsCased; so "x2y" is "X2Y" and
// "o'neil" is "O'Neil". Characters both Unicode versions assign behave as
// in Python; Go's tables may be newer than the Python's.
func Title(s string) string {
	rs := []rune(s)
	var b strings.Builder
	prevCased := false
	for i, r := range rs {
		switch {
		case prevCased && r == 'Σ':
			b.WriteRune(finalSigma(rs, i))
		case prevCased:
			if r == 'İ' {
				b.WriteString("i̇")
			} else {
				b.WriteRune(unicode.ToLower(r))
			}
		default:
			if full, ok := titleFull[r]; ok {
				b.WriteString(full)
			} else {
				b.WriteRune(unicode.ToTitle(r))
			}
		}
		prevCased = isCased(r)
	}
	return b.String()
}

// FieldTitle is pydantic's title for a field of JSON name name:
// name.title().replace('_', ' ').strip().
func FieldTitle(name string) string {
	return strings.TrimFunc(strings.ReplaceAll(Title(name), "_", " "), IsSpace)
}

// IsSpace is Python's str.isspace() for one character (str.strip()'s set):
// Unicode White_Space plus the separators U+001C..U+001F.
func IsSpace(r rune) bool {
	return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f)
}

func isCased(r rune) bool {
	return unicode.IsUpper(r) || unicode.IsLower(r) || unicode.IsTitle(r) ||
		unicode.Is(unicode.Other_Lowercase, r) || unicode.Is(unicode.Other_Uppercase, r)
}

// isCaseIgnorable is Unicode's Case_Ignorable: Mn, Me, Cf, Lm, Sk, and
// Word_Break MidLetter, MidNumLet and Single_Quote.
func isCaseIgnorable(r rune) bool {
	switch r {
	case '\'', '.', ':', '^', '`', 0xb7, 0x387, 0x55f, 0x5f4, 0x2018, 0x2019, 0x2024, 0x2027,
		0xfe13, 0xfe52, 0xfe55, 0xff07, 0xff0e, 0xff1a:
		return true
	}
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk)
}

// finalSigma is CPython's handle_capital_sigma: ς when Σ at i ends a word
// (a cased character before it and none after it, case-ignorable ones
// skipped), else σ.
func finalSigma(rs []rune, i int) rune {
	j := i - 1
	for j >= 0 && isCaseIgnorable(rs[j]) {
		j--
	}
	final := j >= 0 && isCased(rs[j])
	if final {
		k := i + 1
		for k < len(rs) && isCaseIgnorable(rs[k]) {
			k++
		}
		final = k == len(rs) || !isCased(rs[k])
	}
	if final {
		return 'ς'
	}
	return 'σ'
}

// titleFull are the characters whose titlecase is more than one character
// (Unicode's SpecialCasing.txt, unconditional mappings), as Python maps them.
var titleFull = map[rune]string{
	0xdf: "Ss", 0x149: "\u02bcN", 0x1f0: "J\u030c", 0x390: "\u0399\u0308\u0301",
	0x3b0: "\u03a5\u0308\u0301", 0x587: "\u0535\u0582", 0x1e96: "H\u0331", 0x1e97: "T\u0308",
	0x1e98: "W\u030a", 0x1e99: "Y\u030a", 0x1e9a: "A\u02be", 0x1f50: "\u03a5\u0313",
	0x1f52: "\u03a5\u0313\u0300", 0x1f54: "\u03a5\u0313\u0301", 0x1f56: "\u03a5\u0313\u0342",
	0x1fb2: "\u1fba\u0345", 0x1fb4: "\u0386\u0345", 0x1fb6: "\u0391\u0342",
	0x1fb7: "\u0391\u0342\u0345", 0x1fc2: "\u1fca\u0345", 0x1fc4: "\u0389\u0345",
	0x1fc6: "\u0397\u0342", 0x1fc7: "\u0397\u0342\u0345", 0x1fd2: "\u0399\u0308\u0300",
	0x1fd3: "\u0399\u0308\u0301", 0x1fd6: "\u0399\u0342", 0x1fd7: "\u0399\u0308\u0342",
	0x1fe2: "\u03a5\u0308\u0300", 0x1fe3: "\u03a5\u0308\u0301", 0x1fe4: "\u03a1\u0313",
	0x1fe6: "\u03a5\u0342", 0x1fe7: "\u03a5\u0308\u0342", 0x1ff2: "\u1ffa\u0345",
	0x1ff4: "\u038f\u0345", 0x1ff6: "\u03a9\u0342", 0x1ff7: "\u03a9\u0342\u0345",
	0xfb00: "Ff", 0xfb01: "Fi", 0xfb02: "Fl", 0xfb03: "Ffi", 0xfb04: "Ffl", 0xfb05: "St",
	0xfb06: "St", 0xfb13: "\u0544\u0576", 0xfb14: "\u0544\u0565", 0xfb15: "\u0544\u056b",
	0xfb16: "\u054e\u0576", 0xfb17: "\u0544\u056d",
}

// GenericTitle is the title pydantic gives model name instantiated with
// args (each a Python type's name, see the callers): Name[A, B].
func GenericTitle(name string, args []string) string {
	return name + "[" + strings.Join(args, ", ") + "]"
}

var defKeyChars = regexp.MustCompile(`[^a-zA-Z0-9.\-_]`)

// DefKey is pydantic's $defs key for model name instantiated with args:
// normalize_name of Name[A,B] (the model's own arguments joined by a bare
// comma, as its core ref writes them), every character other than a letter,
// digit, ., - or _ one _, and . two (Box[list[int]] → Box_list_int__).
func DefKey(name string, args []string) string {
	s := name
	if len(args) > 0 {
		s += "[" + strings.Join(args, ",") + "]"
	}
	return strings.ReplaceAll(defKeyChars.ReplaceAllString(s, "_"), ".", "__")
}

// Python names of Go's built-in shapes, as pydantic writes them in a
// generic model's name.
const (
	Str      = "str"
	Int      = "int"
	Float    = "float"
	Bool     = "bool"
	Bytes    = "bytes"
	Any      = "Any"
	Datetime = "datetime"
)

// List is list[elem].
func List(elem string) string { return "list[" + elem + "]" }

// Dict is dict[key, value].
func Dict(key, value string) string { return "dict[" + key + ", " + value + "]" }

// Optional is Union[elem, NoneType], as pydantic names X | None; an
// Optional stays one.
func Optional(elem string) string {
	if strings.HasPrefix(elem, "Union[") && strings.HasSuffix(elem, ", NoneType]") {
		return elem
	}
	return "Union[" + elem + ", NoneType]"
}
