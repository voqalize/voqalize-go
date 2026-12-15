package stage

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// The director's state and the steps its methods share. A method whose name
// ends in L runs with s.mu held; it lets go of it only around a callback
// (s.unlocked).

// watchPoll is how often Watch looks, at most, with nothing due sooner.
const watchPoll = 250 * time.Millisecond

// landed are the outcomes that count as the move landing.
func landedOutcome(o Outcome) bool { return o == OutcomeApplied || o == OutcomePartial }

type flight struct {
	callRef string
	move    Move
	// args are a tool move's arguments; nil for a cue.
	args     ToolArgs
	deadline time.Time
	// cueArgs are a cue's arguments, as resolved.
	cueArgs []string
	sentAt  time.Time
	phase   Phase
	// held: Holding already handed it out.
	held bool
	// shown: the page already showed what it did.
	shown bool
}

type finished struct {
	move Move
	at   time.Time
	// expired: reported unknown by Expire or Abandon, rather than answered.
	expired bool
	// corrected: a late result for it was already handed back.
	corrected bool
	// shown: the page showed what it did before its result came.
	shown bool
	// flight is the move as it ran: a site event just behind its applied
	// result may still be its landing (LandedAfterResult).
	flight  *flight
	applied bool
}

type queuedMove struct {
	move Move
	args ToolArgs
	when string
}

type landingLine struct {
	at   time.Time
	line string
}

func (s *Stage) now() time.Time {
	if s.opts.Clock != nil {
		return s.opts.Clock()
	}
	return time.Now()
}

func (s *Stage) logf(level slog.Level, format string, args ...any) {
	logger := s.opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Log(context.Background(), level, fmt.Sprintf(format, args...))
}

// unlocked runs a callback with the Stage unlocked, so it may call the Stage.
func (s *Stage) unlocked(f func()) {
	s.mu.Unlock()
	defer s.mu.Lock()
	f()
}

// dispatchL sends an action, unlocked.
func (s *Stage) dispatchL(a voqalize.Action) error {
	if s.dispatch == nil {
		return nil
	}
	var err error
	s.unlocked(func() { err = s.dispatch(a) })
	return err
}

func (s *Stage) beginTurnL() {
	s.turnSaid = nil
	s.turnSent = map[string]bool{}
	s.turnCued = nil
}

func (s *Stage) reactionL() string {
	if s.reaction == "" {
		return ""
	}
	if s.reacted && s.now().Sub(s.reactedAt) < ReactGap {
		return ""
	}
	return s.reaction
}

// cuedInL reports whether a cue the model wrote this turn stands in
// sentence: the words after it are said there.
func (s *Stage) cuedInL(sentence string) bool {
	words := Tokens(sentence)
	for _, at := range s.turnCued {
		for i := range words {
			if i+len(at) <= len(words) && slices.Equal(words[i:i+len(at)], at) {
				return true
			}
		}
	}
	return false
}

// claimOf is what in sentence claims move, and whether it is one of its
// written claims: the first of its claims said, or else the words of a
// promise about one of its objects.
func claimOf(move Move, sentence string) (phrase string, written, ok bool) {
	for _, claim := range move.Claims {
		if ClaimIn(claim, sentence) {
			return claim, true, true
		}
	}
	if len(move.Objects) == 0 {
		return "", false, false
	}
	shaped, ok := PromiseIn(move.Objects, sentence)
	return shaped, false, ok
}

// flightsL is the moves in flight in the order they were sent.
func (s *Stage) flightsL() []*flight {
	out := make([]*flight, 0, len(s.flightOrder))
	for _, ref := range s.flightOrder {
		out = append(out, s.flights[ref])
	}
	return out
}

// bySentL is the moves in flight, oldest first (a stable sort, as Python's).
func (s *Stage) bySentL() []*flight {
	fs := s.flightsL()
	slices.SortStableFunc(fs, func(a, b *flight) int { return a.sentAt.Compare(b.sentAt) })
	return fs
}

// ─── cues ────────────────────────────────────────────────────────────────

