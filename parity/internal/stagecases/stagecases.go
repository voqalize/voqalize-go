// Package stagecases is the parity bench's layer 3s (parity/CONTRACT.md,
// "Layer 3s: Stage cases"): the shared Stage case files
// (parity/stage/cases/*.json), the results both runners write
// (parity/stage/results/{python,go}.json), the pins of accepted differences
// (parity/stage/cases/go_differs/), and the one rule that compares a result
// with a case's expect.
//
// The Go runner is this package's test TestStageResults; the Python runner is
// parity/python/stage_runner.py.
package stagecases

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// Case is one parity/stage/cases/<name>.json.
type Case struct {
	Name  string `json:"name"`
	About string `json:"about"`
	// Topics are what the case covers (each one of Topics).
	Topics []string `json:"topics"`
	// GoDiffers accepts a difference, as layer 3's does: Go's result must
	// then be exactly its pin.
	GoDiffers string `json:"go_differs,omitempty"`
	// Moves are the brain's moves; Spec a Stage Spec instead (its moves, and
	// with Mirror its mirror). Exactly one of the two.
	Moves  []MoveDef       `json:"moves,omitempty"`
	Spec   json.RawMessage `json:"spec,omitempty"`
	Mirror bool            `json:"mirror,omitempty"`
	Opts   *Options        `json:"options,omitempty"`
	Steps  []Step          `json:"steps"`
}

// MoveDef is one move of a case.
type MoveDef struct {
	ID      string   `json:"id"`
	Verb    string   `json:"verb,omitempty"`
	Class   string   `json:"class"`
	Args    []string `json:"args,omitempty"`
	Say     string   `json:"say,omitempty"`
	Claims  []string `json:"claims,omitempty"`
	Objects []string `json:"objects,omitempty"`
}

// Options are the Stage's options that are data, and the scripted brain's
// callbacks.
type Options struct {
	ResultTimeoutMs  *int64           `json:"result_timeout_ms,omitempty"`
	ResultTimeoutsMs map[string]int64 `json:"result_timeouts_ms,omitempty"`
	Resolve          *ResolveTable    `json:"resolve,omitempty"`
	Backstop         []BackstopRule   `json:"backstop,omitempty"`
	// OnLanded maps a move id to its landing line (null: none). Present (even
	// empty) means the Stage has an OnLanded.
	OnLanded      map[string]*string `json:"on_landed,omitempty"`
	DispatchFails []int              `json:"dispatch_fails,omitempty"`
	// Reenter makes callbacks call the Stage back: per callback (one of
	// ReenterCallbacks), the steps its calls run from inside the callback,
	// one per call, in order (null: none for that call; calls past the list
	// run none).
	Reenter map[string][]json.RawMessage `json:"reenter,omitempty"`
}

// ReenterCallbacks are the callbacks options.reenter may script.
var ReenterCallbacks = []string{
	"dispatch", "resolve", "backstop", "on_drop", "on_progress", "on_unkept", "on_landed", "fits", "on_expired",
}

// ResolveTable is a scripted Resolve: the first rule that matches decides;
// none keeps the arguments.
type ResolveTable struct {
	Rules []ResolveRule `json:"rules"`
	Else  string        `json:"else,omitempty"` // "keep" (the only one)
}

// ResolveRule matches a move id and/or exact arguments; To is a list of
// arguments, null (drop the cue) or "upper" (the arguments upper-cased).
type ResolveRule struct {
	Move *string         `json:"move,omitempty"`
	Args []string        `json:"args,omitempty"`
	To   json.RawMessage `json:"to"`
}

// BackstopRule matches a sentence; the first that matches adds its cues.
type BackstopRule struct {
	Index    *int    `json:"index,omitempty"`
	Contains *string `json:"contains,omitempty"`
	Placed   string  `json:"placed,omitempty"` // "", "none", "some"
	// Add are [verb, [args]] or [verb, [args], offset].
	Add []json.RawMessage `json:"add"`
}

// Step is one step: exactly one action key (StepKeys) with its value, an
// optional note, and what must have come out.
type Step struct {
	Key    string
	Value  json.RawMessage
	Note   string
	Expect StepResult
}

// StepKeys are the step actions (parity/CONTRACT.md, "Layer 3s").
var StepKeys = []string{
	"turn", "page", "advance_ms", "advance_us", "send", "cue", "landed", "expire", "abandon", "holding", "running",
	"take_lines", "reaction", "take_reaction", "visitor_spoke", "begin_turn", "end_turn", "state",
	"move_of", "shown", "mirror", "watch", "landed_ask", "match_label",
}

// Topics are what a case may cover; the report lists a topic no case covers
// as an error.
var Topics = []string{
	"cue_streaming", "unknown_verb", "drops", "resolve", "backstop", "move_classes", "policy",
	"refusals", "result_timeouts", "late", "progress", "abandon", "holding", "watch", "landing",
	"unkept", "labels", "mirror", "notes", "react", "hello", "dispatch_error",
}

