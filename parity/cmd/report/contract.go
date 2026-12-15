package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/voqalize/voqalize-go/parity/internal/contract"
)

// LayerContract is layer 5 (adapter contract) in Problem.Layer.
const LayerContract = 5

// Layer 5 error classes.
const (
	ClassContractPythonFails = "contract python fails"
	ClassContractDiffers     = "contract differs"
	ClassContractMissing     = "missing contract result"
	ClassContractStale       = "stale contract result"
	ClassContractSameExempt  = "contract go_differs but same"
	ClassContractSource      = "contract source"
	ClassContractTestGap     = "contract test without script"
	ClassContractClauseGap   = "contract clause without script"
	ClassContractPinDiffers  = "contract differs from its pin"
	ClassContractPinMissing  = "contract go_differs without pin"
	ClassContractPinStale    = "stale contract pin"
)

// CaseNA is a Go result for a script Go cannot run at all (python_only).
const CaseNA = "n/a"

// ContractRow is one script on one engine in the layer 5 table.
type ContractRow struct {
	Name, Engine, Clause, Test string
	Python, Go                 string
	// GoClauses is how Go's run fares against the script's assertions:
	// "pass", "FAIL (n)" or "" (no Go run).
	GoClauses string
	// Why is the pending or n/a reason.
	Why string
}

// analyzeContract compares Python's and Go's runs of every contract script
// (parity/CONTRACT.md, "Layer 5: adapter contract"): Python's run must pass
// every assertion of its script; Go's run must equal Python's by
// contract.Compare ("same"), else it "differs" unless the script accepts
// the engine's difference with go_differs and Go's run is exactly its pin
// ("exempt"). A run go.json lists as pending is "pending"; a python_only
// script is "n/a" for Go.
func analyzeContract(in *Inputs, r *Result, add addFunc) {
	if in.Contract == nil {
		return
	}
	r.ContractRead = true
	r.ContractPythonRun = in.ContractPython != nil
	r.ContractGoRun = in.ContractGo != nil
	r.ContractCounts = map[string]int{}

	scripts := map[string]contract.Script{}
	runsOn := map[string]bool{} // "<script>.<engine>"
	tests := map[string][]string{}
	clauses := map[string]bool{}
	for _, s := range in.Contract {
		scripts[s.Name] = s
		for _, e := range s.EnginesOf() {
			runsOn[s.Name+"."+e] = true
		}
		if s.Test != "" {
			tests[s.Test] = append(tests[s.Test], s.Name)
		}
		clauses[s.Clause] = true
	}
	for _, t := range contract.Tests {
		switch n := len(tests[t]); {
		case n == 0:
			add(LayerContract, ClassContractTestGap, t, "no script carries this test_brain_contract.py test")
		case n > 1:
			add(LayerContract, ClassContractTestGap, t, "carried by %d scripts (%s): one only", n, strings.Join(tests[t], ", "))
		}
	}
	for _, c := range contract.Clauses {
		if !clauses[c] {
			add(LayerContract, ClassContractClauseGap, c, "no script is the test of this clause")
		}
	}
	pinKeys := make([]string, 0, len(in.ContractPins))
	for k := range in.ContractPins {
		pinKeys = append(pinKeys, k)
	}
	slices.Sort(pinKeys)
	for _, k := range pinKeys {
		pin := in.ContractPins[k]
		s, ok := scripts[pin.Name]
		switch {
		case !ok || !runsOn[k]:
			add(LayerContract, ClassContractPinStale, k, "parity/contract/%s/%s.json names no script engine: remove it", contract.PinDir, k)
		case s.GoDiffers[pin.Engine] == "":
			add(LayerContract, ClassContractPinStale, k, "the script has no go_differs for %s, so Go must match Python: remove parity/contract/%s/%s.json", pin.Engine, contract.PinDir, k)
		}
	}
	if in.ContractPython != nil && in.Python != nil && in.ContractPython.Source != in.Python.Source {
		add(LayerContract, ClassContractSource, "", "parity/contract/results/python.json is from %q, python.json from %q",
			in.ContractPython.Source, in.Python.Source)
	}
	index := func(res *contract.Results, lang string) (map[string]contract.Run, map[string]string) {
		runs, pending := map[string]contract.Run{}, map[string]string{}
		if res == nil {
			return runs, pending
		}
		for _, run := range res.Runs {
			s, ok := scripts[run.Name]
			switch {
			case !runsOn[run.Key()]:
				add(LayerContract, ClassContractStale, run.Key(), "%s run names no script engine in parity/contract", lang)
				continue
			case ok && s.PythonOnly != "" && lang == "Go":
				add(LayerContract, ClassContractStale, run.Key(), "Go ran a python_only script")
				continue
			}
			runs[run.Key()] = run
		}
		for _, p := range res.Pending {
			key := p.Name + "." + p.Engine
			if !runsOn[key] {
				add(LayerContract, ClassContractStale, key, "%s pending entry names no script engine in parity/contract", lang)
				continue
			}
			pending[key] = p.Why
		}
		return runs, pending
	}
	py, _ := index(in.ContractPython, "Python")
	gor, goPending := index(in.ContractGo, "Go")

	for _, s := range in.Contract {
		for _, engine := range s.EnginesOf() {
			key := s.Name + "." + engine
			row := ContractRow{Name: s.Name, Engine: engine, Clause: s.Clause, Test: s.Test, Python: CaseNotRun, Go: CaseNotRun}
			pyRun, pyOK := py[key]
			if in.ContractPython != nil {
				switch {
				case !pyOK:
					row.Python = CaseFail
					add(LayerContract, ClassContractMissing, key, "parity/contract/results/python.json has no run of it")
				default:
					if f := contract.Failed(contract.Evaluate(s, pyRun)); len(f) > 0 {
						row.Python = CaseFail
						add(LayerContract, ClassContractPythonFails, key, "%s", oneLine(strings.Join(f, "; ")))
					} else {
						row.Python = CasePass
					}
				}
			}
			switch {
			case s.PythonOnly != "":
				row.Go, row.Why = CaseNA, s.PythonOnly
			case in.ContractGo == nil:
			default:
				goRun, ok := gor[key]
				why, pending := goPending[key]
				switch {
				case !ok && pending:
					row.Go, row.Why = CasePending, why
				case !ok:
					row.Go = CaseDiffers
					add(LayerContract, ClassContractMissing, key, "parity/contract/results/go.json has no run of it and does not list it pending")
				default:
					if f := contract.Failed(contract.Evaluate(s, goRun)); len(f) > 0 {
						row.GoClauses = fmt.Sprintf("FAIL (%d)", len(f))
					} else {
						row.GoClauses = CasePass
					}
					if !pyOK {
						break // no reference: "not run"
					}
					diffs := contract.Compare(pyRun, goRun)
					reason := s.GoDiffers[engine]
					switch {
					case len(diffs) == 0 && reason != "":
						row.Go = CaseSame
						add(LayerContract, ClassContractSameExempt, key, "Go now matches Python: remove go_differs.%s (%s)", engine, reason)
					case len(diffs) == 0:
						row.Go = CaseSame
					case reason != "":
						pin, pinned := in.ContractPins[key]
						if !pinned {
							row.Go = CaseDiffers
							add(LayerContract, ClassContractPinMissing, key, "no pinned Go run (parity/contract/%s/%s.json): read the difference, then `make parity-contract-pin`", contract.PinDir, key)
							break
						}
						if pd := contract.Compare(pin, goRun); len(pd) > 0 {
							row.Go = CaseDiffers
							add(LayerContract, ClassContractPinDiffers, key, "Go no longer does what the accepted difference pinned: %s", oneLine(strings.Join(pd, "; ")))
							break
						}
						row.Go = CaseExempt
						r.ContractNotes = append(r.ContractNotes, fmt.Sprintf("`%s`: %s. %s", key, reason, oneLine(strings.Join(diffs, "; "))))
					default:
						row.Go = CaseDiffers
						msg := strings.Join(diffs, "; ")
						if f := contract.Failed(contract.Evaluate(s, goRun)); len(f) > 0 {
							msg += "; clauses failed: " + strings.Join(f, "; ")
						}
						add(LayerContract, ClassContractDiffers, key, "%s", oneLine(msg))
					}
				}
			}
			r.ContractCounts[row.Go]++
			r.ContractRows = append(r.ContractRows, row)
		}
	}
	slices.SortFunc(r.ContractRows, func(a, b ContractRow) int {
		return strings.Compare(a.Name+"."+a.Engine, b.Name+"."+b.Engine)
	})
}

