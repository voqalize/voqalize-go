package stage

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go/internal/pyunicode"
)

// The CU differential test: testdata/cu/python.json.gz holds inputs and
// Python's answers (written by testdata/cu/python.py with the pinned SDK);
// Go must give the same answer for every one. With PARITY_PYTHON set,
// TestCUPythonAnswersAreCurrent reruns the script and fails if the file
// would change.

const cuAnswers = "testdata/cu/python.json.gz"

type cuFile struct {
	Unicode string `json:"unicode"`
	Verbs   []string
	Configs map[string]struct {
		Auto  bool `json:"auto"`
		Check bool `json:"check"`
		Unit  int  `json:"unit"`
	} `json:"configs"`
	AutoRules []struct {
		Has  string              `json:"has"`
		Cues [][]json.RawMessage `json:"cues"`
	} `json:"auto_rules"`
	MaxCue    int                 `json:"max_cue"`
	Texts     []string            `json:"texts"`
	Fold      [][]json.RawMessage `json:"fold"`
	Sentences [][]json.RawMessage `json:"sentences"`
	Match     [][]json.RawMessage `json:"match"`
	Claims    [][]json.RawMessage `json:"claims"`
	Promises  [][]json.RawMessage `json:"promises"`
	Runs      []struct {
		Config string              `json:"config"`
		Text   int                 `json:"text"`
		Chunks []string            `json:"chunks"`
		Steps  [][]json.RawMessage `json:"steps"`
	} `json:"runs"`
}

func readCU(t *testing.T) *cuFile {
	t.Helper()
	f, err := os.Open(cuAnswers)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var file cuFile
	if err := json.NewDecoder(zr).Decode(&file); err != nil {
		t.Fatal(err)
	}
	if file.Unicode != pyunicode.UnicodeVersion {
		t.Fatalf("answers are Unicode %s, tables %s", file.Unicode, pyunicode.UnicodeVersion)
	}
	if file.MaxCue != MaxCue {
		t.Fatalf("MAX_CUE %d", file.MaxCue)
	}
	return &file
}

