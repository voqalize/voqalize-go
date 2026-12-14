package wire

import (
	"encoding/json"
	"math"
	"testing"
)

func TestNewJSON(t *testing.T) {
	type action struct {
		Section string  `json:"section"`
		Index   int     `json:"index"`
		Score   float64 `json:"score"`
		Raw     JSON    `json:"raw"`
		None    JSON    `json:"none"`
	}
	j, err := NewJSON(action{Section: "pricing", Index: 2, Score: 1, Raw: JSON(`{"z":NaN,"a":1e16}`)})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"section": "pricing", "index": 2, "score": 1.0, "raw": {"z": NaN, "a": 1e+16}, "none": null}`
	if string(j) != want {
		t.Fatalf("NewJSON = %s\nwant %s", j, want)
	}
	if j, err := NewJSON(math.Inf(1)); err != nil || string(j) != "Infinity" {
		t.Fatalf("NewJSON(+Inf) = %s, %v", j, err)
	}
	if _, err := NewJSON(make(chan int)); err == nil {
		t.Fatal("NewJSON(chan) succeeded")
	}
}

func TestJSONMethods(t *testing.T) {
	var nilJSON JSON
	if nilJSON.String() != "null" || JSON(`{"a": 1}`).String() != `{"a": 1}` {
		t.Fatal("String")
	}
	var m map[string]int
	if err := JSON(`{"a": 1}`).Decode(&m); err != nil || m["a"] != 1 {
		t.Fatalf("Decode = %v, %v", m, err)
	}
	var p *int
	if err := nilJSON.Decode(&p); err != nil || p != nil {
		t.Fatalf("nil Decode = %v, %v", p, err)
	}
	if err := JSON(`{"a": NaN}`).Decode(&m); err == nil {
		t.Fatal("Decode of NaN succeeded")
	}

	type holder struct {
		Data JSON `json:"data"`
		Nil  JSON `json:"nil"`
	}
	b, err := json.Marshal(holder{Data: JSON(`{"b": [1, 2.0]}`)})
	if err != nil || string(b) != `{"data":{"b":[1,2.0]},"nil":null}` {
		t.Fatalf("json.Marshal = %s, %v", b, err)
	}
	if _, err := json.Marshal(holder{Data: JSON(`NaN`)}); err == nil {
		t.Fatal("json.Marshal of NaN succeeded")
	}
	if _, err := JSON(`{"a": Infinity}`).MarshalJSON(); err == nil {
		t.Fatal("MarshalJSON of Infinity succeeded")
	}

	var h holder
	src := []byte(`{"data": {"x": [1, 2]}, "nil": null}`)
	if err := json.Unmarshal(src, &h); err != nil {
		t.Fatal(err)
	}
	if string(h.Data) != `{"x": [1, 2]}` || string(h.Nil) != "null" {
		t.Fatalf("Unmarshal = %q %q", h.Data, h.Nil)
	}
	buf := []byte(`[1]`)
	var j JSON
	if err := j.UnmarshalJSON(buf); err != nil {
		t.Fatal(err)
	}
	buf[1] = '2'
	if string(j) != "[1]" {
		t.Fatal("UnmarshalJSON kept the caller's buffer")
	}
}
