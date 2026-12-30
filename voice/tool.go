package voice

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/pyunicode"
	"github.com/voqalize/voqalize-go/wire"
)

// ToolBudget is how long a tool may take before it is logged as slow
// (Python's TOOL_BUDGET_MS, 20). A tool runs while the user waits for the
// agent's next word, so it reads memory, dispatches to the screen, starts
// background work if it has any, and returns. Nothing is cancelled at the
// budget; the warning is the whole enforcement.
const ToolBudget = 20 * time.Millisecond

// DefaultMaxToolHops is the MaxToolHops a brain gets when its options leave it
// 0 (Python's max_tool_hops=6).
const DefaultMaxToolHops = 6

// RetryText is the note sent on the one retry, after the model's function
// call came out as text or malformed (Python's private voice._RETRY_TEXT,
// exported so every provider layer's Provider.RetryNoteTurn carries the same
// words). It goes on that request only and never into the context, so the
// conversation reads as though the model answered well the first time. When
// the call came after words were spoken, those words are already in the
// context as the model's own, which is how it knows what not to say again.
const RetryText = "Your last reply tried to call a function but wrote the call as text, or " +
	"wrote it malformed. No function ran, and the user heard none of that " +
	"text: only the words before it, if there were any, which are above as " +
	"your own. Make the call through function calling now, or answer in " +
	"speech, and do not say again what was already said. Do not mention " +
	"this note."

// Tool is one tool the model may call: the name it calls, the description it
// reads, the JSON Schema of its arguments, and how to call it with arguments
// that schema allows. Build one with [NewTool]; mark one whose result the
// model must read before it finishes its reply with [NeedsResultNow].
//
// It is provider-neutral: every layer declares the same Tool in its API's
// shape (OpenAI's flat function parameters; Gemini's declaration as
// google-genai builds one from a Python callable) and runs it through
// [VoiceCore.InvokeTool].
type Tool struct {
	// Name is the name the model calls.
	Name string
	// Description is what the model reads about the tool (Python: the
	// docstring).
	Description string
	// Parameters is the JSON Schema of the arguments object, as Python's
	// _portable declares a tool: [voqalize.JSONSchema] of the argument type
	// with every $ref written out in place, the top-level "title" removed,
	// and "properties" present (an empty object for a tool that takes no
	// arguments: {"type": "object", "properties": {}, "additionalProperties":
	// false}).
	Parameters wire.JSON
	// Fn runs the tool: it decodes args (a JSON object) into the argument
	// type, calls the function NewTool was given, and returns its result.
	// An error is the tool's failure, which the model reads as
	// {"error": err.Error()}.
	Fn func(ctx context.Context, s *voqalize.Session, args json.RawMessage) (any, error)
	// Param is what the tool's one parameter is called on Gemini, "args" when
	// empty. google-genai declares a Python tool by its signature, so
	// "async def show(self, action: ShowPlan)" takes {"action": {…}}; a port
	// that wants the same declaration says "action". [FlatParams] declares the
	// fields of the argument type as the parameters. OpenAI has no such level
	// and ignores it.
	Param string
	// Args is a zero value of the argument type (Python's private
	// Tool._model): what a layer reads when it declares the tool its own way
	// (voqalize/gemini builds google-genai's declaration from it). nil for a
	// Tool built by hand.
	Args any
	// Result is a zero value of the result type (Python: the return
	// annotation google-genai reads for response_json_schema). nil for a Tool
	// built by hand.
	Result any

	// resultNow is the NeedsResultNow mark.
	resultNow bool
	// declared is what NewTool read of the types; nil for a Tool built by hand.
	declared *declared
}

// FlatParams as a Tool's Param declares the argument type's fields as the
// tool's own parameters on Gemini, as google-genai declares a Python tool with
// plain parameters ("async def seek(self, start_sec: int = 0)"): the call's
// arguments are {"start_sec": 5}, and a parameter has no title. They are still
// read by the rules of [NewTool], where google-genai checks a plain parameter
// with isinstance.
const FlatParams = "*"

// Call validates arguments against the tool's argument type and runs it
// (Python's Tool.call). A model that sent arguments the type refuses gets the
// decoding error back as the result, which it can read and correct. A nil or
// empty arguments is the empty object.
func (t Tool) Call(ctx context.Context, s *voqalize.Session, arguments json.RawMessage) (any, error) {
	if t.Fn == nil {
		return nil, fmt.Errorf("tool %s has no Fn", pyunicode.Repr(t.Name))
	}
	return t.Fn(ctx, s, arguments)
}

