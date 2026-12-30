// Package tags is fixture tags.
package tags

import voqalize "github.com/voqalize/voqalize-go"

// A line of the basket. Both directions reach it.
type Line struct {
	SKU string `json:"sku"`
	// How many.
	Quantity int `json:"quantity" default:"1" limits:"ge=1,le=20" jsonschema:"How many."`
}

func (Line) JSONSchemaDescription() string {
	return "A line of the basket. Both directions reach it."
}

// Only a field no page fills reaches this from an event.
type Seen struct {
	At int `json:"at"`
}

// Only actions reach this.
type Price struct {
	Net   float64 `json:"net"`
	Gross float64 `json:"gross" jsonschema:"-"`
}

func (Price) JSONSchemaDescription() string { return "Only actions reach this." }

// Only events reach this.
type Edit struct {
	Line Line     `json:"line"`
	Why  string   `json:"why" default:"changed"`
	Tags []string `json:"tags" default_factory:"[]" limits:"max_length=3"`
	Seen Seen     `json:"seen" jsonschema:"-"`
}

func (Edit) JSONSchemaDescription() string { return "Only events reach this." }

// Put an item in the basket.
type AddItem struct {
	// The item's code.
	SKU string `json:"sku" limits:"min_length=1" jsonschema:"The item's code."`
	// How many.
	Quantity int `json:"quantity" default:"1" limits:"ge=1,le=20" jsonschema:"How many."`
	// What they asked for.
	Note  *string `json:"note" default:"null" jsonschema:"What they asked for."`
	Total float64 `json:"total" default:"0"`
	Price Price   `json:"price"`
	Lines int     `json:"lines" jsonschema:"-"`
}

const addItem = "Put an item in the basket."

func (AddItem) ActionName() string            { return "add_item" }
func (AddItem) JSONSchemaDescription() string { return addItem }

type BasketShown struct {
	Lines []Line `json:"lines" default_factory:"[]"`
}

func (BasketShown) ActionName() string { return "basket_shown" }

type BasketEdited struct {
	// What they changed.
	Edits []Edit `json:"edits" limits:"min_length=1" jsonschema:"What they changed."`
	Page  string `json:"page" default:"basket"`
	Count int    `json:"count" jsonschema:"-"`
}

var _, _ = voqalize.NewAppEvents(BasketEdited{})
