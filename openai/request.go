package openai

import (
	"encoding/json"
	"strings"

	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"

	"github.com/voqalize/voqalize-go/voice"
)

// arguments returns one Responses API request's body (Python's
// OpenAIBrain._arguments). "stream": true is NewStreaming's own; the
// RequestOptions go to NewStreaming beside it, last, as Python spreads its
// options over the arguments.
func (p *provider) arguments(contents []*turn, r *request) responses.ResponseNewParams {
	params := responses.ResponseNewParams{
		Model:        shared.ResponsesModel(p.model),
		Instructions: param.NewOpt(p.systemInstruction()),
		Input:        responses.ResponseNewParamsInputUnion{OfInputItemList: input(contents)},
		Store:        param.NewOpt(false),
	}
	if len(r.tools) > 0 {
		params.Tools = make([]responses.ToolUnionParam, len(r.tools))
		for i, t := range r.tools {
			params.Tools[i] = declaration(t)
		}
		params.ToolChoice = toolChoice(r.choice)
	}
	if p.reasoning != "" {
		params.Reasoning = shared.ReasoningParam{Effort: p.reasoning}
		// Kept out of OpenAI's storage, the reasoning has to travel with the
		// context, and this is how it comes back to us to send.
		params.Include = []responses.ResponseIncludable{responses.ResponseIncludableReasoningEncryptedContent}
	}
	return params
}

// declaration is one tool as the request declares it: flat, its Parameters
// the function's parameters, not strict.
func declaration(t voice.Tool) responses.ToolUnionParam {
	return responses.ToolUnionParam{OfFunction: &responses.FunctionToolParam{
		Name:        t.Name,
		Description: param.NewOpt(t.Description),
		Parameters:  schemaMap(t.Parameters),
		Strict:      param.NewOpt(false),
	}}
}

// schemaMap returns a JSON Schema object as FunctionToolParam takes it: each
// member's value carried as its JSON text, so nothing inside it is
// re-encoded (integers of any size, key order). A schema that is not a JSON
// object is sent as an empty one.
func schemaMap(schema []byte) map[string]any {
	var members map[string]json.RawMessage
	if len(schema) == 0 || json.Unmarshal(schema, &members) != nil || members == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(members))
	for k, v := range members {
		out[k] = v
	}
	return out
}

// toolChoice is Python's _choice.
func toolChoice(c voice.ToolChoice) responses.ResponseNewParamsToolChoiceUnion {
	switch c.Mode {
	case voice.ChoiceNone:
		return responses.ResponseNewParamsToolChoiceUnion{OfToolChoiceMode: param.NewOpt(responses.ToolChoiceOptionsNone)}
	case voice.ChoiceOnly:
		return responses.ResponseNewParamsToolChoiceUnion{OfFunctionTool: &responses.ToolChoiceFunctionParam{Name: c.Name}}
	default:
		return responses.ResponseNewParamsToolChoiceUnion{OfToolChoiceMode: param.NewOpt(responses.ToolChoiceOptionsAuto)}
	}
}

// input is the context as Responses API input items (Python's _input).
//
// A model turn's text pieces become one assistant message per run of text of
// one phase, in place among its calls. A reasoning item goes back only ahead of something
// it produced: one whose words were all cut by a barge-in has nothing after
// it, and the API refuses reasoning that precedes nothing.
func input(contents []*turn) responses.ResponseInputParam {
	items := responses.ResponseInputParam{}
	for _, t := range contents {
		switch t.role {
		case "user":
			items = append(items, message(responses.EasyInputMessageRoleUser, t.text(), ""))
			continue
		case "results":
			for _, p := range t.parts {
				items = append(items, responses.ResponseInputItemUnionParam{
					OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
						CallID: param.NewOpt(p.callID),
						Output: responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfString: param.NewOpt(p.output)},
					},
				})
			}
			continue
		}
		var words strings.Builder
		said, phase := false, ""
		flush := func() {
			if said {
				items = append(items, message(responses.EasyInputMessageRoleAssistant, words.String(), phase))
				words.Reset()
				said = false
			}
		}
		for i, p := range t.parts {
			if p.kind == kindText {
				if p.phase != phase {
					flush()
				}
				phase = p.phase
				words.WriteString(p.text)
				said = true
				continue
			}
			flush()
			switch p.kind {
			case kindReasoning:
				if producedSomething(t.parts[i+1:]) {
					items = append(items, param.Override[responses.ResponseInputItemUnionParam](p.raw))
				}
			case kindCall:
				items = append(items, responses.ResponseInputItemUnionParam{
					OfFunctionCall: &responses.ResponseFunctionToolCallParam{
						CallID:    p.callID,
						Name:      p.name,
						Arguments: p.arguments,
					},
				})
			}
		}
		flush()
	}
	return items
}

// producedSomething reports whether any of rest is not reasoning.
func producedSomething(rest []*part) bool {
	for _, p := range rest {
		if p.kind != kindReasoning {
			return true
		}
	}
	return false
}

// message is an easy input message: {"role": role, "content": text}, and the
// phase OpenAI gave it, if any: a line said ahead of a call that comes back
// without one can be read as a finished answer.
func message(role responses.EasyInputMessageRole, text, phase string) responses.ResponseInputItemUnionParam {
	return responses.ResponseInputItemUnionParam{OfMessage: &responses.EasyInputMessageParam{
		Role:    role,
		Content: responses.EasyInputMessageContentUnionParam{OfString: param.NewOpt(text)},
		Phase:   responses.EasyInputMessagePhase(phase),
	}}
}