func un[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// same compares a Go value with Python's JSON by re-encoding the Go value
// and decoding both into plain JSON values.
func same(t *testing.T, got any, want json.RawMessage) bool {
	t.Helper()
	g, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if err := json.Unmarshal(g, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want, &b); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(a, b)
}

func optResult(s string, ok bool) any {
	if ok {
		return s
	}
	return nil
}

func TestCUTextFunctionsMatchPython(t *testing.T) {
	file := readCU(t)
	bad := 0
	report := func(what string, in any, got any, want json.RawMessage) {
		bad++
		if bad <= 30 {
			t.Errorf("%s %#v: Go %#v, Python %s", what, in, got, want)
		}
	}
	for _, c := range file.Fold {
		s := un[string](t, c[0])
		if got := Fold(s); !same(t, got, c[1]) {
			report("Fold", s, got, c[1])
		}
		if got := Tokens(s); !same(t, got, c[2]) {
			report("Tokens", s, got, c[2])
		}
	}
	for _, c := range file.Sentences {
		s := un[string](t, c[0])
		if got := Sentences(s); !same(t, got, c[1]) {
			report("Sentences", s, got, c[1])
		}
	}
	for _, c := range file.Match {
		want, options := un[string](t, c[0]), un[[]string](t, c[1])
		if got := optResult(MatchLabel(want, options)); !same(t, got, c[2]) {
			report("MatchLabel", []any{want, options}, got, c[2])
		}
	}
	for _, c := range file.Claims {
		claim, s := un[string](t, c[0]), un[string](t, c[1])
		if got := ClaimIn(claim, s); !same(t, got, c[2]) {
			report("ClaimIn", []string{claim, s}, got, c[2])
		}
	}
	for _, c := range file.Promises {
		objects, s := un[[]string](t, c[0]), un[string](t, c[1])
		if got := optResult(PromiseIn(objects, s)); !same(t, got, c[2]) {
			report("PromiseIn", []any{objects, s}, got, c[2])
		}
	}
	t.Logf("fold %d, sentences %d, match %d, claims %d, promises %d: %d differ",
		len(file.Fold), len(file.Sentences), len(file.Match), len(file.Claims), len(file.Promises), bad)
}

// recorder is a slog handler keeping each line as Python's sink does:
// ["log", level, message].
type recorder struct{ events *[]any }

func (r recorder) Enabled(context.Context, slog.Level) bool { return true }
func (r recorder) Handle(_ context.Context, rec slog.Record) error {
	*r.events = append(*r.events, []any{"log", rec.Level.String(), rec.Message})
	return nil
}
func (r recorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r recorder) WithGroup(string) slog.Handler      { return r }

func cueJSON(c RawCue) []any {
	var resolved any
	if c.Resolved != nil {
		resolved = c.Resolved
	}
	args := c.Args
	if args == nil {
		args = []string{}
	}
	return []any{c.Verb, args, c.At, c.Before, c.Unit, c.Auto, resolved, c.Sentence}
}

func TestCUCueParserMatchesPython(t *testing.T) {
	file := readCU(t)
	bad := 0
	for ri, run := range file.Runs {
		config := file.Configs[run.Config]
		var events []any
		opts := CueParserOptions{
			Unit:      config.Unit,
			OnUnknown: func(c RawCue) { events = append(events, []any{"unknown", cueJSON(c)}) },
			Logger:    slog.New(recorder{&events}),
		}
		if config.Auto {
			opts.Auto = func(sentence string, index int, placed []PlacedCue) []AutoCue {
				ps := []any{}
				for _, p := range placed {
					ps = append(ps, []any{p.Verb, p.Args})
				}
				events = append(events, []any{"auto", sentence, index, ps})
				var out []AutoCue
				for _, rule := range file.AutoRules {
					if !strings.Contains(sentence, rule.Has) {
						continue
					}
					for _, c := range rule.Cues {
						cue := AutoCue{Verb: un[string](t, c[0]), Args: un[[]string](t, c[1])}
						if off := un[*int](t, c[2]); off != nil {
							cue.Offset = *off
						}
						out = append(out, cue)
					}
				}
				return out
			}
		}
		if config.Check {
			opts.Check = func(raw RawCue) (RawCue, bool) {
				events = append(events, []any{"check", cueJSON(raw)})
				if len(raw.Args) > 0 && (raw.Args[0] == "Gone" || raw.Args[0] == "Nope") {
					return RawCue{}, false
				}
				back := RawCue{Verb: raw.Verb, Args: raw.Args, At: raw.At, Before: raw.Before, Unit: raw.Unit}
				switch raw.Verb {
				case "show":
					back.Resolved = slices.Clone(raw.Args)
					slices.Reverse(back.Resolved)
					if back.Resolved == nil {
						back.Resolved = []string{}
					}
				case "pick":
					back.Resolved = []string{}
				case "page":
					back.Args = []string{strings.Join(raw.Args, "/")}
				default:
					return raw, true
				}
				return back, true
			}
		}
		p := NewCueParser(file.Verbs, opts)
		for si, step := range run.Steps {
			var text string
			var cues []RawCue
			if si < len(run.Chunks) {
				text, cues = p.Feed(run.Chunks[si])
			} else {
				text, cues = p.Flush()
			}
			cs := []any{}
			for _, c := range cues {
				cs = append(cs, cueJSON(c))
			}
			if events == nil {
				events = []any{}
			}
			if !same(t, text, step[0]) || !same(t, cs, step[1]) || !same(t, events, step[2]) {
				bad++
				if bad <= 10 {
					got, _ := json.Marshal([]any{text, cs, events})
					t.Errorf("run %d (%s, text %d %q, chunks %q) step %d:\nGo     %s\nPython %s",
						ri, run.Config, run.Text, file.Texts[run.Text], run.Chunks, si, got, bytes.Join(
							[][]byte{step[0], step[1], step[2]}, []byte(",")))
				}
				break
			}
			events = events[:0]
		}
	}
	t.Logf("%d parser runs over %d texts: %d differ", len(file.Runs), len(file.Texts), bad)
}

// Python's parser is not chunking-invariant, and neither is Go's: at the
// start of each chunk, spaces and tabs after a space already said are
// skipped (meant for the space after a removed cue), so "a  b" fed one
// character at a time speaks "a b". The answers above hold Go to Python's
// result for every chunking instead.

// TestCUPythonAnswersAreCurrent reruns testdata/cu/python.py (PARITY_PYTHON)
// and fails when its answers differ from the committed ones.
func TestCUPythonAnswersAreCurrent(t *testing.T) {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: comparing against the committed Python answers")
	}
	if !filepath.IsAbs(py) && strings.ContainsRune(py, filepath.Separator) {
		py = filepath.Join("..", py)
	}
	out := filepath.Join(t.TempDir(), "python.json.gz")
	cmd := exec.Command(py, "-I", "testdata/cu/python.py", out)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	unzip := func(path string) []byte {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		zr, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(zr)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if !bytes.Equal(unzip(out), unzip(cuAnswers)) {
		t.Errorf("%s differs from what testdata/cu/python.py writes now: regenerate it", cuAnswers)
	}
}
