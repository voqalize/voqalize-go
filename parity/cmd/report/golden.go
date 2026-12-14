package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// Parts of a golden case a surface.yaml golden: exemption names.
const (
	PartEncode = "encode"
	PartDecode = "decode"
	PartBoth   = "both"
)

// goldenWant is what Python did with one golden case, parsed for comparison.
type goldenWant struct {
	decodeOnly bool
	hex        []byte
	decoded    any  // strict decode result (round trip: decoded; decode only: expect)
	decodeErr  bool // strict decode raised (expect_error)
	errName    string
	lenient    bool // the case has expect_lenient or expect_lenient_error
	lenientVal any  // expect_lenient; nil when null (skipped)
	lenientErr bool
	lenientEN  string
}

// goldenGot is what Go did, parsed.
type goldenGot struct {
	hex        []byte // nil when absent
	hasHex     bool
	decoded    any
	err        *string
	lenientVal any
	hasLenient bool // decoded_lenient key present (null included)
	lenientErr *string
}

func analyzeGolden(in *Inputs, r *Result, add addFunc) {
	if in.Golden.Source != in.Python.Source {
		add(2, ClassGoldenSource, "", "frames.json source %q does not match python.json source %q", in.Golden.Source, in.Python.Source)
	}
	if len(in.Golden.Cases) == 0 {
		add(2, ClassGoldenSchema, "", "frames.json: cases is empty or missing")
	}

	// frames.json.
	cases := map[string]GoldenCase{}
	wants := map[string]*goldenWant{} // cases whose expectations parsed
	for i, c := range in.Golden.Cases {
		if c.Name == "" {
			add(2, ClassGoldenSchema, "", "frames.json: case %d has an empty name", i)
			continue
		}
		if _, dup := cases[c.Name]; dup {
			add(2, ClassGoldenSchema, c.Name, "frames.json: duplicate case name")
			continue
		}
		if c.Direction != "to_brain" && c.Direction != "from_brain" {
			add(2, ClassGoldenSchema, c.Name, "frames.json: direction %q (want to_brain or from_brain)", c.Direction)
		}
		if c.Frame == "" && !c.DecodeOnly {
			add(2, ClassGoldenSchema, c.Name, "frames.json: empty frame")
		}
		if i > 0 && in.Golden.Cases[i-1].Name > c.Name {
			add(2, ClassGoldenSchema, c.Name, "frames.json: cases not sorted by name (after %s)", in.Golden.Cases[i-1].Name)
		}
		cases[c.Name] = c
		msgs := validateCaseKeys(c)
		w, err := parseWant(c)
		if err != nil {
			msgs = append(msgs, err.Error())
		}
		for _, m := range msgs {
			add(2, ClassGoldenSchema, c.Name, "frames.json: %s", m)
		}
		if len(msgs) == 0 {
			wants[c.Name] = w
		}
	}

	// surface.yaml golden: exemptions, by case and part.
	exempt := map[string]map[string]GoldenExemption{}
	for _, name := range sortedKeys(in.Map.Golden) {
		ex := in.Map.Golden[name]
		c, known := cases[name]
		if !known {
			add(2, ClassGoldenStaleKey, name, "surface.yaml golden: exemption names a case that is not in frames.json")
			continue
		}
		var msgs []string
		switch ex.Part {
		case PartEncode, PartBoth:
			if c.DecodeOnly {
				msgs = append(msgs, fmt.Sprintf("part %s on a decode_only case (it has no encode; use decode)", ex.Part))
			}
		case PartDecode:
		default:
			msgs = append(msgs, fmt.Sprintf("part %q (want encode, decode or both)", ex.Part))
		}
		if ex.Status != StatusNotInGo && ex.Status != StatusDiffers {
			msgs = append(msgs, fmt.Sprintf("status %q (want not_in_go or differs)", ex.Status))
		}
		if !reasonOK(ex.Reason) {
			msgs = append(msgs, fmt.Sprintf("needs a reason (%s)", reasonRule))
		}
		for _, m := range msgs {
			add(2, ClassGoldenSchema, name, "surface.yaml golden: %s", m)
		}
		if len(msgs) > 0 {
			continue
		}
		exempt[name] = map[string]GoldenExemption{}
		if ex.Part == PartEncode || ex.Part == PartBoth {
			exempt[name][PartEncode] = ex
		}
		if ex.Part == PartDecode || ex.Part == PartBoth {
			exempt[name][PartDecode] = ex
		}
	}
	notInGo := func(name, part string) bool { return exempt[name][part].Status == StatusNotInGo }

	// go-results.json.
	gots := map[string]*goldenGot{}
	seen := map[string]bool{}
	if in.GoResults == nil {
		if in.Map.GoldenRequired {
			add(2, ClassGoldenMissing, "", "surface.yaml golden_required is true but go-results.json is absent")
		}
	} else {
		r.GoResultsFound = true
		for _, m := range in.GoResults.Schema {
			add(2, ClassGoldenSchema, "", "go-results.json: %s", m)
		}
		for i, gr := range in.GoResults.Cases {
			if gr.Name == "" {
				add(2, ClassGoldenSchema, "", "go-results.json: case %d has an empty name", i)
				continue
			}
			if seen[gr.Name] {
				add(2, ClassGoldenSchema, gr.Name, "go-results.json: duplicate case name")
				continue
			}
			seen[gr.Name] = true
			if i > 0 && in.GoResults.Cases[i-1].Name > gr.Name {
				add(2, ClassGoldenSchema, gr.Name, "go-results.json: cases not sorted by name (after %s)", in.GoResults.Cases[i-1].Name)
			}
			c, known := cases[gr.Name]
			if !known {
				add(2, ClassGoldenStale, gr.Name, "go-results.json case is not in frames.json")
				continue
			}
			got, schema, present := parseGot(gr, c, notInGo(gr.Name, PartEncode), notInGo(gr.Name, PartDecode))
			schema = append(slices.Clone(gr.Schema), schema...)
			for _, m := range schema {
				add(2, ClassGoldenSchema, gr.Name, "go-results.json: %s", m)
			}
			for _, m := range present {
				add(2, ClassExemptPresent, gr.Name, "%s", m)
			}
			if len(schema) == 0 && len(present) == 0 {
				gots[gr.Name] = got
			}
		}
	}

	// Compare, part by part.
	for _, name := range sortedKeys(cases) {
		c := cases[name]
		parts := []string{PartEncode, PartDecode}
		if c.DecodeOnly {
			parts = []string{PartDecode}
		}
		w, got := wants[name], gots[name]
		verdicts := map[string]bool{}
		needsResult := false
		for _, part := range parts {
			ex, isExempt := exempt[name][part]
			if isExempt && ex.Status == StatusNotInGo {
				verdicts[GoldenExempt] = true
				r.GoldenNotes = append(r.GoldenNotes, fmt.Sprintf("%s: %s not_in_go: %s", name, part, ex.Reason))
				continue
			}
			needsResult = true
			if got == nil || w == nil {
				verdicts[GoldenPending] = true
				continue
			}
			var detail string
			if part == PartEncode {
				detail = compareEncode(got, w)
			} else {
				detail = compareDecode(got, w)
			}
			switch {
			case detail == "":
				verdicts[GoldenSame] = true
			case isExempt: // status differs
				verdicts[GoldenExempt] = true
				r.GoldenNotes = append(r.GoldenNotes, fmt.Sprintf("%s: %s differs (exempt: %s): %s", name, part, ex.Reason, detail))
			default:
				verdicts[GoldenDiffers] = true
				add(2, ClassGoldenDiffers, name, "%s differs: %s", part, detail)
			}
		}
		if r.GoResultsFound && in.Map.GoldenRequired && needsResult && !seen[name] {
			add(2, ClassGoldenMissing, name, "go-results.json has no result for this case (golden_required is true)")
		}
		res := GoldenSame
		for _, v := range []string{GoldenDiffers, GoldenPending, GoldenExempt} {
			if verdicts[v] {
				res = v
				break
			}
		}

		kind := GoldenRoundTrip
		if c.DecodeOnly {
			kind = GoldenDecodeOnly
		}
		frame := c.Frame
		if frame == "" {
			frame = "(none)"
		}
		r.GoldenTotal++
		r.GoldenCounts[res]++
		r.GoldenKindCounts[kind][res]++
		byFrame := r.GoldenByFrame[kind]
		if byFrame[frame] == nil {
			byFrame[frame] = map[string]int{}
		}
		byFrame[frame][res]++
	}
}

