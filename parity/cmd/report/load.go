package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/voqalize/voqalize-go/parity/internal/calltrace"
	"github.com/voqalize/voqalize-go/parity/internal/cases"
	"github.com/voqalize/voqalize-go/parity/internal/contract"
	"github.com/voqalize/voqalize-go/parity/internal/stagecases"
)

// Surface is python.json or go.json (see parity/CONTRACT.md, "Surface JSON").
type Surface struct {
	Language string        `json:"language"`
	Source   string        `json:"source"`
	Items    []SurfaceItem `json:"items"`
}

// SurfaceItem is one public name of an SDK.
type SurfaceItem struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Parent    *string  `json:"parent"`
	Signature string   `json:"signature"`
	Value     *string  `json:"value,omitempty"`
	Aliases   []string `json:"aliases,omitempty"`
}

// SurfaceMap is parity/surface.yaml.
type SurfaceMap struct {
	Python         string                     `yaml:"python"`
	GoldenRequired bool                       `yaml:"golden_required"`
	Items          map[string]Entry           `yaml:"items"`
	GoOnly         map[string]GoOnly          `yaml:"go_only"`
	Golden         map[string]GoldenExemption `yaml:"golden"`
}

// GoldenExemption excuses one part of a golden case (surface.yaml golden:).
type GoldenExemption struct {
	Part   string `yaml:"part"`   // encode, decode or both
	Status string `yaml:"status"` // not_in_go or differs
	Reason string `yaml:"reason"`
}

// Entry is one surface.yaml item: how a Python name maps to Go.
type Entry struct {
	Status string `yaml:"status"`
	Phase  *int   `yaml:"phase"`
	Go     string `yaml:"go"`
	Reason string `yaml:"reason"`
	KindOK string `yaml:"kind_ok"` // why a kind mismatch is right
}

// GoOnly is a Go name with no Python counterpart.
type GoOnly struct {
	Reason string `yaml:"reason"`
}

// Golden is parity/golden/frames.json.
type Golden struct {
	Source string       `json:"source"`
	Cases  []GoldenCase `json:"cases"`
}

// GoldenCase is one wire frame encoded by Python's WireSerializer, or, when
// DecodeOnly, bytes Python only decodes (with what it decodes them to).
type GoldenCase struct {
	Name      string          `json:"name"`
	Direction string          `json:"direction"`
	Frame     string          `json:"frame"`
	Fields    json.RawMessage `json:"fields"`
	Hex       string          `json:"hex"`

	// Decoded is, on a round-trip case, what strict deserialize returns for
	// hex, in the expect convention.
	Decoded json.RawMessage `json:"decoded"`

	// Decode-only cases (see CONTRACT.md, "Golden frames").
	DecodeOnly         bool            `json:"decode_only"`
	Expect             json.RawMessage `json:"expect"`
	ExpectError        *string         `json:"expect_error"`
	ExpectLenient      json.RawMessage `json:"expect_lenient"`
	ExpectLenientError *string         `json:"expect_lenient_error"`
}

// GoResults is parity/golden/go-results.json, written by a Go test.
type GoResults struct {
	Cases []GoResult `json:"cases"`

	// Schema lists what is wrong with the file's top-level object (a key
	// other than "cases", a repeated key). It is a golden schema error, not a
	// load failure, so the report is still written.
	Schema []string `json:"-"`
}

// GoResult is what the Go codec did with one golden case. It holds no
// verdict: the report compares it with frames.json. A nil RawMessage means
// the key is absent; "null" means it is present with value null.
type GoResult struct {
	Name           string          `json:"name"`
	Hex            *string         `json:"hex"`             // Go's encoding (round-trip cases)
	Decoded        json.RawMessage `json:"decoded"`         // Go's strict decode; null = none
	Error          *string         `json:"error"`           // Go's strict decode error
	DecodedLenient json.RawMessage `json:"decoded_lenient"` // null = skipped
	ErrorLenient   *string         `json:"error_lenient"`

	// Schema lists unknown and repeated keys of this case's object: golden
	// schema errors (the case is then not compared), not load failures.
	Schema []string `json:"-"`
}

// goResultKeys are the keys a go-results.json case may have.
var goResultKeys = map[string]bool{
	"name": true, "hex": true, "decoded": true, "error": true, "decoded_lenient": true, "error_lenient": true,
}

// UnmarshalJSON decodes the file's object, recording unknown and repeated
// keys in Schema instead of failing.
func (r *GoResults) UnmarshalJSON(b []byte) error {
	type fields GoResults
	var f fields
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	keys, err := objectKeys(b)
	if err != nil {
		return err
	}
	f.Schema = keyProblems(keys, map[string]bool{"cases": true})
	*r = GoResults(f)
	return nil
}

// UnmarshalJSON decodes one case, recording unknown and repeated keys in
// Schema instead of failing.
func (g *GoResult) UnmarshalJSON(b []byte) error {
	type fields GoResult
	var f fields
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	keys, err := objectKeys(b)
	if err != nil {
		return err
	}
	f.Schema = keyProblems(keys, goResultKeys)
	*g = GoResult(f)
	return nil
}

