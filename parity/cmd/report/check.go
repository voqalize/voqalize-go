package main

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Statuses a surface.yaml entry may have.
const (
	StatusSame    = "same"
	StatusDiffers = "differs"
	StatusPending = "pending"
	StatusNotInGo = "not_in_go"
)

// Derived Python statuses (never written in surface.yaml).
const (
	StatusInheritedNotInGo = "not_in_go (inherited)"
	StatusUnlisted         = "unlisted"
	StatusInvalid          = "invalid entry"
)

// Golden case results.
const (
	GoldenSame    = "same"
	GoldenDiffers = "differs"
	GoldenPending = "pending"
)

// Golden case kinds: the report counts them separately.
const (
	GoldenRoundTrip  = "round trip"
	GoldenDecodeOnly = "decode only"
)

// Error classes. Every Problem has one.
const (
	ClassInput           = "input"
	ClassSchema          = "schema"
	ClassUnlisted        = "unlisted"
	ClassMissingInGo     = "missing in Go"
	ClassUnlistedGo      = "unlisted Go item"
	ClassStaleKey        = "stale yaml key"
	ClassStaleGoOnly     = "stale go_only key"
	ClassConflict        = "conflict"
	ClassGoldenDiffers   = "golden differs"
	ClassGoldenStale     = "stale go result"
	ClassGoldenMissing   = "missing go result"
	ClassPendingExists   = "pending but in Go"
	ClassGoldenSchema    = "golden schema"
	ClassGoldenSource    = "golden source"
	ClassVersionMismatch = "version mismatch"
)

var validKinds = map[string]bool{
	"module": true, "class": true, "interface": true, "struct": true,
	"function": true, "method": true, "field": true, "attribute": true,
	"constant": true, "enum": true, "enum_value": true, "exception": true,
	"type": true, "cli_command": true, "cli_flag": true,
}

// Problem is one error found by the report. Any Problem fails the run.
type Problem struct {
	Layer int
	Class string
	ID    string
	Msg   string
}

func (p Problem) String() string {
	if p.ID == "" {
		return fmt.Sprintf("[layer %d] %s: %s", p.Layer, p.Class, p.Msg)
	}
	return fmt.Sprintf("[layer %d] %s: %s: %s", p.Layer, p.Class, p.ID, p.Msg)
}

// Result is everything the report prints.
type Result struct {
	PythonSource string
	GoSource     string
	MapPython    string

	// Layer 1.
	PythonStatus  map[string]string // python id -> effective status
	StatusCounts  map[string]int    // effective status -> count
	PhaseCounts   map[int]int       // pending phase -> count
	PythonTotal   int
	SameCount     int
	SameBase      int // python items whose effective status is not not_in_go
	GoTotal       int
	GoTargeted    int
	GoOnlyListed  int
	GoOnlyInherit int
	GoUnlisted    int

	// Layer 2.
	GoldenTotal      int
	GoldenCounts     map[string]int                       // same/differs/pending -> count
	GoldenKindCounts map[string]map[string]int            // round trip/decode only -> result -> count
	GoldenByFrame    map[string]map[string]map[string]int // kind -> frame -> result -> count
	GoResultsFound   bool
	GoldenDiffers    []GoResult

	Problems []Problem
}

// SamePercent is same / python items not marked not_in_go (listed or inherited).
func (r *Result) SamePercent() float64 {
	if r.SameBase == 0 {
		return 0
	}
	return 100 * float64(r.SameCount) / float64(r.SameBase)
}

// OK reports whether the run found no errors.
func (r *Result) OK() bool { return len(r.Problems) == 0 }

