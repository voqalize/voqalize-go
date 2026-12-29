package voice

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/pyunicode"
)

// The turn Respond and RespondWith describe (Python's VoiceCore._respond_turn
// and its plumbing), statement for statement where Go allows.

// call is a call in the context whose tool has not returned (Python's
// running: tuple[_Unit, Any]).
type call[M comparable] struct {
	unit *unit[M]
	part any
}

// maxToolHops resolves Options.MaxToolHops: 0 is 6, a negative value 0.
func (c *VoiceCore[M, R]) maxToolHops() int {
	switch n := c.opts.MaxToolHops; {
	case n == 0:
		return DefaultMaxToolHops
	case n < 0:
		return 0
	default:
		return n
	}
}

func (c *VoiceCore[M, R]) respondTurn(ctx context.Context, s *voqalize.Session, out voqalize.Speaker, choice ToolChoice) (err error) {
	p := c.provider
	tools := c.Tools()
	c.mu.Lock()
	config := p.TurnRequest(tools, choice)
	toolMap := p.RequestTools(config)
	c.mu.Unlock()
	maxHops := c.maxToolHops()

	var u *unit[M]
	// A call in the context whose tool has not returned. A barge-in can land
	// on the speech sent before it, or cancel the tool itself.
	var running *call[M]
	tally := &turnTally{}
	clk := &turnClock{c: c.clock, started: c.clock.Now()}
	retried, note := false, false
	followups := 0
	defer func() {
		// Python's outer finally: also on a barge-in and on an error.
		c.mu.Lock()
		if running != nil {
			c.dropUnanswered(running)
		}
		if u != nil && u.leaked != speech {
			// Cut while an opening was held, or while a leaked call was still
			// streaming: none of the call was heard.
			c.strip(u)
		}
		c.mu.Unlock()
		c.logTurn(ctx, tally, clk)
	}()

	speak := func(pieces []string) error {
		clk.markSpeak()
		return c.speak(out, u, pieces)
	}

	for {
		tally.hops++
		answerNow := followups == maxHops
		if answerNow {
			// The budget is spent: this request may not call a tool, so the
			// turn still ends in something the user hears.
			slog.Default().WarnContext(ctx, fmt.Sprintf(
				"turn: model=%s reached max_tool_hops=%d; the last request may not call a tool",
				c.opts.Model, maxHops))
		}
		// The request is made under the lock that guards the history: the
		// provider copies what it sends inside ModelStream (see Provider), so
		// the copy is ordered before any edit a finalize makes while the
		// stream is read.
		c.mu.Lock()
		contents := slices.Clone(c.history)
		if note {
			// On the retry's request only, and never into the context.
			contents = append(contents, p.RetryNoteTurn())
			note = false
		}
		request := config
		if answerNow {
			request = p.AnswerNowRequest(config)
		}
		stream := p.ModelStream(ctx, contents, request)
		c.mu.Unlock()
		// The response called a tool the model needs the result of now.
		awaited := false
		// The response tried to call a tool, nothing ran, and nothing real was
		// called after it.
		stranded := false

		hop := func() (err error) {
			// This request's usage, as reported so far: a running total.
			var hopUsage *ModelUsage
			hopStarted := c.clock.Now()
			var hopFirst *time.Time
			defer func() {
				// Python's inner finally.
				tally.add(hopUsage)
				usage := ModelUsage{}
				if hopUsage != nil {
					usage = *hopUsage
				}
				c.report(ctx, s, "model", c.opts.Model, c.opts.ProviderName, hopStarted, hopFirst, usage.Counts())
			}()
			for chunk, err := range stream {
				if err != nil {
					return err
				}
				clk.markOpen()
				if hopFirst == nil {
					now := c.clock.Now()
					hopFirst = &now
				}
				if chunk.Usage != nil {
					hopUsage = chunk.Usage
				}
				var pieces []string
				for _, part := range chunk.Parts {
					if u == nil {
						u = c.openUnit()
					}
					if part.Kind == KindCall {
						// Speech before a call goes out before its tool runs.
						if len(pieces) > 0 {
							if err := speak(pieces); err != nil {
								return err
							}
							pieces = nil
						}
						c.mu.Lock()
						c.extendUnit(u, part.Raw)
						name := p.CallName(part.Call)
						c.mu.Unlock()
						u.called = true
						running = &call[M]{unit: u, part: part.Raw}
						tool, declared := toolMap[name]
						var tp *Tool
						if declared {
							tp = &tool
						}
						toolStarted := c.clock.Now()
						reply := p.Run(ctx, s, tp, part.Call)
						if err := ctx.Err(); err != nil {
							// Cancelled with the tool (Python's CancelledError
							// at the await): no response is filed, and the call
							// leaves with the clean-up.
							return err
						}
						c.mu.Lock()
						err := c.file(u, name, reply)
						c.mu.Unlock()
						if err != nil {
							// As Python's: no response, no tool step, no
							// follow-up request; the call leaves with the
							// clean-up.
							return err
						}
						c.report(ctx, s, "tool", name, "", toolStarted, nil, nil)
						running = nil
						tally.calls++
						if declared && tool.resultNow {
							tally.awaited++
							awaited = true
						}
						continue
					}
					c.mu.Lock()
					c.extendUnit(u, part.Raw)
					c.mu.Unlock()
					// Reasoning carries text that is not speech.
					if part.Kind == KindText {
						pieces = append(pieces, u.release(part.Text)...)
					}
				}
				finished, malformed := chunk.Finished, chunk.Malformed
				if finished && u != nil {
					pieces = append(pieces, u.settle(malformed)...)
				}
				if len(pieces) > 0 && u != nil {
					if err := speak(pieces); err != nil {
						return err
					}
				}
				if u != nil && u.leaked == leaked && u.speaking {
					// The model began writing a call as text mid-speech. What
					// went out stays said; nothing after it will be, so the
					// speech ends now rather than when the response does.
					slog.Default().WarnContext(ctx, fmt.Sprintf(
						"turn: model=%s wrote a function call as text after speech began; the words "+
							"before it were spoken and none of the call was", c.opts.Model))
					if err := out.End(); err != nil {
						return err
					}
					u.speaking = false
				}
				if finished {
					if u != nil {
						if u.speaking {
							if err := out.End(); err != nil {
								return err
							}
						}
						c.mu.Lock()
						stranded = c.close(u) || stranded
						c.mu.Unlock()
					} else if malformed {
						// A malformed call usually arrives with no parts at
						// all, so it never opened a unit.
						stranded = true
					}
					u = nil
				}
			}
			return nil
		}
		if err := hop(); err != nil {
			return err
		}

		if u != nil {
			// The stream ended without finishing. Close the unit anyway: a
			// Start with no End is a wire violation.
			if pieces := u.settle(false); len(pieces) > 0 {
				if err := speak(pieces); err != nil {
					return err
				}
			}
			if u.speaking {
				if err := out.End(); err != nil {
					return err
				}
			}
			c.mu.Lock()
			stranded = c.close(u) || stranded
			c.mu.Unlock()
			u = nil
		}
		if stranded && !retried {
			slog.Default().WarnContext(ctx, fmt.Sprintf(
				"turn: model=%s wrote a function call as text or malformed; none of the call was "+
					"spoken and nothing ran — asking once more", c.opts.Model))
			retried, note = true, true
			continue
		}
		if stranded {
			slog.Default().WarnContext(ctx, fmt.Sprintf(
				"turn: model=%s wrote a function call as text or malformed again; the turn ends "+
					"without it", c.opts.Model))
			return nil
		}
		if !awaited || followups == maxHops {
			return nil
		}
		followups++
	}
}

