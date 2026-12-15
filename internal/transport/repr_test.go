package transport

import "testing"

// Python 3.12's repr knows Unicode 15.0.0: a code point Go's newer tables
// call printable but Python leaves unassigned is escaped, as Python does.
func TestPyStrReprUsesPythonsPrintableSet(t *testing.T) {
	for in, want := range map[string]string{
		"nope\U0001fae9": `'nope\U0001fae9'`, // U+1FAE9: Unicode 16
		"é😀":             `'é😀'`,
		"a\x00'":         `"a\x00'"`,
	} {
		if got := PyStrRepr(in); got != want {
			t.Errorf("PyStrRepr(%q) = %s, want %s", in, got, want)
		}
	}
}
