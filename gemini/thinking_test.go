package gemini

// Ports of the Python SDK's tests/unit/test_gemini_thinking.py: a brain picks
// its model's thinking level; unset, it is the voice floor.

import (
	"testing"

	"google.golang.org/genai"
)

// config is Python's brain._config.
func (b *GeminiBrain) config() *genai.GenerateContentConfig { return b.p.config.Load() }

func TestThinkingDefaultsToTheVoiceFloor(t *testing.T) {
	model, thinking := Options{}.resolved()
	eq(t, "model", model, DefaultModel)
	eq(t, "thinking", *thinking, VoiceThinking)
	eq(t, "level", thinking.ThinkingLevel, genai.ThinkingLevelMinimal)

	needCore(t)
	b := New(newModels(), Options{SystemInstruction: "x"})
	eq(t, "brain thinking", *b.config().ThinkingConfig, VoiceThinking)
}

func TestABrainCanChooseItsThinkingLevel(t *testing.T) {
	low := &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevelLow}
	_, thinking := Options{Thinking: low}.resolved()
	if thinking != low {
		t.Errorf("thinking %+v, want the brain's own (Python: is low)", thinking)
	}

	needCore(t)
	b := New(newModels(), Options{SystemInstruction: "x", Thinking: low})
	if b.config().ThinkingConfig != low {
		t.Errorf("thinking %+v, want the brain's own", b.config().ThinkingConfig)
	}
}
