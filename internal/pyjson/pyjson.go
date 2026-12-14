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
package pyjson

// Number is a JSON number as text, in the form json.dumps writes it: an
// integer's digits ("-7", "9007199254740993"), a float's repr ("1.0",
// "1e+20"), or "NaN", "Infinity", "-Infinity". Parse converts a float's
// source text ("1.50", "1E5") to repr form, since Python reads it as a float.
type Number string

// IsInt reports whether n is an integer (Python int), not a float.
func (n Number) IsInt() bool {
	panic("voqalize: not implemented")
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
	panic("voqalize: not implemented")
}

// Dump writes a value tree (the types listed in the package doc) as Python's
// json.dumps does.
func Dump(v any) ([]byte, error) {
	panic("voqalize: not implemented")
}

// Canonical is Dump(Parse(text)): the bytes Python writes after reading text.
func Canonical(text []byte) ([]byte, error) {
	panic("voqalize: not implemented")
}

// Marshal writes any Go value encoding/json can marshal (structs by their json
// tags in declaration order, maps with keys sorted, json.Marshaler and
// json.RawMessage values parsed as JSON) as Python's json.dumps writes the
// equivalent Python value. Floats (float32/float64) are written as Python
// floats (repr), integer types as integers, NaN/±Inf as NaN/Infinity.
func Marshal(v any) ([]byte, error) {
	panic("voqalize: not implemented")
}