// decodeHex decodes lowercase hex, the only form the bench writes: an
// uppercase digit is an error, so two spellings of the same bytes cannot both
// be committed.
func decodeHex(s string) ([]byte, error) {
	if i := strings.IndexAny(s, "ABCDEF"); i >= 0 {
		return nil, fmt.Errorf("uppercase digit %q at offset %d (hex must be lowercase)", s[i], i)
	}
	return hex.DecodeString(s)
}

// validateCaseKeys checks the decoded and decode-only keys of a golden case.
func validateCaseKeys(c GoldenCase) []string {
	var msgs []string
	has := map[string]bool{
		"expect":               c.Expect != nil,
		"expect_error":         c.ExpectError != nil,
		"expect_lenient":       c.ExpectLenient != nil,
		"expect_lenient_error": c.ExpectLenientError != nil,
	}
	if _, err := decodeHex(c.Hex); err != nil {
		msgs = append(msgs, fmt.Sprintf("hex is not valid hex: %v", err))
	}
	if !c.DecodeOnly {
		for _, k := range sortedKeys(has) {
			if has[k] {
				msgs = append(msgs, fmt.Sprintf("%s is only allowed on a decode_only case", k))
			}
		}
		if c.Decoded == nil || !isObject(c.Decoded) {
			msgs = append(msgs, "a round-trip case needs decoded, a JSON object (what strict deserialize returns for hex)")
		}
		return msgs
	}
	if c.Decoded != nil {
		msgs = append(msgs, "decoded is only allowed on a round-trip case (a decode_only case uses expect)")
	}
	if has["expect"] == has["expect_error"] {
		msgs = append(msgs, "a decode_only case needs exactly one of expect and expect_error")
	}
	if has["expect_lenient"] && has["expect_lenient_error"] {
		msgs = append(msgs, "a decode_only case may have at most one of expect_lenient and expect_lenient_error")
	}
	if c.Expect != nil && !isObject(c.Expect) {
		msgs = append(msgs, "expect must be a JSON object")
	}
	// expect_lenient null means the lenient decode skipped the envelope.
	if l := c.ExpectLenient; l != nil && !isNull(l) && !isObject(l) {
		msgs = append(msgs, "expect_lenient must be a JSON object or null")
	}
	for _, f := range []struct {
		key string
		v   *string
	}{{"expect_error", c.ExpectError}, {"expect_lenient_error", c.ExpectLenientError}} {
		if f.v != nil && strings.TrimSpace(*f.v) == "" {
			msgs = append(msgs, fmt.Sprintf("%s must name an error", f.key))
		}
	}
	return msgs
}