// written is a cue as the model wrote it, for the logs.
func written(raw RawCue) string {
	if len(raw.Args) > 0 {
		return "{" + raw.Verb + ": " + strings.Join(raw.Args, " | ") + "}"
	}
	return "{" + raw.Verb + "}"
}

func backstopMark(raw RawCue) string {
	if raw.Auto {
		return " (backstop)"
	}
	return ""
}

func (s *Stage) dropL(raw RawCue, why Dropped) {
	s.logf(slog.LevelInfo, "stage: dropped %s (%s)%s in %s", written(raw), why, backstopMark(raw), pyRepr(raw.Sentence))
	if s.opts.OnDrop != nil {
		s.unlocked(func() { s.opts.OnDrop(raw, why) })
	}
}

// unknownVerb is the parser's OnUnknown.
func (s *Stage) unknownVerb(raw RawCue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropL(raw, DroppedUnknownVerb)
}

// admitL is the move a cue names and its arguments resolved, or false when
// it is dropped (OnDrop told).
func (s *Stage) admitL(raw RawCue) (Move, []string, bool) {
	move, ok := s.moves.ByVerb(raw.Verb)
	if !ok {
		s.dropL(raw, DroppedUnknownVerb)
		return Move{}, nil, false
	}
	if len(raw.Args) > len(move.Args) {
		s.dropL(raw, DroppedTooManyArgs)
		return Move{}, nil, false
	}
	var args []string
	switch {
	case raw.Resolved != nil:
		args = slices.Clone(raw.Resolved)
	case s.opts.Resolve != nil:
		var keep bool
		in := slices.Clone(raw.Args)
		if in == nil {
			in = []string{}
		}
		s.unlocked(func() { args, keep = s.opts.Resolve(move, in) })
		if !keep {
			s.dropL(raw, DroppedUnresolved)
			return Move{}, nil, false
		}
	default:
		args = slices.Clone(raw.Args)
	}
	if args == nil {
		args = []string{}
	}
	return move, args, true
}

// check is the parser's Check: one of the model's cues, resolved once its
// sentence is done, so that one the page will never get leaves the sentence
// to the backstop. Resolved once: not again when sent. The cue's Args stay
// as written; the resolved ones ride in Resolved.
func (s *Stage) check(raw RawCue) (RawCue, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, args, ok := s.admitL(raw)
	if !ok {
		return RawCue{}, false
	}
	raw.Resolved = args
	return raw, true
}

func (s *Stage) cueL(raw RawCue) (string, error) {
	move, args, ok := s.admitL(raw)
	if !ok {
		return "", nil
	}
	s.turnSent[move.ID] = true
	if !raw.Auto {
		if at := Tokens(raw.At); len(at) > 0 {
			s.turnCued = append(s.turnCued, slices.Clone(at[:min(3, len(at))]))
		}
	}
	ref := s.mintL(move)
	now := s.now()
	s.addFlightL(&flight{callRef: ref, move: move, deadline: now.Add(CueWait + s.timeouts[move.Class]),
		cueArgs: slices.Clone(args), sentAt: now})
	s.logf(slog.LevelInfo, "stage: %s cue %s as %s %s at %s before %d%s in %s",
		ref, written(raw), move.ID, pyStrList(args), pyRepr(raw.At), raw.Before, backstopMark(raw), pyRepr(raw.Sentence))
	err := s.dispatchL(StageCue{CallRef: ref, Move: move.ID, Verb: raw.Verb, Args: args, At: raw.At, Before: raw.Before, Unit: raw.Unit})
	return ref, err
}

// ─── tool moves ──────────────────────────────────────────────────────────

func (s *Stage) addFlightL(f *flight) {
	s.flights[f.callRef] = f
	s.flightOrder = append(s.flightOrder, f.callRef)
}

