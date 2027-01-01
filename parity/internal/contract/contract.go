// Package contract is the parity bench's layer 5 (parity/CONTRACT.md, "Layer
// 5: adapter contract"): the shared contract scripts (parity/contract/*.json),
// the results both runners write (parity/contract/results/{python,go}.json),
// the pins of accepted differences (parity/contract/go_differs/), the
// assertions each script makes of a run (the nine clauses of the Python SDK's
// tests/contract/test_brain_contract.py, and a few more), and the one rule
// that compares Go's run of a script with Python's.
//
// The Go runner is this package's test TestContractResults; the Python runner
// is parity/python/contract_runner.py.
package contract

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"
)

// Engines are the model brains every script runs on, unless it names fewer.
var Engines = []string{"gemini", "openai"}

// Clauses are what a script may be the test of: the nine clauses of
// test_brain_contract.py ("1".."9") and "steps" (the TurnSteps every request
// and tool reports, which the plan's gate names and the Python suite does not).
var Clauses = []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "steps"}

// Tests are the 21 tests of test_brain_contract.py (voqalize-agent-sdk
// 0.19.0). Every one must be some script's "test".
var Tests = []string{
	"test_a_plain_turn_is_one_unit",
	"test_a_silent_hop_opens_no_unit",
	"test_speech_either_side_of_a_tool_is_two_units",
	"test_a_turn_never_leaves_a_unit_open",
	"test_a_tool_gets_the_arguments_the_model_sent",
	"test_every_call_is_answered",
	"test_a_tool_that_raises_is_answered_not_dropped",
	"test_calls_run_in_the_order_the_model_produced_them",
	"test_a_model_that_only_calls_tools_still_ends",
	"test_the_method_is_the_declaration",
	"test_the_declarations_go_with_every_request",
	"test_a_tool_reaches_the_session",
	"test_a_sync_tool_is_refused",
	"test_the_tools_are_read_once_per_turn",
	"test_a_unit_heard_in_full_stays_as_it_was",
	"test_a_unit_cut_off_keeps_only_what_was_delivered",
	"test_a_unit_nobody_heard_leaves_the_context",
	"test_a_silent_tool_hop_is_never_reconciled",
	"test_finalizes_are_matched_to_units_in_order",
	"test_a_finalize_with_nothing_awaiting_is_the_greeting",
	"test_every_request_extends_the_last",
}

// Script is one parity/contract/<name>.json.
type Script struct {
	Name  string `json:"name"`
	About string `json:"about"`
	// Clause is what the script is the test of (one of Clauses).
	Clause string `json:"clause"`
	// Test is the test_brain_contract.py test it carries; "" for a script
	// beyond the 21.
	Test string `json:"test,omitempty"`
	// Engines it runs on; absent means all of Engines.
	Engines []string `json:"engines,omitempty"`
	// PythonOnly says why Go cannot run it at all (at least 8 characters).
	PythonOnly string `json:"python_only,omitempty"`
	// GoDiffers accepts Go's difference on an engine (engine -> reason): Go's
	// run must then be exactly its pin.
	GoDiffers map[string]string `json:"go_differs,omitempty"`
	Brain     BrainOpts         `json:"brain,omitzero"`
	Hops      []Hop             `json:"hops"`
	Steps     []Step            `json:"steps"`
	Assert    []Assertion       `json:"assert"`
}

