package stage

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

	"github.com/voqalize/voqalize-go"
)

// The brain's half of Stage: one director per session (Python's
// stage.director).
//
// [Stage] sends every move the brain makes to the page and folds every
// answer back. Cues come out of the reply as the voice streams it
// ([Stage.Cued]); tool moves are sent by [Stage.Send], one at a time when
// their class says so; each answer arrives at [Stage.Handle]; and a move the
// page never answered comes back from [Stage.Expire] as unknown (run it on a
// timer with [Stage.Watch], or read [Stage.NextDeadline]). A page that
// answers after that is not ignored: its result comes back marked Late, so
// the brain can correct what it said. A move that is slow says so with
// [StageProgress], each of which gives it its time again. Every move has a
// call_ref this director mints, and gets exactly one final [StageResult] —
// under that call_ref and its own move id, also when the page carried it on
// to the next page and finished it there. A cue the director could not send
// is not silent either: OnDrop hears of it, with why.
//
// A promise is checked too. A move may name the phrases that claim it
// ([Move.Claims]: "opening the calendar") and the things it acts on
// ([Move.Objects]: "calendar", "nights"), so that "I'll open the calendar"
// or "I'm selecting three nights" claims it with no phrase written for it.
// The director knows what each turn said, as the parser released it to the
// voice, and which moves it sent; at [Stage.EndTurn] — after the model's
// tool calls, which come at the end of its response — a claim for a move the
// turn neither sent nor has running is reported, once, to OnUnkept and in
// the return value, so the brain can ask the model to keep it or to say it
// has not.
//
// A move that has landed is said at once. The moment the page shows what a
// move did — its result, or a site event the brain maps to the running move
// with [Stage.Landed] — OnLanded may return a short written line. The
// director keeps it for [Stage.TakeLines], and the brain says it as soon as
// the floor is free, with no model request before it; the model may then
// add one sentence ([LandedAsk]). A move whose effect was reported gets no
// holding line, and its later result only matters if it failed or was
// partial.
//
// The director decides nothing the brain should: what the model hears about
// a result is the brain's to write, from what [Stage.Handle] returns.

// CueWait is how long the page waits for a cue's words before it drops the
// cue. A cue's answer is due this long, plus the result timeout, after it is
// sent.
const CueWait = 45 * time.Second

// FinishedKeep is how long a finished or expired call_ref is remembered: a
// result that arrives within this after its move was reported unknown comes
// back Late, and a duplicate is told from a stranger.
const FinishedKeep = 60 * time.Second

// HoldingLine is how long a confirmed or reversible move runs before it is
// worth one written line from the brain ([Stage.Holding]), so the silence is
// not taken for a failure.
const HoldingLine = 6 * time.Second

// LandingFloor is the quiet a brain should wait before it says a landing
// line: the idle window to set once [Stage.TakeLines] has one.
const LandingFloor = 300 * time.Millisecond

// LandingLineKeep is how long a landing line waits to be said: past this,
// the screen has moved on, and [Stage.TakeLines] lets it go.
const LandingLineKeep = 8 * time.Second

// LandedAfterResult is how soon after a move's applied result a site event
// may still be its landing: a page may send the result a moment before the
// event that shows it.
const LandedAfterResult = 3 * time.Second

// ResultTimeouts is how long the page has to answer a move, by its class,
// unless the brain says otherwise: a look is quick, a page load is slow (a
// site's load can take over 15 s), and a confirmed move may go through a
// cart or a form. A cue's answer is due [CueWait] later still. Read it;
// never change it.
var ResultTimeouts = map[MoveClass]time.Duration{
	MoveClassLook:       10 * time.Second,
	MoveClassNavigate:   25 * time.Second,
	MoveClassReversible: 20 * time.Second,
	MoveClassConfirmed:  30 * time.Second,
}

// ArgValue is one value of a tool move's arguments: nil (Python's None),
// string, bool, an integer (any Go integer type), a float (float32 or
// float64) or []string. [Stage.Send] refuses any other.
type ArgValue = any

