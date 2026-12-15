package openai

import (
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/voicehook"
)

// An *OpenAIBrain's context is its core's, which renders each turn through
// the provider's RenderTurn.
func init() {
	voicehook.Register(func(brain any) ([]string, bool) {
		b, ok := brain.(*OpenAIBrain)
		if !ok || b == nil || b.core == nil {
			return nil, false
		}
		return voicehook.Context(b.core)
	})
}

// RenderTurn renders one turn of the context in tests/contract/engines.py's
// Engine.context form, as its Gemini engine renders Gemini's (the voice
// core's renderer calls it, turn by turn): a user turn (and a results turn,
// on the user's side as Gemini's is) as "user", a model turn as "model"; a
// turn with no parts as "<kind>: "; a text part with words as
// "<kind>: <text>"; a call as "call: <name><json.dumps(args,
// sort_keys=True)>"; a result as "result: <name> -> <error or result>";
// reasoning not at all.
func (p *provider) RenderTurn(x any) []string {
	t := x.(*turn)
	kind := "model"
	if t.role == "user" || t.role == "results" {
		kind = "user"
	}
	if len(t.parts) == 0 {
		return []string{kind + ": "}
	}
	var out []string
	for _, pt := range t.parts {
		switch pt.kind {
		case kindText:
			if pt.text != "" {
				out = append(out, kind+": "+pt.text)
			}
		case kindCall:
			out = append(out, "call: "+pt.name+renderArgs(pt.arguments))
		case kindCallOutput:
			out = append(out, "result: "+pt.name+" -> "+renderResult(pt.output))
		}
	}
	return out
}

// renderArgs is json.dumps(args or {}, sort_keys=True) of a call's
// arguments; text that is not JSON is dumped as the string it is.
func renderArgs(text string) string {
	var v any = pyjson.Object{}
	if text != "" {
		parsed, err := pyjson.Parse([]byte(text))
		switch {
		case err != nil:
			v = text
		case !empty(parsed):
			v = parsed
		}
	}
	b, err := pyjson.DumpWith(v, pyjson.DumpOptions{SortKeys: true})
	if err != nil {
		return text
	}
	return string(b)
}

// empty is Python's falsiness of a json.loads value, for "args or {}".
func empty(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case bool:
		return !v
	case string:
		return v == ""
	case pyjson.Object:
		return len(v) == 0
	case []any:
		return len(v) == 0
	case pyjson.Number:
		f, err := v.Float64()
		return err == nil && f == 0
	}
	return false
}

// renderResult is str(body.get("error", body.get("result"))) of a response's
// JSON text.
func renderResult(text string) string {
	body, err := pyjson.Parse([]byte(text))
	if err != nil {
		return text
	}
	obj, _ := body.(pyjson.Object)
	got, ok := obj.Get("error")
	if !ok {
		got, _ = obj.Get("result")
	}
	if s, ok := got.(string); ok {
		return s
	}
	return repr(got)
}