// sendL mints, registers and sends one tool move. A bad When or argument
// fails after it is registered, as Python's StageMove fails.
func (s *Stage) sendL(move Move, args ToolArgs, when string) (string, error) {
	ref := s.mintL(move)
	now := s.now()
	s.addFlightL(&flight{callRef: ref, move: move, args: args, deadline: now.Add(s.timeouts[move.Class]), sentAt: now})
	if Policies[move.Class].Serial {
		s.running = ref
	}
	s.logf(slog.LevelInfo, "stage: %s move %s %s (%s)", ref, move.ID, pyArgsRepr(args), when)
	if when != "now" && when != "quiet" {
		return "", fmt.Errorf("stage: when: input should be 'now' or 'quiet', not %s", pyRepr(when))
	}
	if err := checkArgs(args); err != nil {
		return "", err
	}
	if err := s.dispatchL(StageMove{CallRef: ref, Move: move.ID, Args: slices.Clone(args), When: when}); err != nil {
		return "", err
	}
	return ref, nil
}

// liveRunningL is the serial move in flight, unless its time is up. Past
// its time it blocks nothing, but stays the running move until Expire
// reports it, which also settles the queued one.
func (s *Stage) liveRunningL() *flight {
	if s.running == "" {
		return nil
	}
	f, ok := s.flights[s.running]
	if !ok || !f.deadline.After(s.now()) {
		return nil
	}
	return f
}

func (s *Stage) mintL(move Move) string {
	s.n++
	ref := "c" + strconv.Itoa(s.n)
	s.refs[ref] = move
	return ref
}

// ─── answers ─────────────────────────────────────────────────────────────

func (s *Stage) foldL(ev StageEvent) any {
	if s.opts.Mirror == nil {
		s.logf(slog.LevelWarn, "stage: %s came with no mirror to fold it into", ev.Name)
		return nil
	}
	folded, ok := s.opts.Mirror.Fold(ev)
	if !ok {
		return nil
	}
	if folded.Ask != "" {
		s.reaction = folded.Ask
		s.logf(slog.LevelInfo, "stage: %s by the visitor; the agent may speak: %s", ev.Name, pyRepr(folded.Ask))
	}
	return folded
}

func (s *Stage) helloL(ev StageHello) {
	s.hello = &ev
	if ev.Contract != StageContract {
		s.logf(slog.LevelWarn, "stage: the page runs contract %d (%s), this brain %d", ev.Contract, ev.Runtime, StageContract)
	} else {
		s.logf(slog.LevelInfo, "stage: hello from %s at %s", ev.Runtime, ev.URL)
	}
}

func (s *Stage) progressL(ev StageProgress) any {
	f, ok := s.flights[ev.CallRef]
	if !ok {
		s.logf(slog.LevelDebug, "stage: progress for %s (%s) not running", ev.CallRef, ev.Phase)
		return nil
	}
	f.phase = ev.Phase
	if d := s.now().Add(s.timeouts[f.move.Class]); d.After(f.deadline) {
		f.deadline = d
	}
	ev.Move = f.move.ID
	s.logf(slog.LevelInfo, "stage: %s %s %s at %d ms on the page", f.callRef, f.move.ID, ev.Phase, ev.Elapsed.Milliseconds())
	if s.opts.OnProgress != nil {
		s.unlocked(func() { s.opts.OnProgress(ev) })
	}
	return ev
}

func (s *Stage) resultL(ev StageResult) any {
	f, ok := s.flights[ev.CallRef]
	if !ok {
		return s.lateL(ev)
	}
	if ev.Move != f.move.ID {
		s.logf(slog.LevelInfo, "stage: %s answered as %s, minted for %s", f.callRef, ev.Move, f.move.ID)
		ev.Move = f.move.ID
	}
	if ev.Moved {
		if d := s.now().Add(s.timeouts[f.move.Class]); d.After(f.deadline) {
			f.deadline = d
		}
		s.logf(slog.LevelInfo, "stage: %s %s moved on to another page", f.callRef, f.move.ID)
		return ev
	}
	took := s.now().Sub(f.sentAt)
	s.logResult(f.callRef, f.move, ev, &took)
	if ev.Outcome == OutcomeApplied && !f.shown {
		result := ev
		s.showL(f, &result, nil)
		if s.flights[f.callRef] != f {
			// Settled while OnLanded ran (it expired, or was answered).
			return s.lateL(ev)
		}
	}
	note := s.landL(f, landedOutcome(ev.Outcome), false, ev.Outcome == OutcomeApplied)
	if note != "" {
		detail := note
		if ev.Detail != nil && *ev.Detail != "" {
			detail = *ev.Detail + " (" + note + ")"
		}
		ev.Detail = &detail
	}
	return ev
}

