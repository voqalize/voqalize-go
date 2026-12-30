package voqalize

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/runner"
	"github.com/voqalize/voqalize-go/internal/sessionhook"
	"github.com/voqalize/voqalize-go/wire"
)

// settledKept is how many settled units CancelSpeech still answers from memory
// (Python's _SETTLED_KEPT).
const settledKept = 64

// rtviToApp is the set of RTVI types a brain may send (Python's RTVI_TO_APP).
var rtviToApp = []wire.RTVIType{
	wire.RTVITypeServerMessage,
	wire.RTVITypeServerResponse,
	wire.RTVITypeErrorResponse,
	wire.RTVITypeUICommand,
	wire.RTVITypeUIJobGroup,
}

// errSessionEnded is what a CancelSpeech or a request still waiting when the
// session tears down returns (Python cancels the waiting future).
var errSessionEnded = fmt.Errorf("voqalize: the session ended: %w", context.Canceled)

// timeoutError is a request that went unanswered: Python's TimeoutError
// message, matching context.DeadlineExceeded with errors.Is.
type timeoutError struct{ msg string }

func (e *timeoutError) Error() string { return e.msg }
func (e *timeoutError) Unwrap() error { return context.DeadlineExceeded }

// finalWait is one unit's Finalize that CancelSpeech callers wait on; several
// callers may share it.
type finalWait struct {
	done chan struct{}
	fin  Finalize
}

// sessionCore is the state behind every view of one session (Python's
// Session): it emits to the wire and owns the in-flight machinery whose
// lifetime is exactly the socket.
type sessionCore struct {
	// logCtx is the session's context, kept only for the SDK's own lines
	// logged outside a hook: it carries the call's identity (WithSession), so
	// they are tagged as every line inside Python's session_context is.
	logCtx  context.Context
	em      runner.Emitter
	clk     clock.Clock
	id      string
	agentID string
	init    wire.JSON
	caps    []wire.Capability // sorted, deduplicated

	base *Session // the view handed to hooks outside a turn

	mu         sync.Mutex
	ended      bool
	speechSeq  int64
	requestSeq uint64
	awaiting   map[uint64]chan *wire.ResponseFrame
	// Units opened and not yet finalized; what each open unit has put on the
	// wire (Finalize.Generated); the recently finalized, by id, oldest first;
	// the units this end cancelled; the cancelled units whose End the hook
	// made and the SDK held back; whoever waits on a cancelled unit.
	open         map[int64]struct{}
	generated    map[int64]string
	settled      map[int64]Finalize
	settledOrder []int64
	cancelled    map[int64]struct{}
	endWithheld  map[int64]struct{}
	finals       map[int64]*finalWait
	gone         chan struct{} // closed by discardPending
	// When each recent turn's stimulus arrived, on the session's clock, and
	// the turns in the order they were first seen (oldest first), to place
	// their steps (Python's _turn_began).
	turnBegan     map[uint64]time.Time
	turnBeganSeen []uint64
}

func newSessionCore(ctx context.Context, em runner.Emitter, clk clock.Clock, f *wire.SessionStartFrame, agentID string) *sessionCore {
	c := &sessionCore{
		logCtx:      context.WithoutCancel(ctx),
		em:          em,
		clk:         clk,
		id:          f.SessionID,
		agentID:     agentID,
		init:        f.Init,
		awaiting:    map[uint64]chan *wire.ResponseFrame{},
		open:        map[int64]struct{}{},
		generated:   map[int64]string{},
		settled:     map[int64]Finalize{},
		cancelled:   map[int64]struct{}{},
		endWithheld: map[int64]struct{}{},
		finals:      map[int64]*finalWait{},
		gone:        make(chan struct{}),
		turnBegan:   map[uint64]time.Time{},
	}
	for _, cp := range f.Capabilities {
		if !slices.Contains(c.caps, cp) {
			c.caps = append(c.caps, cp)
		}
	}
	slices.Sort(c.caps)
	c.base = &Session{c: c}
	return c
}

func init() {
	sessionhook.Socket = func(s any) any {
		if s := s.(*Session); s != nil && s.c != nil {
			return s.c
		}
		return nil
	}
	sessionhook.SpeakerSocket = func(out any) any {
		if sp, ok := out.(*speaker); ok && sp != nil {
			return sp.c
		}
		return nil
	}
	sessionhook.LastSpeech = func(socket any) int64 {
		c := socket.(*sessionCore)
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.speechSeq
	}
}

// view is the Session handed to a speaking hook for turn.
func (c *sessionCore) view(turn uint64) *Session {
	return &Session{c: c, turn: &turn}
}