// Resolve rewrites a cue's arguments to what the page offers: the arguments
// to send and true, or false to drop the cue.
type Resolve func(move Move, args []string) ([]string, bool)

// Dropped is why a cue was not sent.
type Dropped string

const (
	// DroppedUnresolved: Resolve dropped it.
	DroppedUnresolved Dropped = "unresolved"
	// DroppedUnknownVerb: the verb is no move of this brain.
	DroppedUnknownVerb Dropped = "unknown_verb"
	// DroppedTooManyArgs: it gives more arguments than its move takes.
	DroppedTooManyArgs Dropped = "too_many_args"
)

// OnDrop is told of every cue the reply wrote that was not sent, with why.
type OnDrop func(raw RawCue, why Dropped)

// OnProgress is told of every [StageProgress] for a move still running.
type OnProgress func(p StageProgress)

// OnUnkept is told that a turn said phrase, a claim of move, in sentence,
// and never sent the move.
type OnUnkept func(move Move, phrase, sentence string)

// OnLanded returns a short written line to say as soon as the floor is free
// for a move whose effect landed, or "" for none.
type OnLanded func(l Landing) string

// ErrUnknownMove is what Send returns (wrapped, with the id) for a move id
// the brain does not know (Python's KeyError).
var ErrUnknownMove = errors.New("stage: no such move")

// Refused is the error Send returns when asked for exactly the move that is
// already running, or already queued (same id, equal arguments): it is not
// sent twice.
type Refused struct {
	// Move is the move's id.
	Move string
	// CallRef is the running move's call_ref, or "" for a queued one, which
	// has none yet (Python's None).
	CallRef string
	// Why is "running" or "queued".
	Why string
}

// Error is Python's message: "<move> is already <why>", then " (<call_ref>)"
// when there is one.
func (e *Refused) Error() string {
	msg := e.Move + " is already " + e.Why
	if e.CallRef != "" {
		msg += " (" + e.CallRef + ")"
	}
	return msg
}

// Running is one move still waiting for its result, for the brain to
// describe.
type Running struct {
	Move    Move
	CallRef string
	// Phase is the last phase the page reported, or "" before any (Python's
	// None).
	Phase Phase
	// Elapsed is how long since it was sent.
	Elapsed time.Duration
	// Shown is whether the page already showed what it did ([Stage.Landed],
	// or a landed result): it is not slow, only not answered yet.
	Shown bool
}

// Landing is a move whose visible effect the page reported, handed to
// OnLanded for a written line. Result is the page's result when that is what
// reported it; Event the site event the brain mapped to the move with
// [Stage.Landed]. At most one of them is set.
type Landing struct {
	Move    Move
	CallRef string
	// Elapsed is how long since the move was sent.
	Elapsed time.Duration
	// Result is the page's result, or nil.
	Result *StageResult
	// Event is the site event, or nil.
	Event any
	// Args are a tool move's arguments, as sent (a copy); nil for a cue.
	Args ToolArgs
	// CueArgs are a cue's arguments, as resolved and sent to the page.
	CueArgs []string
}

// LandedAsk returns what to ask the model after a landing line was said: at
// most one more sentence, never the line again. Provider-neutral text for
// the brain's own note.
func LandedAsk(line string) string {
	return `You have just said: "` + line + `". Never say that again. Add at most one short sentence ` +
		"about what is now on their screen, in the language you speak, or say nothing."
}

// Unkept is a promise a turn made and did not keep: it said Phrase in
// Sentence and never sent Move. Phrase is one of Move's claims, as written,
// or the folded words from the verb to the object of a promise about one of
// its objects ("opening the rooms").
type Unkept struct {
	Move     Move
	Phrase   string
	Sentence string
}

