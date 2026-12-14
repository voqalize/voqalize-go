package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"gopkg.in/yaml.v3"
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
	Python string            `yaml:"python"`
	Items  map[string]Entry  `yaml:"items"`
	GoOnly map[string]GoOnly `yaml:"go_only"`
}

// Entry is one surface.yaml item: how a Python name maps to Go.
type Entry struct {
	Status string `yaml:"status"`
	Phase  *int   `yaml:"phase"`
	Go     string `yaml:"go"`
	Reason string `yaml:"reason"`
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
}

// GoResult is the Go codec's verdict on one golden case.
type GoResult struct {
	Name   string `json:"name"`
	Encode string `json:"encode,omitempty"` // absent for decode-only cases
	Decode string `json:"decode"`
	Detail string `json:"detail,omitempty"`
}

// Inputs are all files the report reads. GoResults is nil when the file
// does not exist yet.
type Inputs struct {
	Python    *Surface
	Go        *Surface
	Map       *SurfaceMap
	Golden    *Golden
	GoResults *GoResults
}

// Paths names the input files.
type Paths struct {
	Python, Go, Surface, Golden, GoResults string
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

// parseSurfaceMap decodes surface.yaml strictly: unknown keys and duplicate
// keys are errors.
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
	if m.Items == nil {
		m.Items = map[string]Entry{}
	}
	if m.GoOnly == nil {
		m.GoOnly = map[string]GoOnly{}
	}
	return &m, nil
}