// NewTool declares one tool (Python's _portable.declare, which reads it from
// a function's signature; Go is told).
//
// name is the name the model calls and description what it reads. fn takes
// the turn's ctx, the session (Python's self.session) and the arguments,
// decoded from the model's JSON into A, a struct type: its schema,
// [voqalize.JSONSchema] of A, is what the model fills — one argument model,
// declared flat, as every voice brain takes it. Field descriptions come from
// `jsonschema:"…"` tags, the model's from a JSONSchemaDescription method, and
// a Python Literal is a named type with a JSONSchemaEnum method. Defaults and
// limits (Python's Field(1, ge=1, le=20)) are the default, default_factory and
// limits tags; all of these are described on [voqalize.JSONSchema]. A tool that takes no
// arguments has A = struct{}.
// R is the result type; the result goes to the model as JSON.
//
// The arguments are decoded as pydantic's model_validate reads them, in its
// lax mode (the rules [voqalize.AppEvents.Parse] lists: "2" reads as 2 into
// an int, 2.0 as 2, "yes" as true): a value no rule reads, a missing
// required field (one with no omitempty, omitzero or default) and a value
// outside an enum or its limits are an [*ArgumentsError], returned to the model as the
// call's result; an unknown key is ignored.
// An enum's values are read as a Python Literal's: an integer one takes 2 and
// 2.0, not "2".
//
// Everything a declaration says is read here: descriptions that methods compute
// (JSONSchemaFieldDescriptions) are asked for now, and every request carries
// what they said, on Gemini and OpenAI alike. Build the tool again (in the
// Options.Tools func, say) for new ones.
//
// It panics when A is not a struct type JSONSchema can describe, a tag of it
// that cannot be read included, or when no R can be sent as JSON (a channel, a
// func, a struct with such a field): a programming error, found the first time
// the declaration is built, as regexp.MustCompile panics on a bad pattern. Where
// R holds one that can be absent (below a pointer, say), it is declared as
// anything ({}). R's default, default_factory and
// limits tags are declared as Python declares a result model's and never
// obeyed; one that cannot be read is another library's, and is passed over.
//
//	show := voice.NewTool("show", "Put a section of the screen in front of the caller.",
//		func(ctx context.Context, s *voqalize.Session, args Section) (string, error) {
//			return "shown", s.Dispatch(ShowSection{Name: args.Name})
//		})
func NewTool[A, R any](name, description string, fn func(ctx context.Context, s *voqalize.Session, args A) (R, error)) Tool {
	var zero A
	params, args, err := toolParameters(reflect.TypeFor[A]())
	if err != nil {
		panic(fmt.Sprintf("voqalize: NewTool(%q): %v", name, err))
	}
	takesArgs := args != nil
	if err := pyjson.CanWrite(reflect.TypeFor[R]()); err != nil {
		panic(fmt.Sprintf("voqalize: NewTool(%q): the result type: %v", name, err))
	}
	return Tool{
		Name:        name,
		Description: description,
		Parameters:  params,
		Fn: func(ctx context.Context, s *voqalize.Session, arguments json.RawMessage) (any, error) {
			var args A
			if takesArgs {
				if err := decodeArguments(arguments, &args); err != nil {
					return nil, err
				}
			}
			return fn(ctx, s, args)
		},
		Args:     zero,
		Result:   *new(R),
		declared: &declared{argsType: reflect.TypeOf(zero), resultType: reflect.TypeOf(*new(R)), args: args},
	}
}

// EmptyModel, embedded in an argument type with no fields, makes it Python's
// pydantic model with no fields instead of no parameter at all:
//
//	type EndCall struct{ voice.EmptyModel }
//
// The tool is then declared with the model's schema (its description
// included), and a call's arguments are read by it: an object is required, and
// a key in it is ignored, or refused when the type is an action or an event. A
// tool of struct{}, or of any other type with no fields, takes no arguments
// and reads none.
type EmptyModel struct{}

// ArgumentsError is a call's arguments refused by the tool's argument type
// before the tool ran (Python: the pydantic ValidationError Tool.call
// raises from model_validate, or the arguments not being a JSON object): the
// model reads Error() as the call's error and can correct the call. A
// layer tells it from the tool's own failure with errors.As.
type ArgumentsError struct {
	// Type is the argument type the arguments were read into.
	Type reflect.Type
	// Err says what was refused.
	Err error

	notObject bool // the arguments are not a JSON object: Err alone says so
}

// Error is "<Type>: <Err>", or Err's text alone when the arguments are not
// a JSON object.
func (e *ArgumentsError) Error() string {
	if e.notObject || e.Type == nil || e.Type.Name() == "" {
		return e.Err.Error()
	}
	return e.Type.Name() + ": " + e.Err.Error()
}

// Unwrap returns Err.
func (e *ArgumentsError) Unwrap() error { return e.Err }

// NeedsResultNow marks a tool whose result the model must read before it
// finishes its reply, and returns it (Python's needs_result_now decorator).
//
// Add it when the tool reads data the model needs to answer correctly — a
// balance, a cart, what is on the screen, an eligibility check — from memory.
// Leave it off everything else: actions, screen changes, sign-in prompts,
// language switches, and a tool whose result only repeats what the model
// already said. Unmarked is the default, and the right answer for most tools.
//
// What it changes. By default a tool runs when the model calls it, its result
// goes into the context, and the turn ends when the model stops speaking: the
// model reads the result with the user's next message. With this mark, the
// model is asked again as soon as the tool returns, with every result so far,
// and speaks about it now. That costs the user a whole model round trip of
// silence, which is why it is not the default.
//
// What the user hears if a tool that needs it is missing it: the agent says
// its line, calls the tool, and goes quiet until the user speaks again — then
// answers from the result, a turn late. What they hear if a tool that does
// not need it has it: a pause before every reply that calls it.
//
// It does not make a slow tool acceptable: every tool, marked or not, returns
// within [ToolBudget].
//
//	tools := []voice.Tool{
//		voice.NewTool("show_card_controls", "Put the card controls on screen.", b.showCardControls),
//		voice.NeedsResultNow(voice.NewTool("get_account_balance",
//			"The balance of one of the customer's accounts.", b.accountBalance)),
//	}
func NeedsResultNow(t Tool) Tool {
	t.resultNow = true
	return t
}