// BrainOpts are the brain's options.
type BrainOpts struct {
	// MaxToolHops is Python's max_tool_hops (nil: the default; 0 is Python's
	// 0, Go's negative MaxToolHops).
	MaxToolHops *int `json:"max_tool_hops,omitempty"`
	// NoReportSteps is Python's report_steps=False.
	NoReportSteps bool `json:"no_report_steps,omitempty"`
	// Greet is what greet returns (absent: the default, silent).
	Greet *string `json:"greet,omitempty"`
	// Reasoning is OpenAIBrain's reasoning (Gemini ignores it).
	Reasoning string `json:"reasoning,omitempty"`
	// SyncTool gives the brain one synchronous tool (Python only).
	SyncTool bool `json:"sync_tool,omitempty"`
	// RespondWith: each user turn appends the user's text as a note and
	// answers with respond_with(tools=...): "none", "auto" or "only:<name>".
	RespondWith string `json:"respond_with,omitempty"`
	// SayLine: each user turn appends the user's text as a note and first
	// speaks this line with say_line, then responds.
	SayLine *SayLine `json:"say_line,omitempty"`
	// ShowReturns: what the show tool returns, as JSON.
	ShowReturns json.RawMessage `json:"show_returns,omitempty"`
	// NoteInShow: the show tool appends this note while it runs.
	NoteInShow string `json:"note_in_show,omitempty"`
	// GatedTools adds two tools that wait for the gate "tool" (or the turn's
	// cancellation): slow (not awaited, returns "done") and lag (needs its
	// result now, returns "late").
	GatedTools bool `json:"gated_tools,omitempty"`
}

// SayLine is a say_line before each turn's model reply.
type SayLine struct {
	Line     string `json:"line"`
	Remember bool   `json:"remember,omitempty"`
}

// Hop is one scripted model response: items in stream order, the usage the
// API reports on its last event, and how it ends (Finishes). In a script a
// hop is either a list of items (finish "stop", no usage) or an object.
type Hop struct {
	Items  []Item `json:"items"`
	Usage  *Usage `json:"usage,omitempty"`
	Finish string `json:"finish,omitempty"`
}

// UnmarshalJSON reads a list of items or {"items", "usage", "finish"}.
func (h *Hop) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '[' {
		*h = Hop{Finish: "stop"}
		return strictDecode(b, &h.Items)
	}
	type plain Hop
	var p plain
	if err := strictDecode(b, &p); err != nil {
		return err
	}
	*h = Hop(p)
	if h.Finish == "" {
		h.Finish = "stop"
	}
	return nil
}

// NoCalls is the hop as a model answers when it may not call a tool: its
// calls dropped (engines.py's rule under FunctionCallingConfigMode NONE).
func (h Hop) NoCalls() Hop {
	out := h
	out.Items = nil
	for _, it := range h.Items {
		if it.Call == "" {
			out.Items = append(out.Items, it)
		}
	}
	return out
}

