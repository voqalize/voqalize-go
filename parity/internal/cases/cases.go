// Package cases is the parity bench's layer 3 (parity/CONTRACT.md, "Layer 3:
// frame behavior"): the shared case files (parity/cases/*.json), the results
// both runners write (parity/cases/results/{python,go}.json), and the one rule
// that compares a result with a case's expect.
//
// The Go runner is this package's test TestCaseResults; the Python runner is
// parity/python/cases_runner.py.
package cases

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/voqalize/voqalize-go/parity/brains/scripted"
)

// Case is one parity/cases/<name>.json.
type Case struct {
	Name string `json:"name"`
	// About says what the case shows, in a sentence or two.
	About string `json:"about"`
	// Invariant names the wire.md invariant the case is the named test of
	// (one of Invariants), or is empty.
	Invariant string `json:"invariant,omitempty"`
	// Phase is the Go phase that brings what the case needs (2 for
	// Configure, ReportStep, AppEvents); 0 or 1 for what Go has since phase 1.
	Phase int `json:"phase,omitempty"`
	// InboundQueueSize is run_session's inbound_queue_maxsize /
	// RunOptions.InboundQueueSize; 0 = the default.
	InboundQueueSize int `json:"inbound_queue_size,omitempty"`
	// GoDiffers accepts a difference: Go's result is still compared, and a
	// difference is listed with this reason, not counted as an error, as long
	// as Go's result is exactly the pinned one (go_differs/<name>.json, see
	// LoadPins): an accepted difference is pinned, so a new one is an error.
	GoDiffers string          `json:"go_differs,omitempty"`
	Brain     scripted.Script `json:"brain"`
	Steps     []Step          `json:"steps"`
	// Ended is how the session must end: "ok" (the default: RunSession /
	// run_session returned normally), "error" (it returned an error / raised)
	// or "hung" (it had not returned when nothing could run any more).
	Ended string `json:"ended,omitempty"`
}

// Step is one thing the fake Voqalize does, then what must have come out by
// the time the session settled.
type Step struct {
	Send       json.RawMessage `json:"send,omitempty"`     // an Envelope as protobuf JSON
	SendHex    string          `json:"send_hex,omitempty"` // raw bytes
	Open       string          `json:"open,omitempty"`     // a gate
	AdvanceMs  int64           `json:"advance_ms,omitempty"`
	HoldWrites *bool           `json:"hold_writes,omitempty"`
	Close      bool            `json:"close,omitempty"`
	Note       string          `json:"note,omitempty"`
	Expect     StepResult      `json:"expect"`
}

// Action names the step's action ("send", "send_hex", ...), "" when it has
// none, "(several)" when it has more than one.
func (s Step) Action() string {
	var names []string
	if len(s.Send) > 0 {
		names = append(names, "send")
	}
	if s.SendHex != "" {
		names = append(names, "send_hex")
	}
	if s.Open != "" {
		names = append(names, "open")
	}
	if s.AdvanceMs != 0 {
		names = append(names, "advance_ms")
	}
	if s.HoldWrites != nil {
		names = append(names, "hold_writes")
	}
	if s.Close {
		names = append(names, "close")
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return "(several)"
}

// StepResult is what came out during one step: the frames the brain wrote, in
// order (each an Envelope as protobuf JSON, proto field names), the scripted
// brain's log entries, and whether RunSession / run_session returned.
type StepResult struct {
	Frames   []any    `json:"frames,omitempty"`
	Log      []string `json:"log,omitempty"`
	Returned bool     `json:"returned,omitempty"`
}

// Result is one runner's result for one case.
type Result struct {
	Name  string       `json:"name"`
	Steps []StepResult `json:"steps"`
	Ended string       `json:"ended"`
}

// Results is parity/cases/results/<language>.json.
type Results struct {
	Source string   `json:"source"`
	Cases  []Result `json:"cases"`
}

// Invariants are the nine wire.md invariants ("### Invariants"), by the name
// a case's "invariant" uses, in the order wire.md lists them.
var Invariants = []string{
	"session_start_first",
	"brackets_balance",
	"one_speech_id_per_unit",
	"speech_names_its_turn",
	"watermark_one_way",
	"one_response_per_request",
	"floor_free_outside_turn",
	"heard_text_is_delivered_prefix",
	"one_finalize_per_bracket",
}

// Load reads every parity/cases/*.json under dir, sorted by name, checking
// each against the schema. Unknown keys are an error.
func Load(dir string) ([]Case, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no cases in %s", dir)
	}
	sort.Strings(paths)
	var out []Case
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var c Case
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if want := strings.TrimSuffix(filepath.Base(p), ".json"); c.Name != want {
			return nil, fmt.Errorf("%s: name %q is not the file name", p, c.Name)
		}
		if err := c.Check(); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out = append(out, c)
	}
	return out, nil
}