// speak sends released text as speech, opening the unit on its first piece
// (Python's _speak). The unit is enqueued for its finalize only once the
// Start was taken: a barge-in that lands on it leaves nothing awaiting a
// finalize that will never come.
func (c *VoiceCore[M, R]) speak(out voqalize.Speaker, u *unit[M], pieces []string) error {
	if !u.speaking {
		c.mu.Lock()
		calls := c.calls
		c.mu.Unlock()
		if _, err := out.Start(); err != nil {
			return err
		}
		c.mu.Lock()
		c.await(u, calls)
		c.mu.Unlock()
		u.speaking = true
	}
	for _, piece := range pieces {
		if err := out.Chunk(piece); err != nil {
			return err
		}
	}
	return nil
}

// report sends one step that started at started and ends now, if Voqalize
// records them and this brain has not opted out (Python's _report). Never
// fails the turn: the step is a record, not the call.
func (c *VoiceCore[M, R]) report(ctx context.Context, s *voqalize.Session, kind, name, provider string, started time.Time, first *time.Time, counts map[string]int64) {
	if c.opts.NoReportSteps || s == nil || !s.CanReportSteps() {
		return
	}
	now := c.clock.Now()
	step := voqalize.TurnStep{
		Kind:     kind,
		Name:     name,
		Provider: provider,
		Duration: roundMs(now.Sub(started)),
	}
	if first != nil {
		d := roundMs(first.Sub(started))
		step.FirstOutput = &d
	}
	if len(counts) > 0 {
		step.Counts = make(map[string]uint64, len(counts))
		for k, n := range counts {
			if n < 0 {
				slog.Default().ErrorContext(ctx, fmt.Sprintf(
					"turn: model=%s reported a negative %s (%d); left out of the %s step", c.opts.Model, k, n, kind))
				continue
			}
			step.Counts[k] = uint64(n)
		}
	}
	if err := s.ReportStep(step, nil); err != nil {
		slog.Default().ErrorContext(ctx, fmt.Sprintf("turn: model=%s could not report a %s step", c.opts.Model, kind), "err", err)
	}
}