// StageOptions are a Stage's optional parts (Python's keyword arguments).
// The zero value has none.
type StageOptions struct {
	// Resolve may rewrite a cue's arguments to what the page offers, or drop
	// it; nil sends them as written.
	Resolve Resolve
	// Backstop adds cues to sentences the model left without one (see
	// [CueParser]); nil for none.
	Backstop AutoCues
	// ResultTimeout, when not 0, is how long the page has to answer a move of
	// any class (Python's one number); ResultTimeouts then overrides it per
	// class. 0 means the default, where Python's result_timeout_s=0 means no
	// time at all: for that, give every class 0 in ResultTimeouts (an entry
	// there is used as it is, 0 included).
	ResultTimeout time.Duration
	// ResultTimeouts is how long the page has to answer a move, by class
	// (Python's mapping); a class it leaves out keeps ResultTimeout, else
	// [ResultTimeouts]. A cue's answer is due [CueWait] later still. A move
	// not answered in time is reported by Expire as unknown.
	ResultTimeouts map[MoveClass]time.Duration
	// OnDrop is told of every cue the reply wrote that was not sent, with
	// why — so a brain can say so rather than let the voice claim a move
	// that never went.
	OnDrop OnDrop
	// OnProgress is told of every StageProgress for a running move.
	OnProgress OnProgress
	// OnUnkept is told of every claim a turn made and did not keep
	// ([Stage.EndTurn]).
	OnUnkept OnUnkept
	// OnLanded is asked for a written line the moment a move's visible
	// effect is reported ([Stage.Landed], or a landed result); the lines
	// wait in [Stage.TakeLines].
	OnLanded OnLanded
	// Mirror is the page's state as named acts fold it, when the brain keeps
	// one: a StageEvent is folded into it. nil for none.
	Mirror *Mirror
	// Clock is the director's clock; nil is time.Now. Every deadline,
	// elapsed time and gap is read from it.
	Clock func() time.Time
	// Logger receives the director's log lines (Python's loguru lines, same
	// text and levels): pass one carrying the session; nil is
	// slog.Default().
	Logger *slog.Logger
}

// Stage is the composable director. A brain owns one per session.
//
// A Stage is safe for concurrent use: a turn's goroutine, OnRTVI's and a
// Watch may call it at once. Its callbacks (Dispatch, Resolve, Backstop,
// OnDrop, OnProgress, OnUnkept, OnLanded, Fits) run synchronously on the
// calling goroutine, in Python's order, with the Stage unlocked: a callback
// may call the Stage back, as Python's may (OnLanded may read Running, OnDrop
// may Send), and sees it as Python's would at that point. While a callback
// runs, another goroutine's call may change the Stage too; a move that
// another call settled meanwhile is not settled twice (a result whose move
// expired while OnLanded ran comes back Late, as it would after Expire).
type Stage struct {
	mu       sync.Mutex
	dispatch func(voqalize.Action) error
	moves    *MoveSet
	opts     StageOptions

	timeouts map[MoveClass]time.Duration
	// reaction is an act of the visitor's the agent may speak up about
	// ("" for none); reactedAt when it last did (reacted false: never,
	// Python's -inf).
	reaction  string
	reactedAt time.Time
	reacted   bool
	// lines are landing lines not said yet.
	lines []landingLine
	n     int
	// flights are the moves in flight, by call_ref, flightOrder their
	// call_refs in the order they were sent (Python's dict order).
	flights     map[string]*flight
	flightOrder []string
	refs        map[string]Move
	// finished are the moves answered or expired lately, finishedOrder
	// their call_refs in the order they finished.
	finished      map[string]*finished
	finishedOrder []string
	running       string
	queued        *queuedMove
	hello         *StageHello
	// This turn: what it said, the moves it sent or saw answered, and the
	// first words after each cue the model wrote.
	turnSaid []string
	turnSent map[string]bool
	turnCued [][]string
}

