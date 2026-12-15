package callguard

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestSpokenSameAsPython checks SpokenCallIndex, TailStart and
// MayOpenSpokenCall against Python's _SPOKEN_CALL.search(text, start),
// _tail_start and _may_open_spoken_call on every (text, start) of
// testdata/spoken.json (written by gen/spoken.py with the pinned SDK).
func TestSpokenSameAsPython(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "spoken.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases [][5]any
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 1000 {
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		text := c[0].(string)
		start := int(c[1].(float64))
		want := -1
		if c[2] != nil {
			want = int(c[2].(float64))
		}
		if got := SpokenCallIndex(text, start); got != want {
			t.Errorf("SpokenCallIndex(%q, %d) = %d, Python %d", text, start, got, want)
		}
		if got, want := TailStart(text, start), int(c[3].(float64)); got != want {
			t.Errorf("TailStart(%q, %d) = %d, Python %d", text, start, got, want)
		}
		rest := string([]rune(text)[start:])
		if got, want := MayOpenSpokenCall(rest), c[4].(bool); got != want {
			t.Errorf("MayOpenSpokenCall(%q) = %v, Python %v", rest, got, want)
		}
	}
}

func TestMaxSpokenCallHead(t *testing.T) {
	if MaxSpokenCallHead != len("certain_tool_call") {
		t.Fatalf("MaxSpokenCallHead = %d", MaxSpokenCallHead)
	}
}

// TestSpokenGeneratedFileIsCurrent reruns gen/spoken.py with PARITY_PYTHON
// and fails when testdata/spoken.json differs from what it writes.
func TestSpokenGeneratedFileIsCurrent(t *testing.T) {
	py := parityPython(t)
	cmd := exec.Command(py, "-I", "internal/callguard/gen/spoken.py")
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("spoken.py: %v", err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "spoken.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, want) {
		t.Error("testdata/spoken.json is stale: rerun gen/spoken.py")
	}
}
