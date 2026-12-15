package voqalize

import "testing"

// Python 3.12's repr knows Unicode 15.0.0: a code point Go's newer tables
// call printable but Python leaves unassigned is escaped, as Python does.
func TestPyStrReprUsesPythonsPrintableSet(t *testing.T) {
	if got := pyStrRepr("nope\U0001fae9"); got != `'nope\U0001fae9'` {
		t.Fatal(got)
	}
}