// parseWant parses a valid case's expectations; an error is a JSON value
// that does not parse strictly (a duplicate key).
func parseWant(c GoldenCase) (*goldenWant, error) {
	w := &goldenWant{decodeOnly: c.DecodeOnly}
	w.hex, _ = decodeHex(c.Hex)
	var err error
	strict := c.Decoded
	if c.DecodeOnly {
		strict = c.Expect
	}
	if strict != nil {
		if w.decoded, err = parseJSON(strict); err != nil {
			return nil, fmt.Errorf("decoded/expect: %v", err)
		}
	}
	if c.ExpectError != nil {
		w.decodeErr, w.errName = true, *c.ExpectError
	}
	if c.ExpectLenient != nil {
		w.lenient = true
		if w.lenientVal, err = parseJSON(c.ExpectLenient); err != nil {
			return nil, fmt.Errorf("expect_lenient: %v", err)
		}
	}
	if c.ExpectLenientError != nil {
		w.lenient, w.lenientErr, w.lenientEN = true, true, *c.ExpectLenientError
	}
	return w, nil
}

// parseGot checks one go-results.json case against its frames.json case and
// parses it. schema lists format errors; present lists results given for a
// part exempted as not_in_go.
func parseGot(gr GoResult, c GoldenCase, encNotInGo, decNotInGo bool) (got *goldenGot, schema, present []string) {
	got = &goldenGot{}
	hasLenientCase := c.ExpectLenient != nil || c.ExpectLenientError != nil
	hasDecoded := gr.Decoded != nil && !isNull(gr.Decoded)
	hasErr := gr.Error != nil
	anyLenient := gr.DecodedLenient != nil || gr.ErrorLenient != nil

	// Encode part.
	switch {
	case c.DecodeOnly:
		if gr.Hex != nil {
			schema = append(schema, "hex on a decode_only case (omit it)")
		}
	case encNotInGo:
		if gr.Hex != nil {
			present = append(present, "encode is exempt as not_in_go in surface.yaml golden:, but the result has hex")
		}
	case gr.Hex == nil:
		schema = append(schema, "a round-trip case needs hex (Go's encoding of fields)")
	default:
		b, err := decodeHex(*gr.Hex)
		if err != nil {
			schema = append(schema, fmt.Sprintf("hex is not valid hex: %v", err))
		}
		got.hex, got.hasHex = b, true
	}

	// Decode part (strict and lenient).
	if decNotInGo {
		if hasDecoded || hasErr || anyLenient {
			present = append(present, "decode is exempt as not_in_go in surface.yaml golden:, but the result has decoded/error")
		}
		return got, schema, present
	}
	if hasDecoded == hasErr {
		schema = append(schema, "needs exactly one of decoded (an object) and error")
	}
	if hasDecoded {
		if !isObject(gr.Decoded) {
			schema = append(schema, "decoded must be a JSON object or null")
		} else if v, err := parseJSON(gr.Decoded); err != nil {
			schema = append(schema, fmt.Sprintf("decoded: %v", err))
		} else {
			got.decoded = v
		}
	}
	if hasErr {
		if strings.TrimSpace(*gr.Error) == "" {
			schema = append(schema, "error must not be blank")
		}
		got.err = gr.Error
	}
	switch {
	case !hasLenientCase:
		if anyLenient {
			schema = append(schema, "decoded_lenient/error_lenient only on a decode_only case whose frames.json has expect_lenient or expect_lenient_error")
		}
	case (gr.DecodedLenient != nil) == (gr.ErrorLenient != nil):
		schema = append(schema, "needs exactly one of decoded_lenient (an object, or null when skipped) and error_lenient, as frames.json has expect_lenient*")
	case gr.DecodedLenient != nil:
		got.hasLenient = true
		if !isNull(gr.DecodedLenient) && !isObject(gr.DecodedLenient) {
			schema = append(schema, "decoded_lenient must be a JSON object or null")
		} else if v, err := parseJSON(gr.DecodedLenient); err != nil {
			schema = append(schema, fmt.Sprintf("decoded_lenient: %v", err))
		} else {
			got.lenientVal = v
		}
	default:
		if strings.TrimSpace(*gr.ErrorLenient) == "" {
			schema = append(schema, "error_lenient must not be blank")
		}
		got.lenientErr = gr.ErrorLenient
	}
	return got, schema, present
}

