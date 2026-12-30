// Package tsgen is `voqalize types`: it reads a Go package's Action and
// AppEvent types and writes the TypeScript half of the app contract, the same
// file Python's `voqalize types <module>` writes for the equivalent Python
// classes (voqalize/sdk/cli.py), byte for byte where the types are
// equivalent.
//
// The package is read statically: `go list -export -deps` builds its
// dependencies, and go/types checks the package itself against their export
// data (standard library only; no golang.org/x/tools).
//
// # Which types are actions and events
//
// Python collects the Action and AppEvent subclasses a module names. A Go
// Action is any struct (voqalize.Action is `any`), so the generator looks for
// what marks one in the package:
//
//   - an action: a struct type with an ActionName() string method, a struct
//     type passed to (*voqalize.Session).Dispatch or voqalize.ActionPayload in
//     the package, or a struct type whose doc comment holds the directive
//     line //voqalize:action;
//   - an event: a struct type with an EventName() string method, a struct
//     type passed to voqalize.NewAppEvents in the package, or a struct type
//     whose doc comment holds //voqalize:event.
//
// They are generated in declaration order, types declared in other packages
// (found at a call) first, in the order the package first uses them, as
// Python lists what a module imports before what it defines.
//
// The wire name is the constant ActionName/EventName returns (its body must
// be `return <string constant>`), else the type name in snake_case with
// Python's rule (OpenURL → open_url).
//
// # How Go types map
//
// Field names are encoding/json's (json tag, else the Go name; "-" skipped;
// embedded structs flattened by encoding/json's rules). Descriptions are doc
// comments: a type's becomes the interface's JSDoc, a field's (or its line
// comment) the property's, where Python takes the class docstring and
// Field(description=...). A type whose doc comment holds the directive line
// //voqalize:nodoc keeps its comments, and its fields', for Go readers.
//
// What a Go type tells the model apart from its comments (a jsonschema tag, a
// JSONSchemaDescription or JSONSchemaFieldDescriptions method) is left out:
// the file ships in the customer's web page, and that text is prompt wording.
// Python has one text for both readers, and writes it.
//
//	string                       string
//	bool                         boolean
//	integer and float kinds      number
//	*T                           T | null
//	[]T, [N]T                    T[]   ([]byte: string, base64 as encoding/json writes it)
//	map[K]V                      Record<string, V>
//	any, interfaces              unknown
//	json.RawMessage, wire.JSON   unknown
//	a json.Marshaler             unknown
//	an encoding.TextMarshaler    string
//	time.Time                    string
//	time.Duration                number
//	named struct                 its own interface, referenced by name
//	named string/integer type    an alias of its constants' union when its
//	  with constants of it         package (not the standard library)
//	                               declares some (a Python Enum)
//	other named types            what their underlying type maps to
//	anonymous struct             Record<string, unknown>
//
// A field tagged `json:",string"` is a string.
//
// # Differences from Python
//
// A field is optional (`name?:`) exactly when its json tag says omitempty or
// omitzero, in every shape: that is when encoding/json leaves it out of an
// action, and when an app may leave it out of an event (Go decodes a missing
// field as its zero value). A field with a default or default_factory tag
// follows Python's rule: optional only in a shape only events reach, since an
// action always sends it. A field tagged jsonschema:"-", which the brain sets
// and no sender may fill, is written as Python writes a computed_field: left out
// of a shape only events reach. In a shape that both reach, which Python writes
// twice, it is optional.
//
// A nil slice or map is sent as null by encoding/json, but is typed T[] /
// Record<...> (Python's list[T] / dict[str, V]); a slice that may be null is
// a *[]T. Two structs of one name in different packages are an error rather
// than pydantic's module-qualified names. time.Duration is a number where
// Python's timedelta is a string.
//
// An instantiated generic struct is named as pydantic names the Python
// generic model: the normalized Name[A,B] with each type argument in its
// Python name (string str, integers int, floats float, bool bool, []byte
// bytes, []T list[T], map[K]V dict[K, V], *T Union[T, NoneType], any Any,
// time.Time datetime, a struct or enum its own name), so Box[string] is
// Box_str_ and Box[[]int] Box_list_int__ (internal/pystr).
//
// These differences are also the user's: cmd/voqalize's doc and `voqalize
// types --help` list them.
package tsgen
