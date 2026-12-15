// Command report is the parity bench report (`make parity`).
//
// It compares the Python SDK surface (parity/surface/python.json) with the Go
// surface (parity/surface/go.json) through parity/surface.yaml (layer 1),
// reports golden wire-frame results (layer 2), the shared frame-behavior
// cases (layer 3, parity/cases and its results), the shared Stage cases
// (layer 3s, parity/stage/cases and its results) and the conformance-call
// cross-check from parity/calls/results.json (layer 4) and the adapter
// contract scripts (layer 5, parity/contract and its results), prints a table to stdout,
// writes parity/report.md and exits 1 on any error. Formats are in
// parity/CONTRACT.md.
//
// File flags are relative to -root, which defaults to the nearest directory at
// or above the working directory that contains parity/go.mod.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", "", "repo root; file flags are relative to it (default: nearest dir containing parity/go.mod)")
	python := fs.String("python", "parity/surface/python.json", "Python surface JSON")
	goSurf := fs.String("go", "parity/surface/go.json", "Go surface JSON")
	surface := fs.String("surface", "parity/surface.yaml", "surface map")
	golden := fs.String("golden", "parity/golden/frames.json", "golden frames from Python")
	goResults := fs.String("go-results", "parity/golden/go-results.json", "Go golden results (optional; absent = all pending)")
	casesDir := fs.String("cases", "parity/cases", "layer 3 case files (\"\" = do not read layer 3)")
	casesPy := fs.String("cases-python", "parity/cases/results/python.json", "layer 3 Python results (optional: absent = not run)")
	casesGo := fs.String("cases-go", "parity/cases/results/go.json", "layer 3 Go results (optional: absent = not run)")
	stageDir := fs.String("stage", "parity/stage/cases", "layer 3s Stage case files (\"\" = do not read layer 3s)")
	stagePy := fs.String("stage-python", "parity/stage/results/python.json", "layer 3s Python results (optional: absent = not run)")
	stageGo := fs.String("stage-go", "parity/stage/results/go.json", "layer 3s Go results (optional: absent = not run)")
	contractDir := fs.String("contract", "parity/contract", "layer 5 contract scripts (\"\" = do not read layer 5)")
	contractPy := fs.String("contract-python", "parity/contract/results/python.json", "layer 5 Python results (optional: absent = not run)")
	contractGo := fs.String("contract-go", "parity/contract/results/go.json", "layer 5 Go results (optional: absent = not run)")
	calls := fs.String("calls", "parity/calls/results.json", "layer 4 results from make parity-calls (optional: absent = not run; \"\" = do not read)")
	out := fs.String("out", "parity/report.md", "markdown report to write (\"\" = do not write)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "report: unexpected arguments: %v\n", fs.Args())
		return 1
	}

	base := *root
	if base == "" {
		base = findRoot()
	}
	at := func(p string) string {
		if p == "" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, p)
	}

	in, err := loadInputs(Paths{
		Python: at(*python), Go: at(*goSurf), Surface: at(*surface),
		Golden: at(*golden), GoResults: at(*goResults), Calls: at(*calls),
		Cases: at(*casesDir), CasesPython: at(*casesPy), CasesGo: at(*casesGo),
		Stage: at(*stageDir), StagePython: at(*stagePy), StageGo: at(*stageGo),
		Contract: at(*contractDir), ContractPython: at(*contractPy), ContractGo: at(*contractGo),
	})
	if err != nil {
		fmt.Fprintf(stderr, "report: %v\n", err)
		return 1
	}
	res := analyze(in)
	writeText(stdout, res)

	if *out != "" {
		var md bytes.Buffer
		writeMarkdown(&md, res)
		if err := os.WriteFile(at(*out), md.Bytes(), 0o644); err != nil {
			fmt.Fprintf(stderr, "report: %v\n", err)
			return 1
		}
	}
	if !res.OK() {
		return 1
	}
	return 0
}

// findRoot returns the nearest directory at or above the working directory
// that contains parity/go.mod, or "." when there is none.
func findRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "parity", "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "."
		}
		dir = parent
	}
}
