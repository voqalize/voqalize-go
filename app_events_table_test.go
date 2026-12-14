package voqalize

// AppEvents.Parse against a table of what the pinned Python SDK's
// AppEvents.parse returned for the same messages: testdata/app_events/
// pydantic.json, written by testdata/app_events/gen.py (whose classes the
// types below mirror one for one). The fixed cases at the top of the table
// are the review findings: nested models (plain ones ignore unknown keys,
// AppEvent and Action ones refuse them), NaN and Infinity in the data, a
// []byte refusing an array, a float string mixing whitespace and
// underscores, and int map keys that read as one.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/voqalize/voqalize-go/internal/framespb"
	"github.com/voqalize/voqalize-go/wire"
)

type tblInner struct {
	X int `json:"x"`
}

// tblInnerF mirrors a nested AppEvent subclass: it pins an event name.
type tblInnerF struct {
	X int `json:"x"`
}

func (tblInnerF) EventName() string { return "inner_f" }

// tblInnerA mirrors a nested Action subclass: it pins an action name.
type tblInnerA struct {
	X int `json:"x"`
}

func (tblInnerA) ActionName() string { return "inner_a" }

type (
	tblStr struct {
		V string `json:"v"`
	}
	tblInt struct {
		V int `json:"v"`
	}
	tblFloat struct {
		V float64 `json:"v"`
	}
	tblBool struct {
		V bool `json:"v"`
	}
	tblOptReq struct {
		V *int `json:"v"`
	}
	tblDef struct {
		V int `json:"v,omitempty"`
	}
	tblDefNone struct {
		V *string `json:"v,omitzero"`
	}
	tblList struct {
		V []int `json:"v"`
	}
	tblDictS struct {
		V map[string]int `json:"v"`
	}
	tblDictI struct {
		V map[int]string `json:"v"`
	}
	tblNested struct {
		V tblInner `json:"v"`
	}
	tblNestedF struct {
		V tblInnerF `json:"v"`
	}
	tblNestedA struct {
		V tblInnerA `json:"v"`
	}
	tblNestedL struct {
		V []tblInner `json:"v"`
	}
	tblBytes struct {
		V []byte `json:"v"`
	}
	tblTuple struct {
		V [2]int `json:"v"`
	}
	tblListF struct {
		V []float64 `json:"v"`
	}
	tblTwo struct {
		ItemID   string `json:"item_id"`
		Quantity int    `json:"quantity"`
	}
)

func (tblStr) EventName() string     { return "e_str" }
func (tblInt) EventName() string     { return "e_int" }
func (tblFloat) EventName() string   { return "e_float" }
func (tblBool) EventName() string    { return "e_bool" }
func (tblOptReq) EventName() string  { return "e_optreq" }
func (tblDef) EventName() string     { return "e_def" }
func (tblDefNone) EventName() string { return "e_defnone" }
func (tblList) EventName() string    { return "e_list" }
func (tblDictS) EventName() string   { return "e_dicts" }
func (tblDictI) EventName() string   { return "e_dicti" }
func (tblNested) EventName() string  { return "e_nested" }
func (tblNestedF) EventName() string { return "e_nestedf" }
func (tblNestedA) EventName() string { return "e_nesteda" }
func (tblNestedL) EventName() string { return "e_nestedl" }
func (tblBytes) EventName() string   { return "e_bytes" }
func (tblTuple) EventName() string   { return "e_tuple" }
func (tblListF) EventName() string   { return "e_listf" }
func (tblTwo) EventName() string     { return "e_two" }

func tableEvents(t *testing.T) *AppEvents {
	t.Helper()
	ev, err := NewAppEvents(tblStr{}, tblInt{}, tblFloat{}, tblBool{}, tblOptReq{}, tblDef{}, tblDefNone{},
		tblList{}, tblDictS{}, tblDictI{}, tblNested{}, tblNestedF{}, tblNestedA{}, tblNestedL{}, tblBytes{},
		tblTuple{}, tblListF{}, tblTwo{})
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

// tableNorm renders a parsed value as gen.py's norm does.
func tableNorm(v reflect.Value) any {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		return tableNorm(v.Elem())
	case reflect.Bool:
		return v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return fmt.Sprintf("I:%d", v.Int())
	case reflect.Float32, reflect.Float64:
		if math.IsNaN(v.Float()) {
			return "F:nan"
		}
		return fmt.Sprintf("F:%016x", math.Float64bits(v.Float()))
	case reflect.String:
		return "S:" + v.String()
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return "B:" + hex.EncodeToString(v.Bytes())
		}
		out := []any{}
		for i := range v.Len() {
			out = append(out, tableNorm(v.Index(i)))
		}
		return out
	case reflect.Map:
		out := map[string]any{}
		for it := v.MapRange(); it.Next(); {
			k := "K:" + it.Key().String()
			if it.Key().Kind() == reflect.Int {
				k = fmt.Sprintf("K:I:%d", it.Key().Int())
			}
			out[k] = tableNorm(it.Value())
		}
		return out
	case reflect.Struct:
		out := map[string]any{}
		for i := range v.NumField() {
			name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
			out[name] = tableNorm(v.Field(i))
		}
		return out
	}
	panic(v.Kind().String())
}

