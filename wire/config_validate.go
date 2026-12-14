package wire

import (
	"fmt"
	"strings"
	"unicode"
)

// The bounds of [STTConfig.Patience]. The scale is the contract; what a step
// of it is worth in silence belongs to the speech tier and moves with it.
const (
	PatienceMin = 0
	PatienceMax = 10
)

// ConfigError is a configuration the runtime would refuse, refused here
// instead: [Config.Validate] returns it, where Python raises it when the Config
// is built, because a rejected request costs a turn to find out about. Its
// message is Python's, word for word.
type ConfigError struct {
	msg string
}

func (e *ConfigError) Error() string { return e.msg }

func configError(format string, args ...any) *ConfigError {
	return &ConfigError{msg: fmt.Sprintf(format, args...)}
}

// Validate makes the checks Python's Config, TtsConfig and SttConfig make when
// they are built (their __post_init__), in the same order, and returns the
// first failure as a *ConfigError with Python's message; nil when the
// configuration is one the runtime would read. Session.Configure calls it
// before anything reaches the wire.
//
//   - A voice, language or model that is present is not blank (an empty
//     string would read as unset at one end and as a name at the other).
//   - STTConfig.Language, when given with Languages, is Languages[0].
//   - STTConfig.Patience is from PatienceMin to PatienceMax.
//   - A language named on one leg is named on the other too: tts.Language
//     and the primary stt language (Language, else Languages[0]) are both set
//     or both unset. They may differ.
//
// Whether the speech tier serves a voice or speaks a language is its own
// answer, and comes back as a rejected request instead.
func (c Config) Validate() error {
	if t := c.TTS; t != nil {
		if err := checkNamedConfig("tts.voice", t.Voice); err != nil {
			return err
		}
		if err := checkNamedConfig("tts.language", t.Language); err != nil {
			return err
		}
	}
	if s := c.STT; s != nil {
		if err := checkNamedConfig("stt.language", s.Language); err != nil {
			return err
		}
		for _, l := range s.Languages {
			if err := checkNamedConfig("stt.languages", &l); err != nil {
				return err
			}
		}
		if s.Language != nil && len(s.Languages) > 0 && s.Languages[0] != *s.Language {
			return configError(
				"stt.language is %s but stt.languages starts with %s. stt.language is the "+
					"deprecated spelling of the primary language, the first of stt.languages: give "+
					"stt.languages alone.",
				pyStrRepr(*s.Language), pyStrRepr(s.Languages[0]))
		}
		if err := checkNamedConfig("stt.model", s.Model); err != nil {
			return err
		}
		if p := s.Patience; p != nil && (*p < PatienceMin || *p > PatienceMax) {
			return configError(
				"stt.patience is %d, outside the range %d to %d. It is a scale, not a duration in "+
					"milliseconds or frames: %d answers as soon as it can and %d waits longest. "+
					"Unset takes the deployment's calibration, which is 7.",
				*p, PatienceMin, PatienceMax, PatienceMin, PatienceMax)
		}
	}
	spoken := c.TTS != nil && c.TTS.Language != nil
	heard := c.STT != nil && (c.STT.Language != nil || len(c.STT.Languages) > 0)
	if spoken != heard {
		named, missing := "stt", "tts"
		if spoken {
			named, missing = "tts", "stt"
		}
		return configError(
			"This configuration sets %s.language but not %s.language. A language has two legs "+
				"— the recognizer and the recorded speaker — and moving one without the other is "+
				"silent: the words stay right and only the voice is wrong. Set both, even when they differ.",
			named, missing)
	}
	return nil
}

// checkNamedConfig is Python's _check_named: a name that is present but blank
// (only str.isspace characters) is refused.
func checkNamedConfig(where string, v *string) *ConfigError {
	if v != nil && strings.TrimFunc(*v, pyIsSpace) == "" {
		return configError(
			"%s is an empty string. Leave it as None to keep the current setting, or name one.", where)
	}
	return nil
}

// pyStrRepr is Python's repr of a str: single quotes unless the text holds a
// single quote and no double quote; \\, the quote, \t \n \r escaped; other
// non-printable characters as \xNN, \uNNNN or \UNNNNNNNN.
func pyStrRepr(s string) string {
	q := '\''
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		q = '"'
	}
	var b strings.Builder
	b.WriteRune(q)
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == q:
			b.WriteRune('\\')
			b.WriteRune(q)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r < 0x7f || unicode.IsPrint(r):
			b.WriteRune(r)
		case r <= 0xff:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
	}
	b.WriteRune(q)
	return b.String()
}
