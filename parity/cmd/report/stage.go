package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/voqalize/voqalize-go/parity/internal/stagecases"
)

// LayerStage is layer 3s (Stage cases) in Problem.Layer: listed between
// layers 3 and 4, printed as "3s".
const LayerStage = 35

// layerName is how a Problem names its layer.
func layerName(l int) string {
	if l == LayerStage {
		return "3s"
	}
	return fmt.Sprint(l)
}

// layerRank orders the layers: 3s between 3 and 4.
func layerRank(l int) float64 {
	if l == LayerStage {
		return 3.5
	}
	return float64(l)
}

// Layer 3s error classes.
const (
	ClassStagePythonFails = "stage case python fails"
	ClassStageDiffers     = "stage case differs"
	ClassStageMissing     = "missing stage case result"
	ClassStageStale       = "stale stage case result"
	ClassStageSameExempt  = "stage go_differs but same"
	ClassStageSource      = "stage case source"
	ClassStageTopicGap    = "stage topic without case"
	ClassStagePinDiffers  = "stage case differs from its pin"
	ClassStagePinMissing  = "stage go_differs without pin"
	ClassStagePinStale    = "stale stage pin"
)

// StageRow is one case in the layer 3s table.
type StageRow struct {
	Name, Topics string
	Python, Go   string
	// Pending is why Go could not run it, when it could not.
	Pending string
}

// analyzeStage compares both runners' Stage results with each case's expect
// (parity/CONTRACT.md, "Layer 3s: Stage cases"): Python must match; Go
// matching is "same", else "differs" unless the case says go_differs and Go's
// result is exactly its pin. A case go.json lists as pending (a Stage body
// still a stub) is "pending", not an error.
func analyzeStage(in *Inputs, r *Result, add addFunc) {
	if in.Stage == nil {
		return
	}
	r.StageRead = true
	r.StagePythonRun = in.StagePython != nil
	r.StageGoRun = in.StageGo != nil
	r.StageCounts = map[string]int{}

	names := map[string]bool{}
	differs := map[string]bool{}
	covered := map[string]bool{}
	for _, c := range in.Stage {
		names[c.Name] = true
		differs[c.Name] = c.GoDiffers != ""
		for _, t := range c.Topics {
			covered[t] = true
		}
	}
	for _, t := range stagecases.Topics {
		if !covered[t] {
			add(LayerStage, ClassStageTopicGap, t, "no Stage case covers this topic")
		}
	}
	pinNames := make([]string, 0, len(in.StagePins))
	for name := range in.StagePins {
		pinNames = append(pinNames, name)
	}
	slices.Sort(pinNames)
	for _, name := range pinNames {
		switch {
		case !names[name]:
			add(LayerStage, ClassStagePinStale, name, "parity/stage/cases/%s/%s.json names no case: remove it", stagecases.PinDir, name)
		case !differs[name]:
			add(LayerStage, ClassStagePinStale, name, "the case has no go_differs, so Go must match Python: remove parity/stage/cases/%s/%s.json", stagecases.PinDir, name)
		}
	}
	if in.StagePython != nil && in.Python != nil && in.StagePython.Source != in.Python.Source {
		add(LayerStage, ClassStageSource, "", "parity/stage/results/python.json is from %q, python.json from %q",
			in.StagePython.Source, in.Python.Source)
	}
	index := func(res *stagecases.Results, lang string) (map[string]stagecases.Result, map[string]string) {
		m, pending := map[string]stagecases.Result{}, map[string]string{}
		if res == nil {
			return m, pending
		}
		for _, c := range res.Cases {
			if !names[c.Name] {
				add(LayerStage, ClassStageStale, c.Name, "%s result names no case in parity/stage/cases", lang)
				continue
			}
			m[c.Name] = c
		}
		for _, p := range res.Pending {
			if !names[p.Name] {
				add(LayerStage, ClassStageStale, p.Name, "%s pending entry names no case in parity/stage/cases", lang)
				continue
			}
			pending[p.Name] = p.Why
		}
		return m, pending
	}
	py, _ := index(in.StagePython, "Python")
	gor, goPending := index(in.StageGo, "Go")

	for _, c := range in.Stage {
		row := StageRow{Name: c.Name, Topics: strings.Join(c.Topics, ", "), Python: CaseNotRun, Go: CaseNotRun}
		if in.StagePython != nil {
			res, ok := py[c.Name]
			switch {
			case !ok:
				row.Python = CaseFail
				add(LayerStage, ClassStageMissing, c.Name, "parity/stage/results/python.json has no result for it")
			case len(stagecases.Compare(c, res)) > 0:
				row.Python = CaseFail
				add(LayerStage, ClassStagePythonFails, c.Name, "%s", oneLine(strings.Join(stagecases.Compare(c, res), "; ")))
			default:
				row.Python = CasePass
			}
		}
		if in.StageGo != nil {
			res, ok := gor[c.Name]
			why, pending := goPending[c.Name]
			switch {
			case !ok && pending:
				row.Go, row.Pending = CasePending, why
			case !ok:
				row.Go = CaseDiffers
				add(LayerStage, ClassStageMissing, c.Name, "parity/stage/results/go.json has no result for it and does not list it pending")
			default:
				diffs := stagecases.Compare(c, res)
				switch {
				case len(diffs) == 0 && c.GoDiffers != "":
					row.Go = CaseSame
					add(LayerStage, ClassStageSameExempt, c.Name, "Go now matches Python: remove go_differs (%s)", c.GoDiffers)
				case len(diffs) == 0:
					row.Go = CaseSame
				case c.GoDiffers != "":
					pin, pinned := in.StagePins[c.Name]
					if !pinned {
						row.Go = CaseDiffers
						add(LayerStage, ClassStagePinMissing, c.Name, "no pinned Go result (parity/stage/cases/%s/%s.json): read the difference, then `make parity-stage-pin`", stagecases.PinDir, c.Name)
						break
					}
					if pd := stagecases.ComparePinned(c, pin)(res); len(pd) > 0 {
						row.Go = CaseDiffers
						add(LayerStage, ClassStagePinDiffers, c.Name, "Go no longer does what the accepted difference pinned: %s", oneLine(strings.Join(pd, "; ")))
						break
					}
					row.Go = CaseExempt
					r.StageNotes = append(r.StageNotes, fmt.Sprintf("`%s`: %s. %s", c.Name, c.GoDiffers, oneLine(strings.Join(diffs, "; "))))
				default:
					row.Go = CaseDiffers
					add(LayerStage, ClassStageDiffers, c.Name, "%s", oneLine(strings.Join(diffs, "; ")))
				}
			}
		}
		r.StageCounts[row.Go]++
		r.StageRows = append(r.StageRows, row)
	}
	slices.SortFunc(r.StageRows, func(a, b StageRow) int { return strings.Compare(a.Name, b.Name) })
}

