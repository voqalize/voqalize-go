// Package voicehook lets the SDK's own tests and the parity bench read a voice
// brain's context, which no exported API shows (Python's tests read the
// private _history; tests/contract/engines.py renders it with
// Engine.context). Packages voice, gemini and openai register a renderer for
// their brain types in init; nothing else may.
package voicehook

import "sync"

// Renderer renders brain's context, oldest entry first, one line per part,
// in tests/contract/engines.py's Engine.context form:
//
//	user: <text>                         a user turn's text part
//	model: <text>                        a model turn's text part
//	<kind>:                              a turn with no parts ("user: ", "model: ")
//	call: <name><json.dumps(args, sort_keys=True)>
//	result: <name> -> <error or result>
//
// It returns ok false when brain is not one of its types.
type Renderer func(brain any) (lines []string, ok bool)

var (
	mu        sync.Mutex
	renderers []Renderer
)

// Register adds a renderer (from an init function of package voice, gemini or
// openai). Owner: VC (body), GM and OA (their registrations).
func Register(r Renderer) {
	mu.Lock()
	defer mu.Unlock()
	renderers = append(renderers, r)
}

// Context renders brain's context with the first renderer that knows its
// type; ok false when none does. brain is a *voice.VoiceCore, a
// *gemini.GeminiBrain or an *openai.OpenAIBrain (the SDK's types only, not a
// brain embedding one: pass the embedded field).
func Context(brain any) (lines []string, ok bool) {
	mu.Lock()
	rs := append([]Renderer(nil), renderers...)
	mu.Unlock()
	for _, r := range rs {
		if lines, ok := r(brain); ok {
			return lines, true
		}
	}
	return nil, false
}