// NewStage returns a director that sends actions with dispatch (a session's
// Dispatch: stage.NewStage(s.Dispatch, moves, opts)) and knows moves. A nil
// moves is an empty set. The Stage reads moves; do not add to it while the
// Stage runs.
func NewStage(dispatch func(voqalize.Action) error, moves *MoveSet, opts StageOptions) *Stage {
	if moves == nil {
		moves = &MoveSet{}
	}
	s := &Stage{
		dispatch: dispatch,
		moves:    moves,
		opts:     opts,
		timeouts: map[MoveClass]time.Duration{},
		flights:  map[string]*flight{},
		refs:     map[string]Move{},
		finished: map[string]*finished{},
		turnSent: map[string]bool{},
	}
	for cls, d := range ResultTimeouts {
		if opts.ResultTimeout != 0 {
			d = opts.ResultTimeout
		}
		s.timeouts[cls] = d
	}
	for cls, d := range opts.ResultTimeouts {
		s.timeouts[cls] = d
	}
	return s
}

// Moves returns the moves the director knows.
func (s *Stage) Moves() *MoveSet {
	return s.moves
}

// Mirror returns the director's mirror, or nil when it keeps none.
func (s *Stage) Mirror() *Mirror {
	return s.opts.Mirror
}

// Hello returns the last page that said hello, and true; false before any.
func (s *Stage) Hello() (StageHello, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hello == nil {
		return StageHello{}, false
	}
	return *s.hello, true
}

// ─── Speaking up about what the visitor did ──────────────────────────────

// Reaction returns what the agent may speak up about now, of its own accord:
// the ask of the latest act of the visitor's that the spec lets it speak
// about (react speak), unless it spoke up less than [ReactGap] ago; "" for
// none. A brain that has one waits [ReactQuiet] of quiet (its idle window),
// then takes it ([Stage.TakeReaction]) and lets the model say a sentence or
// two.
func (s *Stage) Reaction() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reactionL()
}

// TakeReaction is Reaction, taken: it is not offered again, and the next
// waits out the gap.
func (s *Stage) TakeReaction() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ask := s.reactionL()
	if ask != "" {
		s.reaction = ""
		s.reactedAt, s.reacted = s.now(), true
	}
	return ask
}

// VisitorSpoke tells the director the visitor said something: what they did
// before it is in the context as its line, and their words come first;
// nothing is spoken up about it.
func (s *Stage) VisitorSpoke() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reaction = ""
}

// ─── turns ───────────────────────────────────────────────────────────────

// BeginTurn starts a turn: it forgets what the last one said and sent.
// Optional — EndTurn starts the next turn too — for a brain whose turn was
// cut off before it could end it.
func (s *Stage) BeginTurn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beginTurnL()
}

// EndTurn ends the turn, after its tool calls have run: every move the turn
// claimed in its speech and did not keep — not sent or cued this turn, not
// running or queued, not answered since the turn began — once per move, in
// the order it was said. Each is logged and told to OnUnkept. Then the next
// turn begins.
//
// A sentence claims a move by saying one of its Claims, or by promising to
// act on one of its Objects ("I'm opening the rooms"); a question is an
// offer, not a claim. A sentence is one promise: when it claims several
// moves, any of them made keeps it, and an unkept one is told as the first
// of them in the brain's order. A promise heard only by its shape is kept,
// too, by a cue the model wrote in its sentence: "{show: Rooms} I'll show
// you the rooms" promised the ring it made.
func (s *Stage) EndTurn() []Unkept {
	s.mu.Lock()
	defer s.mu.Unlock()
	said := strings.Join(s.turnSaid, "")
	kept := maps.Clone(s.turnSent)
	for _, f := range s.flights {
		kept[f.move.ID] = true
	}
	if s.queued != nil {
		kept[s.queued.move.ID] = true
	}
	var out []Unkept
	told := map[string]bool{}
	for _, sentence := range Sentences(said) {
		if strings.HasSuffix(sentence, "?") || strings.HasSuffix(sentence, "\uff1f") {
			continue
		}
		cued := s.cuedInL(sentence)
		type hit struct {
			move   Move
			phrase string
		}
		var hits []hit
		for m := range s.moves.All() {
			phrase, written, ok := claimOf(m, sentence)
			if ok && (written || !cued) {
				hits = append(hits, hit{m, phrase})
			}
		}
		if len(hits) == 0 || slices.ContainsFunc(hits, func(h hit) bool { return kept[h.move.ID] }) {
			continue
		}
		move, phrase := hits[0].move, hits[0].phrase
		if told[move.ID] {
			continue
		}
		told[move.ID] = true
		s.logf(slog.LevelInfo, "stage: unkept %s: the turn said %s and never sent it, in %s",
			move.ID, pyRepr(phrase), pyRepr(sentence))
		if s.opts.OnUnkept != nil {
			s.unlocked(func() { s.opts.OnUnkept(move, phrase, sentence) })
		}
		out = append(out, Unkept{Move: move, Phrase: phrase, Sentence: sentence})
	}
	s.beginTurnL()
	return out
}