// UnmarshalJSON reads a step strictly.
func (s *Step) UnmarshalJSON(b []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	for k, v := range m {
		switch {
		case k == "note":
			if err := json.Unmarshal(v, &s.Note); err != nil {
				return fmt.Errorf("note: %w", err)
			}
		case k == "expect":
			dec := json.NewDecoder(bytes.NewReader(v))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&s.Expect); err != nil {
				return fmt.Errorf("expect: %w", err)
			}
		case slices.Contains(StepKeys, k):
			if s.Key != "" {
				return fmt.Errorf("more than one action (%s, %s)", s.Key, k)
			}
			s.Key, s.Value = k, v
		default:
			return fmt.Errorf("unknown step key %q", k)
		}
	}
	if s.Key == "" {
		return fmt.Errorf("no action")
	}
	return nil
}

// MarshalJSON writes a step back (for pins and tests).
func (s Step) MarshalJSON() ([]byte, error) {
	m := map[string]any{s.Key: s.Value, "expect": s.Expect}
	if s.Note != "" {
		m["note"] = s.Note
	}
	return json.Marshal(m)
}

// StepResult is what one step did: Events (speech in and out, dispatches,
// callbacks, the return value, in order) and Log (the stage package's log
// lines, "<LEVEL> <message>", in order).
//
// Its JSON is read and written with pyjson, not encoding/json: a lone
// surrogate (an \udXXX escape that pairs with nothing, which Python's str
// holds) stays itself (WTF-8 in the Go string, the escape again on writing),
// where encoding/json would read it, and Go's U+FFFD, both as U+FFFD and so
// compare them equal.
type StepResult struct {
	Events []string `json:"events,omitempty"`
	Log    []string `json:"log,omitempty"`
}

// UnmarshalJSON reads {"events"?: [strings], "log"?: [strings]} strictly.
func (r *StepResult) UnmarshalJSON(b []byte) error {
	t, err := pyjson.Parse(b)
	if err != nil {
		return err
	}
	o, ok := t.(pyjson.Object)
	if !ok {
		return fmt.Errorf("a step result is an object")
	}
	*r = StepResult{}
	for _, m := range o {
		var dst *[]string
		switch m.Key {
		case "events":
			dst = &r.Events
		case "log":
			dst = &r.Log
		default:
			return fmt.Errorf("unknown field %q", m.Key)
		}
		items, ok := m.Value.([]any)
		if !ok {
			return fmt.Errorf("%s is a list", m.Key)
		}
		for _, it := range items {
			s, ok := it.(string)
			if !ok {
				return fmt.Errorf("%s holds strings only", m.Key)
			}
			*dst = append(*dst, s)
		}
	}
	return nil
}

// MarshalJSON writes what UnmarshalJSON reads (empty lists left out).
func (r StepResult) MarshalJSON() ([]byte, error) {
	o := pyjson.Object{}
	for _, f := range []struct {
		key  string
		list []string
	}{{"events", r.Events}, {"log", r.Log}} {
		if len(f.list) > 0 {
			items := make([]any, len(f.list))
			for i, s := range f.list {
				items[i] = s
			}
			o = append(o, pyjson.Member{Key: f.key, Value: items})
		}
	}
	return pyjson.DumpWith(o, pyjson.DumpOptions{NoASCII: true})
}

// Result is one runner's result for one case.
type Result struct {
	Name  string       `json:"name"`
	Steps []StepResult `json:"steps"`
}

// Pending is a case the Go runner could not run with this build: a Stage
// body it needs still panics "voqalize: not implemented".
type Pending struct {
	Name string `json:"name"`
	Why  string `json:"why"`
}

// Results is parity/stage/results/<language>.json.
type Results struct {
	Source  string    `json:"source"`
	Cases   []Result  `json:"cases"`
	Pending []Pending `json:"pending,omitempty"`
}

