package voice

import (
	"context"
	"iter"

	"github.com/voqalize/voqalize-go"
)

// Provider is a provider layer: the half of a model-backed brain that knows
// one model API (Python's "The provider layer" methods of VoiceCore, which a
// layer overrides). [New] takes one and the [VoiceCore] it returns calls it.
//
// M is the provider's turn type (what the context is a list of) and R the
// provider's request settings for one turn. A part (of a turn) and a call
// (of a part) are the provider's own values, held as any, as Python holds
// them; the core never looks inside one except through these methods. Each
// method is one small question about the provider's own types, or the one
// call to its API.
//
// Turns and parts are compared by identity (Python's "is"): the core keeps
// the M and the parts it was given and finds them again by ==. So M must be
// a pointer (or another type whose == is identity, never a value two fresh
// turns share), and so must every part and call value: a map or slice part
// would make == panic.
//
// The core calls a Provider from its hooks' goroutines (see
// [voqalize.Brain]), one call at a time for the context methods and
// ModelStream (with the core's lock held: they must not call back into the
// core), and Run without it. ModelStream is called under the lock but its
// stream is read without it: see ModelStream for what that asks of it.
type Provider[M comparable, R any] interface {
	// NewUserTurn returns a user turn holding text.
	NewUserTurn(text string) M
	// NewModelTurn returns a model turn holding parts.
	NewModelTurn(parts []any) M
	// NewResultsTurn returns an empty turn to hold function responses.
	NewResultsTurn() M
	// RetryNoteTurn returns the note the one retry carries, on that request
	// only: a user turn holding [RetryText] (Python's default,
	// _new_user_turn(_RETRY_TEXT)), unless the API takes it another way.
	RetryNoteTurn() M
	// TurnParts returns the parts of turn, in order.
	TurnParts(turn M) []any
	// SetTurnParts replaces the parts of turn, in place.
	SetTurnParts(turn M, parts []any)
	// NewTextPart returns a text part holding text.
	NewTextPart(text string) any
	// PartText returns the text part carries, or "".
	PartText(part any) string
	// SetPartText replaces the text of a text part, in place.
	SetPartText(part any, text string)
	// PartIsThought reports whether part is reasoning.
	PartIsThought(part any) bool
	// PartIsCall reports whether part is a function call.
	PartIsCall(part any) bool
	// TurnRequest returns this turn's request settings: tools declared,
	// limited by choice (the zero ToolChoice is ToolChoiceAuto). tools is
	// [VoiceCore.Tools], read once for the turn (Python's layer reads
	// self.tools here).
	TurnRequest(tools []Tool, choice ToolChoice) R
	// AnswerNowRequest returns request with every tool still declared and
	// none callable.
	AnswerNowRequest(request R) R
	// RequestTools returns the tools request declares, by the name the model
	// calls.
	RequestTools(request R) map[string]Tool
	// CallName returns the name a function call (a ModelPart.Call) asks
	// for.
	CallName(call any) string
	// Run runs one call through [VoiceCore.InvokeTool] and returns its
	// response part, which the core files in the context right after the
	// call. tool is the declared tool of that name, nil when the request
	// declares none (InvokeTool then answers the error).
	Run(ctx context.Context, s *voqalize.Session, tool *Tool, call any) any
	// ModelStream makes one request to the model and returns its stream as
	// [ModelChunk] values. contents is the context to send (the core's
	// history, plus the retry note on a retry); the provider must not keep
	// or change it. An error ends the stream and fails the turn (Python
	// raises). It stops when ctx is done.
	//
	// The core calls ModelStream with its lock held and ranges over the
	// returned stream after releasing it, while heard truth may rewrite the
	// context's turns and parts in place. So ModelStream must copy
	// everything it sends (the turns, their parts, anything of request it
	// reads) synchronously, before it returns; only the request itself and
	// the reading of its response may happen lazily, as the stream is
	// ranged over.
	ModelStream(ctx context.Context, contents []M, request R) iter.Seq2[ModelChunk, error]
}
