package pyjson

// DumpOptions are the json.dumps keyword arguments Dump does not take: the
// Stage tools write JSON as Python writes it with these (phase 3).
type DumpOptions struct {
	// Indent is json.dumps' indent: > 0 puts each array item and object
	// member on its own line, indented by Indent spaces per level, with ","
	// between items (no trailing space) and an empty array or object as []
	// or {}. 0 writes everything on one line.
	Indent int
	// Compact is separators=(",", ":"); otherwise the separators are ", "
	// and ": " on one line, and "," and ": " with Indent.
	Compact bool
	// NoASCII is ensure_ascii=False: non-ASCII code points are written as
	// themselves (a lone surrogate still as its \udXXX escape).
	NoASCII bool
	// SortKeys is sort_keys=True: object members by key, as Python sorts
	// str (by code point).
	SortKeys bool
}

// DumpWith writes a value tree (as Dump takes it) as Python's json.dumps does
// with these options. Owner: SP (doc/phase3-seams.md).
func DumpWith(v any, o DumpOptions) ([]byte, error) {
	panic("voqalize: not implemented")
}
