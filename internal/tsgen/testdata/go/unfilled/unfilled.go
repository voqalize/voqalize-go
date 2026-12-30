// Package unfilled has a shape both directions reach with a field only the brain
// fills. Python writes such a shape twice.
package unfilled

type Line struct {
	SKU   string `json:"sku"`
	Total int    `json:"total" jsonschema:"-"`
}

//voqalize:action
type Show struct {
	Line Line `json:"line"`
}

//voqalize:event
type Edited struct {
	Line Line `json:"line"`
}

//voqalize:event
type Left struct {
	Count int `json:"count" jsonschema:"-"`
}
