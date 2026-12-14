// Package rev3 is fixture rev3.
package rev3

import (
	voqalize "github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/rev3/other"
)

// Both directions reach this.
type Payload struct {
	A int     `json:"a"`
	B *string `json:"b"`
}

func (Payload) JSONSchemaDescription() string { return "Both directions reach this." }

type EventOnly struct {
	C int       `json:"c,omitempty"`
	D other.Pos `json:"d"`
	E *[]string `json:"e,omitempty"`
}

type Show struct {
	Payload Payload `json:"payload"`
	DataX   string  `json:"data-x"`
	Two     int     `json:"2x"`
	Dollar  string  `json:"$ok"`
	Under   string  `json:"_u"`
}

func (Show) ActionName() string { return "show" }

// Clicked it.
//
// See :func:`do_it` and :attr:`x.y`.
type Clicked struct {
	Payload Payload   `json:"payload"`
	Extra   EventOnly `json:"extra"`
	When    *string   `json:"when,omitempty"`
}

func (Clicked) EventName() string { return "ui.clicked" }

func (Clicked) JSONSchemaDescription() string {
	return "Clicked it.\n\nSee :func:`do_it` and :attr:`x.y`."
}

type Typed struct {
	// What was typed */ here.
	Text string `json:"text" jsonschema:"What was typed */ here."`
}

var Events, _ = voqalize.NewAppEvents(Clicked{}, Typed{})

func run(s *voqalize.Session) error {
	if err := s.Dispatch(other.Ping{N: 1}); err != nil {
		return err
	}
	return s.Dispatch(Show{})
}

var _ = run
