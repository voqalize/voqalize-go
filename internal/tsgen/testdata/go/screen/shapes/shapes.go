// Package shapes holds the nested shapes the actions and events reach for,
// from a second package (the parity twin of py/screen/shapes.py).
package shapes

// How loudly to show it.
type Urgency string

const (
	UrgencyLow    Urgency = "low"
	UrgencyHigh   Urgency = "high"
	UrgencyQuoted Urgency = "it's"
)

// The JSONSchema* methods repeat the doc comments and constants for
// voqalize.JSONSchema, which reads types at run time.

func (Urgency) JSONSchemaDescription() string { return "How loudly to show it." }
func (Urgency) JSONSchemaEnum() []any         { return []any{UrgencyLow, UrgencyHigh, UrgencyQuoted} }

type Level int

const (
	LevelOne Level = iota + 1
	LevelTwo
)

func (Level) JSONSchemaEnum() []any { return []any{LevelOne, LevelTwo} }

// One line of the table.
type Row struct {
	// What the row is called.
	Label  string  `json:"label" jsonschema:"What the row is called."`
	Amount float64 `json:"amount"`
	Count  int     `json:"count"`
}

func (Row) JSONSchemaDescription() string { return "One line of the table." }

// A tree, so a shape can reach itself.
type Node struct {
	Name     string `json:"name"`
	Children []Node `json:"children"`
}

func (Node) JSONSchemaDescription() string { return "A tree, so a shape can reach itself." }

// What the person narrowed the list to (only an event reaches this).
type Filter struct {
	Query string    `json:"query"`
	Limit int       `json:"limit,omitempty"`
	Tags  *[]string `json:"tags,omitempty"`
}

func (Filter) JSONSchemaDescription() string {
	return "What the person narrowed the list to (only an event reaches this)."
}

type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}
