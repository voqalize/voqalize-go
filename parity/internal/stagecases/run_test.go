package stagecases

// The Go runner of layer 3s (parity/CONTRACT.md, "Layer 3s: Stage cases").
//
// Each case drives one stage.Stage built with stage.NewStage on an
// internal/clock.Fake (StageOptions.Clock), through the same steps the Python
// runner drives Python's Stage with, and records the same things in the same
// rendering. It never judges: the report compares. A case that reaches a
// Stage body still panicking "voqalize: not implemented" is pending (listed
// in go.json's "pending"), so the layer lights up as the bodies land. Any
// other panic is recorded as the step's last event and ends the case, so it
// differs.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	voqalize "github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/stage"
	"github.com/voqalize/voqalize-go/wire"
)

// notImplemented is what every skeleton stub panics with.
const notImplemented = "voqalize: not implemented"

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "parity", "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no parity/go.mod above the test directory")
		}
		dir = parent
	}
}

// TestStageResults runs every case and, with PARITY_WRITE_RESULTS=1, writes
// parity/stage/results/go.json; with PARITY_PIN_GO=1 it pins Go's result of
// every go_differs case (and removes every other pin).
func TestStageResults(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "parity", "stage", "cases")
	all, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer slog.SetDefault(slog.Default())
	results := &Results{Source: "github.com/voqalize/voqalize-go@dev", Cases: []Result{}}
	for _, c := range all {
		got, pending := runCase(c)
		if pending != "" {
			t.Logf("PENDING %s (%s)", c.Name, pending)
			results.Pending = append(results.Pending, Pending{Name: c.Name, Why: pending})
			continue
		}
		results.Cases = append(results.Cases, got)
		if diffs := Compare(c, got); len(diffs) == 0 {
			t.Logf("same    %s", c.Name)
		} else {
			t.Logf("DIFFERS %s", c.Name)
			for _, d := range diffs {
				t.Logf("    %s", d)
			}
		}
	}
	if os.Getenv("PARITY_PIN_GO") == "1" {
		pins := filepath.Join(dir, PinDir)
		got := map[string]Result{}
		for _, r := range results.Cases {
			got[r.Name] = r
		}
		for _, c := range all {
			r, ran := got[c.Name]
			switch {
			case c.GoDiffers != "" && ran:
				if err := r.WritePin(pins); err != nil {
					t.Fatal(err)
				}
			case c.GoDiffers == "":
				if err := os.Remove(filepath.Join(pins, c.Name+".json")); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
		}
	}
	if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
		if err := results.Write(filepath.Join(root, "parity", "stage", "results", "go.json")); err != nil {
			t.Fatal(err)
		}
	}
}

// ─── One case ─────────────────────────────────────────────────────────────

var start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

var classes = []stage.MoveClass{stage.MoveClassLook, stage.MoveClassNavigate, stage.MoveClassReversible, stage.MoveClassConfirmed}

var errStop = errors.New("watch step done")

type run struct {
	c          Case
	clock      *clock.Fake
	st         *stage.Stage
	events     []string
	log        []string
	dispatches int
	mark       int
	// reenter is options.reenter: per callback, the steps its next calls run.
	reenter map[string][]json.RawMessage
}

// nested runs the next step options.reenter scripts for callback cb, from
// inside the callback (the Stage called back while it is in a call).
func (r *run) nested(cb string) {
	q := r.reenter[cb]
	if len(q) == 0 {
		return
	}
	raw := q[0]
	r.reenter[cb] = q[1:]
	if string(raw) == "null" {
		return
	}
	var s Step
	mustJSON(raw, &s)
	r.events = append(r.events, "nested "+s.Key)
	out := r.act(s)
	if _, ok := out.(nothing); !ok {
		r.events = append(r.events, "nested return "+dump(out))
	}
}

// nothing marks a step that returns nothing (no "return" event).
type nothing struct{}

