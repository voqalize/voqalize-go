// Package voicehook lets the SDK's own tests and the parity bench read a voice
// brain's context, which no exported API shows (Python's tests read the
// private _history; tests/contract/engines.py renders it with
// Engine.context). Packages voice, gemini and openai register a renderer for
// their brain types in init; nothing else may.
//
// How the parts meet: package voice registers the renderer of
// *voice.VoiceCore (any instantiation) and the core hooks (History,
// SetClock). The core renders its history turn by turn through its
// Provider, which implements [TurnRenderer]: only the layer knows its turns'
// roles, calls and results. A layer's own renderer (for *gemini.GeminiBrain,
// *openai.OpenAIBrain) is then Context of its core.
package voicehook

import (
	"sync"

	"github.com/voqalize/voqalize-go/internal/clock"
)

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

// TurnRenderer is implemented by a layer's Provider so that the voice core's
// renderer can render its context: the lines of one turn (an M of the
// layer's Provider[M, R]), in the [Renderer] form. The core calls it with
// its lock held, like the Provider's context methods.
type TurnRenderer interface {
	RenderTurn(turn any) []string
}

var (
	mu        sync.Mutex
	renderers []Renderer
	history   func(core any) ([]any, bool)
	setClock  func(core any, c clock.Clock) bool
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

// RegisterCore installs the core hooks (from package voice's init only).
func RegisterCore(h func(core any) ([]any, bool), c func(core any, clk clock.Clock) bool) {
	mu.Lock()
	defer mu.Unlock()
	history, setClock = h, c
}

// History returns a *voice.VoiceCore's context as it stands: its turns, the
// provider's own M values (pointers, so the caller sees them as the core
// keeps them; read them only while no hook runs). ok false when core is not
// a *voice.VoiceCore.
func History(core any) (turns []any, ok bool) {
	mu.Lock()
	h := history
	mu.Unlock()
	if h == nil {
		return nil, false
	}
	return h(core)
}

// SetClock makes a *voice.VoiceCore time its turns, steps and tools on c (a
// *clock.Fake in tests) instead of the real clock. Call it before the first
// hook. ok false when core is not a *voice.VoiceCore.
func SetClock(core any, c clock.Clock) bool {
	mu.Lock()
	s := setClock
	mu.Unlock()
	if s == nil {
		return false
	}
	return s(core, c)
}
