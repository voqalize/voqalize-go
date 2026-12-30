package voice

import (
	"context"
	"slices"
	"sync"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/sessionhook"
)

// Options configure a [VoiceCore] (Python's VoiceCore keyword arguments and
// the layer's class attributes). A provider layer fills them from its own
// options; a brain sets them through the layer.
type Options struct {
	// Model is the model every request names.
	Model string
	// ProviderName is the company whose meter a model step's counts ran on,
	// as its TurnStep names it (Python's class attribute provider: "google",
	// "openai"). Set by each layer.
	ProviderName string
	// MaxToolHops caps how many times one turn asks the model again for the
	// result of a tool marked [NeedsResultNow]. The last of those times may
	// not call a tool, so the model has to answer. Unmarked tools never ask
	// again, so they never count. 0 means [DefaultMaxToolHops] (6); a
	// negative value is Python's 0: the turn's one request may call no tool.
	MaxToolHops int
	// NoReportSteps keeps the TurnSteps off the wire (Python's
	// report_steps=False); the counts stay in the "turn:" log line.
	// By default a [voqalize.TurnStep] goes to Voqalize for every model
	// request and every tool, when the session can report steps.
	NoReportSteps bool
	// Tools returns the tools the model may call, read once per turn, so the
	// list can depend on the user (Python's tools property). nil for none.
	Tools func() []Tool
}

// SayLineOptions are SayLine's keyword arguments.
type SayLineOptions struct {
	// Remember puts the line in the context as the model's words, cut to what
	// the user heard like any other unit: right for a line the model needs to
	// know was said, such as a question the brain asked. By default it stays
	// out: the model never reads words it did not choose as its own.
	Remember bool
}

// VoiceCore is the voice half of a model-backed brain, for any model
// (Python's voqalize.sdk.voice.VoiceCore). It implements [voqalize.Brain]
// and every optional hook; a provider layer builds one with [New] over its
// [Provider] and forwards a brain's hooks to it.
//
// M is the provider's turn type (what the context is a list of) and R the
// provider's request settings for one turn.
//
// It is safe for the concurrent use the SDK makes of a brain's hooks (see
// [voqalize.Brain]).
type VoiceCore[M comparable, R any] struct {
	provider Provider[M, R]
	opts     Options
	// clock times turns, steps and tools: clock.Real, or a fake in tests.
	clock clock.Clock

	mu sync.Mutex
	// history is the conversation, in the provider's own type, on purpose.
	history []M
	// awaiting are the units still awaiting their heard truth, each socket's
	// in the order Voqalize will report them. Only units that opened a speech
	// unit are here: Voqalize finalizes what it played.
	awaiting []*unit[M]
	// socket numbers the sockets this core has served, 0 the first and one
	// more at each ForgetUnfinalized; sockets has the number of each one named
	// there, by sessionhook.Socket.
	socket  int
	sockets map[any]int
}

// New returns a VoiceCore that drives p (Python: a layer's
// super().__init__(model=..., max_tool_hops=..., report_steps=...)).
func New[M comparable, R any](p Provider[M, R], opts Options) *VoiceCore[M, R] {
	return &VoiceCore[M, R]{provider: p, opts: opts, clock: clock.Real}
}

// Model returns the model every request names.
func (c *VoiceCore[M, R]) Model() string {
	return c.opts.Model
}

// ProviderName returns the company whose meter a model step's counts ran on
// (Python's provider attribute; Options.ProviderName).
func (c *VoiceCore[M, R]) ProviderName() string {
	return c.opts.ProviderName
}

// Tools returns the tools the model may call this turn: Options.Tools(), or
// nil when it is nil (Python's tools property, [] by default).
//
// Every tool returns within [ToolBudget], and its result reaches the model
// with the next request, not this one. Mark the tools whose result the model
// needs to say this reply with [NeedsResultNow], and only those.
func (c *VoiceCore[M, R]) Tools() []Tool {
	if c.opts.Tools == nil {
		return nil
	}
	return c.opts.Tools()
}

// ─── Context the conversation does not carry ────────────────────────────────