// runCase runs c; pending is non-empty when a Stage body it needs is still a
// stub.
func runCase(c Case) (res Result, pending string) {
	r := &run{c: c, clock: clock.NewFake(start), reenter: map[string][]json.RawMessage{}}
	if c.Opts != nil {
		for k, v := range c.Opts.Reenter {
			r.reenter[k] = slices.Clone(v)
		}
	}
	logger := slog.New(&recorder{r: r})
	slog.SetDefault(logger)
	res = Result{Name: c.Name, Steps: []StepResult{}}
	step := 0
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		msg := fmt.Sprint(p)
		where := "building the Stage"
		if step > 0 {
			where = fmt.Sprintf("step %d (%s)", step, c.Steps[step-1].Key)
		}
		if strings.Contains(msg, notImplemented) {
			pending = where + ": " + notImplemented
			return
		}
		r.events = append(r.events, "panic "+dump(msg))
		res.Steps = append(res.Steps, StepResult{Events: r.events, Log: r.log[r.logStart():]})
		for len(res.Steps) < len(c.Steps) {
			res.Steps = append(res.Steps, StepResult{})
		}
	}()
	r.build(logger)
	for i, s := range c.Steps {
		step = i + 1
		r.events = nil
		r.mark = len(r.log)
		out := r.act(s)
		if _, ok := out.(nothing); !ok {
			r.events = append(r.events, "return "+dump(out))
		}
		res.Steps = append(res.Steps, StepResult{Events: r.events, Log: slices.Clone(r.log[r.mark:])})
	}
	return res, ""
}

func (r *run) logStart() int { return min(r.mark, len(r.log)) }

func (r *run) build(logger *slog.Logger) {
	c := r.c
	var moves *stage.MoveSet
	var mirror *stage.Mirror
	if len(c.Spec) > 0 {
		spec, err := stage.LoadSpec(c.Spec)
		if err != nil {
			panic("the case's spec does not load: " + err.Error())
		}
		moves = spec.MoveSet()
		if c.Mirror {
			mirror = stage.NewMirror(spec)
		}
	} else {
		var ms []stage.Move
		for _, m := range c.Moves {
			ms = append(ms, stage.Move{ID: m.ID, Verb: m.Verb, Class: stage.MoveClass(m.Class), Args: m.Args,
				Say: m.Say, Claims: m.Claims, Objects: m.Objects})
		}
		var err error
		if moves, err = stage.NewMoveSet(ms...); err != nil {
			panic("the case's moves do not build: " + err.Error())
		}
	}
	opts := stage.StageOptions{
		OnDrop: r.onDrop,
		OnProgress: func(p stage.StageProgress) {
			r.events = append(r.events, "on_progress "+dump(rProgress(p)))
			r.nested("on_progress")
		},
		OnUnkept: func(m stage.Move, phrase, sentence string) {
			r.events = append(r.events, "on_unkept "+dump(obj("move", m.ID, "phrase", phrase, "sentence", sentence)))
			r.nested("on_unkept")
		},
		Mirror: mirror,
		Clock:  r.clock.Now,
		Logger: logger,
	}
	if o := c.Opts; o != nil {
		if o.ResultTimeoutMs != nil {
			opts.ResultTimeout = time.Duration(*o.ResultTimeoutMs) * time.Millisecond
		}
		if o.ResultTimeoutsMs != nil {
			opts.ResultTimeouts = map[stage.MoveClass]time.Duration{}
			for k, v := range o.ResultTimeoutsMs {
				opts.ResultTimeouts[stage.MoveClass(k)] = time.Duration(v) * time.Millisecond
			}
		}
		if o.Resolve != nil {
			opts.Resolve = r.resolve
		}
		if o.Backstop != nil {
			opts.Backstop = r.backstop
		}
		if o.OnLanded != nil {
			opts.OnLanded = r.onLanded
		}
	}
	r.st = stage.NewStage(r.dispatch, moves, opts)
}

