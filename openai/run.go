package openai

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/pyunicode"
)

// arguments is a call's arguments, checked (Python's _portable.arguments):
// the model's text when it is a JSON object ("" reads as {}), else an error,
// which the voice core returns to the model as the call's error. The text is
// read as Python's json.loads reads it, and the error says what Python's
// says ("Expecting value: line 1 column 1 (char 0)", "arguments must be a
// JSON object, got '[1]'").
func arguments(raw string) (json.RawMessage, error) {
	text := raw
	if text == "" {
		text = "{}"
	}
	v, err := pyjson.Parse([]byte(text))
	if err != nil {
		return nil, decodeError(text, err)
	}
	if _, ok := v.(pyjson.Object); !ok {
		return nil, fmt.Errorf("arguments must be a JSON object, got %s", pyunicode.Repr(raw))
	}
	return json.RawMessage(text), nil
}

var pyjsonError = regexp.MustCompile(`^pyjson: (.*): char (\d+)$`)

// decodeError is Python's json.JSONDecodeError text for err, a pyjson error
// at a byte offset of text: "<msg>: line <l> column <c> (char <n>)", counted
// in code points as Python counts.
func decodeError(text string, err error) error {
	m := pyjsonError.FindStringSubmatch(err.Error())
	if m == nil {
		return err
	}
	msg := m[1]
	at, _ := strconv.Atoi(m[2])
	// Where Python's scanner puts the error, from where pyjson stopped.
	switch msg {
	case "Unterminated string":
		msg, at = "Unterminated string starting at", openQuote(text)
	case "Invalid control character":
		msg = "Invalid control character at"
	case `Invalid \escape`:
		at-- // the backslash
	case `Invalid \uXXXX escape`:
		if at < len(text) && text[at] == '\\' {
			at++ // the u of a second escape
		} else {
			at-- // the u
		}
	}
	at = max(0, min(at, len(text)))
	before := text[:at]
	pos := utf8.RuneCountInString(before)
	line := strings.Count(before, "\n") + 1
	col := pos + 1
	if nl := strings.LastIndexByte(before, '\n'); nl >= 0 {
		col = pos - utf8.RuneCountInString(before[:nl])
	}
	return fmt.Errorf("%s: line %d column %d (char %d)", msg, line, col, pos)
}

// openQuote is the byte offset of the quote that opens the string text ends
// inside.
func openQuote(text string) int {
	start, in := len(text), false
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case !in && c == '"':
			start, in = i, true
		case in && c == '\\':
			i++
		case in && c == '"':
			in = false
		}
	}
	return start
}

// output is a function response as the JSON text the model reads (Python's
// _portable.output, pydantic_core's to_json(response, fallback=str)):
// compact, non-ASCII written as itself, a struct (Python's model) by its json
// tags in declaration order, floats as pydantic-core writes them ("1e+20",
// "0.00001", "1e-7"), NaN and ±Inf as NaN/Infinity except below a struct,
// where a model's fields write them as null. A value JSON cannot hold is
// written as its fmt.Sprint text, as Python falls back to str.
//
// Residue against pydantic: a Go map's keys come sorted, where a Python dict
// keeps its insertion order (a struct keeps its field order); fallback=str
// applies per response key here, per value in Python.
func output(response map[string]any) string {
	opts := pyjson.TreeOptions{ModelNonFiniteNull: true}
	tree, err := pyjson.ToTreeWith(response, opts)
	if err != nil {
		safe := make(map[string]any, len(response))
		for k, v := range response {
			if _, err := pyjson.ToTreeWith(v, opts); err != nil {
				v = fmt.Sprint(v)
			}
			safe[k] = v
		}
		if tree, err = pyjson.ToTreeWith(safe, opts); err != nil {
			return "{}"
		}
	}
	b, err := pyjson.DumpWith(tree, pyjson.DumpOptions{Compact: true, NoASCII: true, PydanticFloats: true})
	if err != nil {
		return "{}"
	}
	return string(b)
}
