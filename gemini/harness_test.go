package gemini

// The harness gemini's turn tests drive a GeminiBrain through: a scripted
// model one level below the brain (Python's _ScriptedModels standing in for
// client.aio.models), a real session over voqalize.RunSession on an
// in-memory channel (Python's _adapter_for + SessionStartFrame), a recording
// Speaker (Python's _drain), and a log capture (Python's logger.add sink).
// Every session test runs in a synctest bubble: no sleeps, and a slow tool's
// time is the bubble's.

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/voicehook"
	"github.com/voqalize/voqalize-go/voice"
	"github.com/voqalize/voqalize-go/wire"
)

// ─── Whether the voice core is in ────────────────────────────────────────────

// nilProvider is enough of a Provider to ask voice.New whether it is built.
type nilProvider struct{ provider }

// needCore skips a test that runs a turn (or reads the context) while the
// voice core is still the phase-4 skeleton's stub: VC builds it in parallel,
// and these tests are enabled by its merge, not edited.
func needCore(t *testing.T) {
	t.Helper()
	ready := func() (ok bool) {
		defer func() {
			if r := recover(); r != nil {
				if fmt.Sprint(r) != "voqalize: not implemented" {
					panic(r)
				}
				ok = false
			}
		}()
		voice.New[*genai.Content, *genai.GenerateContentConfig](&nilProvider{}, voice.Options{})
		voice.NewTool("probe", "", func(context.Context, *voqalize.Session, struct{}) (string, error) { return "", nil })
		return true
	}()
	if !ready {
		t.Skip("voice core (VC) not implemented on this branch yet: runs once p4/vc is merged")
	}
	if _, ok := voicehook.History(voice.New[*genai.Content, *genai.GenerateContentConfig](&nilProvider{}, voice.Options{})); !ok {
		t.Skip("voice core does not register voicehook.SetHistory yet (see internal/voicehook/history.go)")
	}
}

// ─── The model, scripted ─────────────────────────────────────────────────────

func chunk(parts []*genai.Part, finish bool) *genai.GenerateContentResponse {
	c := &genai.Candidate{Content: &genai.Content{Role: "model", Parts: parts}}
	if finish {
		c.FinishReason = genai.FinishReasonStop
	}
	return &genai.GenerateContentResponse{Candidates: []*genai.Candidate{c}}
}

// text is one hop that speaks, each string its own chunk (Python's _text).
func text(done bool, chunks ...string) []*genai.GenerateContentResponse {
	var out []*genai.GenerateContentResponse
	for _, t := range chunks {
		out = append(out, chunk([]*genai.Part{{Text: t}}, false))
	}
	if done {
		out = append(out, chunk(nil, true))
	}
	return out
}

// callArgs are the arguments a scripted call carries (Python's _ARGS).
var callArgs = map[string]map[string]any{"show": {"args": map[string]any{"name": "glucose"}}}

func callPart(name string) *genai.Part {
	args := callArgs[name]
	if args == nil {
		args = map[string]any{}
	}
	return &genai.Part{FunctionCall: &genai.FunctionCall{Name: name, Args: args}}
}

// calls is one hop that only calls tools (Python's _calls).
func calls(names ...string) []*genai.GenerateContentResponse {
	parts := make([]*genai.Part, len(names))
	for i, n := range names {
		parts[i] = callPart(n)
	}
	return []*genai.GenerateContentResponse{chunk(parts, false), chunk(nil, true)}
}

func script(hops ...[]*genai.GenerateContentResponse) []*genai.GenerateContentResponse {
	return slices.Concat(hops...)
}

// scriptedModels stands in for client.Models: one scripted response per
// request, up to and including its finish reason. It runs no tools.
type scriptedModels struct {
	mu     sync.Mutex
	script []*genai.GenerateContentResponse
	// requests is the contents of every request, copied when it was made
	// (the brain goes on writing its context while the stream plays).
	requests [][]*genai.Content
	// configs is every request's config, as sent.
	configs []*genai.GenerateContentConfig
	// mayCall is whether each request allowed a function call.
	mayCall []bool
}