// ─── The brain's callbacks ────────────────────────────────────────────────

func (r *run) dispatch(a voqalize.Action) error {
	r.dispatches++
	name := "?"
	if n, ok := a.(interface{ ActionName() string }); ok {
		name = n.ActionName()
	}
	payload, err := voqalize.ActionPayload(a)
	if err != nil {
		r.events = append(r.events, fmt.Sprintf("dispatch %s !%v", name, err))
	} else {
		r.events = append(r.events, fmt.Sprintf("dispatch %s %s", name, payload))
	}
	r.nested("dispatch")
	if r.c.Opts != nil && slices.Contains(r.c.Opts.DispatchFails, r.dispatches) {
		return errors.New("dispatch failed")
	}
	return nil
}

func (r *run) resolve(m stage.Move, args []string) ([]string, bool) {
	out, ok := slices.Clone(args), true
	if out == nil {
		out = []string{}
	}
	for _, rule := range r.c.Opts.Resolve.Rules {
		if rule.Move != nil && *rule.Move != m.ID {
			continue
		}
		if rule.Args != nil && !slices.Equal(rule.Args, args) {
			continue
		}
		var to any
		mustJSON(rule.To, &to)
		switch to.(type) {
		case nil:
			out, ok = nil, false
		case string: // "upper"
			out = make([]string, len(args))
			for i, a := range args {
				out[i] = strings.ToUpper(a)
			}
		default:
			mustJSON(rule.To, &out)
		}
		break
	}
	var shown any
	if ok {
		shown = strs(out)
	}
	r.events = append(r.events, fmt.Sprintf("resolve %s -> %s", dump(obj("move", m.ID, "args", strs(args))), dump(shown)))
	r.nested("resolve")
	return out, ok
}

func (r *run) backstop(sentence string, index int, placed []stage.PlacedCue) []stage.AutoCue {
	var got []stage.AutoCue
	for _, rule := range r.c.Opts.Backstop {
		if rule.Index != nil && *rule.Index != index {
			continue
		}
		if rule.Contains != nil && !strings.Contains(sentence, *rule.Contains) {
			continue
		}
		if rule.Placed == "none" && len(placed) > 0 || rule.Placed == "some" && len(placed) == 0 {
			continue
		}
		got = []stage.AutoCue{}
		for _, raw := range rule.Add {
			var parts []json.RawMessage
			mustJSON(raw, &parts)
			var cue stage.AutoCue
			mustJSON(parts[0], &cue.Verb)
			mustJSON(parts[1], &cue.Args)
			if len(parts) > 2 {
				mustJSON(parts[2], &cue.Offset)
			}
			got = append(got, cue)
		}
		break
	}
	pl := []any{}
	for _, p := range placed {
		pl = append(pl, []any{p.Verb, strs(p.Args)})
	}
	added := []any{}
	for _, a := range got {
		added = append(added, []any{a.Verb, strs(a.Args), a.Offset})
	}
	r.events = append(r.events, fmt.Sprintf("backstop %s -> %s",
		dump(obj("sentence", sentence, "index", index, "placed", pl)), dump(added)))
	r.nested("backstop")
	return got
}

func (r *run) onDrop(raw stage.RawCue, why stage.Dropped) {
	r.events = append(r.events, "on_drop "+dump(obj("cue", rRaw(raw), "why", string(why))))
	r.nested("on_drop")
}

func (r *run) onLanded(l stage.Landing) string {
	line := r.c.Opts.OnLanded[l.Move.ID]
	var shown any
	if line != nil {
		shown = *line
	}
	r.events = append(r.events, fmt.Sprintf("on_landed %s -> %s", dump(rLanding(l)), dump(shown)))
	r.nested("on_landed")
	if line == nil {
		return ""
	}
	return *line
}

// ─── Steps ────────────────────────────────────────────────────────────────