func (c *sessionCore) has(cp wire.Capability) bool {
	return slices.Contains(c.caps, cp)
}

func (c *sessionCore) emit(f wire.Frame) { c.em.Send(f) }

// ─── The app ────────────────────────────────────────────────────────────────

func (s *Session) sendRTVI(typ wire.RTVIType, data any, id *string) error {
	if !slices.Contains(rtviToApp, typ) {
		names := make([]string, len(rtviToApp))
		for i, t := range rtviToApp {
			names[i] = "'" + string(t) + "'"
		}
		slices.Sort(names)
		return &WireError{msg: fmt.Sprintf(
			"a brain may not send RTVI '%s': the app originates it. Sendable types are [%s].",
			typ, strings.Join(names, ", "))}
	}
	var payload wire.JSON
	switch d := data.(type) {
	case nil:
	case wire.JSON:
		payload = d
	default:
		j, err := wire.NewJSON(data)
		if err != nil {
			return err
		}
		payload = j
	}
	var turn *uint64
	if s.turn != nil {
		t := *s.turn
		turn = &t
	}
	var rid *string
	if id != nil {
		v := *id
		rid = &v
	}
	s.c.emit(&wire.RTVIFrame{Type: typ, Data: payload, ID: rid, TurnID: turn})
	return nil
}

func (s *Session) dispatch(a Action) error {
	payload, err := ActionPayload(a)
	if err != nil {
		return err
	}
	tree, err := pyjson.Parse(payload)
	if err != nil {
		return err
	}
	body, err := pyjson.Dump(pyjson.Object{
		{Key: "command", Value: actionName(a)},
		{Key: "payload", Value: tree},
	})
	if err != nil {
		return err
	}
	return s.sendRTVI(wire.RTVITypeUICommand, wire.JSON(body), nil)
}

// ─── Ending the call ────────────────────────────────────────────────────────

func (c *sessionCore) end(reason string) {
	if reason == "" {
		reason = "agent_ended"
	}
	c.mu.Lock()
	if c.ended {
		c.mu.Unlock()
		return
	}
	c.ended = true
	c.mu.Unlock()
	slog.InfoContext(c.logCtx, "voqalize: session ending", "session_id", c.id, "reason", reason)
	c.emit(&wire.EndFrame{})
}

// ─── Configuration ──────────────────────────────────────────────────────────

// configure is Python's Session.configure: the checks Python's Config makes
// when it is built (cfg.Validate), then the capability checks, all before
// anything is sent; then one request, answered by one Response.
func (c *sessionCore) configure(ctx context.Context, cfg wire.Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if !c.has(wire.CapabilityStringConfig) && namesAString(cfg) {
		return &UnsupportedError{Op: "configure", Capability: wire.CapabilityStringConfig}
	}
	if !c.has(wire.CapabilityRedial) && cfg.Redial != nil && cfg.Redial.Enabled != nil && *cfg.Redial.Enabled {
		return &UnsupportedError{Op: "configure", Capability: wire.CapabilityRedial}
	}
	if !c.has(wire.CapabilityLate) && cfg.Late != nil {
		return &UnsupportedError{Op: "configure", Capability: wire.CapabilityLate}
	}
	return c.request(ctx, "configure", &wire.ConfigureFrame{Config: cloneConfig(cfg)})
}

// namesAString reports whether cfg names a voice or a language, which every
// Go config sends as a string (Python's _names_a_string; Go has no Language
// catalog enum, so a tts language is always a string, and stt's languages go
// out as strings in both).
func namesAString(cfg wire.Config) bool {
	if s := cfg.STT; s != nil && (len(s.Languages) > 0 || s.Language != nil) {
		return true
	}
	return cfg.TTS != nil && (cfg.TTS.Voice != nil || cfg.TTS.Language != nil)
}

