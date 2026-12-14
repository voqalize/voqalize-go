package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func setResult(in *Inputs, name string, f func(gr *GoResult)) {
	for i := range in.GoResults.Cases {
		if in.GoResults.Cases[i].Name == name {
			f(&in.GoResults.Cases[i])
			return
		}
	}
	panic("no result " + name)
}

func setCase(in *Inputs, name string, f func(c *GoldenCase)) {
	for i := range in.Golden.Cases {
		if in.Golden.Cases[i].Name == name {
			f(&in.Golden.Cases[i])
			return
		}
	}
	panic("no case " + name)
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

// Every golden rule (go-results format, report-side comparison,
// golden_required, golden: exemptions), as a mutation of the clean fixture
// that must give exactly the listed problems.
func TestGolden(t *testing.T) {
	type want struct {
		class, id, msg string // msg: substring
	}
	cases := []struct {
		name   string
		mutate func(in *Inputs)
		want   []want
		check  func(t *testing.T, r *Result)
	}{
		// Encode: same <=> hex bytes equal.
		{
			name:   "encode differs: first differing byte",
			mutate: func(in *Inputs) { setResult(in, "error_internal", func(gr *GoResult) { gr.Hex = ptr("0a05") }) },
			want:   []want{{ClassGoldenDiffers, "error_internal", "encode differs: hex byte 1: got 0x05, want 0x04 (Go 2 bytes, Python 2)"}},
		},
		{
			name:   "encode differs: Go shorter",
			mutate: func(in *Inputs) { setResult(in, "error_internal", func(gr *GoResult) { gr.Hex = ptr("0a") }) },
			want:   []want{{ClassGoldenDiffers, "error_internal", "hex: Go ends at byte 1, Python has 0x04"}},
		},
		{
			name:   "encode differs: Go longer",
			mutate: func(in *Inputs) { setResult(in, "error_internal", func(gr *GoResult) { gr.Hex = ptr("0a0400") }) },
			want:   []want{{ClassGoldenDiffers, "error_internal", "hex: Python ends at byte 2, Go has 0x00"}},
		},
		// Decode: deep-equal with JSON paths in the detail.
		{
			name: "decode differs: paths named",
			mutate: func(in *Inputs) {
				setResult(in, "session_start", func(gr *GoResult) {
					gr.Decoded = raw(`{"session_id": "s2", "init": {"b": 1, "a": {"nonfinite": "Infinity"}, "c": [1]}}`)
				})
			},
			want: []want{{ClassGoldenDiffers, "session_start",
				`decode differs: strict: $.init.a.nonfinite: got "Infinity", want "NaN"; $.init.c: got [1], not in Python; $.session_id: got "s2", want "s1"`}},
		},
		{
			name: "decode differs: missing key and array element",
			mutate: func(in *Inputs) {
				setResult(in, "decode_unknown_body", func(gr *GoResult) { gr.Decoded = raw(`{"ratio": 1.5, "tags": ["a"]}`) })
			},
			want: []want{{ClassGoldenDiffers, "decode_unknown_body",
				`strict: $.kind: missing in Go, want "unknown"; $.ratio: got 1.5, want 1.0; $.tags[1]: missing in Go, want "b"`}},
		},
		{
			name: "decode differs: Go failed where Python decoded",
			mutate: func(in *Inputs) {
				setResult(in, "speech_chunk_unicode", func(gr *GoResult) { gr.Decoded = nil; gr.Error = ptr("bad utf-8") })
			},
			want: []want{{ClassGoldenDiffers, "speech_chunk_unicode", "strict: Go failed (bad utf-8), Python decoded"}},
		},
		{
			name: "decode differs: Go decoded where Python raised",
			mutate: func(in *Inputs) {
				setResult(in, "truncated_session_start", func(gr *GoResult) { gr.Error = nil; gr.Decoded = raw(`{"session_id": ""}`) })
			},
			want: []want{{ClassGoldenDiffers, "truncated_session_start", `strict: Go decoded {"session_id":""}, Python raised DecodeError`}},
		},
		{
			name: "error class names are not compared",
			mutate: func(in *Inputs) {
				setResult(in, "truncated_session_start", func(gr *GoResult) { gr.Error = ptr("something else entirely") })
			},
		},
		{
			name: "lenient differs: Go returned a frame where Python skipped",
			mutate: func(in *Inputs) {
				setResult(in, "decode_unknown_body", func(gr *GoResult) { gr.DecodedLenient = raw(`{"kind": "unknown"}`) })
			},
			want: []want{{ClassGoldenDiffers, "decode_unknown_body", `decode differs: lenient: $: got {"kind":"unknown"}, want null`}},
		},
		{
			name: "lenient differs: Go failed",
			mutate: func(in *Inputs) {
				setResult(in, "truncated_session_start", func(gr *GoResult) { gr.DecodedLenient = nil; gr.ErrorLenient = ptr("eof") })
			},
			want: []want{{ClassGoldenDiffers, "truncated_session_start", "lenient: Go failed (eof)"}},
		},
		{
			name: "lenient error matches expect_lenient_error",
			mutate: func(in *Inputs) {
				setCase(in, "truncated_session_start", func(c *GoldenCase) { c.ExpectLenient = nil; c.ExpectLenientError = ptr("DecodeError") })
				setResult(in, "truncated_session_start", func(gr *GoResult) { gr.DecodedLenient = nil; gr.ErrorLenient = ptr("eof") })
			},
		},
		{
			name: "decode compares frames.json decoded, not fields",
			mutate: func(in *Inputs) {
				setCase(in, "speech_chunk_unicode", func(c *GoldenCase) { c.Decoded = raw(`{"text": "नमस्ते", "final": false}`) })
			},
			want: []want{{ClassGoldenDiffers, "speech_chunk_unicode", "$.final: missing in Go, want false"}},
		},
		{
			name: "encode and decode both differ: one problem each",
			mutate: func(in *Inputs) {
				setResult(in, "error_internal", func(gr *GoResult) { gr.Hex = ptr("0b04"); gr.Decoded = raw(`{"code": "internal", "message": "bam"}`) })
			},
			want: []want{
				{ClassGoldenDiffers, "error_internal", "decode differs"},
				{ClassGoldenDiffers, "error_internal", "encode differs"},
			},
		},

		// go-results.json format.
		{
			name:   "round trip without hex",
			mutate: func(in *Inputs) { setResult(in, "error_internal", func(gr *GoResult) { gr.Hex = nil }) },
			want:   []want{{ClassGoldenSchema, "error_internal", "needs hex"}},
		},
		{
			name:   "hex not hex",
			mutate: func(in *Inputs) { setResult(in, "error_internal", func(gr *GoResult) { gr.Hex = ptr("0g") }) },
			want:   []want{{ClassGoldenSchema, "error_internal", "hex is not valid hex"}},
		},
		{
			name:   "hex in uppercase",
			mutate: func(in *Inputs) { setResult(in, "error_internal", func(gr *GoResult) { gr.Hex = ptr("0A04") }) },
			want:   []want{{ClassGoldenSchema, "error_internal", "hex is not valid hex: uppercase digit 'A' at offset 1"}},
		},
		{
			name:   "frames.json hex in uppercase",
			mutate: func(in *Inputs) { setCase(in, "error_internal", func(c *GoldenCase) { c.Hex = "0A04" }) },
			want:   []want{{ClassGoldenSchema, "error_internal", "frames.json: hex is not valid hex: uppercase digit"}},
			check: func(t *testing.T, r *Result) {
				if r.GoldenKindCounts[GoldenRoundTrip][GoldenPending] != 1 {
					t.Errorf("a case with bad hex is not compared: %v", r.GoldenKindCounts)
				}
			},
		},
		{
			name: "unknown and repeated keys in a result",
			mutate: func(in *Inputs) {
				setResult(in, "error_internal", func(gr *GoResult) {
					gr.Hex = ptr("ffff") // would differ, but the case is not compared
					gr.Schema = []string{`unknown key "encode"`, `repeated key "hex"`}
				})
			},
			want: []want{
				{ClassGoldenSchema, "error_internal", `go-results.json: repeated key "hex"`},
				{ClassGoldenSchema, "error_internal", `go-results.json: unknown key "encode"`},
			},
		},
		{
			name:   "unknown top-level key",
			mutate: func(in *Inputs) { in.GoResults.Schema = []string{`unknown key "verdicts"`} },
			want:   []want{{ClassGoldenSchema, "", `go-results.json: unknown key "verdicts"`}},
		},
		{
			name: "hex on a decode-only case",
			mutate: func(in *Inputs) {
				setResult(in, "truncated_session_start", func(gr *GoResult) { gr.Hex = ptr("0a05") })
			},
			want: []want{{ClassGoldenSchema, "truncated_session_start", "hex on a decode_only case"}},
		},
		{
			name:   "neither decoded nor error",
			mutate: func(in *Inputs) { setResult(in, "error_internal", func(gr *GoResult) { gr.Decoded = nil }) },
			want:   []want{{ClassGoldenSchema, "error_internal", "exactly one of decoded"}},
		},
		{
			name:   "decoded null and no error",
			mutate: func(in *Inputs) { setResult(in, "error_internal", func(gr *GoResult) { gr.Decoded = raw("null") }) },
			want:   []want{{ClassGoldenSchema, "error_internal", "exactly one of decoded"}},
		},
		{
			name:   "both decoded and error",
			mutate: func(in *Inputs) { setResult(in, "error_internal", func(gr *GoResult) { gr.Error = ptr("boom") }) },
			want:   []want{{ClassGoldenSchema, "error_internal", "exactly one of decoded"}},
		},
		{
			name:   "decoded not an object",
			mutate: func(in *Inputs) { setResult(in, "error_internal", func(gr *GoResult) { gr.Decoded = raw(`[1]`) }) },
			want:   []want{{ClassGoldenSchema, "error_internal", "decoded must be a JSON object"}},
		},
		{
			name: "decoded with a duplicate key",
			mutate: func(in *Inputs) {
				setResult(in, "error_internal", func(gr *GoResult) { gr.Decoded = raw(`{"code": "a", "code": "b"}`) })
			},
			want: []want{{ClassGoldenSchema, "error_internal", `duplicate key "code"`}},
		},
		{
			name:   "blank error",
			mutate: func(in *Inputs) { setResult(in, "truncated_session_start", func(gr *GoResult) { gr.Error = ptr(" ") }) },
			want:   []want{{ClassGoldenSchema, "truncated_session_start", "error must not be blank"}},
		},
		{
			name: "lenient keys on a case without expect_lenient",
			mutate: func(in *Inputs) {
				setResult(in, "error_internal", func(gr *GoResult) { gr.DecodedLenient = raw(`null`) })
			},
			want: []want{{ClassGoldenSchema, "error_internal", "decoded_lenient/error_lenient only on a decode_only case"}},
		},
		{
			name:   "lenient result missing where expect_lenient exists",
			mutate: func(in *Inputs) { setResult(in, "decode_unknown_body", func(gr *GoResult) { gr.DecodedLenient = nil }) },
			want:   []want{{ClassGoldenSchema, "decode_unknown_body", "exactly one of decoded_lenient"}},
		},
		{
			name: "both lenient keys",
			mutate: func(in *Inputs) {
				setResult(in, "decode_unknown_body", func(gr *GoResult) { gr.ErrorLenient = ptr("x") })
			},
			want: []want{{ClassGoldenSchema, "decode_unknown_body", "exactly one of decoded_lenient"}},
		},
		{
			name: "decoded_lenient not an object",
			mutate: func(in *Inputs) {
				setResult(in, "decode_unknown_body", func(gr *GoResult) { gr.DecodedLenient = raw(`"x"`) })
			},
			want: []want{{ClassGoldenSchema, "decode_unknown_body", "decoded_lenient must be a JSON object or null"}},
		},
		{
			name: "results not sorted, duplicate, stale",
			mutate: func(in *Inputs) {
				c := in.GoResults.Cases
				c[1], c[2] = c[2], c[1]
				in.GoResults.Cases = append(c, c[len(c)-1], GoResult{Name: "zz_gone"})
			},
			want: []want{
				{ClassGoldenSchema, "error_internal", "not sorted"},
				{ClassGoldenSchema, "tts_language_hi", "duplicate case name"},
				{ClassGoldenStale, "zz_gone", "not in frames.json"},
			},
		},

		// frames.json round-trip cases need decoded.
		{
			name:   "round-trip case without decoded",
			mutate: func(in *Inputs) { setCase(in, "error_internal", func(c *GoldenCase) { c.Decoded = nil }) },
			want:   []want{{ClassGoldenSchema, "error_internal", "a round-trip case needs decoded"}},
			check: func(t *testing.T, r *Result) {
				if r.GoldenKindCounts[GoldenRoundTrip][GoldenPending] != 1 {
					t.Errorf("a case with bad expectations is not compared: %v", r.GoldenKindCounts)
				}
			},
		},
		{
			name: "frames decoded with a duplicate key",
			mutate: func(in *Inputs) {
				setCase(in, "error_internal", func(c *GoldenCase) { c.Decoded = raw(`{"code": "a", "code": "b"}`) })
			},
			want: []want{{ClassGoldenSchema, "error_internal", `frames.json: decoded/expect: duplicate key "code"`}},
		},

		// golden_required.
		{
			name:   "required: missing case",
			mutate: func(in *Inputs) { in.GoResults.Cases = removeResult(in.GoResults.Cases, "speech_chunk_unicode") },
			want:   []want{{ClassGoldenMissing, "speech_chunk_unicode", "golden_required is true"}},
		},
		{
			name:   "required: missing file",
			mutate: func(in *Inputs) { in.GoResults = nil },
			want:   []want{{ClassGoldenMissing, "", "go-results.json is absent"}},
		},
		{
			name: "not required: missing case is pending",
			mutate: func(in *Inputs) {
				in.Map.GoldenRequired = false
				in.GoResults.Cases = removeResult(in.GoResults.Cases, "speech_chunk_unicode")
			},
			check: func(t *testing.T, r *Result) {
				if r.GoldenCounts[GoldenPending] != 1 {
					t.Errorf("counts = %v, want 1 pending", r.GoldenCounts)
				}
			},
		},
		{
			name:   "not required: missing file is all pending",
			mutate: func(in *Inputs) { in.Map.GoldenRequired = false; in.GoResults = nil },
			check: func(t *testing.T, r *Result) {
				if r.GoldenCounts[GoldenPending] != 6 {
					t.Errorf("counts = %v, want 6 pending", r.GoldenCounts)
				}
			},
		},
		{
			name: "required: a case exempt not_in_go in every part needs no result",
			mutate: func(in *Inputs) {
				in.Map.Golden["tts_language_hi"] = GoldenExemption{Part: PartBoth, Status: StatusNotInGo, Reason: "not in Go at all"}
				in.GoResults.Cases = removeResult(in.GoResults.Cases, "tts_language_hi")
			},
			check: func(t *testing.T, r *Result) {
				if r.GoldenCounts[GoldenExempt] != 1 || len(r.GoldenNotes) != 2 {
					t.Errorf("counts = %v notes = %q", r.GoldenCounts, r.GoldenNotes)
				}
			},
		},

		// golden: exemptions.
		{
			name: "exempt not_in_go encode but hex present",
			mutate: func(in *Inputs) {
				setResult(in, "tts_language_hi", func(gr *GoResult) { gr.Hex = ptr("2a04") })
			},
			want: []want{{ClassExemptPresent, "tts_language_hi", "encode is exempt as not_in_go"}},
		},
		{
			name: "exempt not_in_go decode but decoded present",
			mutate: func(in *Inputs) {
				in.Map.Golden["error_internal"] = GoldenExemption{Part: PartDecode, Status: StatusNotInGo, Reason: "decode is not in Go"}
			},
			want: []want{{ClassExemptPresent, "error_internal", "decode is exempt as not_in_go"}},
		},
		{
			name: "exempt not_in_go decode with no decode result",
			mutate: func(in *Inputs) {
				in.Map.Golden["error_internal"] = GoldenExemption{Part: PartDecode, Status: StatusNotInGo, Reason: "decode is not in Go"}
				setResult(in, "error_internal", func(gr *GoResult) { gr.Decoded = nil })
			},
			check: func(t *testing.T, r *Result) {
				if r.GoldenKindCounts[GoldenRoundTrip][GoldenExempt] != 2 {
					t.Errorf("counts = %v", r.GoldenKindCounts)
				}
			},
		},
		{
			name: "exempt differs: a difference is not an error, and is shown",
			mutate: func(in *Inputs) {
				in.Map.Golden["error_internal"] = GoldenExemption{Part: PartEncode, Status: StatusDiffers, Reason: "field order differs (D9)"}
				setResult(in, "error_internal", func(gr *GoResult) { gr.Hex = ptr("0a05") })
			},
			check: func(t *testing.T, r *Result) {
				if r.GoldenCounts[GoldenExempt] != 2 {
					t.Errorf("counts = %v", r.GoldenCounts)
				}
				if !strings.Contains(strings.Join(r.GoldenNotes, "\n"), "error_internal: encode differs (exempt: field order differs (D9)): hex byte 1") {
					t.Errorf("notes = %q", r.GoldenNotes)
				}
			},
		},
		{
			name: "exempt differs covers only its part",
			mutate: func(in *Inputs) {
				in.Map.Golden["error_internal"] = GoldenExemption{Part: PartEncode, Status: StatusDiffers, Reason: "field order differs (D9)"}
				setResult(in, "error_internal", func(gr *GoResult) { gr.Decoded = raw(`{"code": "x", "message": "boom"}`) })
			},
			want: []want{{ClassGoldenDiffers, "error_internal", "decode differs: strict: $.code"}},
		},
		{
			name: "exempt differs on a decode-only case covers lenient too",
			mutate: func(in *Inputs) {
				in.Map.Golden["decode_unknown_body"] = GoldenExemption{Part: PartDecode, Status: StatusDiffers, Reason: "Go returns the envelope"}
				setResult(in, "decode_unknown_body", func(gr *GoResult) { gr.DecodedLenient = raw(`{}`) })
			},
		},
		{
			name: "unknown exemption case name",
			mutate: func(in *Inputs) {
				in.Map.Golden["no_such_case"] = GoldenExemption{Part: PartEncode, Status: StatusNotInGo, Reason: "whatever it is"}
			},
			want: []want{{ClassGoldenStaleKey, "no_such_case", "not in frames.json"}},
		},
		{
			name: "exemption schema",
			mutate: func(in *Inputs) {
				in.Map.Golden["error_internal"] = GoldenExemption{Part: "bytes", Status: "pending", Reason: "\u200b \u200b short"}
				in.Map.Golden["truncated_session_start"] = GoldenExemption{Part: PartBoth, Status: StatusDiffers, Reason: "has no encode part"}
			},
			want: []want{
				{ClassGoldenSchema, "error_internal", "needs a reason"},
				{ClassGoldenSchema, "error_internal", `part "bytes"`},
				{ClassGoldenSchema, "error_internal", `status "pending"`},
				{ClassGoldenSchema, "truncated_session_start", "part both on a decode_only case"},
			},
		},
		{
			name: "without its exemption, tts_language_hi needs hex",
			mutate: func(in *Inputs) {
				delete(in.Map.Golden, "tts_language_hi")
			},
			want: []want{{ClassGoldenSchema, "tts_language_hi", "needs hex"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := loadClean(t)
			tc.mutate(in)
			r := analyze(in)
			if len(r.Problems) != len(tc.want) {
				t.Fatalf("problems:\n%s\nwant %d: %v", problemsText(r), len(tc.want), tc.want)
			}
			for i, w := range tc.want {
				p := r.Problems[i]
				if p.Class != w.class || p.ID != w.id || !strings.Contains(p.Msg, w.msg) {
					t.Errorf("problem %d = %s\nwant [%s] %s: ...%s...", i, p, w.class, w.id, w.msg)
				}
			}
			if tc.check != nil {
				tc.check(t, r)
			}
		})
	}
}

func TestCaseKeys(t *testing.T) {
	obj := raw(`{"session_id": ""}`)
	name := ptr("DecodeError")
	cases := []struct {
		name string
		c    GoldenCase
		want []string // substrings, one per expected message
	}{
		{"round trip ok", GoldenCase{Decoded: obj}, nil},
		{"round trip without decoded", GoldenCase{}, []string{"needs decoded"}},
		{"round trip decoded null", GoldenCase{Decoded: raw(`null`)}, []string{"needs decoded"}},
		{"bad hex", GoldenCase{Decoded: obj, Hex: "abc"}, []string{"hex is not valid hex"}},
		{"uppercase hex", GoldenCase{Decoded: obj, Hex: "0aBc"}, []string{"hex is not valid hex: uppercase digit 'B'"}},
		{"decode_only expect", GoldenCase{DecodeOnly: true, Expect: obj}, nil},
		{"decode_only expect_error", GoldenCase{DecodeOnly: true, ExpectError: name}, nil},
		{"decode_only with decoded", GoldenCase{DecodeOnly: true, Expect: obj, Decoded: obj}, []string{"decoded is only allowed on a round-trip case"}},
		{"decode_only with lenient", GoldenCase{DecodeOnly: true, ExpectError: name, ExpectLenient: obj}, nil},
		{"decode_only with lenient error", GoldenCase{DecodeOnly: true, Expect: obj, ExpectLenientError: name}, nil},
		{"decode_only neither", GoldenCase{DecodeOnly: true}, []string{"exactly one of expect and expect_error"}},
		{"decode_only both", GoldenCase{DecodeOnly: true, Expect: obj, ExpectError: name}, []string{"exactly one of expect and expect_error"}},
		{"decode_only both lenient", GoldenCase{DecodeOnly: true, Expect: obj, ExpectLenient: obj, ExpectLenientError: name}, []string{"at most one of expect_lenient"}},
		{"expect not object", GoldenCase{DecodeOnly: true, Expect: raw(`null`)}, []string{"expect must be a JSON object"}},
		{"expect_lenient null means skipped", GoldenCase{DecodeOnly: true, ExpectError: name, ExpectLenient: raw(`null`)}, nil},
		{"expect_lenient not object", GoldenCase{DecodeOnly: true, ExpectError: name, ExpectLenient: raw(`[1]`)}, []string{"expect_lenient must be a JSON object or null"}},
		{"expect_error blank", GoldenCase{DecodeOnly: true, ExpectError: ptr(" ")}, []string{"expect_error must name an error"}},
		{"round trip with expect", GoldenCase{Decoded: obj, Expect: obj}, []string{"expect is only allowed on a decode_only case"}},
		{"round trip with all four", GoldenCase{Decoded: obj, Expect: obj, ExpectError: name, ExpectLenient: obj, ExpectLenientError: name}, []string{
			"expect is only", "expect_error is only", "expect_lenient is only", "expect_lenient_error is only"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msgs := validateCaseKeys(tc.c)
			if len(msgs) != len(tc.want) {
				t.Fatalf("got %q, want %q", msgs, tc.want)
			}
			for i, w := range tc.want {
				if !strings.Contains(msgs[i], w) {
					t.Errorf("message %d = %q, want %q", i, msgs[i], w)
				}
			}
		})
	}
}

// frames.json and go-results.json accept exactly their keys; absent and
// null stay distinguishable where it matters.
func TestGoldenJSONKeys(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "frames.json")
	ok := `{"source":"s","cases":[{"name":"a","direction":"to_brain","frame":"F","hex":"0a","decoded":{"y":2},` +
		`"decode_only":true,"expect":{"x":1},"expect_error":"E","expect_lenient":{},"expect_lenient_error":"E"}]}`
	os.WriteFile(p, []byte(ok), 0o644)
	g, err := loadGolden(p)
	if err != nil {
		t.Fatal(err)
	}
	c := g.Cases[0]
	if !c.DecodeOnly || string(c.Decoded) != `{"y":2}` || string(c.Expect) != `{"x":1}` || *c.ExpectError != "E" || c.ExpectLenient == nil || *c.ExpectLenientError != "E" {
		t.Errorf("decoded %+v", c)
	}
	os.WriteFile(p, []byte(`{"source":"s","cases":[{"name":"a","decode_only":true,"expect_strict":{}}]}`), 0o644)
	if _, err := loadGolden(p); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("err = %v", err)
	}

	r := filepath.Join(dir, "go-results.json")
	os.WriteFile(r, []byte(`{"cases":[{"name":"a","hex":"0a","decoded":null,"error":"e","decoded_lenient":null,"error_lenient":"f"},{"name":"b"}]}`), 0o644)
	res, err := loadGoResults(r)
	if err != nil {
		t.Fatal(err)
	}
	a, b := res.Cases[0], res.Cases[1]
	if *a.Hex != "0a" || string(a.Decoded) != "null" || *a.Error != "e" || string(a.DecodedLenient) != "null" || *a.ErrorLenient != "f" {
		t.Errorf("a = %+v", a)
	}
	if b.Hex != nil || b.Decoded != nil || b.Error != nil || b.DecodedLenient != nil || b.ErrorLenient != nil {
		t.Errorf("absent keys are not nil: %+v", b)
	}
	if len(res.Schema) != 0 || len(a.Schema) != 0 || len(b.Schema) != 0 {
		t.Errorf("schema problems on a valid file: %q %q %q", res.Schema, a.Schema, b.Schema)
	}
	// An unknown or repeated key is a golden schema error, not a load
	// failure: the file loads, and the report says what is wrong.
	for _, tc := range []struct{ key, want string }{
		{`"encode":"same"`, `unknown key "encode"`},
		{`"decode":"same"`, `unknown key "decode"`},
		{`"detail":"x"`, `unknown key "detail"`},
		{`"hex":"0a","hex":"0b"`, `repeated key "hex"`},
	} {
		os.WriteFile(r, []byte(`{"cases":[{"name":"a",`+tc.key+`}]}`), 0o644)
		res, err := loadGoResults(r)
		if err != nil {
			t.Errorf("%s: err = %v", tc.key, err)
			continue
		}
		if got := res.Cases[0].Schema; len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: schema = %q, want [%q]", tc.key, got, tc.want)
		}
	}
	os.WriteFile(r, []byte(`{"cases":[],"verdict":1,"cases":[]}`), 0o644)
	res, err = loadGoResults(r)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{`unknown key "verdict"`, `repeated key "cases"`}; !slices.Equal(res.Schema, want) {
		t.Errorf("top-level schema = %q, want %q", res.Schema, want)
	}
	// A wrong type still makes the file unreadable.
	os.WriteFile(r, []byte(`{"cases":[{"name":1}]}`), 0o644)
	if _, err := loadGoResults(r); err == nil {
		t.Error("a wrong type loaded")
	}
}