func (r *run) act(s Step) any {
	st := r.st
	switch s.Key {
	case "turn":
		r.turn(s.Value)
		return nothing{}
	case "page":
		data := wire.JSON(s.Value)
		if strings.HasPrefix(string(s.Value), `"`) { // the data's JSON text
			var text string
			mustJSON(s.Value, &text)
			data = wire.JSON(text)
		}
		msg := voqalize.RTVIMessage{Type: wire.RTVITypeUIEvent, Data: data}
		def := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil))) // Parse's own logs are layer 2's
		ev, ok := stage.StagePageEvents.Parse(context.Background(), msg)
		slog.SetDefault(def)
		if !ok {
			r.events = append(r.events, "parsed none")
			return nothing{}
		}
		r.events = append(r.events, "parsed "+ev.(interface{ EventName() string }).EventName())
		return rHandled(st.Handle(ev))
	case "advance_ms":
		var ms int64
		mustJSON(s.Value, &ms)
		r.clock.Advance(time.Duration(ms) * time.Millisecond)
		return nothing{}
	case "advance_us":
		var us int64
		mustJSON(s.Value, &us)
		r.clock.Advance(time.Duration(us) * time.Microsecond)
		return nothing{}
	case "send":
		var v struct {
			Move  string          `json:"move"`
			Args  json.RawMessage `json:"args"`
			When  string          `json:"when"`
			Queue *bool           `json:"queue"`
		}
		mustJSON(s.Value, &v)
		ref, err := send(st, v.Move, argValues(v.Args), stage.SendOptions{When: v.When, NoQueue: v.Queue != nil && !*v.Queue})
		var refused *stage.Refused
		switch {
		case errors.As(err, &refused):
			return obj("error", "refused", "move", refused.Move, "call_ref", orNull(refused.CallRef), "why", refused.Why, "message", refused.Error())
		case errors.Is(err, stage.ErrUnknownMove):
			return obj("error", "unknown_move")
		case err != nil:
			return obj("error", "error", "message", err.Error())
		}
		return orNull(ref)
	case "cue":
		var v struct {
			Verb     string    `json:"verb"`
			Args     []string  `json:"args"`
			At       string    `json:"at"`
			Before   int       `json:"before"`
			Unit     int       `json:"unit"`
			Auto     bool      `json:"auto"`
			Resolved *[]string `json:"resolved"`
			Sentence string    `json:"sentence"`
		}
		mustJSON(s.Value, &v)
		raw := stage.RawCue{Verb: v.Verb, Args: v.Args, At: v.At, Before: v.Before, Unit: v.Unit, Auto: v.Auto, Sentence: v.Sentence}
		if raw.Args == nil {
			raw.Args = []string{}
		}
		if v.Resolved != nil {
			raw.Resolved = append([]string{}, *v.Resolved...)
		}
		ref, err := st.Cue(raw)
		if err != nil {
			return obj("error", "error", "message", err.Error())
		}
		return orNull(ref)
	case "landed":
		var v struct {
			Moves   []string        `json:"moves"`
			Event   json.RawMessage `json:"event"`
			CallRef string          `json:"call_ref"`
			Fits    *[]string       `json:"fits"`
		}
		mustJSON(s.Value, &v)
		opts := stage.LandedOptions{CallRef: v.CallRef}
		if len(v.Event) > 0 && string(v.Event) != "null" {
			opts.Event = tree(v.Event)
		}
		if v.Fits != nil {
			refs := *v.Fits
			opts.Fits = func(l stage.Landing) bool {
				ok := slices.Contains(refs, l.CallRef)
				r.events = append(r.events, fmt.Sprintf("fits %s -> %s", dump(rLanding(l)), dump(ok)))
				r.nested("fits")
				return ok
			}
		}
		return orNull(st.Landed(v.Moves, opts))
	case "expire":
		out := []any{}
		for _, x := range st.Expire() {
			out = append(out, rResult(x))
		}
		return out
	case "abandon":
		var v struct {
			CallRef string `json:"call_ref"`
			Detail  string `json:"detail"`
		}
		mustJSON(s.Value, &v)
		x, ok := st.Abandon(v.CallRef, v.Detail)
		if !ok {
			return nil
		}
		return rResult(x)
	case "holding":
		var v struct {
			AfterMs *int64 `json:"after_ms"`
		}
		mustJSON(s.Value, &v)
		after := stage.HoldingLine
		if v.AfterMs != nil {
			after = time.Duration(*v.AfterMs) * time.Millisecond
		}
		return rRunning(st.Holding(after))
	case "running":
		return rRunning(st.Running())
	case "take_lines":
		return strs(st.TakeLines())
	case "reaction":
		return orNull(st.Reaction())
	case "take_reaction":
		return orNull(st.TakeReaction())
	case "visitor_spoke":
		st.VisitorSpoke()
		return nothing{}
	case "begin_turn":
		st.BeginTurn()
		return nothing{}
	case "end_turn":
		out := []any{}
		for _, u := range st.EndTurn() {
			out = append(out, obj("move", u.Move.ID, "phrase", u.Phrase, "sentence", u.Sentence))
		}
		return out
	case "state":
		var due, hello any
		if t, ok := st.NextDeadline(); ok {
			due = wholeMs(t.Sub(start))
		}
		if h, ok := st.Hello(); ok {
			hello = obj("runtime", h.Runtime, "contract", h.Contract, "url", h.URL, "title", h.Title)
		}
		timeouts := pyjson.Object{}
		for _, c := range classes {
			timeouts = append(timeouts, pyjson.Member{Key: string(c), Value: wholeMs(st.Timeout(c))})
		}
		return obj("busy", orNull(st.Busy()), "queued", orNull(st.Queued()), "next_deadline_ms", due,
			"lines_waiting", st.LinesWaiting(), "hello", hello, "timeouts_ms", timeouts)
	case "move_of":
		var ref string
		mustJSON(s.Value, &ref)
		if m, ok := st.MoveOf(ref); ok {
			return m.ID
		}
		return nil
	case "shown":
		var ref string
		mustJSON(s.Value, &ref)
		return st.Shown(ref)
	case "mirror":
		var id string
		mustJSON(s.Value, &id)
		m := st.Mirror()
		if m == nil {
			panic(`a mirror step needs "mirror": true`)
		}
		var version, value any
		if slices.Contains(m.Slices(), id) {
			version = m.Version(id)
		}
		if v, ok := m.Value(id); ok {
			value = string(v)
		}
		return obj("slices", strs(m.Slices()), "version", version, "value", value, "read", m.Read(id))
	case "watch":
		r.watch(s.Value)
		return nothing{}
	case "landed_ask":
		var line string
		mustJSON(s.Value, &line)
		return stage.LandedAsk(line)
	case "match_label":
		var v struct {
			Want    string   `json:"want"`
			Options []string `json:"options"`
		}
		mustJSON(s.Value, &v)
		if got, ok := stage.MatchLabel(v.Want, v.Options); ok {
			return got
		}
		return nil
	}
	panic("unknown step " + s.Key)
}