// contractSection is layer 5: the counts, then one row per script and
// engine.
func contractSection(r *Result) section {
	sec := section{title: "Layer 5: adapter contract", list: problemLines(r, LayerContract), notesTitle: "Accepted by go_differs, and n/a in Go"}
	if !r.ContractRead {
		sec.lines = []string{"Not read (-contract \"\")."}
		return sec
	}
	pass, runs := 0, 0
	for _, row := range r.ContractRows {
		runs++
		if row.Python == CasePass {
			pass++
		}
	}
	var lines []string
	if r.ContractPythonRun {
		lines = append(lines, fmt.Sprintf("Python (the reference): %d of %d script runs pass every assertion of their script.", pass, runs))
	} else {
		lines = append(lines, "Python: not run (parity/contract/results/python.json is absent; `make parity-contract` writes it when parity/.venv exists).")
	}
	if !r.ContractGoRun {
		lines = append(lines, "Go: not run (parity/contract/results/go.json is absent; `make parity-contract` writes it).")
	} else if n := r.ContractCounts[CasePending]; n > 0 {
		lines = append(lines, fmt.Sprintf("Go: %d run(s) pending: the brain or a hook they reach still panics \"voqalize: not implemented\".", n))
	}
	sec.lines = lines
	counts := &table{head: []string{"Go result", "Runs"}}
	for _, s := range append(slices.Clone(caseOrder), CaseNA) {
		if n := r.ContractCounts[s]; n > 0 || s == CaseSame || s == CaseDiffers {
			counts.add(s, fmt.Sprint(n))
		}
	}
	counts.add("total", fmt.Sprint(len(r.ContractRows)))
	rows := &table{head: []string{"Script", "Engine", "Clause", "Python", "Go", "Go clauses"}}
	for _, row := range r.ContractRows {
		gc := row.GoClauses
		if gc == "" {
			gc = "-"
		}
		rows.add(row.Name, row.Engine, row.Clause, row.Python, row.Go, gc)
	}
	sec.tables = []*table{counts, rows}
	notes := slices.Clone(r.ContractNotes)
	for _, row := range r.ContractRows {
		if row.Go == CaseNA {
			notes = append(notes, fmt.Sprintf("`%s.%s` is n/a in Go: %s", row.Name, row.Engine, row.Why))
		}
	}
	sec.notes = notes
	return sec
}