// cloneConfig copies cfg deeply, so the frame the writer serializes later
// cannot change under it (Python's Config is frozen).
func cloneConfig(cfg wire.Config) wire.Config {
	var out wire.Config
	if t := cfg.TTS; t != nil {
		out.TTS = &wire.TTSConfig{Voice: clonePtr(t.Voice), Language: clonePtr(t.Language)}
	}
	if s := cfg.STT; s != nil {
		out.STT = &wire.STTConfig{
			Language:  clonePtr(s.Language),
			Model:     clonePtr(s.Model),
			Languages: slices.Clone(s.Languages),
			Patience:  clonePtr(s.Patience),
		}
	}
	if i := cfg.Idle; i != nil {
		out.Idle = &wire.IdleConfig{Timeout: clonePtr(i.Timeout)}
	}
	if a := cfg.Ack; a != nil {
		out.Ack = &wire.AckConfig{Enabled: clonePtr(a.Enabled)}
	}
	if r := cfg.Redial; r != nil {
		out.Redial = &wire.RedialConfig{Enabled: clonePtr(r.Enabled)}
	}
	if l := cfg.Late; l != nil {
		out.Late = &wire.LateConfig{Enabled: clonePtr(l.Enabled), After: clonePtr(l.After), Text: clonePtr(l.Text)}
	}
	return out
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// ─── What a turn did ────────────────────────────────────────────────────────

// turnsRemembered is how many recent turns a session remembers the start of,
// to place their steps (Python's _TURNS_REMEMBERED).
const turnsRemembered = 32

// beganTurn remembers when the stimulus that opened turn arrived, which is
// where its steps' times run from. Only the newest few: a step is reported as
// its work ends, inside the turn or just after it.
func (c *sessionCore) beganTurn(turn uint64) {
	now := c.clk.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.turnBegan[turn]; !ok {
		c.turnBeganSeen = append(c.turnBeganSeen, turn)
	}
	c.turnBegan[turn] = now
	for len(c.turnBeganSeen) > turnsRemembered {
		delete(c.turnBegan, c.turnBeganSeen[0])
		c.turnBeganSeen = c.turnBeganSeen[1:]
	}
}

func (s *Session) reportStep(step TurnStep, turnID *uint64) error {
	c := s.c
	if !c.has(wire.CapabilityTurnSteps) {
		return &UnsupportedError{Op: "report_step", Capability: wire.CapabilityTurnSteps}
	}
	var turn uint64
	switch {
	case turnID != nil:
		turn = *turnID
	case s.turn != nil:
		turn = *s.turn
	default:
		return errors.New("report_step was called outside a turn without a turn_id; pass the " +
			"turn the step belongs to.")
	}
	var start time.Duration
	if step.Start != nil {
		start = *step.Start
	} else {
		now := c.clk.Now()
		c.mu.Lock()
		began, ok := c.turnBegan[turn]
		c.mu.Unlock()
		if !ok {
			return fmt.Errorf("report_step: turn %d began too long ago to place the step; give its start_ms.", turn)
		}
		// Python: max(0, round(elapsed in ms) - duration_ms).
		start = max(0, roundMs(now.Sub(began))-step.Duration.Truncate(time.Millisecond))
	}
	c.emit(&wire.TurnStepFrame{
		TurnID:      turn,
		Kind:        step.Kind,
		Name:        step.Name,
		Provider:    step.Provider,
		Start:       start,
		Duration:    step.Duration,
		FirstOutput: clonePtr(step.FirstOutput),
		Counts:      maps.Clone(step.Counts),
	})
	return nil
}

// ─── Requests ───────────────────────────────────────────────────────────────

// request sends one request and blocks on its answer (Python's
// Session._request): a ResponseFrame naming its request id, which bypasses the
// frame lanes, so awaiting it from inside a hook cannot stall its delivery.
// A rejection is a *RequestRejected; no answer within RequestTimeout is an
// error wrapping context.DeadlineExceeded.
func (c *sessionCore) request(ctx context.Context, op string, f *wire.ConfigureFrame) error {
	c.mu.Lock()
	c.requestSeq++
	f.RequestID = c.requestSeq
	ch := make(chan *wire.ResponseFrame, 1)
	c.awaiting[f.RequestID] = ch
	gone := c.gone
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.awaiting, f.RequestID)
		c.mu.Unlock()
	}()
	c.emit(f)

	t := c.clk.NewTimer(RequestTimeout)
	defer t.Stop()
	var resp *wire.ResponseFrame
	select {
	case resp = <-ch:
	case <-t.C():
		return &timeoutError{msg: fmt.Sprintf(
			"%s: Voqalize did not answer within %gs, so whether it applied is unknown",
			op, RequestTimeout.Seconds())}
	case <-ctx.Done():
		return ctx.Err()
	case <-gone:
		return errSessionEnded
	}
	if !resp.Accepted {
		var code *wire.ErrorCode
		if resp.Code != nil {
			v := *resp.Code
			code = &v
		}
		return &RequestRejected{Op: op, Detail: resp.Detail, Code: code}
	}
	return nil
}

// settleRequest hands Voqalize's answer to whoever is blocked on it. Never
// blocks.
func (c *sessionCore) settleRequest(f *wire.ResponseFrame) {
	c.mu.Lock()
	ch, ok := c.awaiting[f.RequestID]
	delete(c.awaiting, f.RequestID)
	c.mu.Unlock()
	if !ok {
		slog.WarnContext(c.logCtx, "voqalize: answer to a request arrived with nobody waiting",
			"session_id", c.id, "request_id", f.RequestID)
		return
	}
	ch <- f // buffered, one answer per request
}

