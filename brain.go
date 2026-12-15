package voqalize

import "context"

// Brain is what you write: the callbacks a session runs. Only OnUserMessage is
// required; each optional hook is its own interface ([Greeter],
// [IdleHandler], [RTVIHandler], [Finalizer], [ErrorHandler],
// [SessionStarter], [SessionEnder]) that the SDK finds with a type check.
//
// A brain holds only its own state; capability arrives as the [*Session]
// passed into every hook. A fresh brain serves each session (see
// [BrainFactory]), so nothing leaks between calls.
//
// Hooks run on several goroutines: a speaking hook (OnUserMessage, OnUserIdle)
// runs on its turn's goroutine; OnRTVI off the consumer, one call at a time
// in arrival order, on a goroutine of the session's own; OnFinalize
// and OnError in line with incoming frames, on the session's consumer (except
// the SDK's own congestion report, which OnError gets from a goroutine of its
// own so it reaches a brain whose consumer is stalled). A panic in a hook is
// recovered and treated as the hook's error. Guard state they share.
//
// Every hook gets a ctx; stop when it is done. Go cannot kill a goroutine, so
// where Python cancels a task the SDK cancels ctx and waits: session teardown
// waits for every running hook to return before OnSessionEnd runs, and
// RunSession (or Handler's connection) returns only after that. A hook that
// ignores ctx and blocks keeps the session, OnSessionEnd and RunSession from
// ever finishing.
//
// A turn cut by a barge-in is no longer listened to, but until its hook
// returns its Session calls still go out: a SendRTVI or Dispatch (or End) made
// after the Interruption can reach the wire after the next turn's speech, a
// SendRTVI or Dispatch still tagged with the old turn. Speaker calls fail once
// the turn is cut; Session calls do not. So on ctx.Done() stop, rather than
// finish the turn's side effects.
type Brain interface {
	// OnUserMessage is called when the human finished speaking, so the floor
	// is the brain's. Speak through out; return when done:
	//
	//	rows := b.catalog.Search(msg.Text)
	//	s.Dispatch(ShowResults{Rows: rows})
	//	out.Start()
	//	out.Chunk(fmt.Sprintf("I found %d.", len(rows)))
	//	return out.End()
	//
	// The turn ends when it returns, not when the audio finishes playing. ctx
	// is cancelled when a barge-in cuts the turn (the interruption watermark
	// reaches it) or the session ends; stop then. A returned error is logged
	// and the session goes on; a speech unit left open is closed for you.
	OnUserMessage(ctx context.Context, s *Session, msg UserMessage, out Speaker) error
}

// Greeter is the optional opening line (Python's Brain.greet).
type Greeter interface {
	// Greet returns the first thing the agent says, as one line, spoken as one
	// speech unit on turn 1. "" opens silently, which is right for an agent
	// that waits to be addressed. No model call belongs here: a fixed line, or
	// a template over the session's Init at most. Runs after OnSessionStart. An
	// error fails the session (a fatal ErrorFrame, then End).
	Greet(ctx context.Context, s *Session) (string, error)
}

// IdleHandler is the optional idle hook (Python's Brain.on_user_idle).
type IdleHandler interface {
	// OnUserIdle is called when the human went quiet past the idle timeout, and
	// the floor is the brain's if it wants it. idle.Level counts escalations,
	// so it can nudge gently at 1 and wrap up at 3. It speaks through out like
	// OnUserMessage; without this hook the silence rides.
	OnUserIdle(ctx context.Context, s *Session, idle UserIdle, out Speaker) error
}

// RTVIHandler is the optional app-message hook (Python's Brain.on_rtvi).
type RTVIHandler interface {
	// OnRTVI is called with each RTVI message from the app: a tap, a
	// keystroke, a state push. It cannot speak (there is no Speaker): a click
	// can update the screen or end the call, but it cannot make the agent talk
	// over the person clicking. To answer the app, call Session.SendRTVI or
	// Session.Dispatch. A returned error is logged.
	//
	// Calls come one at a time, in the order the messages arrived, so a
	// message sees what every earlier one did. They run beside turns, never
	// holding one up; but a call that blocks holds back the app messages
	// behind it, so hand slow work to a goroutine of your own.
	OnRTVI(ctx context.Context, s *Session, msg RTVIMessage) error
}