func (r *run) turn(value json.RawMessage) {
	var units []json.RawMessage
	mustJSON(value, &units)
	sp := r.st.Cued(&speaker{r: r})
	fail := func(err error) bool {
		if err != nil {
			r.events = append(r.events, "error "+dump(err.Error()))
			return true
		}
		return false
	}
	for _, u := range units {
		var chunks []string
		end := true
		if strings.HasPrefix(strings.TrimSpace(string(u)), "[") {
			mustJSON(u, &chunks)
		} else {
			var v struct {
				Chunks []string `json:"chunks"`
				End    *bool    `json:"end"`
			}
			mustJSON(u, &v)
			chunks = v.Chunks
			end = v.End == nil || *v.End
		}
		r.events = append(r.events, "in start")
		if _, err := sp.Start(); fail(err) {
			return
		}
		for _, c := range chunks {
			r.events = append(r.events, "in chunk "+dump(c))
			if fail(sp.Chunk(c)) {
				return
			}
		}
		if end {
			r.events = append(r.events, "in end")
			if fail(sp.End()) {
				return
			}
		}
	}
}

func (r *run) watch(value json.RawMessage) {
	var v struct {
		Sleeps int    `json:"sleeps"`
		PollMs *int64 `json:"poll_ms"`
	}
	mustJSON(value, &v)
	left := v.Sleeps
	opts := stage.WatchOptions{Sleep: func(_ context.Context, d time.Duration) error {
		if left == 0 {
			return errStop
		}
		left--
		r.events = append(r.events, fmt.Sprintf("sleep %d", wholeMs(d)))
		r.clock.Advance(d)
		return nil
	}}
	if v.PollMs != nil {
		opts.Poll = time.Duration(*v.PollMs) * time.Millisecond
	}
	err := r.st.Watch(context.Background(), func(x stage.StageResult) error {
		r.events = append(r.events, "expired "+dump(rResult(x)))
		r.nested("on_expired")
		return nil
	}, opts)
	if !errors.Is(err, errStop) {
		r.events = append(r.events, "watch returned "+dump(fmt.Sprint(err)))
	}
}