// Check is the case schema (parity/CONTRACT.md, "Case files").
func (c Case) Check() error {
	if strings.TrimSpace(c.About) == "" {
		return fmt.Errorf("about is empty")
	}
	if c.Invariant != "" && !slices.Contains(Invariants, c.Invariant) {
		return fmt.Errorf("invariant %q is not one of %v", c.Invariant, Invariants)
	}
	if c.Phase < 0 || c.Phase > 4 {
		return fmt.Errorf("phase %d is not 1-4", c.Phase)
	}
	if c.GoDiffers != "" && reasonLen(c.GoDiffers) < 8 {
		return fmt.Errorf("go_differs reason %q is shorter than 8 characters", c.GoDiffers)
	}
	switch {
	case c.Ended == "", c.Ended == "ok", c.Ended == "hung", c.Ended == "error":
	default:
		return fmt.Errorf("ended %q is not ok, error or hung", c.Ended)
	}
	for hook, table := range c.Brain {
		if !slices.Contains(hooks, hook) {
			return fmt.Errorf("brain: unknown hook %q", hook)
		}
		for key, actions := range table {
			for _, a := range actions {
				if !scripted.Known(a.Do) {
					return fmt.Errorf("brain.%s.%s: unknown action %q", hook, key, a.Do)
				}
			}
		}
	}
	if len(c.Steps) == 0 {
		return fmt.Errorf("no steps")
	}
	for i, s := range c.Steps {
		switch s.Action() {
		case "":
			return fmt.Errorf("step %d: no action", i+1)
		case "(several)":
			return fmt.Errorf("step %d: more than one action", i+1)
		}
		if s.Close && i != len(c.Steps)-1 {
			return fmt.Errorf("step %d: close must be the last step", i+1)
		}
	}
	if !c.Steps[len(c.Steps)-1].Close {
		return fmt.Errorf("the last step must be {\"close\": true}")
	}
	return nil
}

var hooks = []string{"session_start", "greet", "message", "idle", "rtvi", "finalize", "error", "session_end"}

func reasonLen(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) && !unicode.Is(unicode.Cf, r) {
			n++
		}
	}
	return n
}

// GoRuns reports whether the Go runner can run c with this build: every
// action of its brain is one the Go scripted brain supports. A case it cannot
// run is pending.
func (c Case) GoRuns() bool {
	for _, table := range c.Brain {
		for _, actions := range table {
			for _, a := range actions {
				if !scripted.Supported(a.Do) {
					return false
				}
			}
		}
	}
	return true
}

// WantEnded is the case's Ended with its default.
func (c Case) WantEnded() string {
	if c.Ended == "" {
		return "ok"
	}
	return c.Ended
}

// LoadResults reads a results file; (nil, nil) when it does not exist.
func LoadResults(path string) (*Results, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Results
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &r, nil
}

// PinDir is the directory, under the case directory, that holds the pinned
// Go result of each go_differs case: go_differs/<name>.json, one Result.
// They are committed, and rewritten only deliberately (make
// parity-cases-pin), after a person has read the new difference.
const PinDir = "go_differs"

// LoadPins reads every <dir>/*.json as a pinned Result keyed by its name (the
// file name); an absent dir is no pins. Unknown keys are an error.
func LoadPins(dir string) (map[string]Result, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	pins := map[string]Result{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var r Result
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		dec.UseNumber()
		if err := dec.Decode(&r); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if want := strings.TrimSuffix(filepath.Base(p), ".json"); r.Name != want {
			return nil, fmt.Errorf("%s: name %q is not the file name", p, r.Name)
		}
		pins[r.Name] = r
	}
	return pins, nil
}

// WritePin writes r as the pinned Go result <dir>/<name>.json (2-space
// indent). Each step's log is grouped by stream (each stream's order kept),
// since how streams interleave is scheduling, so the file is the same on
// every run.
func (r Result) WritePin(dir string) error {
	r.Steps = slices.Clone(r.Steps)
	for i := range r.Steps {
		log := slices.Clone(r.Steps[i].Log)
		slices.SortStableFunc(log, func(a, b string) int { return strings.Compare(streamOf(a), streamOf(b)) })
		r.Steps[i].Log = log
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, r.Name+".json"), b.Bytes(), 0o644)
}

