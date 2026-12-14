package stage

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go"
)

// Helpers for the director's tests (ports of Python's tests/unit/stage
// test_director*.py, test_landing.py, test_react.py, test_state.py).

// needs runs f, and skips the test when f reaches a stub another phase-3
// builder owns (cues, labels, promises: CU; moves, spec: SP), which panics
// until the builders' branches are merged. At merge every such test runs.
func needs(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			if fmt.Sprint(r) == "voqalize: not implemented" {
				t.Skipf("needs %s, another builder's (doc/phase3-seams.md): enabled at merge", what)
			}
			panic(r)
		}
	}()
	f()
}

// needsMoves skips the test until MoveSet (SP) is implemented.
func needsMoves(t *testing.T) {
	t.Helper()
	needs(t, "MoveSet (SP)", func() {
		ms, err := NewMoveSet(Move{ID: "core.show", Verb: "show", Class: MoveClassLook, Args: []string{"target"}})
		if err != nil {
			t.Fatal(err)
		}
		ms.Verbs()
		ms.ByVerb("show")
		for range ms.All() {
		}
		Cueable(MoveClassLook)
	})
}

// needsCues skips the test until the cue parser, labels and promises (CU)
// are implemented.
func needsCues(t *testing.T) {
	t.Helper()
	needsMoves(t)
	needs(t, "CueParser, Tokens, Sentences, ClaimIn, PromiseIn (CU)", func() {
		p := NewCueParser([]string{"show"}, CueParserOptions{})
		p.Feed("{show: a} Hi.")
		p.Flush()
		Tokens("a b")
		Sentences("A. B.")
		ClaimIn("a", "a")
		PromiseIn([]string{"a"}, "I'll open a.")
	})
}

// needsSpec skips the test until LoadSpec (SP) is implemented.
func needsSpec(t *testing.T) {
	t.Helper()
	needsMoves(t)
	needs(t, "LoadSpec (SP)", func() {
		_, _ = LoadSpec([]byte(`{"stage": 1, "id": "x"}`))
	})
}

// testMoves is Python's MOVES.
func testMoves(t *testing.T) []Move {
	return []Move{
		{ID: "core.show", Verb: "show", Class: MoveClassLook, Args: []string{"target"}},
		{ID: "core.page", Verb: "page", Class: MoveClassNavigate, Args: []string{"path"}},
		{ID: "shop.filter", Verb: "filter", Class: MoveClassReversible, Args: []string{"facet", "value"}},
		{ID: "cart.add", Class: MoveClassConfirmed, Args: []string{"product"}},
	}
}

func moveSet(t *testing.T, moves ...Move) *MoveSet {
	t.Helper()
	ms, err := NewMoveSet(moves...)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

// fakeClock is Python's Clock: t seconds, moved by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock(seconds float64) *fakeClock {
	return &fakeClock{t: time.Unix(0, 0).Add(secs(seconds))}
}

func secs(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(seconds float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(secs(seconds))
}

// recorder is a dispatch that keeps what it was sent.
type recorder struct {
	mu   sync.Mutex
	sent []voqalize.Action
}

func (r *recorder) dispatch(a voqalize.Action) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, a)
	return nil
}

func (r *recorder) all() []voqalize.Action {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]voqalize.Action(nil), r.sent...)
}

func (r *recorder) cues() []StageCue {
	var out []StageCue
	for _, a := range r.all() {
		if c, ok := a.(StageCue); ok {
			out = append(out, c)
		}
	}
	return out
}

// newStage is Python's _stage(**kw): the test moves, a recorder, a clock at
// 100 s.
func newStage(t *testing.T, opts StageOptions) (*Stage, *recorder, *fakeClock) {
	t.Helper()
	needsMoves(t)
	rec := &recorder{}
	clock := newClock(100)
	opts.Clock = clock.now
	return NewStage(rec.dispatch, moveSet(t, testMoves(t)...), opts), rec, clock
}

// args builds ToolArgs from name, value pairs.
func args(kv ...any) ToolArgs {
	out := ToolArgs{}
	for i := 0; i < len(kv); i += 2 {
		out = append(out, ToolArg{Name: kv[i].(string), Value: kv[i+1]})
	}
	return out
}

func result(ref, move string, outcome Outcome) StageResult {
	return StageResult{CallRef: ref, Move: move, Outcome: outcome}
}

func ptr[T any](v T) *T { return &v }

// mustSend is Send that fails the test on an error.
func mustSend(t *testing.T, st *Stage, move string, a ToolArgs, opts SendOptions) string {
	t.Helper()
	ref, err := st.Send(move, a, opts)
	if err != nil {
		t.Fatalf("Send(%s): %v", move, err)
	}
	return ref
}

// handled is Handle's StageResult, or fails.
func handled(t *testing.T, got any) StageResult {
	t.Helper()
	r, ok := got.(StageResult)
	if !ok {
		t.Fatalf("Handle returned %#v, want a StageResult", got)
	}
	return r
}

// speech is one event of a turn: start, chunk text, or end.
type speech struct {
	kind string // "start", "chunk", "end"
	text string
}

func start() speech            { return speech{kind: "start"} }
func chunk(text string) speech { return speech{kind: "chunk", text: text} }
func end() speech              { return speech{kind: "end"} }

// speakerRec is the hook's Speaker the Cued speaker passes speech on to.
type speakerRec struct {
	events []speech
	n      int64
}

func (r *speakerRec) Start() (int64, error) {
	r.n++
	r.events = append(r.events, start())
	return r.n, nil
}
func (r *speakerRec) Chunk(text string) error {
	r.events = append(r.events, chunk(text))
	return nil
}
func (r *speakerRec) End() error {
	r.events = append(r.events, end())
	return nil
}

func (r *speakerRec) spoken() string {
	var b strings.Builder
	for _, e := range r.events {
		b.WriteString(e.text)
	}
	return b.String()
}

// turn drives events through st.Cued, as Python's [e async for e in
// stage.cued(_turn(...))].
func turn(t *testing.T, st *Stage, events ...speech) *speakerRec {
	t.Helper()
	out := &speakerRec{}
	sp := st.Cued(out)
	for _, e := range events {
		var err error
		switch e.kind {
		case "start":
			_, err = sp.Start()
		case "chunk":
			err = sp.Chunk(e.text)
		case "end":
			err = sp.End()
		}
		if err != nil {
			t.Fatalf("%s: %v", e.kind, err)
		}
	}
	return out
}

// captureLogs sends the default logger's lines (message only) to a buffer
// for the test, as Python's logs fixture does, at INFO.
func captureLogs(t *testing.T) *logBuf {
	buf := &logBuf{}
	old := slog.Default()
	slog.SetDefault(slog.New(buf))
	t.Cleanup(func() { slog.SetDefault(old) })
	return buf
}

type logBuf struct {
	mu    sync.Mutex
	lines []string
	recs  []slog.Record
}

func (b *logBuf) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelDebug }

func (b *logBuf) Handle(_ context.Context, r slog.Record) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if r.Level >= slog.LevelInfo {
		b.lines = append(b.lines, r.Message)
	}
	b.recs = append(b.recs, r)
	return nil
}

func (b *logBuf) WithAttrs([]slog.Attr) slog.Handler { return b }
func (b *logBuf) WithGroup(string) slog.Handler      { return b }

func (b *logBuf) joined() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.lines, "\n")
}