// speaker is the voice the Cued Speaker passes speech on to.
type speaker struct {
	r *run
	n int64
}

func (s *speaker) Start() (int64, error) {
	s.r.events = append(s.r.events, "speak start")
	s.n++
	return s.n, nil
}

func (s *speaker) Chunk(text string) error {
	s.r.events = append(s.r.events, "speak chunk "+dump(text))
	return nil
}

func (s *speaker) End() error {
	s.r.events = append(s.r.events, "speak end")
	return nil
}

// recorder is the slog handler every Stage log line goes to: "<LEVEL> <msg>",
// with Python's level names.
type recorder struct{ r *run }

func (h *recorder) Enabled(context.Context, slog.Level) bool { return true }
func (h *recorder) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *recorder) WithGroup(string) slog.Handler            { return h }
func (h *recorder) Handle(_ context.Context, rec slog.Record) error {
	level := map[slog.Level]string{slog.LevelDebug: "DEBUG", slog.LevelInfo: "INFO", slog.LevelWarn: "WARNING", slog.LevelError: "ERROR"}[rec.Level]
	if level == "" {
		level = rec.Level.String()
	}
	h.r.log = append(h.r.log, level+" "+rec.Message)
	return nil
}

// ─── Rendering (the Python runner's r_* functions) ─────────────────────────

func obj(kv ...any) pyjson.Object {
	o := pyjson.Object{}
	for i := 0; i < len(kv); i += 2 {
		o = append(o, pyjson.Member{Key: kv[i].(string), Value: kv[i+1]})
	}
	return o
}