// AppendNote adds one sentence to the context, on the user's side, without
// starting a turn — typically what the person just did on screen, arriving
// at OnRTVI:
//
//	func (b *Desk) OnRTVI(ctx context.Context, s *voqalize.Session, msg voqalize.RTVIMessage) error {
//		if e, ok := events.Parse(msg).(QuantitySet); ok {
//			b.AppendNote(fmt.Sprintf("(They set %s to %d.)", e.ItemID, e.Quantity))
//		}
//		return nil
//	}
//
// Append the act, not the screen. One named sentence is what a model can act
// on; a whole-state blob appended on a debounce is a context full of
// near-identical copies, none of them dated, and a model reasoning from
// whichever it noticed.
//
// It appends immediately, once, where you call it. Nothing here debounces,
// diffs or re-renders. Every request is the previous one plus what happened
// since, which is what makes it cacheable and what stops the context
// changing under a turn already in flight.
//
// Calling it mid-turn is safe, including from inside a tool. A call's result
// is filed directly after the call, so a note made while the tool runs lands
// after both and never between them. A note is not a speech unit, so heard
// truth never rewrites it and it is never dropped as an unanswered call.
func (c *VoiceCore[M, R]) AppendNote(text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.history = append(c.history, c.provider.NewUserTurn(text))
}

// AppendTurn adds turn to the context as it is, without starting a turn: the
// path a layer's own appends take (Python: a layer's self._history.append,
// as GeminiBrain.append_to_context does). It is the same as AppendNote for a
// turn the layer built; heard truth never rewrites it.
func (c *VoiceCore[M, R]) AppendTurn(turn M) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.history = append(c.history, turn)
}

// SayLine speaks a line the brain wrote itself, as a unit of its own, from
// inside a speaking hook, through out:
//
//	if err := b.SayLine(out, "One moment, opening it.", voice.SayLineOptions{}); err != nil {
//		return err
//	}
//
// The model did not write it, so by default it stays out of the context: the
// model never reads words it did not choose as its own. With opts.Remember it
// goes in as the model's words, cut to what the user heard like any other
// unit.
//
// Use this rather than speaking the unit through out yourself: every unit
// Voqalize plays gets a finalize, and a unit this core did not open would
// take the finalize meant for the model's next one. A Speaker error (the turn
// was cut) is returned, and nothing awaits a finalize for a unit whose Start
// failed.
func (c *VoiceCore[M, R]) SayLine(out voqalize.Speaker, line string, opts SayLineOptions) error {
	c.mu.Lock()
	var parts []any
	if opts.Remember {
		parts = []any{c.provider.NewTextPart(line)}
	}
	u := &unit[M]{content: c.provider.NewModelTurn(parts)}
	c.mu.Unlock()
	socket, err := c.start(out, nil)
	if err != nil {
		return err
	}
	// Only once the start has been taken: a barge-in that lands on it leaves
	// nothing awaiting a finalize that will never come.
	c.mu.Lock()
	if opts.Remember {
		c.history = append(c.history, u.content)
	}
	c.await(u, socket)
	c.mu.Unlock()
	if err := out.Chunk(line); err != nil {
		return err
	}
	return out.End()
}

// ─── The turn ────────────────────────────────────────────────────────────────

// OnUserMessage adds the user's words to the context as a user turn and
// streams the reply ([VoiceCore.Respond]).
//
// A brain that changes how a turn responds defines its own OnUserMessage:
// b.AppendNote(msg.Text) (the same user turn), then its own respond.
func (c *VoiceCore[M, R]) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	c.AppendNote(msg.Text)
	return c.Respond(ctx, s, out)
}

// Respond streams one turn through out: speech, and the tools the model calls
// along the way. The model may call any tool; [VoiceCore.RespondWith] limits
// it. The rules of the turn are RespondWith's.
func (c *VoiceCore[M, R]) Respond(ctx context.Context, s *voqalize.Session, out voqalize.Speaker) error {
	return c.respondTurn(ctx, s, out, ToolChoiceAuto)
}

