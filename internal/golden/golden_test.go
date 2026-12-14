package golden

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// TestGoldenResults runs the Go codec over every case in
// parity/golden/frames.json and, when PARITY_WRITE_RESULTS=1, writes what it
// did to parity/golden/go-results.json (parity/CONTRACT.md, "The test that
// writes it"). It records and never judges: it fails only when it cannot do
// its job.
func TestGoldenResults(t *testing.T) {
	root, err := findRoot()
	if err != nil {
		t.Fatal(err)
	}
	cases, err := loadCases(filepath.Join(root, "parity", "golden", "frames.json"))
	if err != nil {
		t.Fatal(err)
	}
	exempt, err := loadExemptions(filepath.Join(root, "parity", "surface.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var results []pyjson.Object
	for _, c := range cases {
		enc, dec := notInGo(exempt, c.Name)
		r, err := result(c, enc, dec)
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, r)
	}
	if os.Getenv("PARITY_WRITE_RESULTS") != "1" {
		return
	}
	out := filepath.Join(root, "parity", "golden", "go-results.json")
	if err := writeResults(out, results); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s (%d cases)", out, len(results))
}