// ─── cues ────────────────────────────────────────────────────────────────

// Cued wraps a speaking hook's Speaker (Python's cued(turn) over the turn's
// speech): text given to the returned Speaker has every cue taken out and
// sent to the page as a [StageCue] with a fresh call_ref, and the rest is
// passed on to out. Each unit of speech (Start … End) gets a parser of its
// own; cues are released as their words stream, and the rest at End.
//
// Use the returned Speaker in place of out for the whole turn, on the hook's
// goroutine. Its Start and End are out's (End first passes on what the
// parser held back); Chunk passes on only the speakable text, so a chunk
// that is all cue sends nothing. A Dispatch error is returned by the call
// that sent the cue; an error from out is returned as it is.
func (s *Stage) Cued(out voqalize.Speaker) voqalize.Speaker {
	return &cuedSpeaker{s: s, out: out}
}

// Timeout returns how long the page has to answer a move of class cls.
func (s *Stage) Timeout(cls MoveClass) time.Duration {
	return s.timeouts[cls]
}

// Cue resolves one cue and sends it: its call_ref, or "" when it was dropped
// (OnDrop told). Cued calls this for every cue it parses. A cue the parser
// already resolved (raw.Resolved) is not resolved again. The page gets the
// resolved arguments; raw.Args — what a brain shows the model of its own cue
// — stays as the model wrote it. The error is Dispatch's; the move is then
// in flight all the same, as in Python.
func (s *Stage) Cue(raw RawCue) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cueL(raw)
}

// ─── tool moves ──────────────────────────────────────────────────────────

// SendOptions are Send's optional parts (Python's keyword arguments). The
// zero value sends now and queues.
type SendOptions struct {
	// When is "now" (also "") or "quiet": the page makes the move at once, or
	// once the voice has finished what it is saying.
	When string
	// NoQueue is Python's queue=False, for an app whose own action runner
	// already decides when a move goes (its own gates, queue and timeouts):
	// the move is sent now, and only accounted for here — given a call_ref,
	// counted for this turn's promises, timed, and matched to the page's
	// result. It is never queued and never refused, so Send always returns a
	// call_ref. A serial move sent this way becomes the running move, as any
	// serial move sent now does: a later Send without NoQueue waits behind
	// it, and a move already queued is sent when it lands (or dropped when it
	// does not) rather than behind the move it overtook. The move it overtook
	// is still timed and answered, but no longer holds the queue. Tell the
	// director when your runner stops waiting ([Stage.Abandon]).
	NoQueue bool
}

