package calltrace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// Cell statuses.
const (
	Same    = "same"
	Differs = "differs"
	NA      = "n/a" // nothing to compare: a skipped scenario has no call, the probe has no verdict
)

// Results is parity/calls/results.json, written by parity/cmd/calls and read
// by parity/cmd/report (parity/CONTRACT.md, "Layer 4").
type Results struct {
	// Repeats is how many times the whole matrix ran.
	Repeats int `json:"repeats"`
	// Aspects are the cell columns, in order.
	Aspects []string `json:"aspects"`
	// Runs are the first repeat's kit runs.
	Runs   []RunSummary `json:"runs"`
	Groups []Group      `json:"groups"`
	// Notes are what the relay did besides forwarding (not errors).
	Notes []string `json:"notes"`
	// Errors are the bench's own errors: an assumption that did not hold, a
	// count that is not the expected one.
	Errors []string `json:"errors"`
}

// RunSummary is one kit run's counts.
type RunSummary struct {
	Group   string `json:"group"` // "reference" or "plain"
	Kit     string `json:"kit"`   // "python" or "go"
	Brain   string `json:"brain"` // "python" or "go"
	Exit    int    `json:"exit"`
	Passed  int    `json:"passed"`
	Failed  int    `json:"failed"`
	Skipped int    `json:"skipped"`
}

// Group is one brain kind's connections: the probe, then the catalog.
type Group struct {
	Name      string     `json:"name"`
	Scenarios []Scenario `json:"scenarios"`
}

// Scenario is one connection's cells, one per aspect.
type Scenario struct {
	Name  string          `json:"name"`
	Cells map[string]Cell `json:"cells"`
}

// Cell is one aspect of one scenario.
type Cell struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// Differences counts the cells that differ.
func (r *Results) Differences() int {
	n := 0
	for _, g := range r.Groups {
		for _, s := range g.Scenarios {
			for _, c := range s.Cells {
				if c.Status == Differs {
					n++
				}
			}
		}
	}
	return n
}

// LoadResults reads results.json strictly (unknown keys are errors) and
// checks that every cell names a known aspect and status.
func LoadResults(path string) (*Results, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r Results
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%s: trailing data after JSON value", path)
	}
	known := map[string]bool{}
	for _, a := range r.Aspects {
		known[a] = true
	}
	for _, g := range r.Groups {
		for _, s := range g.Scenarios {
			for a, c := range s.Cells {
				if !known[a] {
					return nil, fmt.Errorf("%s: %s/%s: unknown aspect %q", path, g.Name, s.Name, a)
				}
				if c.Status != Same && c.Status != Differs && c.Status != NA {
					return nil, fmt.Errorf("%s: %s/%s: %s: unknown status %q", path, g.Name, s.Name, a, c.Status)
				}
			}
		}
	}
	return &r, nil
}
