package openai

import (
	"log/slog"
	"unicode/utf8"

	"github.com/openai/openai-go/v4/responses"

	"github.com/voqalize/voqalize-go/internal/pyunicode"
	"github.com/voqalize/voqalize-go/voice"
)

// phaseCommentary is the phase of a message on the way to the answer.
const phaseCommentary = "commentary"

// response decides which words of one response are spoken (Python's
// _Response).
//
// A response can hold more than one message, and OpenAI labels each with a
// phase: commentary on the way to the answer, final_answer for the answer.
// gpt-6-luna often writes its answer as both, in the same words or nearly, and
// a caller who is read every message hears it twice. So commentary is spoken
// only when no other message follows it in the response.
//
// That is known at the first word of the next message or when the response
// ends, so commentary waits until then, and the calls after it wait with it: a
// line said ahead of a call goes out ahead of it. The wait is short, because a
// call is written in a tenth of a second or so. An answer never waits, and
// neither does a message with no label, from a model or a server that gives
// none.
type response struct {
	// phases is each message's label, by its index in the response.
	phases map[int64]string
	// held is commentary nobody has heard, and everything that came after it.
	held []voice.ModelChunk
	// holding is the message whose commentary is held, and spoken the last one
	// that was spoken; none when there is none.
	holding, spoken int64
}

// none is no message: the API counts from zero.
const none = -1

func newResponse() *response {
	return &response{phases: map[int64]string{}, holding: none, spoken: none}
}

// read returns what to pass on now that ev has come.
func (r *response) read(ev responses.ResponseStreamEventUnion) ([]voice.ModelChunk, error) {
	switch ev.Type {
	case "response.output_item.added":
		if ev.Item.Type == "message" {
			r.phases[ev.OutputIndex] = string(ev.Item.Phase)
		}
		return nil, nil
	case "response.output_text.delta", "response.refusal.delta":
		return r.text(ev.OutputIndex, ev.Delta), nil
	}
	chunk, ok, err := chunkOf(ev)
	switch {
	case err != nil || !ok:
		return nil, err
	case chunk.Finished:
		return append(r.ended(), chunk), nil
	case r.holding != none:
		r.held = append(r.held, chunk)
		return nil, nil
	}
	return []voice.ModelChunk{chunk}, nil
}

// text returns what to pass on now that delta has come for the message at
// index.
func (r *response) text(index int64, delta string) []voice.ModelChunk {
	phase := r.phases[index]
	if delta == "" || (phase == phaseCommentary && r.spoken != none) {
		return nil
	}
	var out []voice.ModelChunk
	if r.holding != none && r.holding != index {
		// A message with no words in it replaces nothing.
		if pyunicode.Strip(delta) == "" {
			return nil
		}
		slog.Debug("openai: left out commentary; another message followed it")
		for _, c := range r.held {
			if c.Parts[0].Kind != voice.KindText {
				out = append(out, c)
			}
		}
		r.held, r.holding = nil, none
	}
	if phase == phaseCommentary {
		r.holding = index
		r.held = append(r.held, spokenText(delta, phase))
		return out
	}
	if first, _ := utf8.DecodeRuneInString(delta); r.spoken != none && r.spoken != index && !pyunicode.IsSpace(first) {
		// Two messages arrive with nothing between them, and are one speech.
		delta = " " + delta
	}
	r.spoken = index
	return append(out, spokenText(delta, phase))
}

// ended returns what was still held when the response ended.
func (r *response) ended() []voice.ModelChunk {
	held := r.held
	r.held, r.holding = nil, none
	return held
}

func spokenText(text, phase string) voice.ModelChunk {
	p := &part{kind: kindText, text: text, phase: phase}
	return voice.ModelChunk{Parts: []voice.ModelPart{{Kind: voice.KindText, Raw: p, Text: text}}}
}
