// Package laxhook hands the module's other packages the root package's lax
// reader (pydantic's default validation, the rules AppEvents.Parse follows)
// and its schema of a tool's argument model, without exporting them: the root
// package sets both in its init, and every package that imports the root
// (voqalize/voice does) finds them set.
package laxhook

import "reflect"

// ToolSchema is voqalize.JSONSchema of struct type t as pydantic writes the
// model a tool takes rather than an Action or AppEvent: a type with a
// JSONSchemaEnum method is a Literal, written in place under the field's own
// title, and "additionalProperties": false is on t only when t itself is an
// action or an event. result: t is what the tool returns, which is declared and
// never read, so a default or limits tag that cannot be read is passed over.
var ToolSchema func(t reflect.Type, result bool) ([]byte, error)

// Decode reads raw (JSON text, read as Python's json.loads reads it) into
// ptr, a pointer to a struct (or to a pointer to one), as a pydantic model's
// model_validate reads the dict: each value laxly, every required field
// present, keys matched exactly (case included), an unknown key ignored
// unless the struct is an Action or an AppEvent (extra="forbid", as a nested
// one is), and a value of a type with a JSONSchemaEnum method one of its
// values (Python's Literal). Text that is not a JSON object is refused.
var Decode func(raw []byte, ptr any) error
