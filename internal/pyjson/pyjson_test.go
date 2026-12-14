package pyjson

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// pythonTable is testdata/python_table.json, written by
// testdata/gen_python_table.py with the parity venv's CPython: what json.loads
// and json.dumps do for each input.
type pythonTable struct {
	Python string `json:"python"`
	Loads  []struct {
		In    string  `json:"in"`
		Out   *string `json:"out"`
		Error bool    `json:"error"`
	} `json:"loads"`
	Floats []struct {
		Bits string `json:"bits"`
		Out  string `json:"out"`
	} `json:"floats"`
	Strings []struct {
		CPs []rune `json:"cps"`
		Out string `json:"out"`
	} `json:"strings"`
	IsSpace []rune `json:"isspace"`
}

var (
	tableOnce sync.Once
	table     pythonTable
	tableErr  error
)

func loadTable(t testing.TB) *pythonTable {
	t.Helper()
	tableOnce.Do(func() {
		raw, err := os.ReadFile("testdata/python_table.json")
		if err != nil {
			tableErr = err
			return
		}
		tableErr = json.Unmarshal(raw, &table)
	})
	if tableErr != nil {
		t.Fatal(tableErr)
	}
	if len(table.Loads) == 0 || len(table.Floats) == 0 || len(table.Strings) == 0 {
		t.Fatal("python_table.json has an empty section")
	}
	return &table
}

func short(s string) string {
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}

// TestCanonicalMatchesPython: Canonical(text) is json.dumps(json.loads(text)),
// and refuses exactly what json.loads refuses.
func TestCanonicalMatchesPython(t *testing.T) {
	tab := loadTable(t)
	for _, row := range tab.Loads {
		got, err := Canonical([]byte(row.In))
		switch {
		case row.Error && err == nil:
			t.Errorf("Canonical(%q) = %s, want an error (json.loads refuses it)", short(row.In), short(string(got)))
		case !row.Error && err != nil:
			t.Errorf("Canonical(%q): %v, want %s", short(row.In), err, short(*row.Out))
		case !row.Error && string(got) != *row.Out:
			t.Errorf("Canonical(%q)\n got %s\nwant %s", short(row.In), short(string(got)), short(*row.Out))
		}
	}
}

func TestFormatFloatMatchesPython(t *testing.T) {
	tab := loadTable(t)
	for _, row := range tab.Floats {
		b, err := hex.DecodeString(row.Bits)
		if err != nil || len(b) != 8 {
			t.Fatalf("bad bits %q", row.Bits)
		}
		f := math.Float64frombits(binary.BigEndian.Uint64(b))
		if got := FormatFloat(f); got != row.Out {
			t.Errorf("FormatFloat(%s) = %s, want %s", row.Bits, got, row.Out)
		}
		// Dump of the float, and of its Number, write the same.
		if got, err := Dump(f); err != nil || string(got) != row.Out {
			t.Errorf("Dump(float64 %s) = %s, %v; want %s", row.Bits, got, err, row.Out)
		}
		if got, err := Dump(Number(row.Out)); err != nil || string(got) != row.Out {
			t.Errorf("Dump(Number(%s)) = %s, %v", row.Out, got, err)
		}
	}
}

func TestAppendStringMatchesPython(t *testing.T) {
	tab := loadTable(t)
	for _, row := range tab.Strings {
		var s []byte
		for _, cp := range row.CPs {
			s = appendCodePoint(s, cp)
		}
		got, err := AppendString(nil, string(s))
		if err != nil {
			t.Errorf("AppendString(%x): %v", row.CPs, err)
			continue
		}
		if string(got) != row.Out {
			t.Errorf("AppendString(%x) = %s, want %s", row.CPs, got, row.Out)
		}
		// What it writes reads back to a string written the same way (Python
		// joins an escaped surrogate pair on reading, as Parse does).
		back, err := Parse(got)
		if err != nil {
			t.Errorf("Parse(%s): %v", got, err)
			continue
		}
		if again, err := Dump(back); err != nil || string(again) != row.Out {
			t.Errorf("Dump(Parse(%s)) = %s, %v", got, again, err)
		}
	}
}

func TestIsSpaceTableIsCurrent(t *testing.T) {
	// The wire package's Python-whitespace rule is tested against this list;
	// here only check the table is there.
	if len(loadTable(t).IsSpace) == 0 {
		t.Fatal("no isspace list")
	}
}

func TestParseTree(t *testing.T) {
	v, err := Parse([]byte(` {"b": 1, "a": [1.50, 2E2, -0, "xé😀"], "b": {"z": null, "y": true}} `))
	if err != nil {
		t.Fatal(err)
	}
	want := Object{
		{Key: "b", Value: Object{{Key: "z", Value: nil}, {Key: "y", Value: true}}},
		{Key: "a", Value: []any{Number("1.5"), Number("200.0"), Number("0"), "xé😀"}},
	}
	if !equalTree(v, want) {
		t.Fatalf("Parse = %#v\nwant %#v", v, want)
	}
	if got, ok := want.Get("a"); !ok || len(got.([]any)) != 4 {
		t.Fatal("Object.Get")
	}
	if _, ok := want.Get("missing"); ok {
		t.Fatal("Object.Get found a missing key")
	}
}

