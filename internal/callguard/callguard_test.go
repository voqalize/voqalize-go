package callguard

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestSameAsPython checks LooksLikeCall and SpokenCall against Python's
// _looks_like_call and _SPOKEN_CALL on every text of testdata/cases.json
// (written by gen/cases.py with the pinned SDK).
func TestSameAsPython(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases [][3]any
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 1000 {
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		text := c[0].(string)
		call, decided := LooksLikeCall(text)
		var got any
		if decided {
			got = call
		}
		if got != c[1] {
			t.Errorf("LooksLikeCall(%q) = %v, Python %v", text, got, c[1])
		}
		if SpokenCall(text) != c[2].(bool) {
			t.Errorf("SpokenCall(%q) = %v, Python %v", text, !c[2].(bool), c[2])
		}
	}
}

func TestDecidedFalseOnlyWithCallFalse(t *testing.T) {
	for _, text := range []string{"", "{", "Tool", "{name"} {
		if call, decided := LooksLikeCall(text); decided || call {
			t.Errorf("LooksLikeCall(%q) = %v, %v; want undecided", text, call, decided)
		}
	}
}

func TestTables(t *testing.T) {
	for _, c := range []struct {
		r          rune
		word, prnt bool
	}{
		{'a', true, true}, {'_', true, true}, {'-', false, true}, {' ', false, true},
		{'\n', false, false}, {0x0660, true, true}, {0x0301, false, true}, {0x00A0, false, false},
		{0x4E00, true, true}, {0x10FFFF, false, false},
	} {
		if IsWord(c.r) != c.word || IsPrintable(c.r) != c.prnt {
			t.Errorf("%U: IsWord %v IsPrintable %v", c.r, IsWord(c.r), IsPrintable(c.r))
		}
	}
}

// parityPython is the Python with the pinned SDK named by PARITY_PYTHON (a
// relative path is from the repository root), or "" when it is not set.
func parityPython(t *testing.T) string {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: comparing against the committed Python output")
	}
	if !filepath.IsAbs(py) && filepath.Base(py) != py {
		py = filepath.Join("..", "..", py)
		abs, err := filepath.Abs(py)
		if err != nil {
			t.Fatal(err)
		}
		py = abs
	}
	return py
}

// TestGeneratedFilesAreCurrent reruns gen/gen.py and gen/cases.py with
// PARITY_PYTHON and fails when tables.go or testdata/cases.json differ from
// what they write.
func TestGeneratedFilesAreCurrent(t *testing.T) {
	py := parityPython(t)
	tmp := filepath.Join(t.TempDir(), "tables.go")
	cmd := exec.Command(py, "-I", "internal/callguard/gen/gen.py", tmp)
	cmd.Dir = filepath.Join("..", "..")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gen.py: %v\n%s", err, out)
	}
	compare(t, tmp, "tables.go")
	cmd = exec.Command(py, "-I", "internal/callguard/gen/cases.py")
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("cases.py: %v", err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, want) {
		t.Error("testdata/cases.json is stale: rerun gen/cases.py")
	}
}

func compare(t *testing.T, gotPath, wantPath string) {
	t.Helper()
	got, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is stale: rerun gen/gen.py", wantPath)
	}
}
