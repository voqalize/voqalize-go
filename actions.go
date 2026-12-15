package voqalize

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/voqalize/voqalize-go/wire"
)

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
// A time.Duration field tagged unit:"ms" is sent as whole milliseconds
// (truncated toward zero), as Python's int field of ms.
type Action any

// ActionPayload returns an action's fields as the app receives them (Python's
// Action.to_payload): a's JSON object, written as Python's json.dumps writes
// it. It fails when a is not a struct or a pointer to one, or does not
// marshal.
func ActionPayload(a Action) (wire.JSON, error) {
	v := reflect.ValueOf(a)
	if v.Kind() == reflect.Pointer && v.Type().Elem().Kind() == reflect.Struct {
		if v.IsNil() {
			return nil, fmt.Errorf("voqalize: an action is a struct or a pointer to one; got a nil %s", v.Type())
		}
	} else if v.Kind() != reflect.Struct {
		return nil, fmt.Errorf("voqalize: an action is a struct or a pointer to one; got %T", a)
	}
	return wire.NewJSON(a)
}

// actionNamer is an action that pins its wire name.
type actionNamer interface{ ActionName() string }

// The two regexes Python's _snake_case applies, in order.
var (
	camelBoundary = regexp.MustCompile(`(.)([A-Z][a-z]+)`)
	lowerUpper    = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// snakeCase is Python's actions._snake_case: OpenItinerary → open_itinerary,
// OpenURL → open_url.
func snakeCase(name string) string {
	name = camelBoundary.ReplaceAllString(name, "${1}_${2}")
	return strings.ToLower(lowerUpper.ReplaceAllString(name, "${1}_${2}"))
}

// actionName is an action's wire name: its ActionName method (on the value or
// on a pointer to it) when it has one, else its struct type name in
// snake_case.
func actionName(a Action) string {
	if n, ok := a.(actionNamer); ok {
		return n.ActionName()
	}
	v := reflect.ValueOf(a)
	t := v.Type()
	if t.Kind() != reflect.Pointer {
		p := reflect.New(t)
		p.Elem().Set(v)
		if n, ok := p.Interface().(actionNamer); ok {
			return n.ActionName()
		}
	} else {
		t = t.Elem()
	}
	return snakeCase(t.Name())
}
