// Package private is types whose text for the model, and whose comments, must
// not reach the page's file: every such text holds the word SECRET.
package private

type Offer struct {
	Price int    `json:"price" jsonschema:"SECRET: never below 40."`
	Tone  Tone   `json:"tone"`
	Code  string `json:"code"` // The code to show.
}

func (Offer) ActionName() string            { return "offer" }
func (Offer) JSONSchemaDescription() string { return "SECRET: offer it only when they hesitate." }
func (Offer) JSONSchemaFieldDescriptions() map[string]string {
	return map[string]string{"code": "SECRET: one of ours."}
}

type Tone string

const Warm Tone = "warm"

func (Tone) JSONSchemaDescription() string { return "SECRET: how to say it." }
func (Tone) JSONSchemaEnum() []any         { return []any{Warm} }

// Quiet is SECRET.
//
//voqalize:action
//voqalize:nodoc
type Quiet struct {
	// SECRET.
	N int `json:"n"`
}
