package main

import (
	"fmt"
	"strings"

	"github.com/voqalize/voqalize-go/parity/internal/calltrace"
)

// Layer 4 error classes.
const (
	ClassCallDiffers = "call differs"
	ClassCallsBench  = "calls bench"
)

// analyzeCalls turns parity/calls/results.json into layer 4 problems: one
// per differing cell, one per bench error. An absent file is "not run", not
// an error (a checkout without parity/.venv cannot run the kits).
func analyzeCalls(in *Inputs, r *Result, add addFunc) {
	r.Calls = in.Calls
	if in.Calls == nil {
		return
	}
	for _, e := range in.Calls.Errors {
		add(4, ClassCallsBench, "", "%s", e)
	}
	for _, g := range in.Calls.Groups {
		for _, s := range g.Scenarios {
			for _, a := range in.Calls.Aspects {
				if c, ok := s.Cells[a]; ok && c.Status == calltrace.Differs {
					add(4, ClassCallDiffers, g.Name+"/"+s.Name, "%s: %s", a, oneLine(c.Detail))
				}
			}
		}
	}
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " / ")), " ")
}

// callsSection is layer 4: the kit runs, then one table per brain group with
// a cell per scenario and aspect.
func callsSection(r *Result) section {
	sec := section{title: "Layer 4: full calls (conformance)", list: problemLines(r, 4)}
	c := r.Calls
	if c == nil {
		sec.lines = []string{"Not run: parity/calls/results.json is absent (`make parity-calls` writes it; `make check` runs it when parity/.venv exists)."}
		return sec
	}
	sec.lines = []string{fmt.Sprintf("%d of %d cells differ; matrix run %d time%s.", c.Differences(), cellCount(c), c.Repeats, plural(c.Repeats))}
	runs := &table{head: []string{"Run (kit + brain)", "passed", "failed", "skipped", "exit"}}
	for _, run := range c.Runs {
		runs.add(fmt.Sprintf("%s: %s kit + %s brain", run.Group, run.Kit, run.Brain),
			fmt.Sprint(run.Passed), fmt.Sprint(run.Failed), fmt.Sprint(run.Skipped), fmt.Sprint(run.Exit))
	}
	sec.tables = append(sec.tables, runs)
	for _, g := range c.Groups {
		t := &table{head: append([]string{"Scenario (" + g.Name + " brains)"}, c.Aspects...)}
		for _, s := range g.Scenarios {
			row := []string{s.Name}
			for _, a := range c.Aspects {
				st := calltrace.NA
				if cell, ok := s.Cells[a]; ok {
					st = cell.Status
				}
				row = append(row, st)
			}
			t.add(row...)
		}
		sec.tables = append(sec.tables, t)
	}
	sec.notes = c.Notes
	sec.notesTitle = "Relay notes"
	return sec
}

func cellCount(c *calltrace.Results) int {
	n := 0
	for _, g := range c.Groups {
		for _, s := range g.Scenarios {
			for _, cell := range s.Cells {
				if cell.Status != calltrace.NA {
					n++
				}
			}
		}
	}
	return n
}