// Finalizer is the optional heard-truth hook (Python's Brain.on_finalize).
type Finalizer interface {
	// OnFinalize is called once per speech unit the brain opened, after it
	// finished playing, with what the user heard: the delivered prefix, not
	// what was generated. Record fin.Heard in history, never the generated
	// text. A unit stopped with Session.CancelSpeech is reported here too.
	// Runs in line with incoming frames: do not wait here for another unit.
	OnFinalize(ctx context.Context, s *Session, fin Finalize) error
}

// ErrorHandler is the optional error hook (Python's Brain.on_error).
type ErrorHandler interface {
	// OnError is called with a signal from Voqalize, or the SDK's own
	// congestion report (the wire dropped data). The session is never killed
	// by it. A returned error is logged.
	OnError(ctx context.Context, s *Session, e Error) error
}

// SessionStarter is the optional setup hook (Python's Brain.on_session_start).
type SessionStarter interface {
	// OnSessionStart runs before Greet, so a configuration made here lands
	// before the first word is spoken. It is also where a conversation spanning
	// several sockets picks up: read your identifier out of s.Init() and load
	// your history. With redial on, it runs again on each new socket of the
	// same call. An error fails the session (a fatal ErrorFrame, then End).
	OnSessionStart(ctx context.Context, s *Session) error
}

// SessionEnder is the optional teardown hook (Python's Brain.on_session_end).
type SessionEnder interface {
	// OnSessionEnd runs as the socket closes, for any reason. Best-effort: a
	// returned error is logged and swallowed, and it never keeps the socket
	// from closing. It runs at least once per socket, not exactly once per
	// call (with redial on, once per socket), so make it idempotent, keyed on
	// s.ID().
	OnSessionEnd(ctx context.Context, s *Session) error
}

// Speaker is how a speaking hook speaks (Python's yielded SpeechStart /
// SpeechChunk / SpeechEnd). One Start ... End is one speech unit, the
// granularity at which Voqalize reports what the user heard ([Finalize]) and at
// which a brain can take speech back ([Session.CancelSpeech]).
//
// Each call returns only after the SDK has consumed it, so a Session call made
// after it reaches the wire after it. A Speaker is an interface so a brain can
// wrap it (a logger, a filter, a fake in tests); the SDK's Speaker is valid
// only during the hook it was passed to, and only on that hook's goroutine.
type Speaker interface {
	// Start opens a speech unit and returns the id the SDK minted for it, the
	// id Session.CancelSpeech and Finalize name. Ids are positive and increase
	// through the session. Start inside an open unit returns a *WireError;
	// after the turn was cut (barge-in) it returns the turn context's error.
	Start() (int64, error)

	// Chunk speaks text inside the open unit; stream chunks as you produce
	// them. An empty text sends nothing. Outside a unit it returns a
	// *WireError. After the turn was cut (barge-in) it returns the turn
	// context's error; after the unit was cancelled (CancelSpeech) it drops
	// the text and returns nil. A chunk should be valid UTF-8 and end on a
	// whole code point, as Python's chunks are str: a chunk that is not
	// UTF-8 cannot be encoded on the wire, and its frame is logged and
	// dropped. (Stage's cue parser holds back a code point split between
	// two chunks until the next completes it.)
	Chunk(text string) error

	// End closes the open unit. With no open unit it returns a *WireError;
	// after the turn was cut, the turn context's error.
	End() error
}

// Identity is who a session is for, as the connection's verified token says.
// The [BrainFactory] gets it, so one process can build a different brain per
// agent.
type Identity struct {
	// AgentID is the agent the session was signed for. Empty when nothing
	// verified a token: RunSession or Handler with AllowUnverified (local
	// development), and every session Serve runs (the Cortex relay leg
	// carries no per-session token; Cortex authenticates the API key).
	AgentID string
}

// BrainFactory builds a fresh brain for one session. It runs once per session,
// before the session starts, with the verified identity of the call. An error
// refuses the session.
type BrainFactory func(ctx context.Context, id Identity) (Brain, error)
