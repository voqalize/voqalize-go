package pyjson

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"testing"
)

// FormatFloatPydantic against pydantic-core's to_json over a sweep of
// magnitudes: the "floats" of ../../testdata/tool_output/python.json
// (written by its gen.py in the parity venv).
func TestFormatFloatPydantic(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/tool_output/python.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Floats [][2]string `json:"floats"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Floats) < 3000 {
		t.Fatalf("only %d floats", len(doc.Floats))
	}
	for _, c := range doc.Floats {
		b, err := hex.DecodeString(c[0])
		if err != nil || len(b) != 8 {
			t.Fatalf("bad bits %q", c[0])
		}
		f := math.Float64frombits(binary.BigEndian.Uint64(b))
		if got := FormatFloatPydantic(f); got != c[1] {
			t.Errorf("%v: got %s, pydantic writes %s", f, got, c[1])
		}
	}
	for f, want := range map[float64]string{math.NaN(): "NaN", math.Inf(1): "Infinity", math.Inf(-1): "-Infinity"} {
		if got := FormatFloatPydantic(f); got != want {
			t.Errorf("%v: %s", f, got)
		}
	}
}

// A struct is Python's model: below one, NaN and ±Inf are null
// (ModelNonFiniteNull) and a null field is left out (ExcludeNoneFields);
// a map's nulls stay.
func TestToTreeWithModelRules(t *testing.T) {
	type in struct {
		B *float64 `json:"b"`
		F float64  `json:"f"`
	}
	v := map[string]any{"m": in{F: math.NaN()}, "n": math.NaN(), "d": map[string]any{"x": nil}}
	tree, err := ToTreeWith(v, TreeOptions{ModelNonFiniteNull: true})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := DumpWith(tree, DumpOptions{Compact: true})
	if string(got) != `{"d":{"x":null},"m":{"b":null,"f":null},"n":NaN}` {
		t.Errorf("to_json: %s", got)
	}
	tree, err = ToTreeWith(v, TreeOptions{ExcludeNoneFields: true})
	if err != nil {
		t.Fatal(err)
	}
	got, _ = DumpWith(tree, DumpOptions{Compact: true})
	if string(got) != `{"d":{"x":null},"m":{"f":NaN},"n":NaN}` {
		t.Errorf("exclude_none: %s", got)
	}
}