// Send sends a move because a tool asked for it.
//
// It returns the move's call_ref; or "" when its class is serial and another
// serial move is still running, in which case it is queued and sent once
// that one lands. A newer queued move replaces an older one. It returns a
// *[Refused] for exactly the move already running or queued, an error
// wrapping [ErrUnknownMove] for a move id the brain does not know, and
// Dispatch's error.
//
// args are the tool's arguments in the tool's order, which is the order the
// page gets them in; a name given twice counts once (its first place, its
// last value). A When other than "now" or "quiet", or an argument that is not
// an [ArgValue], fails as Python's StageMove fails: when the move is built to
// be sent, after it was given its call_ref and put in flight (so call_refs
// count as Python's do, and the move expires unknown in its time). A queued
// move is built when it is sent, from Handle or Expire: its error is then
// logged.
func (s *Stage) Send(move string, args ToolArgs, opts SendOptions) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.moves.Get(move)
	if !ok {
		return "", fmt.Errorf("%w %s", ErrUnknownMove, pyRepr(move))
	}
	// Asked for, this turn: sent, queued, or already on its way.
	s.turnSent[m.ID] = true
	payload := args.dict()
	when := opts.When
	if when == "" {
		when = "now"
	}
	if opts.NoQueue || !Policies[m.Class].Serial {
		return s.sendL(m, payload, when)
	}
	running := s.liveRunningL()
	if running != nil && running.move.ID == m.ID && argsEqual(running.args, payload) {
		return "", &Refused{Move: m.ID, CallRef: running.callRef, Why: "running"}
	}
	q := s.queued
	if q != nil && q.move.ID == m.ID && argsEqual(q.args, payload) {
		return "", &Refused{Move: m.ID, Why: "queued"}
	}
	if running == nil {
		if q != nil {
			s.logf(slog.LevelInfo, "stage: %s replaces %s, queued behind a move that timed out", m.ID, q.move.ID)
		}
		s.queued = nil
		return s.sendL(m, payload, when)
	}
	if q != nil {
		s.logf(slog.LevelInfo, "stage: %s replaces %s in the queue", m.ID, q.move.ID)
	}
	s.logf(slog.LevelInfo, "stage: %s queued behind %s (%s)", m.ID, running.move.ID, running.callRef)
	s.queued = &queuedMove{move: m, args: payload, when: when}
	return "", nil
}

// Busy returns the id of the serial move in flight, within its time; ""
// for none.
func (s *Stage) Busy() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f := s.liveRunningL(); f != nil {
		return f.move.ID
	}
	return ""
}

// Queued returns the id of the move waiting for Busy to land; "" for none.
func (s *Stage) Queued() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.queued != nil {
		return s.queued.move.ID
	}
	return ""
}

// MoveOf returns the move a call_ref was minted for, and true. A result
// names it too ([StageResult.Move]), also for a move finished on another
// page.
func (s *Stage) MoveOf(callRef string) (Move, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.refs[callRef]
	return m, ok
}

// ─── answers ─────────────────────────────────────────────────────────────

// Handle folds an answer from the page: what [StagePageEvents] (or
// [StageEvents]) Parse returned, a StageResult, StageHello, StageProgress or
// StageEvent, as a value or a pointer. It returns, as a value:
//
//   - for a StageResult, the result for the brain's note, or nil. A final
//     result clears its move, sends the queued move if the running one
//     landed (applied or partial), and comes back so the brain can write its
//     note. When the running move did not land, the queued move is not sent,
//     and the returned result's Detail says so (its Outcome is as received).
//     A result with Moved set is interim — the next page finishes the move —
//     and comes back without clearing it, its time started again. The result
//     comes back under the move this call_ref was minted for, whichever page
//     answered it. A result for a move Expire already reported unknown comes
//     back once, with Late set: what the page did after all, for the brain
//     to correct itself ("King is applied after all"). A duplicate or a
//     stranger is nil.
//   - for a StageProgress for a running move, the progress (OnProgress is
//     told too), its move given its time again; nil for a move no longer
//     running.
//   - for a StageEvent, the [Folded] the Mirror made of it, with the line
//     for the model; nil without a mirror, or for an event the spec does
//     not declare.
//   - for a StageHello (kept for [Stage.Hello]), or anything else, nil.
func (s *Stage) Handle(ev voqalize.AppEvent) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch e := ev.(type) {
	case StageEvent:
		return s.foldL(e)
	case *StageEvent:
		if e != nil {
			return s.foldL(*e)
		}
	case StageHello:
		s.helloL(e)
	case *StageHello:
		if e != nil {
			s.helloL(*e)
		}
	case StageProgress:
		return s.progressL(e)
	case *StageProgress:
		if e != nil {
			return s.progressL(*e)
		}
	case StageResult:
		return s.resultL(e)
	case *StageResult:
		if e != nil {
			return s.resultL(*e)
		}
	}
	return nil
}

