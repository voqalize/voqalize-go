package voqalize

import "github.com/voqalize/voqalize-go/wire"

// Action is a typed UI command: a command to the app, declared as a shape. It
// renders; it never speaks. Send one with Session.Dispatch, from anywhere.
//
// An Action is a struct (or a pointer to one) whose exported fields are the
// payload, named by their json tags:
//
//	type ShowResults struct {
//		Rows      []Row   `json:"rows"`
//		Highlight *string `json:"highlight"`
//	}
//
//	s.Dispatch(ShowResults{Rows: rows})
//
// Its wire name (the RTVI ui-command's "command") is the type name in
// snake_case (ShowResults → show_results, OpenURL → open_url), so the type
// name is part of your app contract. Pin it with an ActionName method when you
// don't want that coupling:
//
//	func (OpenItinerary) ActionName() string { return "open_itinerary" }
//
// Every field is sent, nil ones as null: don't use omitempty, so the wire
// shape is a function of the type, not of which fields one value set.
type Action any

// ActionPayload returns an action's fields as the app receives them (Python's
// Action.to_payload): a's JSON object, written as Python's json.dumps writes
// it. It fails when a is not a struct or a pointer to one, or does not
// marshal.
func ActionPayload(a Action) (wire.JSON, error) {
	panic("voqalize: not implemented")
}
