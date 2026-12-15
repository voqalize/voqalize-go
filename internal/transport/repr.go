package transport

import "github.com/voqalize/voqalize-go/internal/pyunicode"

// PyStrRepr is Python's repr of a str (the root package's pyStrRepr, which
// package wire cannot import): pyunicode.Repr, whose printable set is the
// pinned Python's (Unicode 15.0.0), not Go's newer unicode tables.
func PyStrRepr(s string) string { return pyunicode.Repr(s) }