// Expire returns every move whose answer is overdue, as an unknown result,
// oldest first. Call it often — Watch does — or at the start of each turn: a
// move is reported no later than the gap between calls.
func (s *Stage) Expire() []StageResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var due []*flight
	for _, f := range s.flightsL() {
		if !f.deadline.After(now) {
			due = append(due, f)
		}
	}
	out := []StageResult{}
	for _, f := range due {
		if s.flights[f.callRef] != f {
			continue // settled while a callback ran
		}
		out = append(out, s.expireL(f, "the page did not answer in time", "never answered"))
	}
	return out
}

// Abandon tells the director the app's own action runner stopped waiting
// for callRef's move (its timeout, a cancel): the move is reported unknown
// now, exactly as Expire would report it when its time ran out — the queue
// and this turn's promises are settled the same way, and a result the page
// sends after all comes back from Handle once, with Late set. detail says
// why, for the brain's note ("" for "the app stopped waiting for it"). Only
// this move: every other one keeps its time. false when callRef is not in
// flight — unknown, answered, or already expired.
func (s *Stage) Abandon(callRef, detail string) (StageResult, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.flights[callRef]
	if !ok {
		s.logf(slog.LevelInfo, "stage: abandon %s: not in flight; nothing to do", callRef)
		return StageResult{}, false
	}
	if detail == "" {
		detail = "the app stopped waiting for it"
	}
	return s.expireL(f, detail, "abandoned"), true
}

// NextDeadline returns when, on the director's clock, the next move falls
// due for Expire, and true; false with nothing in flight.
func (s *Stage) NextDeadline() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var due time.Time
	found := false
	for _, f := range s.flightsL() {
		if !found || f.deadline.Before(due) {
			due, found = f.deadline, true
		}
	}
	return due, found
}