func TestDiffJSON(t *testing.T) {
	cases := []struct{ got, want, diff string }{
		{`{"a":1,"b":[1,2]}`, `{"b":[1,2],"a":1.0}`, ""},
		{`{"a":1e2}`, `{"a":100}`, ""},
		{`{"a":12345678901234567890}`, `{"a":12345678901234567891}`, "$.a: got 12345678901234567890, want 12345678901234567891"},
		{`{"a":"1"}`, `{"a":1}`, `$.a: got "1", want 1`},
		{`{"a":null}`, `{"a":false}`, "$.a: got null, want false"},
		{`{"a":{}}`, `{"a":[]}`, "$.a: got {}, want []"},
		{`{"a b":1}`, `{"a b":2}`, `$["a b"]: got 1, want 2`},
		{`[1,2,3]`, `[1]`, "$[1]: got 2, not in Python; $[2]: got 3, not in Python"},
		{`{"x":"` + strings.Repeat("y", 100) + `"}`, `{}`, `$.x: got "` + strings.Repeat("y", 56) + `..., not in Python`},
		{`{"a":1,"b":1,"c":1,"d":1,"e":1,"f":1,"g":1,"h":1,"i":1,"j":1}`, `{}`, "and 2 more"},
	}
	for _, tc := range cases {
		g, err := parseJSON([]byte(tc.got))
		if err != nil {
			t.Fatal(err)
		}
		w, err := parseJSON([]byte(tc.want))
		if err != nil {
			t.Fatal(err)
		}
		d := diffJSON(g, w)
		if (tc.diff == "") != (d == "") || !strings.Contains(d, tc.diff) {
			t.Errorf("diff(%s, %s) = %q, want %q", tc.got, tc.want, d, tc.diff)
		}
	}
	for _, bad := range []string{`{"a":1,"a":2}`, `{"a":1} x`, `{`} {
		if _, err := parseJSON([]byte(bad)); err == nil {
			t.Errorf("parseJSON(%s) succeeded", bad)
		}
	}
}

// The clean report shows exempt parts in their own list.
func TestReportShowsExemptions(t *testing.T) {
	var md strings.Builder
	writeMarkdown(&md, analyze(loadClean(t)))
	for _, want := range []string{
		"| exempt | 1 | 0 | 1 |",
		"Exempt by surface.yaml golden: (1):",
		"- tts_language_hi: encode not_in_go: Go has no Language enum",
	} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, md.String())
		}
	}
}