func newModels(s ...[]*genai.GenerateContentResponse) *scriptedModels {
	return &scriptedModels{script: script(s...)}
}

func deepCopy[T any](v T) T {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	return out
}

func (m *scriptedModels) GenerateContentStream(ctx context.Context, model string, contents []*genai.Content, config *genai.GenerateContentConfig) iter.Seq2[*genai.GenerateContentResponse, error] {
	m.mu.Lock()
	m.requests = append(m.requests, deepCopy(contents))
	m.configs = append(m.configs, config)
	may := !(config.ToolConfig != nil && config.ToolConfig.FunctionCallingConfig != nil &&
		config.ToolConfig.FunctionCallingConfig.Mode == genai.FunctionCallingConfigModeNone)
	m.mayCall = append(m.mayCall, may)
	var response []*genai.GenerateContentResponse
	for len(m.script) > 0 {
		c := m.script[0]
		m.script = m.script[1:]
		if !may {
			c = withoutCalls(c)
		}
		response = append(response, c)
		if finished(c) {
			break
		}
	}
	m.mu.Unlock()
	return func(yield func(*genai.GenerateContentResponse, error) bool) {
		for _, c := range response {
			if !yield(c, nil) {
				return
			}
		}
	}
}

func finished(c *genai.GenerateContentResponse) bool {
	for _, cand := range c.Candidates {
		if cand.FinishReason != "" {
			return true
		}
	}
	return false
}

// withoutCalls is what the model does when it may not call: it answers.
func withoutCalls(c *genai.GenerateContentResponse) *genai.GenerateContentResponse {
	out := *c
	out.Candidates = nil
	for _, cand := range c.Candidates {
		cc := *cand
		if cand.Content != nil {
			content := *cand.Content
			content.Parts = slices.DeleteFunc(slices.Clone(content.Parts), func(p *genai.Part) bool { return p.FunctionCall != nil })
			cc.Content = &content
		}
		out.Candidates = append(out.Candidates, &cc)
	}
	return &out
}

func (m *scriptedModels) all() ([][]*genai.Content, []bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.requests), slices.Clone(m.mayCall)
}

// ─── A brain with five tools (Python's _Coach) ───────────────────────────────

type SectionArgs struct {
	Name SectionName `json:"name" jsonschema:"Section to show."`
}

func (SectionArgs) JSONSchemaDescription() string { return "Which part of the screen to show." }

// showAction is Python's _Show action.
type showAction struct {
	Name string `json:"name"`
}

func (showAction) ActionName() string { return "_show" }

type coach struct {
	*GeminiBrain
	models *scriptedModels

	mu   sync.Mutex
	ran  []string
	sess *voqalize.Session

	// Overrides, for the tests that change one tool (Python subclasses).
	show func(ctx context.Context, s *voqalize.Session, args SectionArgs) (string, error)
	ping func(ctx context.Context, s *voqalize.Session) (string, error)
	slow func(ctx context.Context, s *voqalize.Session) (string, error)
	// started is closed by a slow override that blocks.
	started chan struct{}
	// tools replaces the tool list when set.
	tools func() []voice.Tool
}

func newCoach(models *scriptedModels, opts Options, edit ...func(*coach)) *coach {
	c := &coach{models: models}
	for _, e := range edit {
		e(c)
	}
	if opts.SystemInstruction == "" {
		opts.SystemInstruction = "be brief"
	}
	opts.Tools = c.toolList
	c.GeminiBrain = New(models, opts)
	return c
}

func (c *coach) note(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ran = append(c.ran, s)
}

func (c *coach) ranList() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.ran)
}

