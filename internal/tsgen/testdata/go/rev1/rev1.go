// Package rev1 is fixture rev1.
package rev1

import (
	voqalize "github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/rev1/parts"
)

// Place it.
//
//voqalize:action
type PlaceOrder struct {
	parts.Stamp
	Branch    parts.Branch          `json:"branch"`
	Boxed     parts.Box[parts.Leaf] `json:"boxed"`
	BoxedStr  parts.Box[string]     `json:"boxed_str"`
	MaybeStrs *[]*string            `json:"maybe_strs"`
	// Line one.
	// Line two.
	Twice  *int    `json:"twice" jsonschema:"Line one.\nLine two."`
	Weight float64 `json:"weight"`
}

func (PlaceOrder) JSONSchemaDescription() string { return "Place it." }

//voqalize:action
type HTTPRequestSent struct {
	URL string `json:"url"`
}

//voqalize:action
type Get2FACode struct{}

//voqalize:event
type TreeChanged struct {
	Branch    parts.Branch   `json:"branch"`
	Leaf      *parts.Leaf    `json:"leaf,omitempty"`
	Labels    []string       `json:"labels,omitempty"`
	Counts    map[string]int `json:"counts,omitempty"`
	ExtraNote string         `json:"extra_note,omitempty"`
}

var _ = voqalize.Action(nil)
