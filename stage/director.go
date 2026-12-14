package stage

import (
	"context"
	"errors"
	"log/slog"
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
	panic("voqalize: not implemented")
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
	// Args are a tool move's arguments, as sent; nil for a cue. Do not
	// change them.
	Args map[string]ArgValue
	// CueArgs are a cue's arguments, as resolved and sent to the page.
	CueArgs []string
}

// LandedAsk returns what to ask the model after a landing line was said: at
// most one more sentence, never the line again. Provider-neutral text for
// the brain's own note.
func LandedAsk(line string) string {
	panic("voqalize: not implemented")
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
	// class.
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
// calling goroutine while the Stage is locked, in Python's order: they must
// not call the Stage.
type Stage struct {
	mu       sync.Mutex
	dispatch func(voqalize.Action) error
	moves    *MoveSet
	opts     StageOptions
	// The rest of the director's state is DI's (doc/phase3-seams.md).
}

// NewStage returns a director that sends actions with dispatch (a session's
// Dispatch: stage.NewStage(s.Dispatch, moves, opts)) and knows moves. A nil
// moves is an empty set. The Stage reads moves; do not add to it while the
// Stage runs.
func NewStage(dispatch func(voqalize.Action) error, moves *MoveSet, opts StageOptions) *Stage {
	panic("voqalize: not implemented")
}

// Moves returns the moves the director knows.
func (s *Stage) Moves() *MoveSet {
	panic("voqalize: not implemented")
}

// Mirror returns the director's mirror, or nil when it keeps none.
func (s *Stage) Mirror() *Mirror {
	panic("voqalize: not implemented")
}

// Hello returns the last page that said hello, and true; false before any.
func (s *Stage) Hello() (StageHello, bool) {
	panic("voqalize: not implemented")
}

// ─── Speaking up about what the visitor did ──────────────────────────────

// Reaction returns what the agent may speak up about now, of its own accord:
// the ask of the latest act of the visitor's that the spec lets it speak
// about (react speak), unless it spoke up less than [ReactGap] ago; "" for
// none. A brain that has one waits [ReactQuiet] of quiet (its idle window),
// then takes it ([Stage.TakeReaction]) and lets the model say a sentence or
// two.
func (s *Stage) Reaction() string {
	panic("voqalize: not implemented")
}

// TakeReaction is Reaction, taken: it is not offered again, and the next
// waits out the gap.
func (s *Stage) TakeReaction() string {
	panic("voqalize: not implemented")
}

// VisitorSpoke tells the director the visitor said something: what they did
// before it is in the context as its line, and their words come first;
// nothing is spoken up about it.
func (s *Stage) VisitorSpoke() {
	panic("voqalize: not implemented")
}

// ─── turns ───────────────────────────────────────────────────────────────

// BeginTurn starts a turn: it forgets what the last one said and sent.
// Optional — EndTurn starts the next turn too — for a brain whose turn was
// cut off before it could end it.
func (s *Stage) BeginTurn() {
	panic("voqalize: not implemented")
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
	panic("voqalize: not implemented")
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
	panic("voqalize: not implemented")
}

// Timeout returns how long the page has to answer a move of class cls.
func (s *Stage) Timeout(cls MoveClass) time.Duration {
	panic("voqalize: not implemented")
}

// Cue resolves one cue and sends it: its call_ref, or "" when it was dropped
// (OnDrop told). Cued calls this for every cue it parses. A cue the parser
// already resolved (raw.Resolved) is not resolved again. The page gets the
// resolved arguments; raw.Args — what a brain shows the model of its own cue
// — stays as the model wrote it. The error is Dispatch's; the move is then
// in flight all the same, as in Python.
func (s *Stage) Cue(raw RawCue) (string, error) {
	panic("voqalize: not implemented")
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
// wrapping [ErrUnknownMove] for a move id the brain does not know, an error
// for an argument that is not an [ArgValue] (before anything is sent; Python
// fails building the StageMove), and Dispatch's error.
func (s *Stage) Send(move string, args map[string]ArgValue, opts SendOptions) (string, error) {
	panic("voqalize: not implemented")
}

// Busy returns the id of the serial move in flight, within its time; ""
// for none.
func (s *Stage) Busy() string {
	panic("voqalize: not implemented")
}

// Queued returns the id of the move waiting for Busy to land; "" for none.
func (s *Stage) Queued() string {
	panic("voqalize: not implemented")
}

// MoveOf returns the move a call_ref was minted for, and true. A result
// names it too ([StageResult.Move]), also for a move finished on another
// page.
func (s *Stage) MoveOf(callRef string) (Move, bool) {
	panic("voqalize: not implemented")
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
	panic("voqalize: not implemented")
}

// Expire returns every move whose answer is overdue, as an unknown result,
// oldest first. Call it often — Watch does — or at the start of each turn: a
// move is reported no later than the gap between calls.
func (s *Stage) Expire() []StageResult {
	panic("voqalize: not implemented")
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
	panic("voqalize: not implemented")
}

// NextDeadline returns when, on the director's clock, the next move falls
// due for Expire, and true; false with nothing in flight.
func (s *Stage) NextDeadline() (time.Time, bool) {
	panic("voqalize: not implemented")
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
	panic("voqalize: not implemented")
}

// Running returns every move still waiting for its result, oldest first,
// with the phase the page last reported: what the brain can describe ("still
// loading the rooms page").
func (s *Stage) Running() []Running {
	panic("voqalize: not implemented")
}

// Holding returns the confirmed and reversible moves running longer than
// after (pass [HoldingLine] for Python's default) that it has not handed out
// before: each is worth one written holding line from the brain, once, so a
// slow move is not heard as a failed one. A move whose effect the page
// already showed is not slow: never one.
func (s *Stage) Holding(after time.Duration) []Running {
	panic("voqalize: not implemented")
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
	panic("voqalize: not implemented")
}

// Shown reports whether the page showed what callRef's move did before (or
// with) its result: a later applied adds nothing for the voice.
func (s *Stage) Shown(callRef string) bool {
	panic("voqalize: not implemented")
}

// TakeLines returns the landing lines waiting to be said, oldest first, and
// forgets them: say them in the next floor, with no model request before
// them. One older than [LandingLineKeep] is let go unsaid.
func (s *Stage) TakeLines() []string {
	panic("voqalize: not implemented")
}

// LinesWaiting reports whether a landing line is waiting for TakeLines.
func (s *Stage) LinesWaiting() bool {
	panic("voqalize: not implemented")
}