func analyze(in *Inputs) *Result {
	r := &Result{
		PythonSource:     in.Python.Source,
		GoSource:         in.Go.Source,
		MapPython:        in.Map.Python,
		PythonStatus:     map[string]string{},
		StatusCounts:     map[string]int{},
		PhaseCounts:      map[int]int{},
		GoldenCounts:     map[string]int{},
		GoldenKindCounts: map[string]map[string]int{GoldenRoundTrip: {}, GoldenDecodeOnly: {}},
		GoldenByFrame:    map[string]map[string]map[string]int{GoldenRoundTrip: {}, GoldenDecodeOnly: {}},
	}
	add := func(layer int, class, id, format string, args ...any) {
		r.Problems = append(r.Problems, Problem{layer, class, id, fmt.Sprintf(format, args...)})
	}

	py := indexSurface(in.Python, "python", 1, add)
	goItems := indexSurface(in.Go, "go", 1, add)

	if in.Map.Python == "" {
		add(1, ClassSchema, "", "surface.yaml: missing top-level \"python\" (the matching Python release)")
	} else if in.Map.Python != in.Python.Source {
		add(1, ClassVersionMismatch, "", "surface.yaml python %q does not match python.json source %q", in.Map.Python, in.Python.Source)
	}

	// Schema of each entry.
	valid := map[string]bool{} // yaml keys whose entry passed schema checks
	for _, id := range sortedKeys(in.Map.Items) {
		e := in.Map.Items[id]
		if msgs := validateEntry(e); len(msgs) > 0 {
			for _, m := range msgs {
				add(1, ClassSchema, id, "%s", m)
			}
			continue
		}
		valid[id] = true
	}
	for _, id := range sortedKeys(in.Map.GoOnly) {
		if strings.TrimSpace(in.Map.GoOnly[id].Reason) == "" {
			add(1, ClassSchema, id, "go_only entry needs a reason")
		}
	}

	// Stale yaml keys.
	for _, id := range sortedKeys(in.Map.Items) {
		if _, ok := py[id]; !ok {
			add(1, ClassStaleKey, id, "not in python.json")
		}
	}

	// Python side: effective status of every item.
	for _, it := range in.Python.Items {
		if _, dup := r.PythonStatus[it.ID]; dup {
			continue // reported by indexSurface
		}
		anc := notInGoAncestor(it.ID, py, in.Map.Items)
		e, listed := in.Map.Items[it.ID]
		var st string
		switch {
		case listed && !valid[it.ID]:
			st = StatusInvalid // schema error already reported
		case listed:
			st = e.Status
			if anc != "" && st != StatusNotInGo {
				add(1, ClassConflict, it.ID, "status %s, but ancestor %s is not_in_go", st, anc)
			}
		case anc != "":
			st = StatusInheritedNotInGo
		default:
			st = StatusUnlisted
			add(1, ClassUnlisted, it.ID, "python item has no surface.yaml entry")
		}
		r.PythonStatus[it.ID] = st
		r.StatusCounts[st]++
		r.PythonTotal++
		if st == StatusPending {
			r.PhaseCounts[*e.Phase]++
		}
		if st == StatusSame {
			r.SameCount++
		}
		if st != StatusNotInGo && st != StatusInheritedNotInGo {
			r.SameBase++
		}
	}

	// Go targets.
	targets := map[string][]string{} // go id -> python ids
	sameOf := map[string][]string{}  // go id -> python ids marked same
	for _, id := range sortedKeys(in.Map.Items) {
		e := in.Map.Items[id]
		if !valid[id] || e.Go == "" {
			continue
		}
		targets[e.Go] = append(targets[e.Go], id)
		_, inGo := goItems[e.Go]
		switch e.Status {
		case StatusSame, StatusDiffers:
			if !inGo {
				add(1, ClassMissingInGo, id, "go target %s (status %s) is not in go.json", e.Go, e.Status)
			} else if anc := goOnlyAncestor(e.Go, goItems, in.Map.GoOnly); anc != "" {
				add(1, ClassConflict, id, "go target %s (status %s) is under go_only %s", e.Go, e.Status, anc)
			}
			if e.Status == StatusSame {
				sameOf[e.Go] = append(sameOf[e.Go], id)
			}
		case StatusPending:
			if inGo {
				add(1, ClassPendingExists, id, "go target %s exists in Go: mark same or differs", e.Go)
			}
		}
	}
	for _, g := range sortedKeys(sameOf) {
		if ids := sameOf[g]; len(ids) > 1 {
			add(1, ClassConflict, g, "go target of several same entries (%s); at most one may be same, mark the others differs with a reason", strings.Join(ids, ", "))
		}
	}

	// go_only keys.
	for _, id := range sortedKeys(in.Map.GoOnly) {
		if it, ok := goItems[id]; !ok {
			add(1, ClassStaleGoOnly, id, "not in go.json")
		} else if it.Kind == "module" {
			add(1, ClassSchema, id, "go_only may not list a package (kind module); list its items instead")
		}
		if py := targets[id]; len(py) > 0 {
			add(1, ClassConflict, id, "listed under go_only but is the go target of %s", strings.Join(py, ", "))
		}
	}

	// Go side: every item is a target or go_only (directly or via its parent chain).
	seenGo := map[string]bool{}
	for _, it := range in.Go.Items {
		if seenGo[it.ID] {
			continue
		}
		seenGo[it.ID] = true
		r.GoTotal++
		switch {
		case len(targets[it.ID]) > 0:
			r.GoTargeted++
		case hasKey(in.Map.GoOnly, it.ID):
			r.GoOnlyListed++
		case goOnlyAncestor(it.ID, goItems, in.Map.GoOnly) != "":
			r.GoOnlyInherit++
		default:
			r.GoUnlisted++
			add(1, ClassUnlistedGo, it.ID, "go item is not the go target of any entry and not under go_only")
		}
	}

	analyzeGolden(in, r, add)

	sort.SliceStable(r.Problems, func(i, j int) bool {
		a, b := r.Problems[i], r.Problems[j]
		if a.Layer != b.Layer {
			return a.Layer < b.Layer
		}
		if a.Class != b.Class {
			return a.Class < b.Class
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Msg < b.Msg
	})
	return r
}

type addFunc func(layer int, class, id, format string, args ...any)

// indexSurface checks a surface file's own integrity and indexes it by id.
func indexSurface(s *Surface, lang string, layer int, add addFunc) map[string]SurfaceItem {
	file := lang + ".json"
	if s.Language != lang {
		add(layer, ClassInput, "", "%s: language is %q, want %q", file, s.Language, lang)
	}
	if len(s.Items) == 0 {
		add(layer, ClassInput, "", "%s: items is empty or missing", file)
	}
	idx := map[string]SurfaceItem{}
	for i, it := range s.Items {
		if it.ID == "" {
			add(layer, ClassInput, "", "%s: item %d has an empty id", file, i)
			continue
		}
		if _, dup := idx[it.ID]; dup {
			add(layer, ClassInput, it.ID, "%s: duplicate id", file)
			continue
		}
		if !validKinds[it.Kind] {
			add(layer, ClassInput, it.ID, "%s: unknown kind %q", file, it.Kind)
		}
		if i > 0 && s.Items[i-1].ID > it.ID {
			add(layer, ClassInput, it.ID, "%s: items not sorted by id (after %s)", file, s.Items[i-1].ID)
		}
		idx[it.ID] = it
	}
	for _, it := range s.Items {
		if it.Parent != nil {
			if _, ok := idx[*it.Parent]; !ok {
				add(layer, ClassInput, it.ID, "%s: parent %s is not an item", file, *it.Parent)
			}
		}
	}
	return idx
}

// validateEntry returns the schema problems of one surface.yaml entry.
func validateEntry(e Entry) []string {
	var msgs []string
	switch e.Status {
	case StatusSame, StatusDiffers, StatusPending, StatusNotInGo:
	case "":
		return []string{"missing status (want same, differs, pending or not_in_go)"}
	default:
		return []string{fmt.Sprintf("unknown status %q (want same, differs, pending or not_in_go)", e.Status)}
	}
	if e.Status == StatusPending {
		if e.Phase == nil {
			msgs = append(msgs, "status pending needs phase (1-4)")
		} else if *e.Phase < 1 || *e.Phase > 4 {
			msgs = append(msgs, fmt.Sprintf("phase %d out of range (1-4)", *e.Phase))
		}
	} else if e.Phase != nil {
		msgs = append(msgs, fmt.Sprintf("phase is only allowed with status pending (status is %s)", e.Status))
	}
	if (e.Status == StatusDiffers || e.Status == StatusNotInGo) && strings.TrimSpace(e.Reason) == "" {
		msgs = append(msgs, fmt.Sprintf("status %s needs reason", e.Status))
	}
	if (e.Status == StatusSame || e.Status == StatusDiffers) && e.Go == "" {
		msgs = append(msgs, fmt.Sprintf("status %s needs go", e.Status))
	}
	if e.Status == StatusNotInGo && e.Go != "" {
		msgs = append(msgs, "status not_in_go must not have go")
	}
	return msgs
}

// notInGoAncestor walks id's parent chain in python.json and returns the
// nearest ancestor whose surface.yaml entry is not_in_go, or "".
func notInGoAncestor(id string, py map[string]SurfaceItem, items map[string]Entry) string {
	seen := map[string]bool{id: true}
	for cur := py[id].Parent; cur != nil; {
		p := *cur
		if seen[p] {
			return "" // cycle; reported elsewhere as bad input if parent is missing
		}
		seen[p] = true
		if e, ok := items[p]; ok && e.Status == StatusNotInGo {
			return p
		}
		next, ok := py[p]
		if !ok {
			return ""
		}
		cur = next.Parent
	}
	return ""
}

// goOnlyAncestor walks a Go item's parent chain and returns the nearest
// ancestor listed under go_only, or "".
func goOnlyAncestor(id string, goItems map[string]SurfaceItem, goOnly map[string]GoOnly) string {
	seen := map[string]bool{id: true}
	for cur := goItems[id].Parent; cur != nil; {
		p := *cur
		if seen[p] {
			return ""
		}
		seen[p] = true
		if _, ok := goOnly[p]; ok {
			return p
		}
		next, ok := goItems[p]
		if !ok {
			return ""
		}
		cur = next.Parent
	}
	return ""
}

func analyzeGolden(in *Inputs, r *Result, add addFunc) {
	if in.Golden.Source != in.Python.Source {
		add(2, ClassGoldenSource, "", "frames.json source %q does not match python.json source %q", in.Golden.Source, in.Python.Source)
	}
	if len(in.Golden.Cases) == 0 {
		add(2, ClassGoldenSchema, "", "frames.json: cases is empty or missing")
	}
	cases := map[string]GoldenCase{}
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
		for _, m := range validateDecodeOnly(c) {
			add(2, ClassGoldenSchema, c.Name, "frames.json: %s", m)
		}
		if i > 0 && in.Golden.Cases[i-1].Name > c.Name {
			add(2, ClassGoldenSchema, c.Name, "frames.json: cases not sorted by name (after %s)", in.Golden.Cases[i-1].Name)
		}
		cases[c.Name] = c
	}

	results := map[string]GoResult{}
	invalid := map[string]bool{} // results with a schema error (already reported)
	if in.GoResults != nil {
		r.GoResultsFound = true
		for i, gr := range in.GoResults.Cases {
			if gr.Name == "" {
				add(2, ClassGoldenSchema, "", "go-results.json: case %d has an empty name", i)
				continue
			}
			if _, dup := results[gr.Name]; dup || invalid[gr.Name] {
				add(2, ClassGoldenSchema, gr.Name, "go-results.json: duplicate case name")
				continue
			}
			if i > 0 && in.GoResults.Cases[i-1].Name > gr.Name {
				add(2, ClassGoldenSchema, gr.Name, "go-results.json: cases not sorted by name (after %s)", in.GoResults.Cases[i-1].Name)
			}
			c, known := cases[gr.Name]
			if !known {
				add(2, ClassGoldenStale, gr.Name, "go-results.json case is not in frames.json")
				continue
			}
			bad := false
			checks := [][2]string{{"decode", gr.Decode}}
			if c.DecodeOnly {
				if gr.Encode != "" {
					add(2, ClassGoldenSchema, gr.Name, "go-results.json: encode %q on a decode_only case (omit it)", gr.Encode)
					bad = true
				}
			} else {
				checks = append([][2]string{{"encode", gr.Encode}}, checks...)
			}
			for _, f := range checks {
				if f[1] != GoldenSame && f[1] != GoldenDiffers {
					add(2, ClassGoldenSchema, gr.Name, "go-results.json: %s is %q (want same or differs)", f[0], f[1])
					bad = true
				}
			}
			if bad {
				invalid[gr.Name] = true
				continue
			}
			results[gr.Name] = gr
		}
	}

	for _, name := range sortedKeys(cases) {
		c := cases[name]
		res := GoldenPending
		if gr, ok := results[name]; ok {
			switch {
			case gr.Decode == GoldenSame && (c.DecodeOnly || gr.Encode == GoldenSame):
				res = GoldenSame
			default:
				res = GoldenDiffers
				r.GoldenDiffers = append(r.GoldenDiffers, gr)
				if c.DecodeOnly {
					add(2, ClassGoldenDiffers, name, "decode %s%s", gr.Decode, detailSuffix(gr.Detail))
				} else {
					add(2, ClassGoldenDiffers, name, "encode %s, decode %s%s", gr.Encode, gr.Decode, detailSuffix(gr.Detail))
				}
			}
		} else if r.GoResultsFound && !invalid[name] {
			add(2, ClassGoldenMissing, name, "go-results.json has no result for this case")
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

// validateDecodeOnly checks the decode-only keys of a golden case.
func validateDecodeOnly(c GoldenCase) []string {
	var msgs []string
	has := map[string]bool{
		"expect":               c.Expect != nil,
		"expect_error":         c.ExpectError != nil,
		"expect_lenient":       c.ExpectLenient != nil,
		"expect_lenient_error": c.ExpectLenientError != nil,
	}
	if !c.DecodeOnly {
		for _, k := range sortedKeys(has) {
			if has[k] {
				msgs = append(msgs, fmt.Sprintf("%s is only allowed on a decode_only case", k))
			}
		}
		return msgs
	}
	if has["expect"] == has["expect_error"] {
		msgs = append(msgs, "a decode_only case needs exactly one of expect and expect_error")
	}
	if has["expect_lenient"] && has["expect_lenient_error"] {
		msgs = append(msgs, "a decode_only case may have at most one of expect_lenient and expect_lenient_error")
	}
	if c.Expect != nil && (len(c.Expect) == 0 || c.Expect[0] != '{') {
		msgs = append(msgs, "expect must be a JSON object")
	}
	// expect_lenient null means the lenient decode skipped the envelope.
	if l := c.ExpectLenient; l != nil && string(l) != "null" && (len(l) == 0 || l[0] != '{') {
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

func detailSuffix(d string) string {
	if d == "" {
		return ""
	}
	return ": " + d
}

func hasKey[V any](m map[string]V, k string) bool {
	_, ok := m[k]
	return ok
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
