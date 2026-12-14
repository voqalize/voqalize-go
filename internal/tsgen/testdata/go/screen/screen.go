// Package screen is a brain-shaped package the generator is pointed at (the
// parity twin of py/screen/actions.py).
package screen

import (
	voqalize "github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/screen/shapes"
)

const NotAnAction = 3

// Put the table up.
type ShowTable struct {
	Rows     []shapes.Row          `json:"rows"`
	Title    string                `json:"title"`
	Caption  *string               `json:"caption"`
	Urgency  shapes.Urgency        `json:"urgency"`
	Level    shapes.Level          `json:"level"`
	Meta     map[string]string     `json:"meta"`
	Extra    map[string]any        `json:"extra"`
	Anything any                   `json:"anything"`
	Tag      string                `json:"data-tag"`
	Scores   []*int                `json:"scores"`
	ByID     map[string]shapes.Row `json:"by_id"`
	Tree     *shapes.Node          `json:"tree"`
	Flag     bool                  `json:"flag"`
	Raw      []byte                `json:"raw"`
	// Where it sits.
	Pin shapes.Point `json:"pin" jsonschema:"Where it sits."`
}

// The JSONSchemaDescription methods repeat the doc comments for
// voqalize.JSONSchema, which reads types at run time.
func (ShowTable) JSONSchemaDescription() string { return "Put the table up." }

// Take it down again.
//
// Answered by `table_closed`; see :meth:`Desk.on_rtvi` for what that does.
// A comment end */ stays inside.
type Dismiss struct{}

func (Dismiss) ActionName() string { return "close_it" }

func (Dismiss) JSONSchemaDescription() string {
	return "Take it down again.\n\nAnswered by ``table_closed``; see :meth:`Desk.on_rtvi` for what that does.\nA comment end */ stays inside."
}

//voqalize:action
type OpenURL struct {
	URL    string `json:"url"`
	NewTab bool   `json:"new_tab"`
}

// The person picked a row.
//
//voqalize:event
type RowPicked struct {
	Row      shapes.Row `json:"row"`
	Index    int        `json:"index"`
	Note     *string    `json:"note,omitempty"`
	Quantity int        `json:"quantity,omitempty"`
}

func (RowPicked) JSONSchemaDescription() string { return "The person picked a row." }

type FilterChanged struct {
	Filter shapes.Filter `json:"filter"`
	At     *shapes.Point `json:"at,omitempty"`
}

func (FilterChanged) EventName() string { return filterSet }

const filterSet = "filter_set"

type Ping struct{}

// Events registers the app events; registering is what makes Ping one.
var Events, _ = voqalize.NewAppEvents(RowPicked{}, FilterChanged{}, Ping{})

// Unrelated is a struct nothing marks as an action or an event: not generated.
type Unrelated struct {
	X int `json:"x"`
}

// show dispatches ShowTable, which is what makes it an action.
func show(s *voqalize.Session) error {
	return s.Dispatch(ShowTable{})
}

var _ = show