// Load reads every *.json under dir, sorted by name, checked against the
// schema.
func Load(dir string) ([]Case, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no Stage cases in %s", dir)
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

// Check is the case schema.
func (c Case) Check() error {
	if strings.TrimSpace(c.About) == "" {
		return fmt.Errorf("about is empty")
	}
	if len(c.Topics) == 0 {
		return fmt.Errorf("no topics")
	}
	for _, t := range c.Topics {
		if !slices.Contains(Topics, t) {
			return fmt.Errorf("topic %q is not one of %v", t, Topics)
		}
	}
	if c.GoDiffers != "" && reasonLen(c.GoDiffers) < 8 {
		return fmt.Errorf("go_differs reason %q is shorter than 8 characters", c.GoDiffers)
	}
	if (len(c.Moves) == 0) == (len(c.Spec) == 0) {
		return fmt.Errorf("exactly one of moves and spec")
	}
	if c.Mirror && len(c.Spec) == 0 {
		return fmt.Errorf("mirror needs a spec")
	}
	if o := c.Opts; o != nil {
		if o.ResultTimeoutMs != nil && *o.ResultTimeoutMs%125 != 0 {
			return fmt.Errorf("options: result_timeout_ms must be a multiple of 125")
		}
		for k, v := range o.ResultTimeoutsMs {
			if v%125 != 0 {
				return fmt.Errorf("options: result_timeouts_ms.%s must be a multiple of 125", k)
			}
		}
	}
	if o := c.Opts; o != nil {
		for cb, steps := range o.Reenter {
			if !slices.Contains(ReenterCallbacks, cb) {
				return fmt.Errorf("options: reenter.%s is not one of %v", cb, ReenterCallbacks)
			}
			for j, raw := range steps {
				if string(raw) == "null" {
					continue
				}
				var s Step
				if err := json.Unmarshal(raw, &s); err != nil {
					return fmt.Errorf("options: reenter.%s[%d]: %w", cb, j, err)
				}
			}
		}
	}
	if len(c.Steps) == 0 {
		return fmt.Errorf("no steps")
	}
	for i, s := range c.Steps {
		var ms int64
		switch s.Key {
		case "advance_ms":
			if err := json.Unmarshal(s.Value, &ms); err != nil || ms <= 0 || ms%125 != 0 {
				return fmt.Errorf("step %d: advance_ms must be a positive multiple of 125", i+1)
			}
		case "advance_us":
			if err := json.Unmarshal(s.Value, &ms); err != nil || ms <= 0 {
				return fmt.Errorf("step %d: advance_us must be a positive whole number", i+1)
			}
		case "holding":
			var h struct {
				AfterMs *int64 `json:"after_ms"`
			}
			if err := json.Unmarshal(s.Value, &h); err != nil || (h.AfterMs != nil && *h.AfterMs%125 != 0) {
				return fmt.Errorf("step %d: holding.after_ms must be a multiple of 125", i+1)
			}
		}
	}
	return nil
}

func reasonLen(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) && !unicode.Is(unicode.Cf, r) {
			n++
		}
	}
	return n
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
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &r, nil
}

// Write writes results deterministically (sorted, 2-space indent).
func (r *Results) Write(path string) error {
	sort.Slice(r.Cases, func(i, j int) bool { return r.Cases[i].Name < r.Cases[j].Name })
	sort.Slice(r.Pending, func(i, j int) bool { return r.Pending[i].Name < r.Pending[j].Name })
	return writeJSON(path, r)
}

// PinDir is the directory, under the case directory, holding the pinned Go
// result of each go_differs case (go_differs/<name>.json, one Result).
const PinDir = "go_differs"

// LoadPins reads every <dir>/*.json as a pinned Result keyed by its name.
func LoadPins(dir string) (map[string]Result, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	pins := map[string]Result{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var r Result
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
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

// WritePin writes r as the pinned Go result <dir>/<name>.json.
func (r Result) WritePin(dir string) error {
	return writeJSON(filepath.Join(dir, r.Name+".json"), r)
}

func writeJSON(path string, v any) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

// Compare is the rule both runners' results are held to: step by step, the
// events equal and in order, and the log lines equal and in order (the
// director is synchronous, so both orders are behavior). It returns every
// difference.
func Compare(c Case, got Result) []string {
	if len(got.Steps) != len(c.Steps) {
		return []string{fmt.Sprintf("%d step results for %d steps", len(got.Steps), len(c.Steps))}
	}
	var diffs []string
	for i, s := range c.Steps {
		want, res := s.Expect, got.Steps[i]
		if d := listDiff(want.Events, res.Events); d != "" {
			diffs = append(diffs, fmt.Sprintf("step %d (%s): events: %s", i+1, s.Key, d))
		}
		if d := listDiff(want.Log, res.Log); d != "" {
			diffs = append(diffs, fmt.Sprintf("step %d (%s): log: %s", i+1, s.Key, d))
		}
	}
	return diffs
}

// ComparePinned holds got to a go_differs case's pin by the same rule.
func ComparePinned(c Case, pin Result) func(Result) []string {
	return func(got Result) []string {
		if len(pin.Steps) != len(c.Steps) {
			return []string{fmt.Sprintf("the pin has %d step results for %d steps: re-pin", len(pin.Steps), len(c.Steps))}
		}
		pinned := c
		pinned.Steps = slices.Clone(c.Steps)
		for i := range pinned.Steps {
			pinned.Steps[i].Expect = pin.Steps[i]
		}
		return Compare(pinned, got)
	}
}

// listDiff says where two lists first differ, "" when equal.
func listDiff(want, got []string) string {
	for i := 0; i < len(want) || i < len(got); i++ {
		w, g := "(nothing)", "(nothing)"
		if i < len(want) {
			w = want[i]
		}
		if i < len(got) {
			g = got[i]
		}
		if w != g {
			return fmt.Sprintf("item %d of %d/%d: want %s, got %s", i+1, len(want), len(got), w, g)
		}
	}
	return ""
}
