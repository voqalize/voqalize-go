package main

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/voqalize/voqalize-go/parity/internal/calltrace"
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

// Golden case results (per case and per part).
const (
	GoldenSame    = "same"
	GoldenDiffers = "differs"
	GoldenExempt  = "exempt" // excused by a surface.yaml golden: exemption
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
	ClassKindMismatch    = "kind mismatch"
	ClassExemptPresent   = "exempt but present"
	ClassGoldenStaleKey  = "stale golden key"
	ClassCLIFlag         = "cli flag differs"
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
		return fmt.Sprintf("[layer %s] %s: %s", layerName(p.Layer), p.Class, p.Msg)
	}
	return fmt.Sprintf("[layer %s] %s: %s: %s", layerName(p.Layer), p.Class, p.ID, p.Msg)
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
	GoldenNotes      []string // exempted parts, for the report

	// Layer 3: CasesRead when the case files were read (-cases not "");
	// CasesPythonRun / CasesGoRun when that runner's results exist.
	CasesRead      bool
	CasesPythonRun bool
	CasesGoRun     bool
	CaseRows       []CaseRow
	CaseCounts     map[string]int // Go result -> cases
	CaseNotes      []string       // go_differs cases that differ, with the reason and the detail

	// Layer 3s (Stage cases): as layer 3.
	StageRead      bool
	StagePythonRun bool
	StageGoRun     bool
	StageRows      []StageRow
	StageCounts    map[string]int
	StageNotes     []string

	// Layer 4: nil when parity/calls/results.json is absent.
	Calls *calltrace.Results

	// Layer 5 (adapter contract).
	ContractRead      bool
	ContractPythonRun bool
	ContractGoRun     bool
	ContractRows      []ContractRow
	ContractCounts    map[string]int
	ContractNotes     []string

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
		if !reasonOK(in.Map.GoOnly[id].Reason) {
			add(1, ClassSchema, id, "go_only entry needs a reason (%s)", reasonRule)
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
			} else if anc := goOnlyAncestor(e.Go, goItems, in.Map.GoOnly); anc != "" && goItems[anc].Kind != "interface" {
				// A go_only interface stands for the type only: a method
				// of it may map a Python item (parity/CONTRACT.md,
				// "go_only interfaces"); its other members inherit.
				add(1, ClassConflict, id, "go target %s (status %s) is under go_only %s", e.Go, e.Status, anc)
			}
			if pit, ok := py[id]; ok && inGo {
				g := goItems[e.Go]
				switch compat := kindCompatible(pit.Kind, g, goItems); {
				case !compat && e.KindOK == "":
					add(1, ClassKindMismatch, id, "python kind %s cannot map to go kind %s (%s); fix the go target, or add kind_ok: \"<why>\"", pit.Kind, g.Kind, e.Go)
				case compat && e.KindOK != "":
					add(1, ClassKindMismatch, id, "kind_ok is set but python kind %s maps to go kind %s (%s) anyway; remove kind_ok", pit.Kind, g.Kind, e.Go)
				}
			}
			if e.Status == StatusSame {
				sameOf[e.Go] = append(sameOf[e.Go], id)
				// A same CLI flag must agree on type, default and names
				// after normalisation (parity/CONTRACT.md, "CLI").
				if pit, ok := py[id]; ok && inGo && pit.Kind == "cli_flag" && goItems[e.Go].Kind == "cli_flag" {
					if why := compareCLIFlag(pit.Signature, goItems[e.Go].Signature); why != "" {
						add(1, ClassCLIFlag, id, "status same but %s (go %s); fix the Go flag or mark differs with a reason", why, e.Go)
					}
				}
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
	analyzeCases(in, r, add)
	analyzeStage(in, r, add)
	analyzeCalls(in, r, add)
	analyzeContract(in, r, add)

	sort.SliceStable(r.Problems, func(i, j int) bool {
		a, b := r.Problems[i], r.Problems[j]
		if a.Layer != b.Layer {
			return layerRank(a.Layer) < layerRank(b.Layer)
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
		msgs = append(msgs, fmt.Sprintf("status %s needs reason (%s)", e.Status, reasonRule))
	} else if e.Reason != "" && !reasonOK(e.Reason) {
		msgs = append(msgs, fmt.Sprintf("reason %q is too short (%s)", e.Reason, reasonRule))
	}
	if e.KindOK != "" {
		if e.Status == StatusNotInGo {
			msgs = append(msgs, "kind_ok is not allowed with status not_in_go")
		} else if !reasonOK(e.KindOK) {
			msgs = append(msgs, fmt.Sprintf("kind_ok %q is too short (%s)", e.KindOK, reasonRule))
		}
	}
	if (e.Status == StatusSame || e.Status == StatusDiffers) && e.Go == "" {
		msgs = append(msgs, fmt.Sprintf("status %s needs go", e.Status))
	}
	if e.Status == StatusNotInGo && e.Go != "" {
		msgs = append(msgs, "status not_in_go must not have go")
	}
	return msgs
}

// reasonRule says what reasonOK requires.
const reasonRule = "at least 8 characters that are not whitespace or invisible format characters"

// reasonOK reports whether s has at least 8 characters that are neither
// Unicode whitespace nor format characters (category Cf, such as U+200B), so
// a blank or invisible reason does not pass.
func reasonOK(s string) bool {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) && !unicode.Is(unicode.Cf, r) {
			n++
		}
	}
	return n >= 8
}