func equalTree(a, b any) bool {
	ja, err1 := Dump(a)
	jb, err2 := Dump(b)
	return err1 == nil && err2 == nil && string(ja) == string(jb)
}

func TestNumberIsInt(t *testing.T) {
	for n, want := range map[Number]bool{
		"0": true, "-7": true, "123456789012345678901234567890": true,
		"1.0": false, "1e+16": false, "1e-07": false, "NaN": false, "Infinity": false, "-Infinity": false, "": false,
	} {
		if got := n.IsInt(); got != want {
			t.Errorf("Number(%q).IsInt() = %v, want %v", n, got, want)
		}
	}
}

func TestDumpRefuses(t *testing.T) {
	for name, v := range map[string]any{
		"bad number":      Number("1.2.3"),
		"bad int":         Number("12a"),
		"huge int":        Number(strings.Repeat("9", maxIntDigits+1)),
		"invalid utf8":    "\xff",
		"unknown type":    struct{}{},
		"map":             map[string]any{"a": 1},
		"nested bad":      []any{Object{{Key: "a", Value: Number("x")}}},
		"invalid key":     Object{{Key: "\xc3", Value: nil}},
		"too deep arrays": deepArray(MaxDepth + 1),
	} {
		if b, err := Dump(v); err == nil {
			t.Errorf("%s: Dump = %s, want an error", name, short(string(b)))
		}
	}
}

func deepArray(n int) any {
	var v any = Number("1")
	for range n {
		v = []any{v}
	}
	return v
}

func TestDepthLimit(t *testing.T) {
	if _, err := Dump(deepArray(MaxDepth)); err != nil {
		t.Fatalf("Dump at MaxDepth: %v", err)
	}
	ok := strings.Repeat("[", MaxDepth) + strings.Repeat("]", MaxDepth)
	if _, err := Parse([]byte(ok)); err != nil {
		t.Fatalf("Parse at MaxDepth: %v", err)
	}
	if _, err := Parse([]byte("[" + ok + "]")); err == nil {
		t.Fatal("Parse past MaxDepth succeeded")
	}
	obj := strings.Repeat(`{"a":`, MaxDepth+1) + "1" + strings.Repeat("}", MaxDepth+1)
	if _, err := Parse([]byte(obj)); err == nil {
		t.Fatal("Parse of objects past MaxDepth succeeded")
	}
}

func TestParseRefusesInvalidUTF8(t *testing.T) {
	for _, s := range []string{"\"\xff\"", "[\"\xed\xa0\x80\"]", "\xc3"} {
		if _, err := Parse([]byte(s)); err == nil {
			t.Errorf("Parse(%q) succeeded", s)
		}
	}
}

// ─── Marshal ─────────────────────────────────────────────────────────────────

type textKey struct{ a, b int }

func (k textKey) MarshalText() ([]byte, error) {
	return []byte(strings.Repeat("k", k.a) + strings.Repeat("j", k.b)), nil
}

type rawMarshaler struct{}

func (rawMarshaler) MarshalJSON() ([]byte, error) { return []byte(`{"z": 1.0, "a": NaN}`), nil }

type ptrMarshaler struct{ n int }

func (p *ptrMarshaler) MarshalJSON() ([]byte, error) { return []byte(`"ptr"`), nil }

type Inner struct {
	X int    `json:"x"`
	Y string `json:"y,omitempty"`
}

type Shadow struct {
	Name string `json:"name"`
}

type outer struct {
	Zeta    int               `json:"zeta"`
	Alpha   float64           `json:"alpha"`
	Small   float32           `json:"small"`
	Skip    string            `json:"-"`
	Dash    string            `json:"-,"`
	Untag   bool              //
	Omit    string            `json:"omit,omitempty"`
	OmitZ   time.Time         `json:"omitz,omitzero"`
	Quoted  int64             `json:"quoted,string"`
	Bytes   []byte            `json:"bytes"`
	NilList []int             `json:"nil_list"`
	List    []any             `json:"list"`
	Map     map[string]int    `json:"map"`
	IntMap  map[int]bool      `json:"int_map"`
	TextMap map[textKey]int   `json:"text_map"`
	Ptr     *int              `json:"ptr"`
	Raw     json.RawMessage   `json:"raw"`
	Num     json.Number       `json:"num"`
	Marsh   rawMarshaler      `json:"marsh"`
	PtrM    ptrMarshaler      `json:"ptrm"`
	Iface   any               `json:"iface"`
	Nested  map[string]Object `json:"nested"`
	unexp   int
	Inner
	*Shadow
	Name string `json:"name"`
}