// openUnit appends a model turn to the history now, filled as the stream
// arrives (Python's _open_unit). Not yet awaiting a finalize: a response that
// only calls a tool was never played.
func (c *VoiceCore[M, R]) openUnit() *unit[M] {
	c.mu.Lock()
	defer c.mu.Unlock()
	u := &unit[M]{content: c.provider.NewModelTurn(nil)}
	c.history = append(c.history, u.content)
	return u
}

// ─── The context (every method below runs with c.mu held) ───────────────────

func (c *VoiceCore[M, R]) extendUnit(u *unit[M], part any) {
	p := c.provider
	p.SetTurnParts(u.content, append(slices.Clone(p.TurnParts(u.content)), part))
}

// close finishes a unit and returns whether the turn is stranded on a call
// that never ran (Python's _close). A leaked unit leaves the context.
func (c *VoiceCore[M, R]) close(u *unit[M]) bool {
	if u.leaked == leaked {
		c.strip(u)
	}
	return u.failedCall()
}

// strip takes a call written as text out of the context and keeps what the
// unit said before it (Python's _strip). A unit that said nothing leaves
// entirely.
func (c *VoiceCore[M, R]) strip(u *unit[M]) {
	if len(u.said) == 0 {
		c.unsay(u)
		return
	}
	p := c.provider
	said := strings.Join(u.said, "")
	var kept []any
	placed := false
	for _, part := range p.TurnParts(u.content) {
		if p.PartText(part) == "" || p.PartIsThought(part) {
			kept = append(kept, part)
		} else if !placed {
			p.SetPartText(part, said)
			kept = append(kept, part)
			placed = true
		}
	}
	p.SetTurnParts(u.content, kept)
}

// unsay takes out everything a unit wrote except its real function calls
// (Python's _unsay); a turn left with nothing leaves the context.
func (c *VoiceCore[M, R]) unsay(u *unit[M]) {
	p := c.provider
	var kept []any
	for _, part := range p.TurnParts(u.content) {
		if p.PartIsCall(part) {
			kept = append(kept, part)
		}
	}
	p.SetTurnParts(u.content, kept)
	if len(kept) == 0 {
		c.remove(u.content)
	}
}

func (c *VoiceCore[M, R]) remove(turn M) {
	c.history = slices.DeleteFunc(c.history, func(t M) bool { return t == turn })
}

// file puts a function response in the turn directly after the model turn
// that made the call, by identity (Python's _file): content appended while
// the tool ran lands after the responses.
//
// The model turn can be out of the context: a finalize that heard nothing of
// the unit's speech takes the unit out while the model still streams, and a
// call that arrives after that extends a turn the context no longer holds.
// Python's next() raises there; so does this. Nothing is filed (a response
// whose call is not in the context is a request no model API accepts), and
// the turn ends with the error.
func (c *VoiceCore[M, R]) file(u *unit[M], name string, reply any) error {
	p := c.provider
	if !u.hasResponses {
		at := slices.Index(c.history, u.content)
		if at < 0 {
			return fmt.Errorf("voice: the result of %s was not filed: the model turn that called it "+
				"left the context (none of its speech was heard) before the call arrived", name)
		}
		u.responses, u.hasResponses = p.NewResultsTurn(), true
		c.history = slices.Insert(c.history, at+1, u.responses)
	}
	p.SetTurnParts(u.responses, append(slices.Clone(p.TurnParts(u.responses)), reply))
	return nil
}

// dropUnanswered takes out a call whose response never came back (Python's
// _drop_unanswered).
func (c *VoiceCore[M, R]) dropUnanswered(r *call[M]) {
	p := c.provider
	var kept []any
	for _, part := range p.TurnParts(r.unit.content) {
		if part != r.part {
			kept = append(kept, part)
		}
	}
	p.SetTurnParts(r.unit.content, kept)
	if len(kept) == 0 {
		c.remove(r.unit.content)
	}
}

// reconcile collapses a unit's text down to heard, in place (Python's
// _reconcile).
func (c *VoiceCore[M, R]) reconcile(u *unit[M], heard string) {
	p := c.provider
	var kept []any
	placed := false
	for _, part := range p.TurnParts(u.content) {
		if p.PartText(part) == "" {
			kept = append(kept, part)
		} else if heard != "" && !placed {
			p.SetPartText(part, heard)
			kept = append(kept, part)
			placed = true
		}
	}
	p.SetTurnParts(u.content, kept)
	if len(kept) == 0 {
		c.remove(u.content)
	}
}

// ─── Tools ───────────────────────────────────────────────────────────────────

