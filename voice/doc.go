// Package voice is the voice core: how a model's stream becomes a voice turn,
// for any model (Python's voqalize.sdk.voice).
//
//	brain := gemini.New(client.Models, gemini.Options{SystemInstruction: "You are …"})
//	// or openai.New(&client.Responses, openai.Options{…})
//
// [VoiceCore] is the part of a model-backed brain that is about voice, not
// about any one model: when speech opens and closes, when a tool runs against
// the words around it, which tool results are worth a round trip of silence,
// what the context records once the user cut a reply short, and what a turn
// cost. It holds no prompt, no product rule and no model client, and it
// imports no vendor. Every word it sends to speech is a word the model wrote.
//
// A provider layer (voqalize/gemini's GeminiBrain, voqalize/openai's
// OpenAIBrain) is the other part. It implements [Provider]: it calls the
// model's API and hands the core its stream as [ModelChunk] values, keeps the
// conversation in the provider's own types, and answers a handful of small
// questions about them (is this part text? a call? add this part). Nothing
// else. Use a layer, never this package directly, unless you are writing a
// layer.
//
// The model speaks first, and a tool's result waits for the next request.
// A brain's tools are [Tool] values (built with [NewTool]): the name the model
// calls, the description it reads, the schema of its arguments. Each call runs
// the moment it arrives in the stream, and the call and its result go into the
// context. The model is not asked again for that result: it reads it with the
// user's next message. A voice turn that waits a whole round trip for an "ok"
// is dead air the user sits through, so that wait is the exception, and a tool
// asks for it by name — [NeedsResultNow], for a tool that reads data the model
// needs to say its reply. Every tool returns within [ToolBudget]; a slower one
// is logged.
//
// The brain owns the context, and what it records is what was heard. Each
// unit of speech goes into the context as it streams, then
// [VoiceCore.OnFinalize] rewrites it to the delivered prefix. A reply that
// generated three sentences and was cut after one is remembered as one, which
// is the only version the user and the model can both agree on.
//
// Every turn reports what it did. One "turn:" log line per model loop, and,
// when Voqalize records them, one [voqalize.TurnStep] on the wire for every
// model request and every tool: what ran, when, for how long, and for a model
// request its tokens by kind. Counts, never prices. Build with
// Options.NoReportSteps to keep them off the wire; the log line stays.
//
// # Go and Python
//
// The package is the Go port of voqalize.sdk.voice (and of the Tool half of
// the private voqalize.sdk._portable). Python is the reference for behaviour:
// the same model stream, tool results and finalizes give the same speech, the
// same tool calls in the same order, the same steps and the same requests.
// Where Go cannot say what Python says, these rules apply:
//
//   - A brain is not a subclass. Python subclasses a layer and overrides its
//     tools property and hooks; in Go a layer's brain (GeminiBrain,
//     OpenAIBrain) is built by the layer's New with an options struct whose
//     Tools func is read once per turn, and a brain of your own embeds it and
//     defines the hooks it changes (Greet, OnSessionStart, ...), calling the
//     embedded brain's where Python calls super().
//   - Speech goes to the [voqalize.Speaker] a hook is given (D2), not yielded.
//     Respond, RespondWith and SayLine take that Speaker, so a brain can wrap
//     it first: stage.Stage.Cued(out), a logger, a test fake.
//   - A tool is declared explicitly ([NewTool]): Go cannot read a function's
//     parameters or doc comment at run time, so the name, the description
//     and the argument type are given; the schema is [voqalize.JSONSchema] of
//     the argument struct. A tool takes (ctx, *voqalize.Session, args) where
//     Python's reads self.session.
//   - The provider-layer hooks (Python's _-prefixed VoiceCore methods) are the
//     exported methods of [Provider], implemented by an unexported type of
//     each layer.
//   - Durations are [time.Duration] ([ToolBudget]); Python's "X | None" is a
//     pointer ([ModelUsage] counts, [ModelChunk].Usage); a Python Literal is
//     a named string type with one constant per value ([PartKind],
//     [ChoiceMode]), its zero value read as Python's default.
//   - Options: 0 means Python's default (MaxToolHops 0 is 6, as
//     DefaultMaxToolHops says; a negative value is Python's 0); a Python
//     default of True is a No... field false.
//   - Hooks run on several goroutines (see [voqalize.Brain]), so the core
//     guards its context with a lock it never holds across a Speaker call, a
//     model stream step or a tool: what interleaves at Python's await points
//     (a finalize, an AppendNote from OnRTVI or from inside a tool) interleaves
//     at the same points here.
//
// Accepted differences from Python, each read and kept:
//
//   - Turns that run side by side (a new message while the last turn still
//     speaks) interleave their frames and steps in an order that varies run
//     to run; Python's event loop fixes one order. Each turn's own frames and
//     steps keep their order (accepted since phase 2).
//   - A barge-in cancels the turn's ctx; a tool that ignores ctx runs to its
//     end (Python cancels the coroutine at its next await). Its call still
//     leaves the context, as Python's does.
//   - An integer argument beyond int64 is refused as a bad argument; Python's
//     int has no bound.
//   - A model parameter that itself has a default in Python (args: SayArgs =
//     NO_SAY) is not listed as required there, and a call may leave it out; on
//     Gemini a Go tool's one parameter is always required.
//   - A pydantic validator (BeforeValidator, field_validator) has no tag: the
//     field is read by its type and its limits, and the tool's function does
//     the rest.
//   - With [FlatParams] arguments are read by the rules of [NewTool], where
//     google-genai checks a plain parameter with isinstance. A struct field's
//     jsonschema tag replaces the struct's own description there, which
//     google-genai refuses to declare.
//   - A type with a JSONSchemaEnum method is a Literal in a tool's arguments
//     and result, and an Enum in an app event; Python's class says which.
//   - A default, default_factory or limits tag that cannot be read is an error
//     in an argument type and passed over in a result type, which is often a
//     type of the program's own with another library's tags. Two result types of
//     one name are told apart by their Go package, not a Python module.
//   - A default that contains itself (Kids []Node with default:"[{}]") is
//     refused: Python keeps it as plain dicts, never as the model.
//   - A finalize or a turn of a socket that a redial has replaced is matched
//     with that socket's units ([VoiceCore.ForgetUnfinalized]); in Python it
//     goes to the brain object of that socket.
//   - A tool result that is a map reaches the model with its keys sorted
//     (Go maps have no order); a struct keeps its field order.
//   - The slow-tool warning names the layer (GeminiBrain.<tool>,
//     OpenAIBrain.<tool>, VoiceCore.<tool> for a layer of your own), not
//     your brain's type as Python's type(self).__name__ does.
package voice
