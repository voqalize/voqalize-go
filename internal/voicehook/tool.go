package voicehook

import "encoding/json"

// Declared is what voice.NewTool read of a tool's types when it was called: the
// schema of its argument model as pydantic writes it, $defs and all
// (Tool.Parameters has them written out in place), and of its result.
type Declared interface {
	// ArgsSchema is the argument type's, nil when it has no JSON fields.
	ArgsSchema() json.RawMessage
	// Once returns what make returned the first time it was asked for key, so
	// that a layer builds its own form of a tool once and not on every turn.
	Once(key string, make func() (json.RawMessage, error)) (json.RawMessage, error)
}

// DeclaredOf returns what NewTool read for tool, a voice.Tool; nil for one
// built by hand, or whose Args or Result is another type's now. Package voice
// sets it.
var DeclaredOf func(tool any) Declared
