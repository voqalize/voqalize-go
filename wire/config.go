package wire

import "time"

// Config is one configuration, in optional sections: the same shape
// sessions.connect accepts immediately before the call starts, and what a
// brain sends mid-call in a [ConfigureFrame].
//
// At session creation, unset means take Voqalize's default. In a mid-call
// request, unset means leave it alone. A section left nil is untouched; a
// field left nil inside a section that is present is untouched too.
//
// Both legs carry their own language, and that is not duplication: fewer
// languages can be spoken than understood, so understanding Assamese while
// speaking with the Hindi clip is a real configuration. The rule is that you
// state both: naming a language on one leg and not the other is refused.
// Python refuses it when the Config is built (ConfigError); Go checks it in
// [Config.Validate], which Session.Configure calls before sending.
type Config struct {
	TTS    *TTSConfig
	STT    *STTConfig
	Idle   *IdleConfig
	Ack    *AckConfig
	Redial *RedialConfig
	Late   *LateConfig
}

// TTSConfig is how the session speaks. It applies to the next speech unit,
// never mid-utterance.
//
// Language is the language the voice reads in, and not every voice reads every
// language. Which voice speaks what is the speech tier's business, so a
// pairing it cannot speak comes back as a rejected [ResponseFrame] saying
// which languages that voice does speak.
//
// Both are strings: Voice is a voice id such as "aurivox-1/ananya", Language
// a BCP-47 tag such as "hi"; either needs a Voqalize that advertises
// [CapabilityStringConfig]. A voice or language that a Voqalize sends as a
// deprecated catalog number decodes to its id or tag.
type TTSConfig struct {
	Voice    *string
	Language *string
}

// STTConfig is how the session listens.
//
// Languages is every language the caller may speak, the primary one first, as
// BCP-47 tags such as "ta". The primary language is the one a short opening
// turn is heard in, and the one Voqalize's own acknowledgements are spoken in.
// Languages and Model apply once the open turn commits, never mid-utterance.
// Patience applies immediately, to the pause already in progress.
type STTConfig struct {
	// Language is deprecated: use Languages. Language "ta" is Languages
	// ["ta"]. Given with Languages, it must equal Languages[0]. Only Languages
	// goes on the wire (Language alone is sent as a one-element list), and a
	// decoded STTConfig has both filled, as Python's has.
	Language *string

	// Model is which recognizer model listens. "audira" hears one language and
	// is the default; "audira-multi" hears every one in Languages and decides
	// for each turn which was spoken. A model Voqalize does not serve is
	// refused with [ErrorCodeUnsupportedModel].
	Model *string

	// Languages is every language the caller may speak, the primary one
	// first. More than one needs a multilingual model. A request that names
	// languages replaces the whole list.
	Languages []string

	// Patience is how long the recognizer waits through a pause it is not sure
	// about, on a 0 to 10 scale (higher waits longer); nil takes the
	// deployment's own calibration. A scale, not a duration.
	Patience *int
}

// IdleConfig is when the brain gets the floor back. A Timeout of zero disables
// idle detection (timeout_ms on the wire).
type IdleConfig struct {
	Timeout *time.Duration
}

// AckConfig is whether Voqalize acknowledges the caller while the brain
// thinks: a short line such as "Let me check.", said when the caller's turn
// ends and before the brain's reply begins.
//
// On unless a session turns it off. A brain that opens its replies with its own
// acknowledgement should set Enabled to false, or the caller hears two. A
// change applies from the next turn.
type AckConfig struct {
	Enabled *bool
}

// RedialConfig is whether the call survives the brain's socket dropping.
//
// On, Voqalize redials the brain's URL when the socket fails with no close
// frame or closes with 1001, 1011, 1012, 1013, 1014 or an unassigned code, with
// the same session id, init and parameters; every turn the brain had not
// answered is sent again in order. Off by default, because a brain that keeps a
// session in the memory of one connection takes a redial for a new call. It
// applies at once, and only on a Voqalize that advertises [CapabilityRedial].
type RedialConfig struct {
	Enabled *bool
}

// LateConfig is what Voqalize says when the brain is slow to answer a turn.
//
// A caller's turn that has produced no audio after After hears Voqalize's own
// line (or Text, spoken as given), and the brain is not told. At session
// creation, unset is on, 15 s and Voqalize's own line. In a mid-call request,
// unset leaves a field alone, and an empty Text goes back to Voqalize's line.
// After runs from 5 s to 120 s (after_ms on the wire) and Text to 200
// characters. Applies from the next turn, only on a Voqalize that advertises
// [CapabilityLate].
type LateConfig struct {
	Enabled *bool
	After   *time.Duration
	Text    *string
}
