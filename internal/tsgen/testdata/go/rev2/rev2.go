// Package rev2 is fixture rev2.
package rev2

import "time"

// Colour to paint.
type Color string

const (
	ColorRed   Color = "red"
	ColorBack  Color = `back\slash`
	ColorQuote Color = "it's"
	ColorUni   Color = "café"
)

func (Color) JSONSchemaDescription() string { return "Colour to paint." }
func (Color) JSONSchemaEnum() []any         { return []any{ColorRed, ColorBack, ColorQuote, ColorUni} }

type Priority int

const (
	PriorityNeg  Priority = -1
	PriorityLow  Priority = 0
	PriorityHigh Priority = 5
)

func (Priority) JSONSchemaEnum() []any { return []any{PriorityNeg, PriorityLow, PriorityHigh} }

type Ratio float64

const (
	RatioHalf Ratio = 0.5
	RatioOne  Ratio = 1.0
)

func (Ratio) JSONSchemaEnum() []any { return []any{RatioHalf, RatioOne} }

// Only an event reaches this.
type Mode string

const (
	ModeA Mode = "a"
	ModeB Mode = "b"
)

func (Mode) JSONSchemaDescription() string { return "Only an event reaches this." }
func (Mode) JSONSchemaEnum() []any         { return []any{ModeA, ModeB} }

// Plain is a named string with no constants.
type Plain string

//voqalize:action
type SetTheme struct {
	Color  Color               `json:"color"`
	Colors []Color             `json:"colors"`
	Maybe  *Color              `json:"maybe"`
	Prio   Priority            `json:"prio"`
	ByPrio map[string]Priority `json:"by_prio"`
	Ratio  Ratio               `json:"ratio"`
	When   time.Time           `json:"when"`
	Plain  Plain               `json:"plain"`
}

//voqalize:event
type ModeChanged struct {
	Mode  Mode       `json:"mode"`
	Modes []Mode     `json:"modes"`
	Prio  *Priority  `json:"prio,omitempty"`
	When  *time.Time `json:"when,omitempty"`
}
