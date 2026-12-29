// Package tags is fixture tags.
package tags

import voqalize "github.com/voqalize/voqalize-go"

// Line keeps its comments here: the page reads what the model reads.
//
//voqalize:nodoc
type Line struct {
	// Codes are upper case since the import of 2025.
	SKU string `json:"sku"`
	// Checked against the stock too.
	Quantity int `json:"quantity" default:"1" limits:"ge=1,le=20" jsonschema:"How many."`
}

func (Line) JSONSchemaDescription() string {
	return "A line of the basket. Both directions reach it."
}

// Only events reach this.
type Edit struct {
	Line Line     `json:"line"`
	Why  string   `json:"why" default:"changed"`
	Tags []string `json:"tags" default_factory:"[]" limits:"max_length=3"`
}

func (Edit) JSONSchemaDescription() string { return "Only events reach this." }

type AddItem struct {
	SKU      string  `json:"sku" limits:"min_length=1" jsonschema:"The item's code."`
	Quantity int     `json:"quantity" default:"1" limits:"ge=1,le=20" jsonschema:"How many."`
	Note     *string `json:"note" default:"null" jsonschema:"What they asked for."`
	Total    float64 `json:"total" default:"0"`
}

const addItem = "Put an item in the basket."

func (AddItem) ActionName() string            { return "add_item" }
func (AddItem) JSONSchemaDescription() string { return addItem }

type BasketShown struct {
	Lines []Line `json:"lines" default_factory:"[]"`
}

func (BasketShown) ActionName() string { return "basket_shown" }

type BasketEdited struct {
	Edits []Edit `json:"edits" limits:"min_length=1" jsonschema:"What they changed."`
	Page  string `json:"page" default:"basket"`
}

var _, _ = voqalize.NewAppEvents(BasketEdited{})