// objectKeys returns the keys of the JSON object b, in order, repeats
// included.
func objectKeys(b []byte) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil {
		return nil, err
	} else if tok != json.Delim('{') {
		return nil, fmt.Errorf("want a JSON object, got %v", tok)
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

// keyProblems describes the keys not in allowed, and the repeated ones.
func keyProblems(keys []string, allowed map[string]bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range keys {
		switch {
		case seen[k]:
			out = append(out, fmt.Sprintf("repeated key %q", k))
		case !allowed[k]:
			out = append(out, fmt.Sprintf("unknown key %q", k))
		}
		seen[k] = true
	}
	return out
}

// Inputs are all files the report reads. GoResults is nil when the file
// does not exist yet.
type Inputs struct {
	Python    *Surface
	Go        *Surface
	Map       *SurfaceMap
	Golden    *Golden
	GoResults *GoResults
	// Cases are parity/cases/*.json (layer 3); nil when not read.
	Cases []cases.Case
	// CasesPython and CasesGo are the runners' results; nil when absent.
	CasesPython, CasesGo *cases.Results
	// CasesPins are the pinned Go results of go_differs cases
	// (parity/cases/go_differs/<name>.json), by case name.
	CasesPins map[string]cases.Result
	// Stage are parity/stage/cases/*.json (layer 3s); nil when not read.
	Stage []stagecases.Case
	// StagePython and StageGo are the runners' results; nil when absent.
	StagePython, StageGo *stagecases.Results
	// StagePins are the pinned Go results of go_differs Stage cases.
	StagePins map[string]stagecases.Result
	// Calls is parity/calls/results.json (layer 4); nil when absent.
	Calls *calltrace.Results
	// Contract are parity/contract/*.json (layer 5); nil when not read.
	Contract []contract.Script
	// ContractPython and ContractGo are the runners' results; nil when absent.
	ContractPython, ContractGo *contract.Results
	// ContractPins are the pinned Go runs of go_differs engines, by
	// "<script>.<engine>".
	ContractPins map[string]contract.Run
}

// Paths names the input files.
type Paths struct {
	Python, Go, Surface, Golden, GoResults, Calls string
	// Layer 3: the case directory ("" = do not read layer 3) and the two
	// results files (absent = that runner did not run).
	Cases, CasesPython, CasesGo string
	// Layer 3s: the Stage case directory ("" = do not read layer 3s) and the
	// two results files.
	Stage, StagePython, StageGo string
	// Layer 5: the contract script directory ("" = do not read layer 5) and
	// the two results files.
	Contract, ContractPython, ContractGo string
}

func loadInputs(p Paths) (*Inputs, error) {
	var in Inputs
	var err error
	if in.Python, err = loadSurface(p.Python); err != nil {
		return nil, err
	}
	if in.Go, err = loadSurface(p.Go); err != nil {
		return nil, err
	}
	if in.Map, err = loadSurfaceMap(p.Surface); err != nil {
		return nil, err
	}
	if in.Golden, err = loadGolden(p.Golden); err != nil {
		return nil, err
	}
	if in.GoResults, err = loadGoResults(p.GoResults); err != nil {
		return nil, err
	}
	if p.Cases != "" {
		if in.Cases, err = cases.Load(p.Cases); err != nil {
			return nil, err
		}
		if in.CasesPython, err = cases.LoadResults(p.CasesPython); err != nil {
			return nil, err
		}
		if in.CasesGo, err = cases.LoadResults(p.CasesGo); err != nil {
			return nil, err
		}
		if in.CasesPins, err = cases.LoadPins(filepath.Join(p.Cases, cases.PinDir)); err != nil {
			return nil, err
		}
	}
	if p.Stage != "" {
		if in.Stage, err = stagecases.Load(p.Stage); err != nil {
			return nil, err
		}
		if in.StagePython, err = stagecases.LoadResults(p.StagePython); err != nil {
			return nil, err
		}
		if in.StageGo, err = stagecases.LoadResults(p.StageGo); err != nil {
			return nil, err
		}
		if in.StagePins, err = stagecases.LoadPins(filepath.Join(p.Stage, stagecases.PinDir)); err != nil {
			return nil, err
		}
	}
	if p.Contract != "" {
		if in.Contract, err = contract.Load(p.Contract); err != nil {
			return nil, err
		}
		if in.ContractPython, err = contract.LoadResults(p.ContractPython); err != nil {
			return nil, err
		}
		if in.ContractGo, err = contract.LoadResults(p.ContractGo); err != nil {
			return nil, err
		}
		if in.ContractPins, err = contract.LoadPins(filepath.Join(p.Contract, contract.PinDir)); err != nil {
			return nil, err
		}
	}
	if p.Calls != "" {
		in.Calls, err = calltrace.LoadResults(p.Calls)
		if errors.Is(err, fs.ErrNotExist) {
			in.Calls, err = nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	return &in, nil
}

func decodeJSONFile(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("%s: trailing data after JSON value", path)
	}
	return nil
}

func loadSurface(path string) (*Surface, error) {
	var s Surface
	if err := decodeJSONFile(path, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func loadGolden(path string) (*Golden, error) {
	var g Golden
	if err := decodeJSONFile(path, &g); err != nil {
		return nil, err
	}
	return &g, nil
}

func loadGoResults(path string) (*GoResults, error) {
	var r GoResults
	err := decodeJSONFile(path, &r)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func loadSurfaceMap(path string) (*SurfaceMap, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseSurfaceMap(path, b)
}

// parseSurfaceMap decodes surface.yaml strictly: unknown keys, duplicate
// keys and more than one YAML document are errors.
func parseSurfaceMap(name string, b []byte) (*SurfaceMap, error) {
	var m SurfaceMap
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s: empty file", name)
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	var more yaml.Node
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, fmt.Errorf("%s: after the first YAML document: %w", name, err)
		}
		return nil, fmt.Errorf("%s: more than one YAML document (line %d); the file must be exactly one", name, more.Line)
	}
	if m.Items == nil {
		m.Items = map[string]Entry{}
	}
	if m.GoOnly == nil {
		m.GoOnly = map[string]GoOnly{}
	}
	if m.Golden == nil {
		m.Golden = map[string]GoldenExemption{}
	}
	return &m, nil
}
