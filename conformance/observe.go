package conformance

import (
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// GreetingTurn is the turn the opening line answers: SessionStart is turn 1, so
// there is no sentinel turn and no unbound speech.
const GreetingTurn = 1

// Recorded is one brain→Voqalize frame the driver received, timestamped on the
// driver's clock when its reader decoded it.
type Recorded struct {
	Frame wire.Frame
	At    time.Time
}

// SpeechObs is the driver's observation of one speech unit the brain opened.
type SpeechObs struct {
	SpeechID  uint64
	StartedAt time.Time
	Ended     bool
	// EndedAt is when the unit ended; the zero time while it has not.
	EndedAt   time.Time
	Texts     []string
	TextTimes []time.Time
	// Cancelled is set when a SpeechCancel closed this unit (its own, or one
	// naming an earlier unit of the turn, since the cut stops every unit
	// queued so far). Ended is set too, and anything it sends for the unit
	// afterwards is ignored rather than recorded.
	Cancelled bool
}

// Text returns the unit's chunks joined.
func (u SpeechObs) Text() string {
	panic("voqalize: not implemented")
}

// Spoke reports whether the unit carried any chunk.
func (u SpeechObs) Spoke() bool {
	panic("voqalize: not implemented")
}

// TurnObs is the driver's observation of one turn (1 = the session's opening
// line).
type TurnObs struct {
	TurnID uint64
	Units  []SpeechObs
	// Finalized is the set of speech ids the driver has sent a Finalize for.
	Finalized map[uint64]bool
}

// Completed reports whether every bracket the brain opened for this turn, it
// closed (and it opened at least one). The wire has no end-of-turn frame; this
// is what "the brain finished" means.
func (o TurnObs) Completed() bool {
	panic("voqalize: not implemented")
}

// Unit returns the unit with this speech id, or nil.
func (o TurnObs) Unit(speechID uint64) *SpeechObs {
	panic("voqalize: not implemented")
}

// Turn is the result of one driven turn (UserSays, UserIdle, BargeIn or the
// greeting).
type Turn struct {
	TurnID      uint64
	Units       []SpeechObs
	Completed   bool
	Interrupted bool
	// Heard is, for a barge-in, the partial heard-truth the driver finalized
	// the cut unit with: "" means the barge landed before any audio played;
	// nil means the turn was not a barge-in (or no unit was open to cut).
	Heard *string
}

// Text returns the text of the units that spoke, joined with spaces.
func (t Turn) Text() string {
	panic("voqalize: not implemented")
}