// RespondWith runs one more model loop on the turn under way, with tools
// limiting what every request of it may do: [ToolChoiceNone] makes the model
// speak, [ToolChoiceOnly](name) makes it call name, [ToolChoiceAuto] is
// Respond.
//
// For a brain that checks what a turn did and asks again — a turn that moved
// the screen and said nothing, a reply that promised a link and put none up —
// wrap out to see what went out:
//
//	func (b *Coach) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
//		b.AppendNote(msg.Text)
//		w := &watch{Speaker: out}
//		if err := b.Respond(ctx, s, w); err != nil || w.spoke {
//			return err
//		}
//		return b.RespondWith(ctx, s, out, voice.ToolChoiceNone)
//	}
//
// One request, and the turn ends when its stream does. Each function call
// runs the moment it arrives, in stream order, after the speech before it has
// gone out — so "Opening it now." is heard as the screen changes, not after.
// Its result is filed in the context right after the call, and the model
// reads it with the next request. That next request is normally the user's
// next message: a result the model does not need to say this reply costs no
// silence. A response that called a tool marked [NeedsResultNow] is the
// exception — the model is asked again at once, with every result that
// response produced, up to Options.MaxToolHops times; the last of those may
// not call a tool, so the model has to answer.
//
// So a model that calls a tool without speaking first leaves the user in
// silence until they speak again. That is the prompt's to fix — tell the
// model to say a short line, then call, in the same response — or the
// brain's, by asking again with ToolChoiceNone, or by speaking a line of its
// own with [VoiceCore.SayLine].
//
// A unit of speech is one response. It opens on the first spoken text,
// lazily, so a response that only calls a tool never opens one; it closes
// when the response finishes or the stream ends.
//
// A function call written as text is never spoken. At low thinking a model
// sometimes writes its call out as words (default_api:read_screen,
// {"name": …}) instead of making it. That text would be read aloud and
// nothing would run. So a unit's opening is held only while it could still
// be one: a sentence that opens with a letter, a digit or Devanagari passes
// on its first piece, and an ambiguous opening waits one more piece, or until
// the response ends. A unit that is a call written as text, or a response
// that ends malformed, speaks nothing and leaves the context, and the request
// goes once more, with a note ([RetryText]) that is not kept in the context.
//
// A call written after speech began is cut where it begins. A speaking
// unit's text is watched for the forms no sentence carries (a fence, a call
// tag, certain_tool_call, default_api:, {"name":), including one split across
// chunks. The only text held is a tail that could still be the start of one
// — "default" at the end of a chunk, one backtick — never a sentence, and
// speech in Devanagari holds nothing. From the marker on, nothing is spoken;
// the speech ends there, and the unit keeps in the context exactly the words
// that went out. The turn then asks once more, as it does for a leaked
// opening. Once only: a model that leaks twice in a row is not converging,
// and a third request is more silence for the user to sit in.
//
// Each model request and each tool is reported as a [voqalize.TurnStep] when
// it ends, unless built with Options.NoReportSteps, and when the turn ends —
// finished, cut by a barge-in, or failed — it logs one "turn:" line.
//
// A barge-in cancels ctx (Python closes the generator): out's calls then
// fail, the stream stops, and RespondWith returns that error after the same
// clean-up Python's finally does (a call whose tool never returned leaves the
// context, a held opening is stripped). A model stream error is returned
// after that clean-up too.
func (c *VoiceCore[M, R]) RespondWith(ctx context.Context, s *voqalize.Session, out voqalize.Speaker, tools ToolChoice) error {
	return c.respondTurn(ctx, s, out, tools)
}

// ─── Tools ───────────────────────────────────────────────────────────────────

// InvokeTool runs one call and returns its response, timed against
// [ToolBudget]: {"result": v} when run returns v, {"error": err.Error()} when
// it fails (a panic in it included), and {"error": "there is no tool named
// '<name>'"} when tool is nil (a call to a tool not declared this turn). The
// model reads an error like any other result; the failure is logged, as is a
// tool over the budget. A provider layer's Provider.Run calls it, with run
// calling tool with the arguments the layer built.
func (c *VoiceCore[M, R]) InvokeTool(ctx context.Context, tool *Tool, name string, run func() (any, error)) map[string]any {
	return c.invokeTool(ctx, tool, name, run)
}

// ─── Heard truth ─────────────────────────────────────────────────────────────

// OnFinalize rewrites the unit Voqalize just finished playing down to what
// the user actually heard.
//
// A unit this core never opened is the greeting: Greet returns a string the
// SDK speaks, so the only record of it anywhere is what comes back here —
// already heard truth, already cut to the delivered prefix if the user talked
// over it. Without this the model does not know it greeted, and asks its
// opening question a second time.
//
// A brain with its own OnFinalize calls this one too (Python's super()).
func (c *VoiceCore[M, R]) OnFinalize(ctx context.Context, s *voqalize.Session, fin voqalize.Finalize) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	socket := c.socketOf(s)
	i := slices.IndexFunc(c.awaiting, func(u *unit[M]) bool { return u.socket == socket })
	if i < 0 {
		if fin.Heard != "" {
			c.history = append(c.history, c.provider.NewModelTurn([]any{c.provider.NewTextPart(fin.Heard)}))
		}
		return nil
	}
	u := c.awaiting[i]
	c.awaiting = slices.Delete(c.awaiting, i, i+1)
	c.reconcile(u, fin.Heard)
	return nil
}