// stageSection is layer 3s: the counts, then one row per case.
func stageSection(r *Result) section {
	sec := section{title: "Layer 3s: Stage cases", list: problemLines(r, LayerStage), notesTitle: "Accepted by the case's go_differs"}
	if !r.StageRead {
		sec.lines = []string{"Not read (-stage \"\")."}
		return sec
	}
	pass := 0
	for _, row := range r.StageRows {
		if row.Python == CasePass {
			pass++
		}
	}
	var lines []string
	if r.StagePythonRun {
		lines = append(lines, fmt.Sprintf("Python (the reference): %d of %d Stage cases match their expect.", pass, len(r.StageRows)))
	} else {
		lines = append(lines, "Python: not run (parity/stage/results/python.json is absent; `make parity-stage` writes it when parity/.venv exists).")
	}
	if !r.StageGoRun {
		lines = append(lines, "Go: not run (parity/stage/results/go.json is absent; `make parity-stage` writes it).")
	} else if n := r.StageCounts[CasePending]; n > 0 {
		lines = append(lines, fmt.Sprintf("Go: %d case(s) pending: a Stage body they reach still panics \"voqalize: not implemented\".", n))
	}
	sec.lines = lines
	counts := &table{head: []string{"Go result", "Cases"}}
	for _, s := range caseOrder {
		if n := r.StageCounts[s]; n > 0 || s == CaseSame || s == CaseDiffers {
			counts.add(s, fmt.Sprint(n))
		}
	}
	counts.add("total", fmt.Sprint(len(r.StageRows)))
	rows := &table{head: []string{"Case", "Topics", "Python", "Go"}}
	for _, row := range r.StageRows {
		rows.add(row.Name, row.Topics, row.Python, row.Go)
	}
	sec.tables = []*table{counts, rows}
	sec.notes = r.StageNotes
	return sec
}
