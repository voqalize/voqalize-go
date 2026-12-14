package conformance

import (
	"strings"
	"sync"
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
	return strings.Join(u.Texts, "")
}

// Spoke reports whether the unit carried any chunk.
func (u SpeechObs) Spoke() bool {
	return len(u.Texts) > 0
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
	if len(o.Units) == 0 {
		return false
	}
	for _, u := range o.Units {
		if !u.Ended {
			return false
		}
	}
	return true
}

// Unit returns the unit with this speech id, or nil.
func (o TurnObs) Unit(speechID uint64) *SpeechObs {
	for i := range o.Units {
		if o.Units[i].SpeechID == speechID {
			return &o.Units[i]
		}
	}
	return nil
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

	// Units is a snapshot taken when the driver call returned. Python's
	// Turn.units holds the live unit objects, so a scenario that reads a
	// unit after a later wait sees chunks that arrived since; live and mu
	// (the driver's lock) give the scenarios that view (currentUnits).
	live []*SpeechObs
	mu   *sync.Mutex
}

// currentUnits returns the turn's units as they are now: the units the call
// returned, with everything the driver has recorded for them since. A Turn
// not made by a driver returns Units.
func (t *Turn) currentUnits() []SpeechObs {
	if t.mu == nil {
		return t.Units
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]SpeechObs, len(t.live))
	for i, u := range t.live {
		out[i] = u.clone()
	}
	return out
}

// currentText is Text over currentUnits.
func (t *Turn) currentText() string {
	return Turn{Units: t.currentUnits()}.Text()
}

// Text returns the text of the units that spoke, joined with spaces.
func (t Turn) Text() string {
	var parts []string
	for _, u := range t.Units {
		if u.Spoke() {
			parts = append(parts, u.Text())
		}
	}
	return strings.Join(parts, " ")
}

// clone returns a deep copy of the unit.
func (u SpeechObs) clone() SpeechObs {
	u.Texts = append([]string(nil), u.Texts...)
	u.TextTimes = append([]time.Time(nil), u.TextTimes...)
	return u
}