func (c *VoiceCore[M, R]) invokeTool(ctx context.Context, tool *Tool, name string, run func() (any, error)) map[string]any {
	started := c.clock.Now()
	var response map[string]any
	if tool == nil {
		response = map[string]any{"error": "there is no tool named " + pyunicode.Repr(name)}
	} else {
		v, err := callRecovering(run)
		if err != nil {
			response = map[string]any{"error": err.Error()}
		} else {
			response = map[string]any{"result": v}
		}
	}
	took := c.clock.Now().Sub(started)
	if e, failed := response["error"]; failed {
		// The model will read this and may well tell the user it did the
		// thing. This line is the only place the failure shows on our side.
		slog.Default().WarnContext(ctx, fmt.Sprintf("tool %s failed: %s", name, e))
	}
	if took > ToolBudget {
		slog.Default().WarnContext(ctx, fmt.Sprintf(
			"tool %s.%s took %dms, over the %dms budget; the user waited for it",
			c.brainName(), name, roundMs(took)/time.Millisecond, ToolBudget/time.Millisecond))
	}
	return response
}

// callRecovering calls run, turning a panic into its error (Python's except
// Exception around the await).
func callRecovering(run func() (any, error)) (v any, err error) {
	defer func() {
		if p := recover(); p != nil {
			if e, ok := p.(error); ok {
				err = e
			} else {
				err = fmt.Errorf("%v", p)
			}
		}
	}()
	return run()
}

// brainName is Python's type(self).__name__ in the tool budget warning: the
// layer's brain type (Go has no subclass to name).
func (c *VoiceCore[M, R]) brainName() string {
	switch c.opts.ProviderName {
	case "google":
		return "GeminiBrain"
	case "openai":
		return "OpenAIBrain"
	}
	return "VoiceCore"
}

// ─── What a turn cost ────────────────────────────────────────────────────────

// turnClock is when a turn's two moments happened, relative to asking for it
// (Python's _Clock). speak is the one the user experiences; a moment that
// never came reads "none".
type turnClock struct {
	c             interface{ Now() time.Time }
	started       time.Time
	open, speakAt *time.Time
}

func (k *turnClock) markOpen() {
	if k.open == nil {
		now := k.c.Now()
		k.open = &now
	}
}

func (k *turnClock) markSpeak() {
	if k.speakAt == nil {
		now := k.c.Now()
		k.speakAt = &now
	}
}

func (k *turnClock) since(at *time.Time) string {
	if at == nil {
		return "none"
	}
	return fmt.Sprintf("%dms", roundMs(at.Sub(k.started))/time.Millisecond)
}

func (k *turnClock) String() string {
	now := k.c.Now()
	return fmt.Sprintf("open=%s speak=%s total=%s", k.since(k.open), k.since(k.speakAt), k.since(&now))
}

// turnTally is what a turn did (Python's _Tally): requests made, tools run,
// how many of those the model was asked again for, and the tokens summed.
type turnTally struct {
	hops, calls, awaited int
	usage                *ModelUsage
}

func (t *turnTally) add(u *ModelUsage) {
	if u == nil {
		return
	}
	if t.usage == nil {
		v := *u
		t.usage = &v
		return
	}
	v := t.usage.Add(*u)
	t.usage = &v
}

// logTurn logs what one turn cost, in tokens and in silence (Python's
// _log_turn). Counts and durations only: speech is never a log field.
func (c *VoiceCore[M, R]) logTurn(ctx context.Context, tally *turnTally, clk *turnClock) {
	speechless := "no"
	if clk.speakAt == nil {
		speechless = "yes"
	}
	shape := fmt.Sprintf("hops=%d calls=%d awaited=%d speechless=%s", tally.hops, tally.calls, tally.awaited, speechless)
	u := tally.usage
	if u == nil {
		slog.Default().InfoContext(ctx, fmt.Sprintf("turn: model=%s %s %s — no usage reported", c.opts.Model, shape, clk))
		return
	}
	n := func(p *int64) int64 {
		if p == nil {
			return 0
		}
		return *p
	}
	slog.Default().InfoContext(ctx, fmt.Sprintf("turn: model=%s %s %s prompt=%d cached=%d output=%d thoughts=%d",
		c.opts.Model, shape, clk, n(u.Input), n(u.CachedInput), n(u.Output), n(u.Reasoning)))
}

// roundMs rounds d to whole milliseconds as Python's round() does (half to
// even).
func roundMs(d time.Duration) time.Duration {
	q, r := d/time.Millisecond, d%time.Millisecond
	if r < 0 {
		q, r = q-1, r+time.Millisecond
	}
	if r > time.Millisecond/2 || r == time.Millisecond/2 && q%2 != 0 {
		q++
	}
	return q * time.Millisecond
}