func strs(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// wholeMs is a duration in whole ms, rounded as the Python runner's ms()
// rounds (to the nearest; a duration on the 125 ms grid is exact either way,
// and an advance_us case keeps clear of a half-ms tie, where Python's float
// clock may round either way).
func wholeMs(d time.Duration) int64 { return d.Round(time.Millisecond).Milliseconds() }

func msPtr(d *time.Duration) any {
	if d == nil {
		return nil
	}
	return wholeMs(*d)
}

func rResult(x stage.StageResult) pyjson.Object {
	var detail, fired any
	if x.Detail != nil {
		detail = *x.Detail
	}
	if x.Fired != nil {
		fired = string(*x.Fired)
	}
	refused := []any{}
	for _, f := range x.Refused {
		refused = append(refused, obj("arg", f.Arg, "why", f.Why, "options", strs(f.Options)))
	}
	return obj("call_ref", x.CallRef, "move", x.Move, "outcome", string(x.Outcome), "detail", detail,
		"refused", refused, "moved", x.Moved, "ms", wholeMs(x.Took), "fired", fired,
		"received_ms", msPtr(x.ResultAfter), "queued_ms", msPtr(x.QueuedAfter), "fired_ms", msPtr(x.FiredAfter),
		"ringed_ms", msPtr(x.RingedAfter), "lag_ms", msPtr(x.Lag), "late", x.Late)
}

func rProgress(p stage.StageProgress) pyjson.Object {
	return obj("call_ref", p.CallRef, "move", p.Move, "phase", string(p.Phase), "ms", wholeMs(p.Elapsed))
}

func rFolded(f stage.Folded) pyjson.Object {
	return obj("slice", f.Slice, "version", f.Version, "note", orNull(f.Note), "changed", f.Changed, "ask", orNull(f.Ask))
}

func rRaw(c stage.RawCue) pyjson.Object {
	var resolved any
	if c.Resolved != nil {
		resolved = strs(c.Resolved)
	}
	return obj("verb", c.Verb, "args", strs(c.Args), "at", c.At, "before", c.Before, "unit", c.Unit,
		"auto", c.Auto, "resolved", resolved, "sentence", c.Sentence)
}

func rLanding(l stage.Landing) pyjson.Object {
	var result, args any
	if l.Result != nil {
		result = rResult(*l.Result)
	}
	if pairs, ok := argPairs(reflect.ValueOf(l.Args)); ok {
		sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].Key < pairs[j].Key })
		o := pyjson.Object{}
		for _, p := range pairs {
			o = append(o, pyjson.Member{Key: p.Key, Value: argTree(p.Value)})
		}
		args = o
	}
	return obj("move", l.Move.ID, "call_ref", l.CallRef, "elapsed_ms", wholeMs(l.Elapsed),
		"result", result, "event", l.Event, "args", args, "cue_args", strs(l.CueArgs))
}

func rRunning(rs []stage.Running) []any {
	out := []any{}
	for _, x := range rs {
		out = append(out, obj("move", x.Move.ID, "call_ref", x.CallRef, "phase", orNull(string(x.Phase)),
			"elapsed_ms", wholeMs(x.Elapsed), "shown", x.Shown))
	}
	return out
}

func rHandled(v any) any {
	switch v := v.(type) {
	case nil:
		return nil
	case stage.StageResult:
		return obj("result", rResult(v))
	case *stage.StageResult:
		return obj("result", rResult(*v))
	case stage.StageProgress:
		return obj("progress", rProgress(v))
	case *stage.StageProgress:
		return obj("progress", rProgress(*v))
	case stage.Folded:
		return obj("folded", rFolded(v))
	case *stage.Folded:
		return obj("folded", rFolded(*v))
	}
	return fmt.Sprintf("<Handle returned %T>", v)
}

// argTree is an ArgValue as a pyjson tree value.
func argTree(v stage.ArgValue) any {
	switch v := v.(type) {
	case []string:
		return strs(v)
	case float32:
		return float64(v)
	case int8, int16, int32, uint, uint8, uint16, uint32, uint64:
		n, _ := strconv.ParseInt(fmt.Sprint(v), 10, 64)
		return n
	}
	return v
}

// The tool arguments' Go type is the director's: the skeleton's
// map[string]ArgValue, or an ordered list of {Name, Value} (which keeps the
// tool's order, as Python's dict does). The runner reaches both through
// reflection, so it builds against either.

