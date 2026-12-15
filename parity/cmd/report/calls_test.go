package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// copyClean copies the clean fixture into a temp dir and returns its paths.
func copyClean(t *testing.T) (string, Paths) {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{"python.json", "go.json", "surface.yaml", "frames.json", "go-results.json", "calls.json"} {
		b, err := os.ReadFile(filepath.Join(cleanDir, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(filepath.Join(dir, "stage"), os.DirFS(filepath.Join(cleanDir, "stage"))); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(dir, "cases"), os.DirFS(filepath.Join(cleanDir, "cases"))); err != nil {
		t.Fatal(err)
	}
	return dir, cleanPaths(dir)
}

func runPaths(t *testing.T, dir string, p Paths) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run([]string{"-python", p.Python, "-go", p.Go, "-surface", p.Surface, "-golden", p.Golden,
		"-go-results", p.GoResults, "-calls", p.Calls, "-out", filepath.Join(dir, "report.md"),
		"-cases", p.Cases, "-cases-python", p.CasesPython, "-cases-go", p.CasesGo,
		"-stage", p.Stage, "-stage-python", p.StagePython, "-stage-go", p.StageGo}, &stdout, &stderr)
	md, _ := os.ReadFile(filepath.Join(dir, "report.md"))
	return code, string(md), stderr.String()
}

// A differing cell and a bench error are layer 4 errors; the report still
// renders the table.
func TestCallsDiffersIsAnError(t *testing.T) {
	dir, p := copyClean(t)
	b, _ := os.ReadFile(p.Calls)
	s := strings.Replace(string(b),
		`{"name": "greeting", "cells": {"verdict": {"status": "same"}, "brain frames, Python kit": {"status": "same"}`,
		`{"name": "greeting", "cells": {"verdict": {"status": "same"}, "brain frames, Python kit": {"status": "differs", "detail": "event 2 of 3/3 differs:\n  a: x\n  b: y"}`, 1)
	s = strings.Replace(s, `"errors": []`, `"errors": ["plain/python-kit/python-brain: 3 connections for 2 expected"]`, 1)
	if s == string(b) {
		t.Fatal("fixture did not change")
	}
	os.WriteFile(p.Calls, []byte(s), 0o644)
	code, md, stderr := runPaths(t, dir, p)
	if code != 1 {
		t.Fatalf("exit %d, want 1; stderr: %s", code, stderr)
	}
	for _, want := range []string{
		"Result: FAIL (2 errors)",
		"1 of 10 cells differ",
		"| greeting | same | differs | same | same | same |",
		"call differs: `plain/greeting`: brain frames, Python kit: event 2 of 3/3 differs: / a: x / b: y",
		"calls bench: plain/python-kit/python-brain: 3 connections for 2 expected",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("report.md lacks %q:\n%s", want, md)
		}
	}
}

// results.json is read strictly.
func TestCallsStrict(t *testing.T) {
	for name, edit := range map[string][2]string{
		"unknown key":    {`"repeats": 1,`, `"repeats": 1, "extra": 1,`},
		"unknown status": {`"verdict": {"status": "n/a"}`, `"verdict": {"status": "maybe"}`},
		"unknown aspect": {`"verdict": {"status": "n/a"}`, `"verdicts": {"status": "n/a"}`},
	} {
		t.Run(name, func(t *testing.T) {
			dir, p := copyClean(t)
			b, _ := os.ReadFile(p.Calls)
			s := strings.Replace(string(b), edit[0], edit[1], 1)
			if s == string(b) {
				t.Fatal("fixture did not change")
			}
			os.WriteFile(p.Calls, []byte(s), 0o644)
			if code, _, stderr := runPaths(t, dir, p); code != 1 || !strings.Contains(stderr, "calls.json") {
				t.Fatalf("exit %d, stderr %q; want 1 naming calls.json", code, stderr)
			}
		})
	}
}