func (c *coach) toolList() []voice.Tool {
	if c.tools != nil {
		return c.tools()
	}
	return []voice.Tool{
		voice.NewTool("show", "Put a section of the screen in front of the caller.",
			func(ctx context.Context, s *voqalize.Session, args SectionArgs) (string, error) {
				if c.show != nil {
					return c.show(ctx, s, args)
				}
				c.note("show:" + string(args.Name))
				return "shown", nil
			}),
		voice.NewTool("ping", "Say hello to nothing in particular.",
			func(ctx context.Context, s *voqalize.Session, _ struct{}) (string, error) {
				if c.ping != nil {
					return c.ping(ctx, s)
				}
				c.note("ping")
				return "pong", nil
			}),
		voice.NewTool("boom", "Fail.",
			func(context.Context, *voqalize.Session, struct{}) (string, error) {
				return "", fmt.Errorf("kaboom")
			}),
		voice.NeedsResultNow(voice.NewTool("lookup", "Read a number the model needs to answer.",
			func(context.Context, *voqalize.Session, struct{}) (int, error) {
				c.note("lookup")
				return 42, nil
			})),
		voice.NewTool("slow", "Take longer than a tool may.",
			func(ctx context.Context, s *voqalize.Session, _ struct{}) (string, error) {
				if c.slow != nil {
					return c.slow(ctx, s)
				}
				time.Sleep(2 * voice.ToolBudget) // bubble time: inside synctest.Test
				c.note("slow")
				return "done", nil
			}),
	}
}

func (c *coach) OnSessionStart(ctx context.Context, s *voqalize.Session) error {
	c.mu.Lock()
	c.sess = s
	c.mu.Unlock()
	return c.GeminiBrain.OnSessionStart(ctx, s)
}

func (c *coach) session() *voqalize.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess
}

// history is Python's _history: each turn as "role: what-is-in-it".
func (c *coach) history(t *testing.T) []string {
	t.Helper()
	turns, ok := voicehook.History(c.GeminiBrain.core)
	if !ok {
		t.Fatal("voicehook.History: no history for the core")
	}
	var out []string
	for _, turn := range turns {
		content := turn.(*genai.Content)
		var bits []string
		for _, p := range content.Parts {
			if p.Text != "" {
				bits = append(bits, p.Text)
			}
			if p.FunctionCall != nil {
				bits = append(bits, "call:"+p.FunctionCall.Name)
			}
			if p.FunctionResponse != nil {
				bits = append(bits, "resp:"+p.FunctionResponse.Name)
			}
		}
		out = append(out, content.Role+": "+strings.Join(bits, "|"))
	}
	return out
}

// contents is the core's context as Gemini's own values.
func (c *coach) contents(t *testing.T) []*genai.Content {
	t.Helper()
	turns, ok := voicehook.History(c.GeminiBrain.core)
	if !ok {
		t.Fatal("voicehook.History: no history for the core")
	}
	out := make([]*genai.Content, len(turns))
	for i, turn := range turns {
		out[i] = turn.(*genai.Content)
	}
	return out
}

// said is Python's _said: the function responses a request carried.
func said(contents []*genai.Content) []string {
	var out []string
	for _, c := range contents {
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				out = append(out, "resp:"+p.FunctionResponse.Name)
			}
		}
	}
	return out
}

// ─── The session ─────────────────────────────────────────────────────────────

// memChannel is RunSession's Channel, in memory.
type memChannel struct {
	inbox chan []byte
	mu    sync.Mutex
	out   []wire.Frame
}

func (c *memChannel) Send(_ context.Context, data []byte) error {
	f, err := wire.WireSerializer{}.Deserialize(data)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.out = append(c.out, f)
	c.mu.Unlock()
	return nil
}

func (c *memChannel) Recv(ctx context.Context) ([]byte, error) {
	select {
	case b := <-c.inbox:
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *memChannel) frames() []wire.Frame {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.out)
}

func (c *memChannel) send(t *testing.T, f wire.Frame) {
	t.Helper()
	b, err := wire.WireSerializer{}.Serialize(f)
	if err != nil {
		t.Fatal(err)
	}
	c.inbox <- b
	synctest.Wait()
}

// call is one session on a brain, in a synctest bubble.
type call struct {
	t      *testing.T
	ch     *memChannel
	cancel context.CancelFunc
	done   chan error
}