// compareEncode returns "" when Go's bytes equal Python's, else where they
// first differ.
func compareEncode(got *goldenGot, w *goldenWant) string {
	g, p := got.hex, w.hex
	if bytes.Equal(g, p) {
		return ""
	}
	n := min(len(g), len(p))
	i := 0
	for i < n && g[i] == p[i] {
		i++
	}
	lens := fmt.Sprintf("(Go %d bytes, Python %d)", len(g), len(p))
	switch {
	case i == len(g):
		return fmt.Sprintf("hex: Go ends at byte %d, Python has 0x%02x %s", i, p[i], lens)
	case i == len(p):
		return fmt.Sprintf("hex: Python ends at byte %d, Go has 0x%02x %s", i, g[i], lens)
	}
	return fmt.Sprintf("hex byte %d: got 0x%02x, want 0x%02x %s", i, g[i], p[i], lens)
}

// compareDecode returns "" when Go's strict (and, when the case has one,
// lenient) decode matches Python's, else what differs. Error class names
// are not compared: only whether decoding failed.
func compareDecode(got *goldenGot, w *goldenWant) string {
	var out []string
	if d := compareOne("strict", got.err, got.decoded, w.decodeErr, w.errName, w.decoded); d != "" {
		out = append(out, d)
	}
	if w.lenient {
		if d := compareOne("lenient", got.lenientErr, got.lenientVal, w.lenientErr, w.lenientEN, w.lenientVal); d != "" {
			out = append(out, d)
		}
	}
	return strings.Join(out, "; ")
}

func compareOne(mode string, gotErr *string, gotVal any, wantErr bool, wantErrName string, wantVal any) string {
	switch {
	case gotErr != nil && wantErr:
		return ""
	case gotErr != nil:
		return fmt.Sprintf("%s: Go failed (%s), Python decoded %s", mode, *gotErr, jsonText(wantVal))
	case wantErr:
		return fmt.Sprintf("%s: Go decoded %s, Python raised %s", mode, jsonText(gotVal), wantErrName)
	}
	if d := diffJSON(gotVal, wantVal); d != "" {
		return mode + ": " + d
	}
	return ""
}
