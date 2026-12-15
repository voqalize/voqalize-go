package voice

import (
	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/voicehook"
)

// coreHooks is what every *VoiceCore[M, R] gives internal/voicehook, whatever
// M and R are (a type switch cannot name a generic type uninstantiated).
type coreHooks interface {
	hookHistory() []any
	hookRender() ([]string, bool)
	hookSetClock(c clock.Clock)
}

func init() {
	voicehook.Register(func(brain any) ([]string, bool) {
		if h, ok := brain.(coreHooks); ok {
			return h.hookRender()
		}
		return nil, false
	})
	voicehook.RegisterCore(
		func(core any) ([]any, bool) {
			if h, ok := core.(coreHooks); ok {
				return h.hookHistory(), true
			}
			return nil, false
		},
		func(core any, c clock.Clock) bool {
			if h, ok := core.(coreHooks); ok {
				h.hookSetClock(c)
				return true
			}
			return false
		},
	)
}

func (c *VoiceCore[M, R]) hookHistory() []any {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]any, len(c.history))
	for i, t := range c.history {
		out[i] = t
	}
	return out
}

// hookRender renders the history through the provider's
// voicehook.TurnRenderer; ok false when the provider has none.
func (c *VoiceCore[M, R]) hookRender() ([]string, bool) {
	r, ok := any(c.provider).(voicehook.TurnRenderer)
	if !ok {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	lines := []string{}
	for _, t := range c.history {
		lines = append(lines, r.RenderTurn(t)...)
	}
	return lines, true
}

func (c *VoiceCore[M, R]) hookSetClock(clk clock.Clock) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clock = clk
}
