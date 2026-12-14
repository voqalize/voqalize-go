package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// Marshal (NewJSON) reads a JSON inside a value by parsing its text as Python
// does, NaN included, not through MarshalJSON.
func init() { pyjson.RegisterRaw(reflect.TypeFor[JSON]()) }

// JSON is one JSON value as the wire carries it: the text of
// [SessionStartFrame.Init] and [RTVIFrame.Data].
//
// Python reads these with json.loads and writes them with json.dumps, so a
// value's key order (first occurrence; a repeated key keeps its first position
// and its last value), its exact numbers (integers of any size; floats as
// Python's repr writes them) and NaN/Infinity survive a round trip. JSON keeps
// the text, so Go does the same:
//
//   - a JSON the serializer decoded, or that [NewJSON] built, is in the
//     canonical form: exactly the bytes Python's json.dumps (default settings:
//     ", " and ": " separators, ensure_ascii) writes for that value;
//   - a JSON built by converting raw bytes, JSON(`{"a":1}`), may be any text
//     Python's json.loads accepts; the serializer re-writes it in the
//     canonical form when it encodes, and refuses text json.loads would
//     refuse.
//
// Nil is "no value": Python's None for [RTVIFrame.Data] (sent as null), and
// Python's default {} for [SessionStartFrame.Init] (sent as {}).
type JSON []byte

// NewJSON returns v as JSON in the canonical form, the bytes Python's
// json.dumps writes for the same value. v is anything encoding/json can
// marshal (struct fields by their json tags, in declaration order, map keys
// sorted); a JSON or json.RawMessage inside v is carried as its value. A
// float64 is written as Python's repr writes a float (1.0, 1e+20), an integer
// type as an integer; NaN and ±Inf are written as NaN and Infinity, as Python
// does.
func NewJSON(v any) (JSON, error) {
	b, err := pyjson.Marshal(v)
	if err != nil {
		return nil, err
	}
	return JSON(b), nil
}

// Decode unmarshals j into v with encoding/json (so key order is lost, as it
// is for any Go map or struct). A nil JSON decodes as null. It fails on NaN
// or Infinity, which encoding/json cannot represent.
func (j JSON) Decode(v any) error {
	if j == nil {
		return json.Unmarshal([]byte("null"), v)
	}
	return json.Unmarshal(j, v)
}

// String returns the JSON text; "null" for nil.
func (j JSON) String() string {
	if j == nil {
		return "null"
	}
	return string(j)
}

// MarshalJSON returns j's text ("null" for nil), so a JSON inside a struct
// marshals as its value rather than as base64. It fails on NaN or Infinity,
// which standard JSON cannot hold.
func (j JSON) MarshalJSON() ([]byte, error) {
	if j == nil {
		return []byte("null"), nil
	}
	if !json.Valid(j) {
		return nil, errors.New("wire: JSON is not standard JSON (NaN or Infinity, or not JSON at all)")
	}
	return bytes.Clone(j), nil
}

// UnmarshalJSON stores a copy of data, so a JSON field decodes as raw text.
func (j *JSON) UnmarshalJSON(data []byte) error {
	*j = append(JSON(nil), data...)
	return nil
}
