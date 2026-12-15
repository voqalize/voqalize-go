package gemini

import (
	"strings"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/pyunicode"
	"github.com/voqalize/voqalize-go/internal/voicehook"
)

func init() {
	voicehook.Register(func(brain any) ([]string, bool) {
		b, ok := brain.(*GeminiBrain)
		if !ok || b == nil {
			return nil, false
		}
		return voicehook.Context(b.core)
	})
}

// RenderTurn is voicehook.TurnRenderer: one turn in
// tests/contract/engines.py's GeminiEngine.context form, one line per part.
// The core calls it with its lock held.
func (p *provider) RenderTurn(turn any) []string {
	c, ok := turn.(*genai.Content)
	if !ok || c == nil {
		return nil
	}
	return renderContext([]*genai.Content{c})
}

// renderContext is GeminiEngine.context: the conversation as
// "kind: what-is-in-it", one line per part.
func renderContext(contents []*genai.Content) []string {
	out := []string{}
	for _, c := range contents {
		if c == nil {
			continue
		}
		kind := "model"
		if c.Role == "user" {
			kind = "user"
		}
		if len(c.Parts) == 0 {
			// An entry emptied by reconciliation and not removed.
			out = append(out, kind+": ")
		}
		for _, part := range c.Parts {
			switch {
			case part == nil:
			case part.Text != "":
				out = append(out, kind+": "+part.Text)
			case part.FunctionCall != nil:
				args := map[string]any{}
				if part.FunctionCall.Args != nil {
					args = part.FunctionCall.Args
				}
				out = append(out, "call: "+part.FunctionCall.Name+dumpSorted(args))
			case part.FunctionResponse != nil:
				body := part.FunctionResponse.Response
				got, ok := body["error"]
				if !ok {
					got = body["result"]
				}
				out = append(out, "result: "+part.FunctionResponse.Name+" -> "+pyStr(got))
			}
		}
	}
	return out
}

// dumpSorted is json.dumps(v, sort_keys=True).
func dumpSorted(v any) string {
	tree, err := pyjson.ToTree(v)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	b, err := pyjson.DumpWith(tree, pyjson.DumpOptions{SortKeys: true})
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(b)
}

// pyStr is Python's str() of a tool's result as the model reads it back: a
// string as itself, anything else as Python writes the JSON value it is
// (repr of a dict or list, True/False/None).
func pyStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	tree, err := pyjson.ToTree(v)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	var b strings.Builder
	pyRepr(&b, tree)
	return b.String()
}

func pyRepr(b *strings.Builder, v any) {
	switch x := v.(type) {
	case nil:
		b.WriteString("None")
	case bool:
		if x {
			b.WriteString("True")
		} else {
			b.WriteString("False")
		}
	case string:
		b.WriteString(pyunicode.Repr(x))
	case pyjson.Number:
		switch x {
		case "NaN":
			b.WriteString("nan")
		case "Infinity":
			b.WriteString("inf")
		case "-Infinity":
			b.WriteString("-inf")
		default:
			b.WriteString(string(x))
		}
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteString(", ")
			}
			pyRepr(b, e)
		}
		b.WriteByte(']')
	case pyjson.Object:
		b.WriteByte('{')
		for i, m := range x {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(pyunicode.Repr(m.Key))
			b.WriteString(": ")
			pyRepr(b, m.Value)
		}
		b.WriteByte('}')
	default:
		b.WriteString("<?>")
	}
}
