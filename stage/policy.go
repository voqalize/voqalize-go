package stage

import "slices"

// What a move's class decides, written down once (Python's stage.policy).
//
// Every move an agent can make on a screen has a class, and the class — not
// the move's author — decides how it is delivered, when it fires, how it is
// checked and what the model hears about it. A move picks its class; it
// inherits the rest.
//
// commit is not a class a move can have. It is the answer for anything only
// the person in front of the screen may do — pay, submit personal data,
// consent — and a move that would need it is refused rather than declared.

// MoveClass is how much a move changes, from nothing to something the person
// owns.
type MoveClass string

const (
	// MoveClassLook changes only what is in view: scroll to, ring, open a tab
	// or a question.
	MoveClassLook MoveClass = "look"
	// MoveClassNavigate opens another page or item.
	MoveClassNavigate MoveClass = "navigate"
	// MoveClassReversible changes the page's state, and can be undone:
	// filter, sort, search, pick.
	MoveClassReversible MoveClass = "reversible"
	// MoveClassConfirmed changes something the person owns, after they said
	// yes: add to cart, fill, book.
	MoveClassConfirmed MoveClass = "confirmed"
)

// Delivery is how a move reaches the page. A cue is written inside the reply
// and fires as its words are spoken; a tool is called after the reply's words
// and acts when it is called.
type Delivery string

const (
	// DeliveryCue is a move written inside the reply.
	DeliveryCue Delivery = "cue"
	// DeliveryTool is a move a tool call sends.
	DeliveryTool Delivery = "tool"
)

// Policy is what one class decides.
type Policy struct {
	// Deliveries is how a move of this class may reach the page, the first
	// being the default.
	Deliveries []Delivery
	// Retries is how many times a failed move is sent again on its own.
	Retries int
	// NeedsEffect is whether the move must say how to check it worked.
	NeedsEffect bool
	// NeedsUndo is whether the move must say how it is undone.
	NeedsUndo bool
	// TellsModel is what reaches the model after it fires: "on_failure"
	// (nothing unless it failed), "always" (one line naming the act) or
	// "talk_through" (a turn of its own to say what happened).
	TellsModel string
	// Serial is whether it waits for the move before it to finish.
	Serial bool
}

// Policies is every class's policy (Python's POLICY), one entry per
// [MoveClass]. Read it; never change it.
var Policies = map[MoveClass]Policy{
	MoveClassLook:       {Deliveries: []Delivery{DeliveryCue, DeliveryTool}, Retries: 0, NeedsEffect: false, NeedsUndo: false, TellsModel: "on_failure", Serial: false},
	MoveClassNavigate:   {Deliveries: []Delivery{DeliveryCue, DeliveryTool}, Retries: 1, NeedsEffect: false, NeedsUndo: false, TellsModel: "always", Serial: true},
	MoveClassReversible: {Deliveries: []Delivery{DeliveryCue, DeliveryTool}, Retries: 1, NeedsEffect: true, NeedsUndo: true, TellsModel: "always", Serial: true},
	MoveClassConfirmed:  {Deliveries: []Delivery{DeliveryTool}, Retries: 0, NeedsEffect: true, NeedsUndo: false, TellsModel: "talk_through", Serial: true},
}

// Cueable reports whether a move of class cls may be written inside a reply
// (its policy delivers it as a cue). An unknown class is not.
func Cueable(cls MoveClass) bool {
	p, ok := Policies[cls]
	return ok && slices.Contains(p.Deliveries, DeliveryCue)
}