// Item is one piece of a hop: exactly one of Say (chunks, each its own
// stream event), Call (a function call: the tool's own arguments, or
// RawArgs as the exact JSON text), Thought (a reasoning part), Wait (the
// stream stops until a step opens this gate), Raise and Chunk.
type Item struct {
	Say []string `json:"say,omitempty"`
	// Phase: what OpenAI calls the message a say is, such as "commentary"
	// (OpenAI only).
	Phase   string          `json:"phase,omitempty"`
	Call    string          `json:"call,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
	RawArgs *string         `json:"raw_args,omitempty"`
	Thought *string         `json:"thought,omitempty"`
	Wait    string          `json:"wait,omitempty"`
	// Raise: the stream fails here with this message.
	Raise *string `json:"raise,omitempty"`
	// Chunk: these say, call and thought items as the parts of one stream
	// chunk (Gemini only), a say's every string one text part.
	Chunk []Item `json:"chunk,omitempty"`
	// Signature (base64): the Gemini thought signature on the item's first
	// part (OpenAI ignores it).
	Signature string `json:"signature,omitempty"`
}

// Finishes are how a hop may end: "stop"; "malformed" (Gemini
// MALFORMED_FUNCTION_CALL); "none" (no finishing event); "failed" (OpenAI
// response.failed; Gemini: the stream raises after the items); "error"
// (OpenAI an error event; Gemini: the stream raises); "incomplete" (OpenAI
// response.incomplete, OpenAI only). Any other value in capitals is a raw
// Gemini finish reason (MAX_TOKENS, SAFETY, …; Gemini only).
var Finishes = []string{"stop", "malformed", "none", "failed", "error", "incomplete"}

func geminiReason(f string) bool {
	return f != "" && strings.ToUpper(f) == f && strings.Trim(f, "ABCDEFGHIJKLMNOPQRSTUVWXYZ_") == ""
}

// Usage is what a hop's API reports, in the voice core's names.
type Usage struct {
	Input       int64 `json:"input,omitempty"`
	CachedInput int64 `json:"cached_input,omitempty"`
	Output      int64 `json:"output,omitempty"`
	Reasoning   int64 `json:"reasoning,omitempty"`
}

// Step is one thing Voqalize (or the brain's owner) does: exactly one of User
// (a user message, the next turn id), Finalize, Open (a gate), Interrupt (an
// Interruption through the current turn), Declare (declare the tools, Python
// only), SetSystem, AppendNote and Advance.
type Step struct {
	User      *string   `json:"user,omitempty"`
	Finalize  *Finalize `json:"finalize,omitempty"`
	Open      string    `json:"open,omitempty"`
	Interrupt bool      `json:"interrupt,omitempty"`
	Declare   bool      `json:"declare,omitempty"`
	Note      string    `json:"note,omitempty"`
	// SetSystem sets the brain's system instruction.
	SetSystem *string `json:"set_system,omitempty"`
	// AppendNote appends a note (a user turn) to the brain's context.
	AppendNote *string `json:"append_note,omitempty"`
	// Advance moves the clock this many seconds, firing each timer due.
	Advance *float64 `json:"advance,omitempty"`
}

// Finalize is a Finalize frame for the Unit-th unit the session started
// (1-based, in speech_start order), or for SpeechID.
type Finalize struct {
	Unit     int     `json:"unit,omitempty"`
	SpeechID *uint64 `json:"speech_id,omitempty"`
	Heard    string  `json:"heard"`
}

// Assertion is one claim a script makes of a run (Checks lists them).
type Assertion struct {
	Check    string          `json:"check"`
	Step     int             `json:"step,omitempty"`
	Equals   json.RawMessage `json:"equals,omitempty"`
	Name     string          `json:"name,omitempty"`
	Max      *int            `json:"max,omitempty"`
	Min      *int            `json:"min,omitempty"`
	All      []string        `json:"all,omitempty"`
	Order    []string        `json:"order,omitempty"`
	Contains string          `json:"contains,omitempty"`
	Request  int             `json:"request,omitempty"`
	Index    int             `json:"index,omitempty"`
	// Engines limits the assertion to these engines.
	Engines []string `json:"engines,omitempty"`
}

// Checks are the assertion kinds (parity/CONTRACT.md, "Layer 5").
var Checks = []string{
	"shape", "units", "units_balance", "tools", "tool_count_max", "unanswered", "result_has", "declare",
	"declared_every_request", "session_seen", "tools_read", "said", "said_last", "context",
	"calls_in_context", "requests_extend", "requests", "raised", "answer_now", "retry_note",
	"turn_steps", "step_counts",
}

// EnginesOf returns the engines s runs on.
func (s Script) EnginesOf() []string {
	if len(s.Engines) == 0 {
		return Engines
	}
	return s.Engines
}

// StepResult is what one step did (the runner's first step, index 0, is the
// session start; script step i is index i).
type StepResult struct {
	// Frames are what the brain wrote, as protobuf JSON (layer 3's rendering).
	Frames []json.RawMessage `json:"frames"`
	// Tools are the tool invocations, "<name> <args> session=<bool>".
	Tools []string `json:"tools"`
	// Requests are the model requests, normalized.
	Requests []json.RawMessage `json:"requests"`
	// Context is the brain's context after the step.
	Context []string `json:"context"`
	// ToolsRead is how many times the brain read its tools.
	ToolsRead int `json:"tools_read"`
	// Raised is what declaring the tools raised (a declare step).
	Raised string `json:"raised,omitempty"`
	// Panics are panics the Go SDK recovered from a hook (never Python's).
	Panics []string `json:"panics,omitempty"`
}

// Run is one runner's run of one script on one engine.
type Run struct {
	Name   string       `json:"name"`
	Engine string       `json:"engine"`
	Steps  []StepResult `json:"steps"`
	Ended  string       `json:"ended"`
}

// Key names a run: "<script>.<engine>".
func (r Run) Key() string { return r.Name + "." + r.Engine }

// Pending is a run Go could not do with this build: something it reaches
// still panics "voqalize: not implemented".
type Pending struct {
	Name   string `json:"name"`
	Engine string `json:"engine"`
	Why    string `json:"why"`
}

// Results is parity/contract/results/<language>.json.
type Results struct {
	Source  string    `json:"source"`
	Runs    []Run     `json:"runs"`
	Pending []Pending `json:"pending,omitempty"`
}

// ─── Loading ──────────────────────────────────────────────────────────────────

func strictDecode(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// Load reads every *.json in dir (not its subdirectories), sorted by name,
// checked against the schema.
func Load(dir string) ([]Script, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no contract scripts in %s", dir)
	}
	sort.Strings(paths)
	var out []Script
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var s Script
		if err := strictDecode(b, &s); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if want := strings.TrimSuffix(filepath.Base(p), ".json"); s.Name != want {
			return nil, fmt.Errorf("%s: name %q is not the file name", p, s.Name)
		}
		if err := s.Check(); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out = append(out, s)
	}
	return out, nil
}

// Check is the script schema.
func (s Script) Check() error {
	if strings.TrimSpace(s.About) == "" {
		return fmt.Errorf("about is empty")
	}
	if !slices.Contains(Clauses, s.Clause) {
		return fmt.Errorf("clause %q is not one of %v", s.Clause, Clauses)
	}
	if s.Test != "" && !slices.Contains(Tests, s.Test) {
		return fmt.Errorf("test %q is not one of test_brain_contract.py's", s.Test)
	}
	for _, e := range s.Engines {
		if !slices.Contains(Engines, e) {
			return fmt.Errorf("engine %q is not one of %v", e, Engines)
		}
	}
	if s.PythonOnly != "" && reasonLen(s.PythonOnly) < 8 {
		return fmt.Errorf("python_only reason %q is shorter than 8 characters", s.PythonOnly)
	}
	for e, why := range s.GoDiffers {
		if !slices.Contains(s.EnginesOf(), e) {
			return fmt.Errorf("go_differs.%s: the script does not run on %s", e, e)
		}
		if reasonLen(why) < 8 {
			return fmt.Errorf("go_differs.%s reason %q is shorter than 8 characters", e, why)
		}
	}
	if s.PythonOnly != "" && len(s.GoDiffers) > 0 {
		return fmt.Errorf("python_only and go_differs together")
	}
	if s.Brain.SyncTool && s.PythonOnly == "" {
		return fmt.Errorf("sync_tool needs python_only")
	}
	if rw := s.Brain.RespondWith; rw != "" && rw != "none" && rw != "auto" && (!strings.HasPrefix(rw, "only:") || rw == "only:") {
		return fmt.Errorf("respond_with %q is not none, auto or only:<name>", rw)
	}
	for i, h := range s.Hops {
		switch {
		case geminiReason(h.Finish):
			if slices.Contains(s.EnginesOf(), "openai") {
				return fmt.Errorf("hop %d: finish %q is a Gemini finish reason: the script must run on gemini only", i+1, h.Finish)
			}
		case h.Finish == "incomplete":
			if slices.Contains(s.EnginesOf(), "gemini") {
				return fmt.Errorf("hop %d: finish incomplete is OpenAI's: the script must run on openai only", i+1)
			}
		case !slices.Contains(Finishes, h.Finish):
			return fmt.Errorf("hop %d: finish %q is not one of %v or a Gemini finish reason", i+1, h.Finish, Finishes)
		}
		for j, it := range h.Items {
			n := 0
			if it.Say != nil {
				n++
			}
			if it.Call != "" {
				n++
			}
			if it.Thought != nil {
				n++
			}
			if it.Wait != "" {
				n++
			}
			if it.Raise != nil {
				n++
			}
			if it.Chunk != nil {
				n++
			}
			if n != 1 {
				return fmt.Errorf("hop %d item %d: exactly one of say, call, thought, wait, raise, chunk", i+1, j+1)
			}
			if it.Signature != "" {
				if it.Say == nil && it.Call == "" && it.Thought == nil {
					return fmt.Errorf("hop %d item %d: a signature goes on a say, call or thought", i+1, j+1)
				}
				if _, err := base64.StdEncoding.DecodeString(it.Signature); err != nil {
					return fmt.Errorf("hop %d item %d: signature: %v", i+1, j+1, err)
				}
			}
			if it.Phase != "" {
				if it.Say == nil {
					return fmt.Errorf("hop %d item %d: a phase goes on a say", i+1, j+1)
				}
				if slices.Contains(s.EnginesOf(), "gemini") {
					return fmt.Errorf("hop %d item %d: phase is OpenAI's: the script must run on openai only", i+1, j+1)
				}
			}
			if it.Chunk != nil {
				if slices.Contains(s.EnginesOf(), "openai") {
					return fmt.Errorf("hop %d item %d: chunk is Gemini's: the script must run on gemini only", i+1, j+1)
				}
				for k, in := range it.Chunk {
					kinds := 0
					for _, set := range []bool{in.Say != nil, in.Call != "", in.Thought != nil} {
						if set {
							kinds++
						}
					}
					if kinds != 1 || in.Wait != "" || in.Raise != nil || in.Chunk != nil || in.Signature != "" || in.Phase != "" {
						return fmt.Errorf("hop %d item %d part %d: exactly one of say, call, thought", i+1, j+1, k+1)
					}
				}
			}
			if (len(it.Args) > 0 || it.RawArgs != nil) && it.Call == "" {
				return fmt.Errorf("hop %d item %d: args without a call", i+1, j+1)
			}
			if len(it.Args) > 0 && it.RawArgs != nil {
				return fmt.Errorf("hop %d item %d: args and raw_args together", i+1, j+1)
			}
		}
	}
	if len(s.Steps) == 0 {
		return fmt.Errorf("no steps")
	}
	for i, st := range s.Steps {
		n := 0
		for _, set := range []bool{st.User != nil, st.Finalize != nil, st.Open != "", st.Interrupt, st.Declare, st.SetSystem != nil, st.AppendNote != nil, st.Advance != nil} {
			if set {
				n++
			}
		}
		if n != 1 {
			return fmt.Errorf("step %d: exactly one of user, finalize, open, interrupt, declare, set_system, append_note, advance", i+1)
		}
		if f := st.Finalize; f != nil && (f.Unit > 0) == (f.SpeechID != nil) {
			return fmt.Errorf("step %d: a finalize names exactly one of unit and speech_id", i+1)
		}
		if st.Advance != nil && *st.Advance <= 0 {
			return fmt.Errorf("step %d: advance must be positive", i+1)
		}
		if st.Declare && s.PythonOnly == "" {
			return fmt.Errorf("step %d: declare is Python only (python_only)", i+1)
		}
	}
	if len(s.Assert) == 0 {
		return fmt.Errorf("no assertions")
	}
	for i, a := range s.Assert {
		if !slices.Contains(Checks, a.Check) {
			return fmt.Errorf("assert %d: check %q is not one of %v", i+1, a.Check, Checks)
		}
		if a.Step < 0 || a.Step > len(s.Steps) {
			return fmt.Errorf("assert %d: step %d is not a step", i+1, a.Step)
		}
		for _, e := range a.Engines {
			if !slices.Contains(s.EnginesOf(), e) {
				return fmt.Errorf("assert %d: engine %q is not one the script runs on", i+1, e)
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
	if err := strictDecode(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &r, nil
}

// Write writes results deterministically (sorted, 2-space indent).
func (r *Results) Write(path string) error {
	sort.Slice(r.Runs, func(i, j int) bool { return r.Runs[i].Key() < r.Runs[j].Key() })
	sort.Slice(r.Pending, func(i, j int) bool {
		return r.Pending[i].Name+"."+r.Pending[i].Engine < r.Pending[j].Name+"."+r.Pending[j].Engine
	})
	return writeJSON(path, r)
}

// PinDir is the directory, under the script directory, holding the pinned Go
// run of each go_differs engine of a script (go_differs/<name>.<engine>.json).
const PinDir = "go_differs"

// LoadPins reads every <dir>/*.json as a pinned Run keyed by Run.Key.
func LoadPins(dir string) (map[string]Run, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	pins := map[string]Run{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var r Run
		if err := strictDecode(b, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if want := strings.TrimSuffix(filepath.Base(p), ".json"); r.Key() != want {
			return nil, fmt.Errorf("%s: names %q, not the file name", p, r.Key())
		}
		pins[r.Key()] = r
	}
	return pins, nil
}

// WritePin writes r as the pinned Go run <dir>/<name>.<engine>.json.
func (r Run) WritePin(dir string) error {
	return writeJSON(filepath.Join(dir, r.Key()+".json"), r)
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

// ─── Comparison ───────────────────────────────────────────────────────────────

// Compare is the rule Go's run is held to (want is Python's run, or a pin):
// step by step, the frames equal and in order, the tool invocations equal
// and in order, the requests equal and in order (JSON equality: objects by
// key, numbers by value), the context lines equal, the tools read the same
// number of times and the same declare error; and the session ended the same
// way. A Go step's Panics always differ. It returns every difference.
func Compare(want, got Run) []string {
	if len(want.Steps) != len(got.Steps) {
		return []string{fmt.Sprintf("%d step results for %d", len(got.Steps), len(want.Steps))}
	}
	var diffs []string
	for i := range want.Steps {
		w, g := want.Steps[i], got.Steps[i]
		at := fmt.Sprintf("step %d", i)
		if d := rawListDiff(w.Frames, g.Frames); d != "" {
			diffs = append(diffs, at+": frames: "+d)
		}
		if d := listDiff(w.Tools, g.Tools); d != "" {
			diffs = append(diffs, at+": tools: "+d)
		}
		if d := rawListDiff(w.Requests, g.Requests); d != "" {
			diffs = append(diffs, at+": requests: "+d)
		}
		if d := listDiff(w.Context, g.Context); d != "" {
			diffs = append(diffs, at+": context: "+d)
		}
		if w.ToolsRead != g.ToolsRead {
			diffs = append(diffs, fmt.Sprintf("%s: tools_read: want %d, got %d", at, w.ToolsRead, g.ToolsRead))
		}
		if w.Raised != g.Raised {
			diffs = append(diffs, fmt.Sprintf("%s: raised: want %q, got %q", at, w.Raised, g.Raised))
		}
		if d := listDiff(w.Panics, g.Panics); d != "" {
			diffs = append(diffs, at+": panics: "+d)
		}
	}
	if want.Ended != got.Ended {
		diffs = append(diffs, fmt.Sprintf("ended: want %s, got %s", want.Ended, got.Ended))
	}
	return diffs
}

// listDiff says where two lists first differ, "" when equal.
func listDiff(want, got []string) string {
	for i := 0; i < len(want) || i < len(got); i++ {
		w, g := "(nothing)", "(nothing)"
		if i < len(want) {
			w = fmt.Sprintf("%q", want[i])
		}
		if i < len(got) {
			g = fmt.Sprintf("%q", got[i])
		}
		if w != g {
			return fmt.Sprintf("item %d of %d/%d: want %s, got %s", i+1, len(want), len(got), w, g)
		}
	}
	return ""
}

func rawListDiff(want, got []json.RawMessage) string {
	for i := 0; i < len(want) || i < len(got); i++ {
		if i >= len(want) {
			return fmt.Sprintf("item %d of %d/%d: want (nothing), got %s", i+1, len(want), len(got), short(got[i]))
		}
		if i >= len(got) {
			return fmt.Sprintf("item %d of %d/%d: want %s, got (nothing)", i+1, len(want), len(got), short(want[i]))
		}
		if d := JSONDiff(want[i], got[i]); d != "" {
			return fmt.Sprintf("item %d of %d/%d: %s", i+1, len(want), len(got), d)
		}
	}
	return ""
}

func short(b json.RawMessage) string {
	s := string(compact(b))
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

func compact(b json.RawMessage) []byte {
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil {
		return b
	}
	return buf.Bytes()
}

// JSONDiff says where two JSON values differ ("" when equal): objects by
// key, arrays in order, numbers by value. It names up to maxPaths paths, so
// one difference does not hide the next.
func JSONDiff(want, got json.RawMessage) string {
	w, err1 := decode(want)
	g, err2 := decode(got)
	if err1 != nil || err2 != nil {
		if bytes.Equal(compact(want), compact(got)) {
			return ""
		}
		return fmt.Sprintf("want %s, got %s", short(want), short(got))
	}
	var paths []string
	valueDiff("$", w, g, &paths)
	if len(paths) > maxPaths {
		paths = append(paths[:maxPaths], fmt.Sprintf("(%d more)", len(paths)-maxPaths))
	}
	return strings.Join(paths, "; ")
}

const maxPaths = 4

func decode(b json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	err := dec.Decode(&v)
	return v, err
}

func valueDiff(path string, w, g any, out *[]string) {
	add := func(format string, args ...any) { *out = append(*out, fmt.Sprintf(format, args...)) }
	switch wv := w.(type) {
	case map[string]any:
		gv, ok := g.(map[string]any)
		if !ok {
			add("%s: want %s, got %s", path, render(w), render(g))
			return
		}
		keys := map[string]bool{}
		for k := range wv {
			keys[k] = true
		}
		for k := range gv {
			keys[k] = true
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			a, inW := wv[k]
			b, inG := gv[k]
			switch {
			case !inW:
				add("%s.%s: want (absent), got %s", path, k, render(b))
			case !inG:
				add("%s.%s: want %s, got (absent)", path, k, render(a))
			default:
				valueDiff(path+"."+k, a, b, out)
			}
		}
	case []any:
		gv, ok := g.([]any)
		if !ok {
			add("%s: want %s, got %s", path, render(w), render(g))
			return
		}
		for i := 0; i < len(wv) || i < len(gv); i++ {
			p := fmt.Sprintf("%s[%d]", path, i)
			switch {
			case i >= len(wv):
				add("%s: want (absent), got %s", p, render(gv[i]))
			case i >= len(gv):
				add("%s: want %s, got (absent)", p, render(wv[i]))
			default:
				valueDiff(p, wv[i], gv[i], out)
			}
		}
	case json.Number:
		if gv, ok := g.(json.Number); !ok || !numEqual(wv, gv) {
			add("%s: want %s, got %s", path, render(w), render(g))
		}
	default:
		if w != g {
			add("%s: want %s, got %s", path, render(w), render(g))
		}
	}
}

func numEqual(a, b json.Number) bool {
	if a == b {
		return true
	}
	x, err1 := a.Float64()
	y, err2 := b.Float64()
	return err1 == nil && err2 == nil && x == y
}

func render(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	s := string(b)
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}