// send calls st.Send with args (in the case's order) as Send's own type.
func send(st *stage.Stage, move string, args pyjson.Object, opts stage.SendOptions) (string, error) {
	fn := reflect.ValueOf(st.Send)
	t := fn.Type().In(1)
	var v reflect.Value
	switch {
	case args == nil:
		v = reflect.Zero(t)
	case t.Kind() == reflect.Map:
		v = reflect.MakeMap(t)
		for _, m := range args {
			v.SetMapIndex(reflect.ValueOf(m.Key), argValue(m.Value, t.Elem()))
		}
	case t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Struct:
		v = reflect.MakeSlice(t, 0, len(args))
		for _, m := range args {
			e := reflect.New(t.Elem()).Elem()
			e.FieldByName("Name").SetString(m.Key)
			e.FieldByName("Value").Set(argValue(m.Value, e.FieldByName("Value").Type()))
			v = reflect.Append(v, e)
		}
	default:
		panic(fmt.Sprintf("Send takes %s: the runner knows a map or a list of {Name, Value}", t))
	}
	out := fn.Call([]reflect.Value{reflect.ValueOf(move), v, reflect.ValueOf(opts)})
	err, _ := out[1].Interface().(error)
	return out[0].String(), err
}

func argValue(v any, t reflect.Type) reflect.Value {
	if v == nil {
		return reflect.Zero(t)
	}
	return reflect.ValueOf(v)
}

// argPairs reads tool arguments of either type; false for nil (a cue).
func argPairs(v reflect.Value) ([]pyjson.Member, bool) {
	if !v.IsValid() || v.IsNil() {
		return nil, false
	}
	var out []pyjson.Member
	switch v.Kind() {
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			out = append(out, pyjson.Member{Key: it.Key().String(), Value: it.Value().Interface()})
		}
	case reflect.Slice:
		for i := range v.Len() {
			e := v.Index(i)
			out = append(out, pyjson.Member{Key: e.FieldByName("Name").String(), Value: e.FieldByName("Value").Interface()})
		}
	}
	return out, true
}

// argValues reads a send step's args, in order, as ArgValues: an integer as
// int64 (above int64 as uint64; above that as a *big.Int, which is no
// ArgValue, so Send's error is the finding), a float as float64, a list as
// []string. Args given as [name, value] pairs are passed as they are, a
// repeated name included (Python builds dict(pairs)).
func argValues(raw json.RawMessage) pyjson.Object {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var o pyjson.Object
	switch t := tree(raw).(type) {
	case pyjson.Object:
		o = t
	case []any:
		o = pyjson.Object{}
		for _, p := range t {
			pair, ok := p.([]any)
			if !ok || len(pair) != 2 {
				panic("send args pairs are [name, value]")
			}
			o = append(o, pyjson.Member{Key: pair[0].(string), Value: pair[1]})
		}
	default:
		panic("send args are an object or [name, value] pairs")
	}
	out := pyjson.Object{}
	add := func(k string, v any) { out = append(out, pyjson.Member{Key: k, Value: v}) }
	for _, m := range o {
		switch v := m.Value.(type) {
		case pyjson.Number:
			if v.IsInt() {
				if n, err := strconv.ParseInt(string(v), 10, 64); err == nil {
					add(m.Key, n)
				} else if u, err := strconv.ParseUint(string(v), 10, 64); err == nil {
					add(m.Key, u)
				} else if b, ok := new(big.Int).SetString(string(v), 10); ok {
					add(m.Key, b)
				} else {
					panic(fmt.Sprintf("send arg %s: %s is no integer", m.Key, v))
				}
			} else {
				f, err := v.Float64()
				if err != nil {
					panic(err)
				}
				add(m.Key, f)
			}
		case []any:
			ss := []string{}
			for _, x := range v {
				ss = append(ss, x.(string))
			}
			add(m.Key, ss)
		default:
			add(m.Key, v)
		}
	}
	return out
}

func tree(raw json.RawMessage) any {
	v, err := pyjson.Parse(raw)
	if err != nil {
		panic(err)
	}
	return v
}

// dump is json.dumps(v) with default settings, as the Python runner writes.
func dump(v any) string {
	b, err := pyjson.Dump(v)
	if err != nil {
		return fmt.Sprintf("<%v>", err)
	}
	return string(b)
}

func mustJSON(raw json.RawMessage, v any) {
	if err := json.Unmarshal(raw, v); err != nil {
		panic(fmt.Sprintf("case value %s: %v", raw, err))
	}
}