func TestMarshal(t *testing.T) {
	one := 1
	v := &outer{
		Zeta: 1, Alpha: 1, Small: 0.1, Skip: "s", Dash: "d", Untag: true, OmitZ: time.Time{}, Quoted: 7,
		Bytes: []byte("hi"), List: []any{1, 2.5, math.NaN(), math.Inf(-1), "é", nil},
		Map: map[string]int{"b": 2, "a": 1}, IntMap: map[int]bool{10: true, 9: false},
		TextMap: map[textKey]int{{1, 0}: 1, {0, 1}: 2}, Ptr: &one, Raw: json.RawMessage(`[1, 1.0, 1e5]`),
		Num: "12345678901234567890", Iface: map[string]any{"k": uint8(3)},
		Nested: map[string]Object{"o": {{Key: "z", Value: true}, {Key: "a", Value: false}}},
		unexp:  5, Inner: Inner{X: 3}, Shadow: &Shadow{Name: "shadowed"}, Name: "outer",
	}
	got, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"zeta": 1, "alpha": 1.0, "small": 0.1, "-": "d", "Untag": true, "quoted": "7", ` +
		`"bytes": "aGk=", "nil_list": null, "list": [1, 2.5, NaN, -Infinity, "\u00e9", null], ` +
		`"map": {"a": 1, "b": 2}, "int_map": {"10": true, "9": false}, "text_map": {"j": 2, "k": 1}, ` +
		`"ptr": 1, "raw": [1, 1.0, 100000.0], "num": 12345678901234567890, "marsh": {"z": 1.0, "a": NaN}, ` +
		`"ptrm": "ptr", "iface": {"k": 3}, "nested": {"o": {"z": true, "a": false}}, "x": 3, "name": "outer"}`
	if string(got) != want {
		t.Fatalf("Marshal\n got %s\nwant %s", got, want)
	}
}

func TestMarshalScalars(t *testing.T) {
	for _, c := range []struct {
		in   any
		want string
	}{
		{nil, "null"},
		{true, "true"},
		{"a\x7f\"<>&", `"a\u007f\"<>&"`},
		{"\xff", `"\ufffd"`},
		{1e16, "1e+16"},
		{1e-7, "1e-07"},
		{math.Copysign(0, -1), "-0.0"},
		{float32(1e16), "1e+16"},
		{float32(math.Inf(1)), "Infinity"},
		{uint64(math.MaxUint64), "18446744073709551615"},
		{int8(-5), "-5"},
		{[2]string{"x", "y"}, `["x", "y"]`},
		{[]uint8(nil), "null"},
		{map[string]int(nil), "null"},
		{(*int)(nil), "null"},
		{json.Number(""), "0"},
		{json.RawMessage(nil), "null"},
		{Object{}, "{}"},
		{[]any{}, "[]"},
	} {
		got, err := Marshal(c.in)
		if err != nil || string(got) != c.want {
			t.Errorf("Marshal(%#v) = %s, %v; want %s", c.in, got, err, c.want)
		}
	}
}

func TestMarshalRefuses(t *testing.T) {
	type cyc struct{ Next *cyc }
	loop := &cyc{}
	loop.Next = loop
	for name, v := range map[string]any{
		"chan":         make(chan int),
		"func":         func() {},
		"complex":      complex(1, 2),
		"bad raw":      json.RawMessage(`{`),
		"bad number":   json.Number("1x"),
		"bad map key":  map[[2]int]int{{1, 2}: 3},
		"cycle":        loop,
		"huge integer": json.Number(strings.Repeat("1", maxIntDigits+1)),
	} {
		if b, err := Marshal(v); err == nil {
			t.Errorf("%s: Marshal = %s, want an error", name, short(string(b)))
		}
	}
}

type rawType []byte

func TestRegisterRaw(t *testing.T) {
	RegisterRaw(reflect.TypeFor[rawType]())
	got, err := Marshal(map[string]any{"a": rawType(`{"y": NaN, "x": 1E2}`), "b": rawType(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"a": {"y": NaN, "x": 100.0}, "b": null}`; string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

// FuzzCanonical: Parse never panics; what it accepts Dump writes, and the
// canonical form is a fixed point.
func FuzzCanonical(f *testing.F) {
	tab := loadTable(f)
	for i, row := range tab.Loads {
		if i%7 == 0 && len(row.In) < 2000 {
			f.Add([]byte(row.In))
		}
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		c, err := Canonical(in)
		if err != nil {
			return
		}
		again, err := Canonical(c)
		if err != nil {
			t.Fatalf("Canonical(%q) = %q, which does not parse: %v", in, c, err)
		}
		if string(again) != string(c) {
			t.Fatalf("not a fixed point: %q -> %q -> %q", in, c, again)
		}
		for _, b := range c {
			if b >= 0x7f || (b < 0x20) {
				t.Fatalf("Canonical(%q) = %q is not printable ASCII", in, c)
			}
		}
	})
}
