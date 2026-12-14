package stage

import (
	"sync"

	"github.com/voqalize/voqalize-go/wire"
)

// State without a screen dump: the brain's mirror of the page (Python's
// stage.state).
//
// The page never sends its state whole. It sends named acts — [StageEvent]
// cart.changed — and the brain folds each into a slice of its [Mirror],
// versioned, so the mirror is what the page shows without the page ever
// pushing it. The model hears one short line naming the act (the event's
// note), never the values, and reads the values when it needs them through
// one tool that answers from the mirror ([Mirror.Read]).
//
// What a slice holds is an allowlist: only the fields its spec declares are
// kept, whatever the page sent, each of the type it declares, and a field
// marked private is dropped here even if a page sent it.
//
// A session starts from first principles, not from a screen: a slice nothing
// has reported yet reads as unknown, never as empty.

// Folded is what one event did to the mirror.
type Folded struct {
	// Slice is the id of the slice it folded into.
	Slice string
	// Version is the slice's version after it.
	Version int
	// Note is the line for the model, in square brackets; "" when the event
	// is folded in silence (Python's None; a note is never empty).
	Note string
	// Changed is whether the slice is different for it. A page that reports
	// the same state again (a cart re-read on every page load) changed
	// nothing: no new version, and no line. Python's default is true; the
	// Mirror always sets it.
	Changed bool
	// Ask is, for an event the spec lets the agent speak about (react
	// speak), done by the visitor and changing something, what the agent
	// should say, as an instruction for the model; "" otherwise (Python's
	// None, and an ask whose placeholders were all blank, which Python's
	// director treats as none too).
	Ask string
}

// Mirror is the page's state as the brain knows it, one versioned slice at a
// time. It is safe for concurrent use.
type Mirror struct {
	spec *StageSpec
	mu   sync.Mutex
	// The rest of the mirror's state is DI's (doc/phase3-seams.md).
}

// NewMirror returns an empty mirror of the slices spec declares.
func NewMirror(spec *StageSpec) *Mirror {
	panic("voqalize: not implemented")
}

// Slices returns the slice ids the spec declares, in its order.
func (m *Mirror) Slices() []string {
	panic("voqalize: not implemented")
}

// Version returns how many events have changed this slice: 0 before the
// first, and for a slice the spec does not declare (Python raises KeyError).
func (m *Mirror) Version(sliceID string) int {
	panic("voqalize: not implemented")
}

// Value returns the slice as the page last reported it, as JSON (the object
// Python's json.dumps writes for the slice's dict, keys in Python's order,
// numbers as the page sent them), and true; false when nothing has.
func (m *Mirror) Value(sliceID string) (wire.JSON, bool) {
	panic("voqalize: not implemented")
}

// Fold folds one event into its slice and returns what it did. An event the
// spec does not declare is logged and ignored: false.
func (m *Mirror) Fold(ev StageEvent) (Folded, bool) {
	panic("voqalize: not implemented")
}

// Read returns the slice in plain lines, for the model: at most the slice's
// window of any list, the rest counted. A slice nothing has reported reads
// as unknown; one the spec does not declare names the ones it does.
func (m *Mirror) Read(sliceID string) string {
	panic("voqalize: not implemented")
}