// kindGroups maps a Python kind to the Go kinds (as gosurface writes them) a
// same/differs entry may target. The hyphenated names are a Go kind allowed
// only in a narrower form, checked by kindCompatible.
var kindGroups = func() map[string][]string {
	types := []string{"struct", "interface", "type", "exception", "enum", "attribute-not-func"}
	callables := []string{"method", "function", "field-func", "interface-methodset"}
	values := []string{"field", "method", "attribute", "constant"}
	consts := []string{"constant", "attribute"}
	return map[string][]string{
		"module":      {"module"},
		"class":       types,
		"struct":      types,
		"enum":        types,
		"exception":   types,
		"type":        types,
		"interface":   types,
		"method":      callables,
		"function":    callables,
		"field":       values,
		"attribute":   values,
		"constant":    consts,
		"enum_value":  consts,
		"cli_command": {"cli_command"},
		"cli_flag":    {"cli_flag"},
	}
}()

// kindCompatible reports whether a Python item of kind pyKind may be marked
// same/differs against Go item g (parity/CONTRACT.md, "Kind
// compatibility"). A class may map to a Go variable but not to one holding
// a function (a constructor: list it under go_only); a method or function
// may map to a func-typed field or a method-set interface. "Func-typed"
// includes a named func type of the module (type Fn func(), and aliases of
// it), looked up in goItems.
func kindCompatible(pyKind string, g SurfaceItem, goItems map[string]SurfaceItem) bool {
	isFunc := funcTyped(g, goItems)
	for _, k := range kindGroups[pyKind] {
		switch k {
		case "attribute-not-func":
			if g.Kind == "attribute" && !isFunc {
				return true
			}
		case "field-func":
			if g.Kind == "field" && isFunc {
				return true
			}
		case "interface-methodset":
			// gosurface writes "interface" (after any type parameters) for a
			// method set; a constraint's signature is its type set.
			if g.Kind == "interface" && (g.Signature == "interface" || strings.HasSuffix(g.Signature, "] interface")) {
				return true
			}
		default:
			if g.Kind == k {
				return true
			}
		}
	}
	return false
}

// funcTyped reports whether Go item it (a field, variable or constant) has
// a func type: a func type literal, or a type of this module whose
// definition is one (type Fn func(), type Fn[T any] func(T)), directly or
// through aliases (type A = Fn). Types are named as gosurface writes them:
// unqualified in their own package, else by package id ("voqalize.Fn").
// A pointer to a func, or a type of another module, is not func-typed.
func funcTyped(it SurfaceItem, goItems map[string]SurfaceItem) bool {
	sig := strings.TrimPrefix(it.Signature, "embedded ")
	pkg := goPackageOf(it, goItems)
	for range 64 { // alias chains are short, and a cycle does not type-check
		if strings.HasPrefix(sig, "func(") || strings.HasPrefix(sig, "func[") {
			return true
		}
		name := sig
		if i := strings.IndexByte(name, '['); i >= 0 { // type arguments
			name = name[:i]
		}
		if name == "" || strings.ContainsAny(name, " *()") {
			return false
		}
		id := name
		if !strings.Contains(name, ".") {
			id = pkg + "." + name
		}
		def, ok := goItems[id]
		if !ok || def.Kind != "type" {
			return false
		}
		sig = def.Signature
		if strings.HasPrefix(sig, "[") { // type parameters
			end := strings.Index(sig, "] ")
			if end < 0 {
				return false
			}
			sig = sig[end+2:]
		}
		sig = strings.TrimPrefix(sig, "= ")
		pkg = goPackageOf(def, goItems)
	}
	return false
}

// goPackageOf returns the id of the package (kind module) Go item it
// belongs to, following its parents through goItems; "" when there is none.
func goPackageOf(it SurfaceItem, goItems map[string]SurfaceItem) string {
	for range 64 {
		if it.Kind == "module" {
			return it.ID
		}
		if it.Parent == nil {
			return ""
		}
		parent, ok := goItems[*it.Parent]
		if !ok {
			return ""
		}
		it = parent
	}
	return ""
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
