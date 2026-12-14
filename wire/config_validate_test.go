package wire

import (
	"errors"
	"testing"
	"time"
)

// Config.Validate stands in for the checks Python's Config, TtsConfig and
// SttConfig make when they are built. Ported from the Python SDK's
// tests/wire/test_config_pairing.py, test_stt_patience.py,
// test_string_config.py and tests/direct/test_stt_model.py. The expected
// messages are Python 0.18.0's vstr(ConfigError), copied from a run of it.

func vstr(s string) *string { return &s }
func vint(n int) *int       { return &n }

const (
	pairingTail = " A language has two legs — the recognizer and the recorded speaker — and moving " +
		"one without the other is silent: the words stay right and only the voice is wrong. Set both, " +
		"even when they differ."
	emptyTail    = " is an empty string. Leave it as None to keep the current setting, or name one."
	patienceTail = ", outside the range 0 to 10. It is a scale, not a duration in milliseconds or frames: " +
		"0 answers as soon as it can and 10 waits longest. Unset takes the deployment's calibration, which is 7."
	mismatchTail = ". stt.language is the deprecated spelling of the primary language, the first of " +
		"stt.languages: give stt.languages alone."
)

func TestValidateRefusesWithPythonsMessages(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		// test_config_pairing: naming a language on one leg only.
		{"tts leg only", Config{TTS: &TTSConfig{Language: vstr("hi")}},
			"This configuration sets tts.language but not stt.language." + pairingTail},
		{"stt leg only", Config{STT: &STTConfig{Language: vstr("hi")}},
			"This configuration sets stt.language but not tts.language." + pairingTail},
		// test_stt_model: the list states the primary language too.
		{"stt list only", Config{STT: &STTConfig{Model: vstr("audira-multi"), Languages: []string{"hi", "en"}}},
			"This configuration sets stt.language but not tts.language." + pairingTail},
		// test_string_config / test_stt_model: an empty name.
		{"empty voice", Config{TTS: &TTSConfig{Voice: vstr("")}}, "tts.voice" + emptyTail},
		{"blank tts language", Config{TTS: &TTSConfig{Language: vstr("  ")}}, "tts.language" + emptyTail},
		{"empty stt language", Config{STT: &STTConfig{Language: vstr("")}}, "stt.language" + emptyTail},
		{"empty model", Config{STT: &STTConfig{Model: vstr("")}}, "stt.model" + emptyTail},
		{"blank model", Config{STT: &STTConfig{Model: vstr("  ")}}, "stt.model" + emptyTail},
		{"empty in languages", Config{STT: &STTConfig{Languages: []string{"hi", ""}}}, "stt.languages" + emptyTail},
		// str.isspace counts the information separators; unicode.IsSpace does not.
		{"separator voice", Config{TTS: &TTSConfig{Voice: vstr("\x1c")}}, "tts.voice" + emptyTail},
		// test_stt_model: language given with languages must be its first.
		{"language not first", Config{STT: &STTConfig{Language: vstr("hi"), Languages: []string{"en", "hi"}}},
			"stt.language is 'hi' but stt.languages starts with 'en'" + mismatchTail},
		{"language not first, repr", Config{STT: &STTConfig{Language: vstr("it's"), Languages: []string{"a\nb"}}},
			`stt.language is "it's" but stt.languages starts with 'a\nb'` + mismatchTail},
		// test_stt_patience: off scale.
		{"patience -1", Config{STT: &STTConfig{Patience: vint(-1)}}, "stt.patience is -1" + patienceTail},
		{"patience 11", Config{STT: &STTConfig{Patience: vint(PatienceMax + 1)}}, "stt.patience is 11" + patienceTail},
		{"patience 100", Config{STT: &STTConfig{Patience: vint(100)}}, "stt.patience is 100" + patienceTail},
		{"patience 500", Config{STT: &STTConfig{Patience: vint(500)}}, "stt.patience is 500" + patienceTail},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.cfg.Validate()
			var ce *ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("Validate() = %v, want a *ConfigError", err)
			}
			if err.Error() != c.want {
				t.Fatalf("message:\n got %q\nwant %q", err.Error(), c.want)
			}
		})
	}
}

func TestValidateAccepts(t *testing.T) {
	var timeout time.Duration // 0: idle detection off
	cases := []struct {
		name string
		cfg  Config
	}{
		// test_config_pairing: the guard is statedness, not equality.
		{"legs differ", Config{STT: &STTConfig{Language: vstr("as")}, TTS: &TTSConfig{Language: vstr("hi")}}},
		{"voice only", Config{TTS: &TTSConfig{Voice: vstr("aurivox-1/gaurav")}}},
		{"no language at all", Config{Idle: &IdleConfig{Timeout: &timeout}}},
		{"empty", Config{}},
		// test_stt_patience.
		{"patience min", Config{STT: &STTConfig{Patience: vint(PatienceMin)}}},
		{"patience max", Config{STT: &STTConfig{Patience: vint(PatienceMax)}}},
		{"patience alone states no language", Config{STT: &STTConfig{Patience: vint(9)}}},
		{"patience beside a pair", Config{STT: &STTConfig{Language: vstr("ta"), Patience: vint(9)}, TTS: &TTSConfig{Language: vstr("ta")}}},
		// test_stt_model.
		{"model alone", Config{STT: &STTConfig{Model: vstr("audira")}}},
		{"language is the first of languages", Config{STT: &STTConfig{Language: vstr("hi"), Languages: []string{"hi", "en"}}, TTS: &TTSConfig{Language: vstr("hi")}}},
		{"multilingual pair", Config{STT: &STTConfig{Model: vstr("audira-multi"), Languages: []string{"hi", "en"}}, TTS: &TTSConfig{Language: vstr("hi")}}},
		// test_string_config: strings pair like any language.
		{"string legs", Config{TTS: &TTSConfig{Language: vstr("hi")}, STT: &STTConfig{Language: vstr("as")}}},
	}
	for _, c := range cases {
		if err := c.cfg.Validate(); err != nil {
			t.Errorf("%s: Validate() = %v, want nil", c.name, err)
		}
	}
}