// lateL is a result for a move no longer in flight: once, marked Late, when
// Expire reported it unknown; otherwise nil.
func (s *Stage) lateL(ev StageResult) any {
	s.pruneL()
	done, ok := s.finished[ev.CallRef]
	if !ok {
		s.logf(slog.LevelInfo, "stage: result for %s (%s) unknown; ignored", ev.CallRef, ev.Move)
		return nil
	}
	if !done.expired || done.corrected {
		s.logf(slog.LevelInfo, "stage: result for %s (%s) after it was answered; ignored", ev.CallRef, ev.Move)
		return nil
	}
	ev.Move = done.move.ID
	ev.Late = true
	if ev.Moved {
		s.logf(slog.LevelInfo, "stage: %s %s moved on, after it expired", ev.CallRef, done.move.ID)
		return ev
	}
	done.corrected = true
	s.logResult(ev.CallRef, done.move, ev, nil)
	return ev
}

func msOpt(d *time.Duration) (int64, bool) {
	if d == nil {
		return 0, false
	}
	return d.Milliseconds(), true
}

func (s *Stage) logResult(ref string, move Move, r StageResult, took *time.Duration) {
	var times []string
	for _, t := range []struct {
		name string
		d    *time.Duration
	}{{"received", r.ResultAfter}, {"queued", r.QueuedAfter}, {"fired", r.FiredAfter}, {"ringed", r.RingedAfter}, {"lag", r.Lag}} {
		if ms, ok := msOpt(t.d); ok {
			times = append(times, t.name+" "+strconv.FormatInt(ms, 10))
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "stage: %s %s -> %s", ref, move.ID, r.Outcome)
	if r.Late {
		b.WriteString(" (late)")
	}
	if r.Detail != nil && *r.Detail != "" {
		b.WriteString(": " + *r.Detail)
	}
	if len(r.Refused) > 0 {
		args := make([]string, len(r.Refused))
		for i, x := range r.Refused {
			args[i] = x.Arg
		}
		b.WriteString(" refused " + pyStrList(args))
	}
	fmt.Fprintf(&b, " [%d ms acting", r.Took.Milliseconds())
	if r.Fired != nil && *r.Fired != "" {
		b.WriteString("; " + string(*r.Fired))
	}
	if len(times) > 0 {
		b.WriteString("; " + strings.Join(times, ", ") + " ms")
	}
	if took != nil {
		b.WriteString("; sent to answered " + strconv.FormatFloat(float64(*took)/float64(time.Millisecond), 'f', 0, 64) + " ms")
	}
	b.WriteString("]")
	s.logf(slog.LevelInfo, "%s", b.String())
}

// expireL retires f unanswered, as an unknown result whose answer, if it
// comes, is late.
func (s *Stage) expireL(f *flight, detail, why string) StageResult {
	phase := string(f.phase)
	if phase == "" {
		phase = "none"
	}
	s.logf(slog.LevelWarn, "stage: %s %s %s (last phase %s); unknown", f.callRef, f.move.ID, why, phase)
	if note := s.landL(f, false, true, false); note != "" {
		detail = detail + " (" + note + ")"
	}
	return StageResult{CallRef: f.callRef, Move: f.move.ID, Outcome: OutcomeUnknown, Detail: &detail}
}

// landL retires f; if it was the running move, sends or drops the queued
// one. It returns a note when the queued move was dropped.
func (s *Stage) landL(f *flight, landed, expired, applied bool) string {
	delete(s.flights, f.callRef)
	if i := slices.Index(s.flightOrder, f.callRef); i >= 0 {
		s.flightOrder = slices.Delete(s.flightOrder, i, i+1)
	}
	if !expired {
		// Answered during this turn: a claim of it this turn is true.
		s.turnSent[f.move.ID] = true
	}
	s.pruneL()
	if _, ok := s.finished[f.callRef]; !ok {
		s.finishedOrder = append(s.finishedOrder, f.callRef)
	}
	s.finished[f.callRef] = &finished{move: f.move, at: s.now(), expired: expired, shown: f.shown, flight: f, applied: applied}
	if s.running != f.callRef {
		return ""
	}
	s.running = ""
	q := s.queued
	s.queued = nil
	if q == nil {
		return ""
	}
	if landed {
		s.logf(slog.LevelInfo, "stage: %s landed; sending the queued %s", f.move.ID, q.move.ID)
		if _, err := s.sendL(q.move, q.args, q.when); err != nil {
			s.logf(slog.LevelError, "stage: the queued %s was not sent: %v", q.move.ID, err)
		}
		return ""
	}
	s.logf(slog.LevelInfo, "stage: %s did not land; the queued %s is dropped", f.move.ID, q.move.ID)
	return "so " + q.move.ID + ", asked for while it ran, was not sent"
}

func (s *Stage) pruneL() {
	cut := s.now().Add(-FinishedKeep)
	s.finishedOrder = slices.DeleteFunc(s.finishedOrder, func(ref string) bool {
		if s.finished[ref].at.Before(cut) {
			delete(s.finished, ref)
			return true
		}
		return false
	})
}

// ─── landings ────────────────────────────────────────────────────────────

func (s *Stage) landingL(f *flight, now time.Time, result *StageResult, event any) Landing {
	return Landing{
		Move:    f.move,
		CallRef: f.callRef,
		Elapsed: now.Sub(f.sentAt),
		Result:  result,
		Event:   event,
		Args:    slices.Clone(f.args),
		CueArgs: slices.Clone(f.cueArgs),
	}
}

// typeName is Python's type(event).__name__ for a site event: a Go value of
// a JSON-like kind is named as the Python value it stands for (dict, list,
// str, int, float, bool, NoneType); any other named type by its own name, as
// Python names a class.
func typeName(v any) string {
	switch x := v.(type) {
	case nil:
		return "NoneType"
	case pyjson.Object:
		return "dict"
	case pyjson.Number:
		if x.IsInt() {
			return "int"
		}
		return "float"
	}
	t := reflect.TypeOf(v)
	for t.Kind() == reflect.Pointer {
		if t.Elem().Kind() == reflect.Struct && t.Elem().Name() != "" {
			return t.Elem().Name()
		}
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Map:
		return "dict"
	case reflect.Slice, reflect.Array:
		return "list"
	case reflect.String:
		return "str"
	case reflect.Bool:
		return "bool"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return "int"
	case reflect.Float32, reflect.Float64:
		return "float"
	}
	if t.Name() != "" {
		return t.Name()
	}
	return t.String()
}

// showL: f's effect is on the page: shown, and its line asked for. A result
// shows it only when the brain has a line for it (an event that came first
// already did): with none, it is simply answered.
func (s *Stage) showL(f *flight, result *StageResult, event any) string {
	now := s.now()
	if result == nil {
		f.shown = true
		s.logf(slog.LevelInfo, "stage: %s %s shown on the page at %s ms (%s)", f.callRef, f.move.ID,
			strconv.FormatFloat(float64(now.Sub(f.sentAt))/float64(time.Millisecond), 'f', 0, 64), typeName(event))
	}
	if s.opts.OnLanded == nil {
		return ""
	}
	landing := s.landingL(f, now, result, event)
	var line string
	s.unlocked(func() { line = s.opts.OnLanded(landing) })
	if line != "" {
		f.shown = true
		s.logf(slog.LevelInfo, "stage: %s %s landing line %s", f.callRef, f.move.ID, pyRepr(line))
		s.lines = append(s.lines, landingLine{at: now, line: line})
	}
	return line
}

// realSleep waits d on a real timer, or until ctx is done.
func realSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