// ForgetUnfinalized says that the call goes on over s, a new socket: nothing
// spoken so far is waited for on it, and its words stay in the context whole.
// Call it when a redial goes on with this core: Voqalize dialed again after the
// socket dropped (wire.RedialConfig), a new session started, and the brain
// that takes over keeps the conversation of the one before. What that socket
// played and never finalized is finalized on no other, so without this the new
// socket's first finalize would rewrite an old unit.
//
//	func (b *Desk) OnSessionStart(ctx context.Context, s *voqalize.Session) error {
//		if old, ok := calls.Take(s.ID()); ok {
//			b.GeminiBrain = old.GeminiBrain
//			b.ForgetUnfinalized(s)
//		}
//		return nil
//	}
//
// The core keeps its Options too: Tools is still the old brain's.
//
// The old socket can still be at work when the new one starts: Voqalize may see
// it drop before this process does, and an OnFinalize under way is waited for,
// not cut. A finalize that comes on it that late is matched with what was
// spoken on it, and never with the new socket's units; the same holds for a
// turn of it that is still being cut.
//
// In Python the brain that takes over is a new object, whose queue starts
// empty, and copies the old one's history.
func (c *VoiceCore[M, R]) ForgetUnfinalized(s *voqalize.Session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.socket++
	if key := sessionhook.Socket(s); key != nil {
		if c.sockets == nil {
			c.sockets = map[any]int{}
		}
		c.sockets[key] = c.socket
	}
}

// socketOf numbers the socket s belongs to: the first, unless ForgetUnfinalized
// named it. A test's session (nil, or a zero one) is the newest. The caller
// holds c.mu.
func (c *VoiceCore[M, R]) socketOf(s *voqalize.Session) int {
	key := sessionhook.Socket(s)
	if key == nil {
		return c.socket
	}
	return c.sockets[key]
}

// start opens a speech unit through out and returns the number of the socket it
// was opened on: s's, or without s (a line of the brain's own) out's. A Speaker
// the brain wrapped does not say, so then it is the socket whose newest unit is
// another one after the Start than before; the first, which nobody named, when
// that is none of the others. Should two sockets open a unit in that moment, the
// id decides, if the wrapper passes it on, and else the newer one is taken.
func (c *VoiceCore[M, R]) start(out voqalize.Speaker, s *voqalize.Session) (int, error) {
	c.mu.Lock()
	socket, key := c.socketOf(s), sessionhook.SpeakerSocket(out)
	if s == nil && key != nil {
		socket = c.sockets[key]
	}
	known := s != nil || key != nil || len(c.sockets) == 0
	before := map[any]int64{}
	if !known {
		for key := range c.sockets {
			before[key] = sessionhook.LastSpeech(key)
		}
	}
	c.mu.Unlock()
	id, err := out.Start()
	if known {
		return socket, err
	}
	socket = 0
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, was := range before {
		last := sessionhook.LastSpeech(key)
		if last > was && (id == 0 || id > was && id <= last) {
			socket = max(socket, c.sockets[key])
		}
	}
	return socket, err
}

// await queues a unit for its finalize. The caller holds c.mu.
func (c *VoiceCore[M, R]) await(u *unit[M], socket int) {
	u.socket = socket
	c.awaiting = append(c.awaiting, u)
}

// ─── The rest of Brain, as Python's Brain defaults ───────────────────────────

// Greet returns "": the core opens silently (Python's Brain.greet returns
// None). A brain with an opening line defines its own Greet.
func (c *VoiceCore[M, R]) Greet(ctx context.Context, s *voqalize.Session) (string, error) {
	return "", nil
}

// OnUserIdle says nothing and lets the silence ride (Python's default).
func (c *VoiceCore[M, R]) OnUserIdle(ctx context.Context, s *voqalize.Session, idle voqalize.UserIdle, out voqalize.Speaker) error {
	return nil
}

// OnRTVI ignores the message (Python's default).
func (c *VoiceCore[M, R]) OnRTVI(ctx context.Context, s *voqalize.Session, msg voqalize.RTVIMessage) error {
	return nil
}

// OnError ignores the signal (Python's default).
func (c *VoiceCore[M, R]) OnError(ctx context.Context, s *voqalize.Session, e voqalize.Error) error {
	return nil
}

// OnSessionStart does nothing (Python's default).
func (c *VoiceCore[M, R]) OnSessionStart(ctx context.Context, s *voqalize.Session) error {
	return nil
}

// OnSessionEnd does nothing (Python's default).
func (c *VoiceCore[M, R]) OnSessionEnd(ctx context.Context, s *voqalize.Session) error {
	return nil
}
