package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go/parity/internal/contract"
)

// contractInputs is a layer 5 with every test and clause carried (the
// coverage errors stay quiet): script "a" on both engines asserting one unit,
// "p" python_only; Python passes, Go matches on gemini and is pending on
// openai.
func contractInputs(t *testing.T) *Inputs {
	t.Helper()
	var scripts []contract.Script
	one := func(name, test, clause string) contract.Script {
		var s contract.Script
		src := `{"name": "` + name + `", "about": "x", "clause": "` + clause + `", "test": "` + test + `",
			"hops": [[{"say": ["Hi."]}]], "steps": [{"user": "hello"}], "assert": [{"check": "units", "equals": 1}]}`
		if err := json.Unmarshal([]byte(src), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	scripts = append(scripts, one("a", "", "1"))
	p := one("p", "", "6")
	p.PythonOnly = "Go cannot write it at all"
	scripts = append(scripts, p)
	for i, name := range contract.Tests {
		scripts = append(scripts, one("t"+name, name, contract.Clauses[i%len(contract.Clauses)]))
	}
	unit := func(name, engine string) contract.Run {
		return contract.Run{Name: name, Engine: engine, Ended: "ok", Steps: []contract.StepResult{{}, {
			Frames: []json.RawMessage{
				json.RawMessage(`{"speech_start": {"speech_id": "1"}}`),
				json.RawMessage(`{"speech_chunk": {"speech_id": "1", "text": "Hi."}}`),
				json.RawMessage(`{"speech_end": {"speech_id": "1"}}`),
			},
			Context: []string{"user: hello", "model: Hi."},
		}}}
	}
	py := &contract.Results{Source: "voqalize-agent-sdk 0.18.0"}
	gor := &contract.Results{Source: "go"}
	for _, s := range scripts {
		for _, e := range s.EnginesOf() {
			py.Runs = append(py.Runs, unit(s.Name, e))
			switch {
			case s.PythonOnly != "":
			case e == "openai":
				gor.Pending = append(gor.Pending, contract.Pending{Name: s.Name, Engine: e, Why: "building the brain: voqalize: not implemented"})
			default:
				gor.Runs = append(gor.Runs, unit(s.Name, e))
			}
		}
	}
	return &Inputs{Contract: scripts, ContractPython: py, ContractGo: gor, ContractPins: map[string]contract.Run{}}
}

func analyzeOnly(in *Inputs) *Result {
	r := &Result{}
	analyzeContract(in, r, func(layer int, class, id, format string, args ...any) {
		r.Problems = append(r.Problems, Problem{Layer: layer, Class: class, ID: id, Msg: format})
	})
	return r
}

func TestContractClean(t *testing.T) {
	r := analyzeOnly(contractInputs(t))
	if len(r.Problems) != 0 {
		t.Fatalf("problems: %v", r.Problems)
	}
	n := len(contract.Tests) + 1
	if got := r.ContractCounts; got[CaseSame] != n || got[CasePending] != n || got[CaseNA] != 2 {
		t.Fatalf("counts = %v", got)
	}
	sec := contractSection(r)
	if !strings.Contains(strings.Join(sec.lines, "\n"), "pending") || len(sec.notes) != 2 {
		t.Fatalf("section = %+v", sec)
	}
}

func TestContractErrors(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(in *Inputs)
		class string
		id    string
	}{
		{"go differs", func(in *Inputs) {
			in.ContractGo.Runs[0].Steps[1].Context = []string{"user: hello"}
		}, ClassContractDiffers, "a.gemini"},
		{"python fails", func(in *Inputs) {
			in.ContractPython.Runs[0].Steps[1].Frames = nil
		}, ClassContractPythonFails, "a.gemini"},
		{"missing go", func(in *Inputs) { in.ContractGo.Runs = in.ContractGo.Runs[1:] }, ClassContractMissing, "a.gemini"},
		{"stale go", func(in *Inputs) {
			in.ContractGo.Runs = append(in.ContractGo.Runs, contract.Run{Name: "zz", Engine: "gemini"})
		}, ClassContractStale, "zz.gemini"},
		{"go ran python only", func(in *Inputs) {
			in.ContractGo.Runs = append(in.ContractGo.Runs, contract.Run{Name: "p", Engine: "gemini"})
		}, ClassContractStale, "p.gemini"},
		{"test gap", func(in *Inputs) {
			in.Contract = slices.DeleteFunc(in.Contract, func(s contract.Script) bool { return s.Test == contract.Tests[3] })
		}, ClassContractTestGap, contract.Tests[3]},
		{"go_differs without pin", func(in *Inputs) {
			in.Contract[0].GoDiffers = map[string]string{"gemini": "Open finding: a reason"}
			in.ContractGo.Runs[0].Steps[1].Context = nil
		}, ClassContractPinMissing, "a.gemini"},
		{"go_differs but same", func(in *Inputs) {
			in.Contract[0].GoDiffers = map[string]string{"gemini": "Open finding: a reason"}
		}, ClassContractSameExempt, "a.gemini"},
		{"stale pin", func(in *Inputs) {
			in.ContractPins["a.gemini"] = contract.Run{Name: "a", Engine: "gemini"}
		}, ClassContractPinStale, "a.gemini"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := contractInputs(t)
			tc.edit(in)
			r := analyzeOnly(in)
			if !slices.Contains(classes(r)[tc.class], tc.id) {
				t.Fatalf("want %s %s; problems: %v", tc.class, tc.id, r.Problems)
			}
		})
	}
}

// A go_differs engine whose Go run is exactly its pin is exempt, and a run
// that moves off the pin is an error.
func TestContractPinned(t *testing.T) {
	in := contractInputs(t)
	in.Contract[0].GoDiffers = map[string]string{"gemini": "Open finding: a reason"}
	in.ContractGo.Runs[0].Steps[1].Context = []string{"user: hello"}
	pin := in.ContractGo.Runs[0]
	pin.Steps = slices.Clone(pin.Steps)
	in.ContractPins["a.gemini"] = pin
	r := analyzeOnly(in)
	if len(r.Problems) != 0 || r.ContractCounts[CaseExempt] != 1 || len(r.ContractNotes) != 1 {
		t.Fatalf("problems %v counts %v notes %v", r.Problems, r.ContractCounts, r.ContractNotes)
	}
	in.ContractGo.Runs[0].Steps[1].Context = []string{"user: bye"}
	r = analyzeOnly(in)
	if !slices.Contains(classes(r)[ClassContractPinDiffers], "a.gemini") {
		t.Fatalf("problems: %v", r.Problems)
	}
}