// beyondInt64 reports whether a normalized Python value holds an int Go's
// int cannot (AppEvents.Parse refuses it, as documented).
func beyondInt64(v any) bool {
	switch v := v.(type) {
	case string:
		if n, ok := new(big.Int).SetString(strings.TrimPrefix(v, "I:"), 10); ok && strings.HasPrefix(v, "I:") {
			return !n.IsInt64()
		}
	case []any:
		for _, x := range v {
			if beyondInt64(x) {
				return true
			}
		}
	case map[string]any:
		for _, x := range v {
			if beyondInt64(x) {
				return true
			}
		}
	}
	return false
}

func TestAppEventsMatchPydanticTable(t *testing.T) {
	b, err := os.ReadFile("testdata/app_events/pydantic.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Type string         `json:"type"`
		Data string         `json:"data"`
		Py   map[string]any `json:"py"`
	}
	if err := json.Unmarshal(b, &rows); err != nil {
		t.Fatal(err)
	}
	ev := tableEvents(t)
	narrower, fails := 0, 0
	for _, row := range rows {
		got, ok := ev.Parse(context.Background(), RTVIMessage{Type: wire.RTVIType(row.Type), Data: wire.JSON(row.Data)})
		var goRes map[string]any
		if ok {
			goRes = map[string]any{"name": got.(interface{ EventName() string }).EventName(), "fields": tableNorm(reflect.ValueOf(got))}
			// Through JSON, as the table was: lone surrogates become U+FFFD on both sides.
			b, _ := json.Marshal(goRes)
			goRes = nil
			_ = json.Unmarshal(b, &goRes)
		}
		if reflect.DeepEqual(goRes, row.Py) {
			continue
		}
		if goRes == nil && beyondInt64(row.Py) {
			narrower++
			continue
		}
		if fails++; fails <= 20 {
			t.Errorf("%s %s:\n\tpython %v\n\tgo     %v", row.Type, row.Data, row.Py, goRes)
		}
	}
	if fails > 20 {
		t.Errorf("... %d differences in all", fails)
	}
	t.Logf("%d messages; %d refused only because an int is beyond int64", len(rows), narrower)
}

// NaN and Infinity reach Parse the way Python sends them: the bytes Python's
// json.dumps writes for a float('nan') / float('inf') payload, inside an
// Envelope, decoded by the wire serializer (which keeps the tokens) and handed
// to OnRTVI by a running session.
func TestAppEventNonFiniteFloatsThroughTheWireDecoder(t *testing.T) {
	type Gauge struct {
		Level float64   `json:"level"`
		Marks []float64 `json:"marks"`
	}
	events, err := NewAppEvents(Gauge{})
	if err != nil {
		t.Fatal(err)
	}
	env := &framespb.Envelope{Body: &framespb.Envelope_Rtvi{Rtvi: &framespb.RTVIFrame{
		Type: framespb.RTVIType_RTVI_TYPE_UI_EVENT,
		// json.dumps({"event": "gauge", "payload": {"level": float("nan"),
		//   "marks": [float("inf"), float("-inf"), 1e400, 2.5]}})
		Data: `{"event": "gauge", "payload": {"level": NaN, "marks": [Infinity, -Infinity, Infinity, 2.5]}}`,
	}}}
	b, err := proto.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	f, err := wire.WireSerializer{}.Deserialize(b)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(f.(*wire.RTVIFrame).Data), "NaN") {
		t.Fatalf("the decoder dropped the token: %s", f.(*wire.RTVIFrame).Data)
	}

	got := make(chan AppEvent, 1)
	v := newVoq(t)
	errc := v.open(&fnBrain{onRTVI: func(ctx context.Context, _ *Session, msg RTVIMessage) error {
		ev, ok := events.Parse(ctx, msg)
		if !ok {
			ev = nil
		}
		got <- ev
		return nil
	}})
	v.send(f)
	ev := <-got
	g, ok := ev.(Gauge)
	if !ok || !math.IsNaN(g.Level) || len(g.Marks) != 4 || !math.IsInf(g.Marks[0], 1) ||
		!math.IsInf(g.Marks[1], -1) || !math.IsInf(g.Marks[2], 1) || g.Marks[3] != 2.5 {
		t.Fatalf("Parse = %#v", ev)
	}
	v.send(&wire.EndFrame{})
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

// A nested struct the set was handed is an event, so it refuses unknown keys
// (Python's nested AppEvent subclass); the same struct in a set that was not
// handed it is a plain nested model, which ignores them.
func TestAppEventNestedEventOfTheSetIsStrict(t *testing.T) {
	type Picked struct {
		ID int `json:"id"`
	}
	type Basket struct {
		Item Picked `json:"item"`
	}
	msg := RTVIMessage{Type: wire.RTVITypeUIEvent,
		Data: wire.JSON(`{"event": "basket", "payload": {"item": {"id": 1, "zz": 2}}}`)}
	plain, err := NewAppEvents(Basket{})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := plain.Parse(context.Background(), msg); !ok || got.(Basket).Item.ID != 1 {
		t.Fatalf("plain nested: Parse = %#v, %v", got, ok)
	}
	strict, err := NewAppEvents(Basket{}, Picked{})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := strict.Parse(context.Background(), msg); ok {
		t.Fatalf("nested event: parsed as %#v", got)
	}
}
