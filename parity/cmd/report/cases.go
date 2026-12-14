package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/voqalize/voqalize-go/parity/internal/cases"
)

// Layer 3 error classes.
const (
	ClassCasePythonFails  = "case python fails"
	ClassCaseDiffers      = "case differs"
	ClassCaseMissing      = "missing case result"
	ClassCaseStale        = "stale case result"
	ClassCaseSameExempt   = "go_differs but same"
	ClassCaseSource       = "case source"
	ClassCaseInvariantGap = "invariant without case"
	ClassCasePinDiffers   = "case differs from its pin"
	ClassCasePinMissing   = "go_differs without pin"
	ClassCasePinStale     = "stale pin"
)

// Layer 3 per-case results.
const (
	CasePass    = "pass"
	CaseFail    = "FAIL"
	CaseSame    = "same"
	CaseDiffers = "differs"
	CaseExempt  = "exempt" // differs, accepted by the case's go_differs
	CasePending = "pending"
	CaseNotRun  = "not run"
)

var caseOrder = []string{CaseSame, CaseDiffers, CaseExempt, CasePending, CaseNotRun}

// CaseRow is one case in the layer 3 table.
type CaseRow struct {
	Name, Invariant string
	Phase           int
	Python, Go      string
}

// analyzeCases compares both runners' results with each case's expect
// (parity/CONTRACT.md, "Layer 3: frame behavior"). Python must match (it is
// the reference: a mismatch means the case or the pin is wrong); Go matching
// is "same", else "differs" (an error) unless the case says go_differs and
// Go's result is exactly the one pinned for it (parity/cases/go_differs/):
// an accepted difference is pinned, so it cannot hide a new one.
func analyzeCases(in *Inputs, r *Result, add addFunc) {
	if in.Cases == nil {
		return
	}
	r.CasesRead = true
	r.CasesPythonRun = in.CasesPython != nil
	r.CasesGoRun = in.CasesGo != nil
	r.CaseCounts = map[string]int{}

	covered := map[string]bool{}
	names := map[string]bool{}
	differs := map[string]bool{}
	for _, c := range in.Cases {
		names[c.Name] = true
		differs[c.Name] = c.GoDiffers != ""
		if c.Invariant != "" {
			covered[c.Invariant] = true
		}
	}
	pinNames := make([]string, 0, len(in.CasesPins))
	for name := range in.CasesPins {
		pinNames = append(pinNames, name)
	}
	slices.Sort(pinNames)
	for _, name := range pinNames {
		switch {
		case !names[name]:
			add(3, ClassCasePinStale, name, "parity/cases/%s/%s.json names no case: remove it", cases.PinDir, name)
		case !differs[name]:
			add(3, ClassCasePinStale, name, "the case has no go_differs, so its Go result must match Python: remove parity/cases/%s/%s.json", cases.PinDir, name)
		}
	}
	for _, inv := range cases.Invariants {
		if !covered[inv] {
			add(3, ClassCaseInvariantGap, inv, "no case names this wire.md invariant")
		}
	}

	index := func(res *cases.Results, lang string) map[string]cases.Result {
		m := map[string]cases.Result{}
		if res == nil {
			return m
		}
		for _, c := range res.Cases {
			if !names[c.Name] {
				add(3, ClassCaseStale, c.Name, "%s result names no case in parity/cases", lang)
				continue
			}
			m[c.Name] = c
		}
		return m
	}
	if in.CasesPython != nil && in.Python != nil && in.CasesPython.Source != in.Python.Source {
		add(3, ClassCaseSource, "", "parity/cases/results/python.json is from %q, python.json from %q",
			in.CasesPython.Source, in.Python.Source)
	}
	py := index(in.CasesPython, "Python")
	gor := index(in.CasesGo, "Go")

	for _, c := range in.Cases {
		row := CaseRow{Name: c.Name, Invariant: c.Invariant, Phase: c.Phase, Python: CaseNotRun, Go: CaseNotRun}
		if in.CasesPython != nil {
			res, ok := py[c.Name]
			switch {
			case !ok:
				row.Python = CaseFail
				add(3, ClassCaseMissing, c.Name, "parity/cases/results/python.json has no result for it")
			case len(cases.Compare(c, res)) > 0:
				row.Python = CaseFail
				add(3, ClassCasePythonFails, c.Name, "%s", strings.Join(cases.Compare(c, res), "; "))
			default:
				row.Python = CasePass
			}
		}
		if in.CasesGo != nil {
			res, ok := gor[c.Name]
			switch {
			case !ok && !c.GoRuns():
				row.Go = CasePending
			case !ok:
				row.Go = CaseDiffers
				add(3, ClassCaseMissing, c.Name, "parity/cases/results/go.json has no result for it, and the Go brain can run it")
			default:
				diffs := cases.Compare(c, res)
				switch {
				case len(diffs) == 0 && c.GoDiffers != "":
					row.Go = CaseSame
					add(3, ClassCaseSameExempt, c.Name, "Go now matches Python: remove go_differs (%s)", c.GoDiffers)
				case len(diffs) == 0:
					row.Go = CaseSame
				case c.GoDiffers != "":
					// An accepted difference is pinned: Go must still do
					// exactly what it did when the difference was accepted.
					pin, pinned := in.CasesPins[c.Name]
					if !pinned {
						row.Go = CaseDiffers
						add(3, ClassCasePinMissing, c.Name, "no pinned Go result (parity/cases/%s/%s.json): read the difference, then `make parity-cases-pin`", cases.PinDir, c.Name)
						break
					}
					if pd := cases.ComparePinned(c, pin, res); len(pd) > 0 {
						row.Go = CaseDiffers
						add(3, ClassCasePinDiffers, c.Name, "Go no longer does what the accepted difference pinned: %s", oneLine(strings.Join(pd, "; ")))
						break
					}
					row.Go = CaseExempt
					r.CaseNotes = append(r.CaseNotes, fmt.Sprintf("`%s`: %s. %s", c.Name, c.GoDiffers, oneLine(strings.Join(diffs, "; "))))
				default:
					row.Go = CaseDiffers
					add(3, ClassCaseDiffers, c.Name, "%s", oneLine(strings.Join(diffs, "; ")))
				}
			}
		}
		r.CaseCounts[row.Go]++
		r.CaseRows = append(r.CaseRows, row)
	}
	slices.SortFunc(r.CaseRows, func(a, b CaseRow) int { return strings.Compare(a.Name, b.Name) })
}

