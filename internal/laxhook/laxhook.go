// Package laxhook hands the module's other packages the root package's lax
// reader (pydantic's default validation, the rules AppEvents.Parse follows)
// without exporting it: the root package sets Decode in its init, and every
// package that imports the root (voqalize/voice does) finds it set.
package laxhook

// Decode reads raw (JSON text, read as Python's json.loads reads it) into
// ptr, a pointer to a struct (or to a pointer to one), as a pydantic model's
// model_validate reads the dict: each value laxly, every required field
// present, keys matched exactly (case included), an unknown key ignored
// unless the struct is an Action or an AppEvent (extra="forbid", as a nested
// one is), and a value of a type with a JSONSchemaEnum method one of its
// values (Python's Literal). Text that is not a JSON object is refused.
var Decode func(raw []byte, ptr any) error