// open starts a session on brain (Python's _open) and returns once
// OnSessionStart ran. Call inside synctest.Test; close before the bubble
// ends.
func open(t *testing.T, brain voqalize.Brain) *call {
	t.Helper()
	ch := &memChannel{inbox: make(chan []byte, 64)}
	ctx, cancel := context.WithCancel(context.Background())
	c := &call{t: t, ch: ch, cancel: cancel, done: make(chan error, 1)}
	go func() {
		c.done <- voqalize.RunSession(ctx, ch, func(context.Context, voqalize.Identity) (voqalize.Brain, error) {
			return brain, nil
		}, voqalize.RunOptions{SessionID: "s", AllowUnverified: true})
	}()
	ch.send(t, &wire.SessionStartFrame{SessionID: "s", TurnID: 1, WireVersion: wire.WireVersion,
		Capabilities: []wire.Capability{wire.CapabilityTurnSteps, wire.CapabilitySpeechCancel}})
	t.Cleanup(c.close)
	return c
}

// turn drives one user message the way Voqalize does (Python's _turn) and
// waits for the turn to settle.
func (c *call) turn(text string) {
	c.ch.send(c.t, &wire.UserMessageFrame{TurnID: 2, Text: text})
	synctest.Wait()
}

func (c *call) close() {
	if c.cancel == nil {
		return
	}
	c.cancel()
	<-c.done
	c.cancel = nil
}

// inBubble runs f in a synctest bubble with a session on the coach.
func inBubble(t *testing.T, f func(t *testing.T)) {
	t.Helper()
	synctest.Test(t, f)
}

// ─── The speaker (Python's _drain and _shape) ────────────────────────────────

// speaker records what a hook spoke as Python's _shape: "[" a start, each
// chunk's text, "]" an end. cutAt, when set, is a barge-in at the first
// event it matches: that event is recorded, the turn's context cancelled,
// and the event returns its error (Python closing the generator there).
type speaker struct {
	mu     sync.Mutex
	events []string
	next   int64
	ids    []int64
	cutAt  func(event string) bool
	cancel context.CancelFunc
	ctx    context.Context
	// onEvent sees every event (Python's order list).
	onEvent func(event string)
}

func newSpeaker(ctx context.Context) (*speaker, context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	return &speaker{ctx: ctx, cancel: cancel}, ctx
}

func (s *speaker) record(ev string) error {
	s.mu.Lock()
	if err := s.ctx.Err(); err != nil {
		s.mu.Unlock()
		return err
	}
	s.events = append(s.events, ev)
	cut := s.cutAt != nil && s.cutAt(ev)
	on := s.onEvent
	s.mu.Unlock()
	if on != nil {
		on(ev)
	}
	if cut {
		s.cancel()
		return s.ctx.Err()
	}
	return nil
}

func (s *speaker) Start() (int64, error) {
	s.mu.Lock()
	s.next++
	id := s.next
	s.ids = append(s.ids, id)
	s.mu.Unlock()
	return id, s.record("[")
}

func (s *speaker) Chunk(text string) error {
	if text == "" {
		return nil
	}
	return s.record(text)
}

func (s *speaker) End() error { return s.record("]") }

func (s *speaker) shape() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events)
}

// drain is Python's _drain: one OnUserMessage("hello"), its speech.
func drain(t *testing.T, b *coach) []string {
	t.Helper()
	out, ctx := newSpeaker(context.Background())
	if err := b.OnUserMessage(ctx, b.session(), voqalize.UserMessage{Text: "hello"}, out); err != nil {
		t.Fatalf("OnUserMessage: %v", err)
	}
	return out.shape()
}

// ─── Logs (Python's logger.add sink) ─────────────────────────────────────────

type logLines struct {
	mu    sync.Mutex
	lines []string
	level slog.Level
}

func (l *logLines) Enabled(_ context.Context, level slog.Level) bool { return level >= l.level }
func (l *logLines) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, r.Message)
	return nil
}
func (l *logLines) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logLines) WithGroup(string) slog.Handler      { return l }

func (l *logLines) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.lines)
}

// captureLogs collects every message at level or above until the test ends.
func captureLogs(t *testing.T, level slog.Level) *logLines {
	l := &logLines{level: level}
	old := slog.Default()
	slog.SetDefault(slog.New(l))
	t.Cleanup(func() { slog.SetDefault(old) })
	return l
}

func firstWith(lines []string, prefix string) string {
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}