// ComparePinned holds got to a go_differs case's pinned Go result by the same
// rule as Compare (frames, each log stream, returned, ending), and returns
// every difference.
func ComparePinned(c Case, pin Result, got Result) []string {
	if len(pin.Steps) != len(c.Steps) {
		return []string{fmt.Sprintf("the pin has %d step results for %d steps: re-pin", len(pin.Steps), len(c.Steps))}
	}
	pinned := c
	pinned.Steps = slices.Clone(c.Steps)
	for i := range pinned.Steps {
		pinned.Steps[i].Expect = pin.Steps[i]
	}
	pinned.Ended = pin.Ended
	return Compare(pinned, got)
}

// Write writes results deterministically (sorted by name, 2-space indent).
func (r *Results) Write(path string) error {
	sort.Slice(r.Cases, func(i, j int) bool { return r.Cases[i].Name < r.Cases[j].Name })
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

// Compare is the rule both runners' results are held to: step by step, the
// frames equal and in order (JSON deep equality, numbers by value), each log
// stream's entries equal and in order (how streams interleave is scheduling,
// not behavior), Returned equal; then the ending. It returns every
// difference, "" when there is none.
func Compare(c Case, got Result) []string {
	var diffs []string
	if len(got.Steps) != len(c.Steps) {
		return []string{fmt.Sprintf("%d step results for %d steps", len(got.Steps), len(c.Steps))}
	}
	for i, s := range c.Steps {
		want, res := s.Expect, got.Steps[i]
		if !equalJSON(want.Frames, res.Frames) {
			diffs = append(diffs, fmt.Sprintf("step %d (%s): frames: %s", i+1, s.Action(), listDiff(frameLines(want.Frames), frameLines(res.Frames))))
		}
		if !reflect.DeepEqual(Streams(want.Log), Streams(res.Log)) {
			diffs = append(diffs, fmt.Sprintf("step %d (%s): log: %s", i+1, s.Action(), listDiff(want.Log, res.Log)))
		}
		if want.Returned != res.Returned {
			diffs = append(diffs, fmt.Sprintf("step %d (%s): session returned: want %t, got %t", i+1, s.Action(), want.Returned, res.Returned))
		}
	}
	if c.WantEnded() != got.Ended {
		diffs = append(diffs, fmt.Sprintf("ended: want %s, got %s", c.WantEnded(), got.Ended))
	}
	return diffs
}

// Streams groups log entries by stream (the "[...]" prefix), keeping each
// stream's order.
func Streams(log []string) map[string][]string {
	out := map[string][]string{}
	for _, e := range log {
		stream := streamOf(e)
		out[stream] = append(out[stream], e)
	}
	return out
}

// streamOf is a log entry's stream: its "[...]" prefix, "" when it has none.
func streamOf(e string) string {
	if strings.HasPrefix(e, "[") {
		if i := strings.Index(e, "]"); i > 0 {
			return e[1:i]
		}
	}
	return ""
}

func equalJSON(a, b []any) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	return Canonical(a) == Canonical(b)
}

// Canonical is v as compact JSON with sorted keys and numbers normalized, so
// that two values are deep-equal exactly when their Canonical forms are.
func Canonical(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("<%v>", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var x any
	if err := dec.Decode(&x); err != nil {
		return fmt.Sprintf("<%v>", err)
	}
	x = normNumbers(x)
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(x)
	return strings.TrimRight(out.String(), "\n")
}

func normNumbers(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			v[k] = normNumbers(x)
		}
	case []any:
		for i, x := range v {
			v[i] = normNumbers(x)
		}
	case json.Number:
		if f, err := v.Float64(); err == nil {
			return json.Number(fmt.Sprint(f))
		}
	}
	return v
}

func frameLines(fs []any) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = Canonical(f)
	}
	return out
}

// listDiff says where two lists first differ.
func listDiff(want, got []string) string {
	for i := 0; i < len(want) || i < len(got); i++ {
		var w, g string
		if i < len(want) {
			w = want[i]
		} else {
			w = "(nothing)"
		}
		if i < len(got) {
			g = got[i]
		} else {
			g = "(nothing)"
		}
		if w != g {
			return fmt.Sprintf("item %d of %d/%d: want %s, got %s", i+1, len(want), len(got), w, g)
		}
	}
	return fmt.Sprintf("same items in another order across streams: want %v, got %v", want, got)
}
