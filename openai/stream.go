package openai

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v4/responses"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/pyunicode"
	"github.com/voqalize/voqalize-go/voice"
)

// chunkOf reads one stream event (Python's match in
// OpenAIBrain._model_stream): ok false for an event that carries nothing the
// core reads; an error for a failed response or an error event.
func chunkOf(ev responses.ResponseStreamEventUnion) (chunk voice.ModelChunk, ok bool, err error) {
	switch ev.Type {
	case "response.output_text.delta", "response.refusal.delta":
		if ev.Delta == "" {
			return chunk, false, nil
		}
		p := &part{kind: kindText, text: ev.Delta}
		return voice.ModelChunk{Parts: []voice.ModelPart{{Kind: voice.KindText, Raw: p, Text: ev.Delta}}}, true, nil
	case "response.output_item.done":
		switch ev.Item.Type {
		case "function_call":
			call := ev.Item.AsFunctionCall()
			p := &part{kind: kindCall, callID: call.CallID, name: call.Name, arguments: call.Arguments}
			return voice.ModelChunk{Parts: []voice.ModelPart{{Kind: voice.KindCall, Raw: p, Call: p}}}, true, nil
		case "reasoning":
			raw, err := reasoningItem(ev.Item.RawJSON())
			if err != nil {
				return chunk, false, err
			}
			p := &part{kind: kindReasoning, raw: raw}
			return voice.ModelChunk{Parts: []voice.ModelPart{{Kind: voice.KindThought, Raw: p}}}, true, nil
		}
		return chunk, false, nil
	case "response.completed", "response.incomplete":
		return voice.ModelChunk{Finished: true, Usage: usageOf(ev.Response.Usage.RawJSON())}, true, nil
	case "response.failed":
		return chunk, false, errors.New("OpenAI response failed: " + modelRepr(ev.Response.Error.RawJSON(), responseError))
	case "error":
		return chunk, false, errors.New("OpenAI stream error: " + ev.Message)
	}
	return chunk, false, nil
}

// ─── Usage ───────────────────────────────────────────────────────────────────

