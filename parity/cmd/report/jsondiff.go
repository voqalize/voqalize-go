package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// maxDiffPaths caps how many differing JSON paths a detail names.
const maxDiffPaths = 8

// jsonObject is a parsed JSON object (key order is not compared).
type jsonObject map[string]any

// parseJSON parses one JSON value strictly: numbers stay exact
// (json.Number), a duplicate object key is an error, and nothing may follow
// the value.
func parseJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := parseValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("trailing data after JSON value")
	}
	return v, nil
}

func parseValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := jsonObject{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k := kt.(string)
				if _, dup := obj[k]; dup {
					return nil, fmt.Errorf("duplicate key %q", k)
				}
				v, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				obj[k] = v
			}
			if _, err := dec.Token(); err != nil { // '}'
				return nil, err
			}
			return obj, nil
		case '[':
			arr := []any{}
			for dec.More() {
				v, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
			if _, err := dec.Token(); err != nil { // ']'
				return nil, err
			}
			return arr, nil
		}
		return nil, fmt.Errorf("unexpected %v", t)
	default: // nil, bool, string, json.Number
		return tok, nil
	}
}

// diffJSON returns the JSON paths where got differs from want, each with
// both values ("" when equal). Objects compare by key regardless of order,
// arrays by position, numbers by exact value (1 equals 1.0).
func diffJSON(got, want any) string {
	var paths []string
	diffValue("$", got, want, &paths)
	if len(paths) == 0 {
		return ""
	}
	n := len(paths)
	if n > maxDiffPaths {
		paths = append(paths[:maxDiffPaths], fmt.Sprintf("and %d more", n-maxDiffPaths))
	}
	return strings.Join(paths, "; ")
}

func diffValue(path string, got, want any, out *[]string) {
	switch w := want.(type) {
	case jsonObject:
		g, ok := got.(jsonObject)
		if !ok {
			break
		}
		keys := map[string]bool{}
		for k := range w {
			keys[k] = true
		}
		for k := range g {
			keys[k] = true
		}
		for _, k := range sortedKeys(keys) {
			p := path + jsonKey(k)
			gv, gok := g[k]
			wv, wok := w[k]
			switch {
			case !gok:
				*out = append(*out, fmt.Sprintf("%s: missing in Go, want %s", p, jsonText(wv)))
			case !wok:
				*out = append(*out, fmt.Sprintf("%s: got %s, not in Python", p, jsonText(gv)))
			default:
				diffValue(p, gv, wv, out)
			}
		}
		return
	case []any:
		g, ok := got.([]any)
		if !ok {
			break
		}
		for i := 0; i < max(len(g), len(w)); i++ {
			p := fmt.Sprintf("%s[%d]", path, i)
			switch {
			case i >= len(g):
				*out = append(*out, fmt.Sprintf("%s: missing in Go, want %s", p, jsonText(w[i])))
			case i >= len(w):
				*out = append(*out, fmt.Sprintf("%s: got %s, not in Python", p, jsonText(g[i])))
			default:
				diffValue(p, g[i], w[i], out)
			}
		}
		return
	case json.Number:
		if g, ok := got.(json.Number); ok && numbersEqual(g, w) {
			return
		}
	default: // nil, bool, string
		if got == want {
			return
		}
	}
	*out = append(*out, fmt.Sprintf("%s: got %s, want %s", path, jsonText(got), jsonText(want)))
}

func numbersEqual(a, b json.Number) bool {
	x, okx := new(big.Rat).SetString(string(a))
	y, oky := new(big.Rat).SetString(string(b))
	if !okx || !oky {
		return a == b
	}
	return x.Cmp(y) == 0
}

var identKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func jsonKey(k string) string {
	if identKey.MatchString(k) {
		return "." + k
	}
	return "[" + strconv.Quote(k) + "]"
}

// jsonText renders a parsed value compactly (object keys sorted), cut to a
// readable length.
func jsonText(v any) string {
	var b strings.Builder
	writeJSON(&b, v)
	s := b.String()
	if r := []rune(s); len(r) > 60 {
		s = string(r[:57]) + "..."
	}
	return s
}

func writeJSON(b *strings.Builder, v any) {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(t))
	case json.Number:
		b.WriteString(string(t))
	case string:
		q, _ := json.Marshal(t)
		b.Write(q)
	case []any:
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSON(b, e)
		}
		b.WriteByte(']')
	case jsonObject:
		b.WriteByte('{')
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			q, _ := json.Marshal(k)
			b.Write(q)
			b.WriteByte(':')
			writeJSON(b, t[k])
		}
		b.WriteByte('}')
	}
}

// isObject reports whether raw is a JSON object (after leading space).
func isObject(raw json.RawMessage) bool {
	t := bytes.TrimLeft(raw, " \t\r\n")
	return len(t) > 0 && t[0] == '{'
}

// isNull reports whether raw is the JSON literal null.
func isNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}