// discardPending wakes everyone still waiting on an answer: the session is
// tearing down.
func (c *sessionCore) discardPending() {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.gone:
	default:
		close(c.gone)
	}
	clear(c.awaiting)
	clear(c.finals)
}

// ─── Taking speech back ─────────────────────────────────────────────────────

func (c *sessionCore) cancelSpeech(ctx context.Context, speechID int64) (Finalize, error) {
	if !c.has(wire.CapabilitySpeechCancel) {
		return Finalize{}, &UnsupportedError{Op: "cancel_speech", Capability: wire.CapabilitySpeechCancel}
	}
	c.mu.Lock()
	if fin, ok := c.settled[speechID]; ok {
		c.mu.Unlock()
		return fin, nil
	}
	if _, ok := c.open[speechID]; !ok {
		seq := c.speechSeq
		c.mu.Unlock()
		if 0 < speechID && speechID <= seq {
			return Finalize{}, fmt.Errorf(
				"cancel_speech: speech %d finalized more than %d units ago, and its Finalize went to on_finalize",
				speechID, settledKept)
		}
		return Finalize{}, fmt.Errorf("cancel_speech: speech %d was never opened by this session", speechID)
	}
	w := c.finals[speechID]
	if w == nil {
		w = &finalWait{done: make(chan struct{})}
		c.finals[speechID] = w
	}
	if _, ok := c.cancelled[speechID]; !ok {
		c.cancelled[speechID] = struct{}{}
		c.emit(&wire.SpeechCancelFrame{SpeechID: uint64(speechID)})
	}
	gone := c.gone
	c.mu.Unlock()

	t := c.clk.NewTimer(RequestTimeout)
	defer t.Stop()
	select {
	case <-w.done:
		return w.fin, nil
	case <-t.C():
		// Unanswered, so not evidently closed: stop suppressing the unit, and
		// its End (the hook's, or the one a finished turn sends) still goes
		// out to close it.
		c.mu.Lock()
		delete(c.cancelled, speechID)
		if _, ok := c.endWithheld[speechID]; ok {
			delete(c.endWithheld, speechID)
			c.emit(&wire.SpeechEndFrame{SpeechID: uint64(speechID)})
		}
		c.mu.Unlock()
		return Finalize{}, &timeoutError{msg: fmt.Sprintf(
			"cancel_speech: Voqalize did not finalize speech %d within %gs",
			speechID, RequestTimeout.Seconds())}
	case <-ctx.Done():
		return Finalize{}, ctx.Err()
	case <-gone:
		return Finalize{}, errSessionEnded
	}
}

// ─── Units (used by the Speaker and the adapter; c.mu held) ─────────────────

func (c *sessionCore) nextSpeechIDLocked() int64 {
	c.speechSeq++
	c.open[c.speechSeq] = struct{}{}
	c.generated[c.speechSeq] = ""
	return c.speechSeq
}

// isClosedLocked reports whether nothing more of the unit may go on the wire:
// cancelled, or already finalized while it was still open.
func (c *sessionCore) isClosedLocked(id int64) bool {
	if _, ok := c.cancelled[id]; ok {
		return true
	}
	_, open := c.open[id]
	return !open
}

// withholdEndLocked: the hook closed a unit whose cancel is still unanswered.
func (c *sessionCore) withholdEndLocked(id int64) {
	_, cancelled := c.cancelled[id]
	_, open := c.open[id]
	if cancelled && open {
		c.endWithheld[id] = struct{}{}
	}
}

// settleUnit records a unit's one Finalize, and wakes whoever cancelled it.
// It returns the Finalize, with Generated filled from what went on the wire.
func (c *sessionCore) settleUnit(id int64, heard string) Finalize {
	c.mu.Lock()
	defer c.mu.Unlock()
	fin := Finalize{SpeechID: id, Heard: heard, Generated: c.generated[id]}
	delete(c.generated, id)
	delete(c.open, id)
	delete(c.endWithheld, id)
	if _, ok := c.settled[id]; !ok {
		c.settledOrder = append(c.settledOrder, id)
	}
	c.settled[id] = fin
	for len(c.settledOrder) > settledKept {
		delete(c.settled, c.settledOrder[0])
		c.settledOrder = c.settledOrder[1:]
	}
	if w := c.finals[id]; w != nil {
		delete(c.finals, id)
		w.fin = fin
		close(w.done)
	}
	return fin
}

// isTimeout reports whether err is an unanswered request (used in tests).
func isTimeout(err error) bool {
	var t *timeoutError
	return errors.As(err, &t)
}
