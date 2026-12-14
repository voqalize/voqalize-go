package voqalize

import (
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// UserMessage says the human finished an utterance and the floor is the
// brain's.
type UserMessage struct {
	Text string
	// Language is the BCP-47 tag the recognizer heard it in, such as "hi".
	// Under a multilingual model it can change from one turn to the next,
	// which is how the brain learns the caller switched. Empty when the
	// recognizer did not say, and from a Voqalize that predates it.
	Language string
}

// UserIdle says the human has gone quiet, and the floor is the brain's if it
// wants it.
type UserIdle struct {
	// Level counts consecutive escalations with no intervening speech (1 is the
	// first nudge; it resets the moment they say something).
	Level int
	// Idle is the silence that had elapsed when Voqalize noticed.
	Idle time.Duration
}

// RTVIMessage is one RTVI message from the app: a tap, a keystroke, a state
// push. Voqalize forwards the whitelisted types verbatim and interprets
// nothing about them.
type RTVIMessage struct {
	Type wire.RTVIType
	// Data is the payload as JSON text; nil when the message carried none.
	Data wire.JSON
	// ID is RTVI's own correlation id when the message carries one; answer
	// such a message with Session.SendRTVI quoting it back (pass msg.ID).
	ID *string
}

// Finalize is what the user actually heard for one unit of speech.
//
// It arrives after playout, which may be long after the hook that produced the
// unit returned. Heard is the delivered prefix, not what was generated; on a
// barge-in the two differ, and recording the generated version is how a model
// ends up referencing sentences it never finished saying.
type Finalize struct {
	// SpeechID names the unit: the id Speaker.Start returned.
	SpeechID int64
	// Heard is what reached the user, a verbatim prefix of Generated.
	Heard string
	// Generated is the text this end put on the wire for that unit, kept by
	// the SDK.
	Generated string
}

// Interrupted reports whether the unit was cut short: the user talked over
// it, or the brain cancelled it with Session.CancelSpeech before it played
// out. It is Heard != Generated.
func (f Finalize) Interrupted() bool {
	return f.Heard != f.Generated
}

// Error is a signal from Voqalize. Today: the wire dropped data under
// congestion.
type Error struct {
	Code    wire.ErrorCode
	Message string
	Fatal   bool
}
