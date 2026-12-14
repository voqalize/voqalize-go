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

type Level int

const (
	LevelOne Level = iota + 1
	LevelTwo
)

// One line of the table.
type Row struct {
	// What the row is called.
	Label  string  `json:"label"`
	Amount float64 `json:"amount"`
	Count  int     `json:"count"`
}

// A tree, so a shape can reach itself.
type Node struct {
	Name     string `json:"name"`
	Children []Node `json:"children"`
}

// What the person narrowed the list to (only an event reaches this).
type Filter struct {
	Query string    `json:"query"`
	Limit int       `json:"limit,omitempty"`
	Tags  *[]string `json:"tags,omitempty"`
}

type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}
