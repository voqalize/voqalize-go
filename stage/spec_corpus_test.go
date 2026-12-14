package stage

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"
)

// While CU's Tokens is not built (it panics), the tests of the spec stand in
// a splitter that agrees with it on the words these tests use: runs of
// letters, marks, digits and ', lowercased. On the integration branch
// Tokens itself runs.
func init() {
	defer func() {
		if recover() != nil {
			moveTokens = standInTokens
		}
	}()
	Tokens("probe")
}

func standInTokens(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) || r == '\'')
	})
}

// needs skips a test whose subject another phase-3 builder has not built
// yet (its stub panics "not implemented"); on the integration branch it
// runs.
func needs(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			if s, ok := r.(string); ok && s == "voqalize: not implemented" {
				t.Skip("waits for another builder's part (stub not implemented)")
			}
			panic(r)
		}
	}()
	f()
}

type corpusCase struct {
	Text   string `json:"text"`
	Python struct {
		Canonical *string `json:"canonical"`
		SHA256    string  `json:"sha256"`
		Errors    []struct {
			Loc  []string `json:"loc"`
			Type string   `json:"type"`
			Msg  string   `json:"msg"`
		} `json:"errors"`
		Exception string `json:"exception"`
	} `json:"python"`
}

// corpusDiffers are the corpus texts Go reads otherwise than Python, each
// with the reason (documented on LoadSpec's callers and in the report).
var corpusDiffers = map[string]string{}

// TestSpecCorpus is LoadSpec against Python's load_spec over
// testdata/spec_corpus.json: the same accept or refuse; for an accepted spec
// the same canonical text and hash; for a refused one the same error
// locations, and Python's message wherever a validator raised a ValueError.
func TestSpecCorpus(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "spec_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []corpusCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		spec, err := LoadSpec([]byte(c.Text))
		py := c.Python
		switch {
		case py.Canonical != nil:
			if err != nil {
				t.Errorf("%s\n  Python accepts it; Go: %v", c.Text, err)
				continue
			}
			if got := spec.Canonical(); got != *py.Canonical {
				t.Errorf("%s\n  canonical:\n  go %s\n  py %s", c.Text, got, *py.Canonical)
			}
			if got := spec.SHA256(); got != py.SHA256 {
				t.Errorf("%s\n  sha256 %s, Python %s", c.Text, got, py.SHA256)
			}
		case err == nil:
			t.Errorf("%s\n  Python refuses it (%v%s); Go accepts it", c.Text, py.Errors, py.Exception)
		case py.Errors != nil:
			var se *specError
			if !errors.As(err, &se) {
				t.Errorf("%s\n  not a specError: %v", c.Text, err)
				continue
			}
			var want, got []string
			for _, e := range py.Errors {
				w := strings.Join(e.Loc, ".") + ": " + e.Msg
				if e.Type == "json_invalid" {
					// Python's JSON parser words its errors otherwise.
					w = "invalid JSON"
				}
				want = append(want, w)
			}
			for i, e := range se.errs {
				g := strings.Join(e.loc, ".") + ": " + e.msg
				if i < len(py.Errors) && py.Errors[i].Type == "json_invalid" && strings.HasPrefix(e.msg, "Invalid JSON: ") {
					g = "invalid JSON"
				}
				got = append(got, g)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s\n  errors:\n  go %q\n  py %q", c.Text, got, want)
			}
		}
	}
}

// TestSpecCorpusIsCurrent re-runs testdata/spec_corpus.py when PARITY_PYTHON
// names a Python with the pinned SDK (a relative path is from the repository
// root) and checks the committed output is what it writes.
// PARITY_WRITE_RESULTS=1 rewrites it.
func TestSpecCorpusIsCurrent(t *testing.T) {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: comparing against the committed Python output")
	}
	if !filepath.IsAbs(py) && strings.Contains(py, string(filepath.Separator)) {
		py = filepath.Join("..", py)
	}
	out, err := exec.Command(py, "-I", filepath.Join("testdata", "spec_corpus.py")).Output()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "spec_corpus.json")
	if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
		if err := os.WriteFile(path, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, want) {
		t.Fatalf("%s is stale: run the script and commit its output", path)
	}
}