// WatchOptions are Watch's optional parts (Python's keyword arguments). The
// zero value polls every 250 ms on real time.
type WatchOptions struct {
	// Poll is the longest Watch waits between looks, with nothing due
	// sooner; 0 is 250 ms.
	Poll time.Duration
	// Sleep waits d or until ctx is done (returning ctx's error); nil waits
	// on a real timer. Tests pass a fake one, as Python's sleep argument.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Watch runs Expire as each deadline falls, until ctx is done, and hands
// each unknown result to onExpired, on Watch's goroutine. Start it once per
// session (go st.Watch(ctx, ...)); nothing is reported more than Poll late.
// It returns ctx's error, or the first error onExpired returns.
func (s *Stage) Watch(ctx context.Context, onExpired func(StageResult) error, opts WatchOptions) error {
	poll := opts.Poll
	if poll == 0 {
		poll = watchPoll
	}
	sleep := opts.Sleep
	if sleep == nil {
		sleep = realSleep
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		wait := poll
		if due, ok := s.NextDeadline(); ok {
			wait = min(poll, max(0, due.Sub(s.now())))
		}
		if err := sleep(ctx, wait); err != nil {
			return err
		}
		for _, r := range s.Expire() {
			if err := onExpired(r); err != nil {
				return err
			}
		}
	}
}

// Running returns every move still waiting for its result, oldest first,
// with the phase the page last reported: what the brain can describe ("still
// loading the rooms page").
func (s *Stage) Running() []Running {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	out := []Running{}
	for _, f := range s.bySentL() {
		out = append(out, Running{Move: f.move, CallRef: f.callRef, Phase: f.phase, Elapsed: now.Sub(f.sentAt), Shown: f.shown})
	}
	return out
}

// Holding returns the confirmed and reversible moves running longer than
// after (pass [HoldingLine] for Python's default) that it has not handed out
// before: each is worth one written holding line from the brain, once, so a
// slow move is not heard as a failed one. A move whose effect the page
// already showed is not slow: never one.
func (s *Stage) Holding(after time.Duration) []Running {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	out := []Running{}
	for _, f := range s.bySentL() {
		if f.held || f.shown || (f.move.Class != MoveClassConfirmed && f.move.Class != MoveClassReversible) {
			continue
		}
		if now.Sub(f.sentAt) < after {
			continue
		}
		f.held = true
		out = append(out, Running{Move: f.move, CallRef: f.callRef, Phase: f.phase, Elapsed: now.Sub(f.sentAt)})
	}
	return out
}

// ─── landings ────────────────────────────────────────────────────────────

// LandedOptions are Landed's optional parts (Python's keyword arguments).
type LandedOptions struct {
	// Event is the site event that shows the move's effect, handed to Fits
	// and OnLanded as Landing.Event; nil for none.
	Event any
	// CallRef, when not "", names the one move it can be.
	CallRef string
	// Fits, when not nil, says whether the event fits a candidate move (the
	// listing has the filter the move asked for, not the unfiltered one a
	// load showed first).
	Fits func(Landing) bool
}

// Landed tells the director the page shows what a running move did: a site
// event the brain reads as its effect (a listing shown for a filter, the
// calendar for an availability check). moves names the move ids it can be
// the effect of; the newest running one of them not shown yet (or
// opts.CallRef's), and that fits the event when opts.Fits is given, is
// marked shown: it gets no holding line from now, and OnLanded is asked for
// its written line, kept for TakeLines. Once per move: the line, or "" when
// no such move is running, or the brain has none. A move whose applied
// result came in the last [LandedAfterResult] with no line for it counts as
// running here: the page may answer a moment before the event that shows
// it.
func (s *Stage) Landed(moves []string, opts LandedOptions) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := map[string]bool{}
	for _, id := range moves {
		ids[id] = true
	}
	now := s.now()
	candidates := s.flightsL()
	for _, ref := range s.finishedOrder {
		d := s.finished[ref]
		if d.flight != nil && d.applied && now.Sub(d.at) <= LandedAfterResult {
			candidates = append(candidates, d.flight)
		}
	}
	var found *flight
	for _, f := range candidates {
		if !ids[f.move.ID] || f.shown {
			continue
		}
		if opts.CallRef != "" && f.callRef != opts.CallRef {
			continue
		}
		if opts.Fits != nil {
			landing := s.landingL(f, now, nil, opts.Event)
			fits := false
			s.unlocked(func() { fits = opts.Fits(landing) })
			if !fits {
				continue
			}
		}
		// The newest; of two sent at once, the first (Python's max).
		if found == nil || f.sentAt.After(found.sentAt) {
			found = f
		}
	}
	if found == nil {
		return ""
	}
	line := s.showL(found, nil, opts.Event)
	if done, ok := s.finished[found.callRef]; ok {
		done.shown = true
	}
	return line
}

// Shown reports whether the page showed what callRef's move did before (or
// with) its result: a later applied adds nothing for the voice.
func (s *Stage) Shown(callRef string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.flights[callRef]; ok {
		return f.shown
	}
	done, ok := s.finished[callRef]
	return ok && done.shown
}

// TakeLines returns the landing lines waiting to be said, oldest first, and
// forgets them: say them in the next floor, with no model request before
// them. One older than [LandingLineKeep] is let go unsaid.
func (s *Stage) TakeLines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := s.now().Add(-LandingLineKeep)
	lines := []string{}
	for _, l := range s.lines {
		if !l.at.Before(cut) {
			lines = append(lines, l.line)
		}
	}
	if len(lines) < len(s.lines) {
		s.logf(slog.LevelInfo, "stage: %d landing line(s) too old to say", len(s.lines)-len(lines))
	}
	s.lines = nil
	return lines
}

// LinesWaiting reports whether a landing line is waiting for TakeLines.
func (s *Stage) LinesWaiting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.lines) > 0
}