// casesSection is layer 3: the counts, then one row per case.
func casesSection(r *Result) section {
	sec := section{title: "Layer 3: frame behavior", list: problemLines(r, 3), notesTitle: "Accepted by the case's go_differs"}
	if !r.CasesRead {
		sec.lines = []string{"Not read (-cases \"\")."}
		return sec
	}
	pass := 0
	for _, row := range r.CaseRows {
		if row.Python == CasePass {
			pass++
		}
	}
	var lines []string
	if r.CasesPythonRun {
		lines = append(lines, fmt.Sprintf("Python (the reference): %d of %d cases match their expect.", pass, len(r.CaseRows)))
	} else {
		lines = append(lines, "Python: not run (parity/cases/results/python.json is absent; `make parity-cases` writes it when parity/.venv exists).")
	}
	if !r.CasesGoRun {
		lines = append(lines, "Go: not run (parity/cases/results/go.json is absent; `make parity-cases` writes it).")
	}
	sec.lines = lines
	counts := &table{head: []string{"Go result", "Cases"}}
	for _, s := range caseOrder {
		if n := r.CaseCounts[s]; n > 0 || s == CaseSame || s == CaseDiffers {
			counts.add(s, fmt.Sprint(n))
		}
	}
	counts.add("total", fmt.Sprint(len(r.CaseRows)))
	rows := &table{head: []string{"Case", "Invariant", "Phase", "Python", "Go"}}
	for _, row := range r.CaseRows {
		phase := "1"
		if row.Phase > 1 {
			phase = fmt.Sprint(row.Phase)
		}
		inv := row.Invariant
		if inv == "" {
			inv = "-"
		}
		rows.add(row.Name, inv, phase, row.Python, row.Go)
	}
	sec.tables = []*table{counts, rows}
	sec.notes = r.CaseNotes
	return sec
}