type usageJSON struct {
	InputTokens        *int64 `json:"input_tokens"`
	InputTokensDetails *struct {
		CachedTokens     *int64 `json:"cached_tokens"`
		CacheWriteTokens *int64 `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	OutputTokens        *int64 `json:"output_tokens"`
	OutputTokensDetails *struct {
		ReasoningTokens *int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

// usageOf is Python's _usage: OpenAI's counts in the voice core's names, nil
// when the response reports none. output_tokens includes the reasoning,
// which is counted apart here. A count the response leaves out (or sends as
// null) is nil.
func usageOf(raw string) *voice.ModelUsage {
	var u *usageJSON
	if raw == "" || json.Unmarshal([]byte(raw), &u) != nil || u == nil {
		return nil
	}
	out := &voice.ModelUsage{Input: u.InputTokens}
	if d := u.InputTokensDetails; d != nil {
		out.CachedInput, out.CacheWrite = d.CachedTokens, d.CacheWriteTokens
	}
	if d := u.OutputTokensDetails; d != nil {
		out.Reasoning = d.ReasoningTokens
	}
	if u.OutputTokens != nil {
		n := *u.OutputTokens
		if out.Reasoning != nil {
			n -= *out.Reasoning
		}
		out.Output = &n
	}
	return out
}

// ─── Python's view of the API's models ───────────────────────────────────────

// model is one of the openai package's pydantic models, as far as this layer
// renders one the way Python does: its declared fields in order, and for a
// field holding a model (or a list of them), that model.
type model struct {
	name   string
	fields []field
}

type field struct {
	name string
	of   *model
}

var (
	responseError = &model{name: "ResponseError", fields: []field{
		{name: "code"}, {name: "message"},
		{name: "misalignment", of: &model{name: "Misalignment", fields: []field{
			{name: "detailed_explanation"}, {name: "error_type"}, {name: "review_target"},
			{name: "steer", of: &model{name: "MisalignmentSteer", fields: []field{{name: "message"}}}},
		}}},
		{name: "param"}, {name: "type"},
	}}
	reasoningModel = &model{name: "ResponseReasoningItem", fields: []field{
		{name: "id"},
		{name: "summary", of: &model{name: "Summary", fields: []field{{name: "text"}, {name: "type"}}}},
		{name: "type"},
		{name: "content", of: &model{name: "Content", fields: []field{{name: "text"}, {name: "type"}}}},
		{name: "encrypted_content"},
		{name: "status"},
	}}
)

// reasoningItem is a reasoning output item as Python keeps it:
// item.model_dump(exclude_none=True, mode="json") without "status" — the
// declared fields in order, then the rest as they came, each member whose
// value is null left out (inside the item, its summary and content; not
// inside a value the model does not declare).
func reasoningItem(raw string) (json.RawMessage, error) {
	tree, err := pyjson.Parse([]byte(raw))
	if err != nil {
		return nil, fmt.Errorf("openai: reasoning item: %w", err)
	}
	obj, _ := dump(tree, reasoningModel).(pyjson.Object)
	kept := obj[:0:0]
	for _, m := range obj {
		if m.Key != "status" {
			kept = append(kept, m)
		}
	}
	b, err := pyjson.DumpWith(kept, pyjson.DumpOptions{Compact: true, NoASCII: true})
	if err != nil {
		return nil, fmt.Errorf("openai: reasoning item: %w", err)
	}
	return json.RawMessage(b), nil
}

// dump is model_dump(exclude_none=True) of v read as m.
func dump(v any, m *model) any {
	switch v := v.(type) {
	case pyjson.Object:
		var out pyjson.Object
		for _, f := range m.fields {
			if x, ok := v.Get(f.name); ok && x != nil {
				if f.of != nil {
					x = dump(x, f.of)
				}
				out = append(out, pyjson.Member{Key: f.name, Value: x})
			}
		}
		for _, mem := range v {
			if !m.declares(mem.Key) && mem.Value != nil {
				out = append(out, mem)
			}
		}
		if out == nil {
			out = pyjson.Object{}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = dump(x, m)
		}
		return out
	}
	return v
}

func (m *model) declares(key string) bool {
	for _, f := range m.fields {
		if f.name == key {
			return true
		}
	}
	return false
}

// modelRepr is str() of the model m the JSON text raw holds, as the openai
// package writes one (its str is its repr): Name(field=value, …), every
// declared field in order (None when absent), then the rest as they came.
// Empty or null text is None.
func modelRepr(raw string, m *model) string {
	if raw == "" {
		return "None"
	}
	tree, err := pyjson.Parse([]byte(raw))
	if err != nil {
		return "None"
	}
	return reprAs(tree, m)
}

func reprAs(v any, m *model) string {
	obj, ok := v.(pyjson.Object)
	if !ok || m == nil {
		if list, ok := v.([]any); ok && m != nil {
			items := make([]string, len(list))
			for i, x := range list {
				items[i] = reprAs(x, m)
			}
			return "[" + strings.Join(items, ", ") + "]"
		}
		return repr(v)
	}
	var args []string
	for _, f := range m.fields {
		x, _ := obj.Get(f.name)
		args = append(args, f.name+"="+reprAs(x, f.of))
	}
	for _, mem := range obj {
		if !m.declares(mem.Key) {
			args = append(args, mem.Key+"="+repr(mem.Value))
		}
	}
	return m.name + "(" + strings.Join(args, ", ") + ")"
}

// repr is Python's repr of a json.loads value.
func repr(v any) string {
	switch v := v.(type) {
	case nil:
		return "None"
	case bool:
		if v {
			return "True"
		}
		return "False"
	case string:
		return pyunicode.Repr(v)
	case pyjson.Number:
		switch v {
		case "NaN":
			return "nan"
		case "Infinity":
			return "inf"
		case "-Infinity":
			return "-inf"
		}
		return string(v)
	case []any:
		items := make([]string, len(v))
		for i, x := range v {
			items[i] = repr(x)
		}
		return "[" + strings.Join(items, ", ") + "]"
	case pyjson.Object:
		items := make([]string, len(v))
		for i, m := range v {
			items[i] = pyunicode.Repr(m.Key) + ": " + repr(m.Value)
		}
		return "{" + strings.Join(items, ", ") + "}"
	}
	return fmt.Sprint(v)
}
