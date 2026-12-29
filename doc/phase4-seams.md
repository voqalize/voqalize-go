# Phase 4 seams

The phase-4 skeleton fixes the exported API of packages `voqalize/voice`
(VoiceCore and its provider layer), `voqalize/gemini` (GeminiBrain) and
`voqalize/openai` (OpenAIBrain): every phase-4 item of `parity/surface.yaml`
(now all `same`/`differs`), plus the Go-only constructors, option structs,
Literal constants and the two client interfaces, and the internal seams
between the four builders. This file is the contract between them. The
Python SDK (voqalize-agent-sdk 0.18.0, `make parity-python` →
`parity/.venv/lib/python3.12/site-packages/voqalize/sdk/{voice,gemini,openai,_portable}.py`)
is the spec for behaviour, `~/Desktop/voqalize/worktrees/phase4-plan.md` the
plan; this file only says who owns what, how the parts meet, and the mapping
rules the skeleton chose.

Rules for every builder (as in phases 1 and 3):

- Do not change an exported name, type or signature without asking: the
  parity bench (`make check`) and the other builders depend on them. Adding
  an exported name means a `surface.yaml` entry (and asking first).
- Stub bodies are `panic("voqalize: not implemented")`. Replace them; leave
  no reachable panic. Unexported state is yours to add (each stub struct says
  whose the rest of its state is).
- No sleeps in tests, `-race`. Time comes from `internal/clock` (VoiceCore
  takes it unexported: give `VoiceCore` an unexported clock field, set to the
  real clock by `New` and to `clock.Fake` by in-package tests and the
  export_test hooks); the model and the tools are scripted.
- No new dependency beyond `google.golang.org/genai` (v1.82.0) and
  `github.com/openai/openai-go/v4` (v4.7.0), both already in go.mod. Do not
  import `golang.org/x/text` (it is in the module graph, indirectly). `go 1.26`
  stays the floor.
- No real network call in any test: scripted clients only (section 5).
- Log with `log/slog` (`slog.Default()`, the `...Context` forms with the
  hook's ctx, so `voqalize.WithSession` fields show) where Python logs with
  loguru, same level and the same text; Python's `{!r}` is
  `internal/pyunicode.Repr` / `internal/pystr`.

## Who owns what

| Builder | Owns (files) | Ports (Python tests in `tests/unit`) |
|---|---|---|
| VC voice core | `voice/*.go` (all bodies: `core.go`, `tool.go`, `model.go`), new unexported files under `voice/`, `internal/callguard` (new functions only, see 4), `internal/voicehook` (body; already working) and the `*voice.VoiceCore` renderer | `test_voice_core.py`, `test_portable_tools.py`, `test_turn_steps.py`, `test_gemini_leaked_call.py` (the guard and retry rules are the core's: port them against an in-package fake Provider whose parts mirror Gemini's) |
| GM gemini | `gemini/*.go` (bodies, the unexported provider type, the `*GeminiBrain` renderer) | `test_gemini_turn.py`, `test_gemini_heard_truth.py`, `test_gemini_thinking.py`, `test_flat_parameters.py` |
| OA openai | `openai/*.go` (bodies, the unexported `turn`/`request`/provider types, the `*OpenAIBrain` renderer) | `test_openai_brain.py` |
| BL bench | layer 5 under `parity/` (script format, Python runner over `tests/contract/engines.py`-style scripted clients plus a Python OpenAI engine, Go runner, report section — the report already prints a "Layer 5 … not started" row —, `parity/CONTRACT.md` section, Makefile target) | `tests/contract/test_brain_contract.py` (21 tests, 9 clauses) as shared scripts |

For a Python test that cannot apply in Go, write the reason in the Go test
file as a comment naming it (`// test_x: not ported: <reason>`): gate 3
counts each Python test as ported or reasoned. `test_*_interactions_*` and
`test_litellm_brain.py` are not in Go (D1): no port, no reason needed.

GM and OA build against VC's stubs: their tests that run a turn fail until
VC lands on the integration branch. Test your own half (request building,
stream parsing, the Provider methods, the renderer) directly in-package
meanwhile; the turn-level ports pass after integration.

Shared files: `parity/surface.yaml` (whoever adds a name; the skeleton lists
every name), `Makefile` (BL only), `internal/callguard` (VC adds; GN's
existing functions stay as they are: Stage depends on them).

## 1. The packages and the mapping rules

| Python | Go | Builder |
|---|---|---|
| `voice.py` (ModelPart, ModelUsage, ModelChunk, ToolChoice, TOOL_BUDGET_MS, needs_result_now, VoiceCore, _RETRY_TEXT) | `voice/model.go`, `voice/tool.go`, `voice/core.go` | VC |
| `voice.py` "The provider layer" (`_new_user_turn` … `_model_stream`) | `voice/provider.go`: the `Provider[M, R]` interface | — (fixed) |
| `voice._CALL_HEADS`, `_looks_like_call`, `_SPOKEN_CALL`, `_tail_start`, `_may_open_spoken_call`, `_Unit`, `_Clock`, `_Tally`, `_log_turn` | `internal/callguard` (the guard) and unexported VoiceCore state | VC |
| `_portable.Tool`, `declare`, `_schema`, `arguments`, `output` | `voice.Tool`, `voice.NewTool`, `Tool.Call` (and OA's own `arguments`/`output`) | VC (Tool), OA |
| `_portable.Turn`, `Request`, `PortableBrain` hooks | unexported types of package `openai` | OA |
| `gemini.py` | `gemini/gemini.go` + an unexported provider | GM |
| `openai.py` | `openai/openai.go` + an unexported provider | OA |

Mapping rules (also in `voice/doc.go` for users):

- **A brain is not a subclass.** A layer's brain is built by `gemini.New(models,
  gemini.Options{…})` / `openai.New(&client.Responses, openai.Options{…})`.
  `Options.Tools func() []voice.Tool` is Python's `tools` property, read once
  per turn (Python test "tools is read once per turn"). A user's brain embeds
  `*gemini.GeminiBrain` and defines the hooks it changes; it calls the
  embedded brain's hook where Python calls `super()`.
- **The brain types forward, they do not embed.** `GeminiBrain` and
  `OpenAIBrain` hold an unexported `*voice.VoiceCore[...]` and declare every
  Brain hook and accessor themselves (one line each, forwarding), because
  `gosurface` lists a promoted method at the type that declares it: embedding
  `*voice.VoiceCore` would list `GeminiBrain.Greet` nowhere. Their methods
  are exactly Python's members of the class (plus `SetSystemInstruction`).
- **Defaults.** Python keyword arguments are option fields; 0 means Python's
  default: `MaxToolHops` 0 is 6 (`voice.DefaultMaxToolHops`), a negative value
  is Python's `max_tool_hops=0` (the precedent: `wire` backoffs);
  `NoReportSteps` false is `report_steps=True`; `gemini.Options.Model` ""
  is `gemini.DefaultModel`, `Thinking` nil is `gemini.VoiceThinking`;
  `openai.Options.Reasoning` "" is `reasoning=None`. Constants and default
  values are final and equal Python's: `ToolBudget` 20 ms, `RetryText`,
  `DefaultModel` ($VOQAL_GEMINI_MODEL, else "gemini-3.5-flash"),
  `VoiceThinking` (ThinkingLevel MINIMAL), provider names "google"/"openai".
- **Literals** are named string types with one constant per value
  (`PartKind`: `KindText`…; `ChoiceMode`: `ChoiceAuto`…); a zero
  `ToolChoice.Mode` reads as auto.
- **None** is a pointer (`ModelUsage` counts `*int64`, `ModelChunk.Usage`),
  or "" where "" is never a real value (`ToolChoice.Name`).
- **Speech** goes to the `voqalize.Speaker` the hook was given (D2):
  `Respond(ctx, s, out)`, `RespondWith(ctx, s, out, tools)`,
  `SayLine(out, line, voice.SayLineOptions{Remember})`. Stage composes:
  `b.GeminiBrain.OnUserMessage(ctx, s, msg, b.stage.Cued(out))`.
- **Errors.** Python raises → Go returns (`AppendToContext`'s ValueError, a
  stream's RuntimeError). A model stream error or a Speaker error ends the
  turn after Python's `finally` clean-up and is returned from Respond.

## 2. The Provider seam

`voice.New[M comparable, R any](p Provider[M, R], opts Options)` builds the
core over one provider. Each layer has an unexported provider type
implementing `Provider` and holding a back-pointer to its core (it needs
`core.InvokeTool` in `Run`):

```go
b := &GeminiBrain{}
p := &provider{models: models, config: …}
b.core = voice.New[*genai.Content, *genai.GenerateContentConfig](p, voice.Options{
	Model: model, ProviderName: "google", MaxToolHops: opts.MaxToolHops,
	NoReportSteps: opts.NoReportSteps, Tools: opts.Tools,
})
p.core = b.core
```

| Python hook | Go | Gemini (GM) | OpenAI (OA) |
|---|---|---|---|
| `_new_user_turn(text)` | `NewUserTurn(text) M` | `&genai.Content{Role: "user", Parts: [{Text}]}` | `&turn{role: "user", parts: [text part]}` |
| `_new_model_turn(parts)` | `NewModelTurn([]any) M` | role "model" | role "model" |
| `_new_results_turn()` | `NewResultsTurn() M` | role "user", no parts | role "results" |
| `_retry_note_turn()` | `RetryNoteTurn() M` | one shared note Content (Python's `_RETRY_NOTE`) | `NewUserTurn(voice.RetryText)` |
| `_turn_parts` / `_set_turn_parts` | `TurnParts(M) []any` / `SetTurnParts(M, []any)` | `[]*genai.Part` ↔ `[]any` | OA's part pointers |
| `_new_text_part` / `_part_text` / `_set_part_text` | same names | `*genai.Part.Text` | `{"type": "text"}` part |
| `_part_is_thought` / `_part_is_call` | same names | `Part.Thought` / `Part.FunctionCall != nil` | type reasoning / function_call |
| `_turn_request(tools)` | `TurnRequest(tools []Tool, choice ToolChoice) R` | config with the tools declared, AFC off, ToolConfig NONE / ANY+allowed name | declared tools + choice |
| `_answer_now_request(r)` | `AnswerNowRequest(R) R` | ToolConfig mode NONE | choice none |
| `_request_tools(r)` | `RequestTools(R) map[string]Tool` | by declared name | by declared name |
| `_call_name(call)` | `CallName(any) string` | `FunctionCall.Name` | the call's name |
| `_run(tool, call)` | `Run(ctx, s, *Tool, call any) any` | `FunctionResponse` part (id, name, response) | `function_call_output` part |
| `_model_stream(contents, r)` | `ModelStream(ctx, []M, R) iter.Seq2[ModelChunk, error]` | `Models.GenerateContentStream` | `Responses.NewStreaming` |
| `self._history.append(c)` (layer) | `VoiceCore.AppendTurn(M)` | `AppendToContext` | — |
| `self._invoke_tool(…)` | `VoiceCore.InvokeTool(ctx, *Tool, name, run) map[string]any` | in Run | in Run |

Identity: Python compares turns and parts with `is`. Go compares with `==`,
so **M and every part and call value must be pointers** (`*genai.Content`,
`*genai.Part`, `*genai.FunctionCall`; OA uses pointer parts, never maps).
`Provider` requires `M comparable`; a map part would panic on `==`.

Locking: the core holds its lock while it calls the context methods
(`NewUserTurn` … `PartIsCall`, `TurnRequest`, `AnswerNowRequest`,
`RequestTools`, `CallName`): they must not call back into the core. It calls
`ModelStream` and `Run` without the lock (a tool may call `AppendNote`; a
finalize may land while the stream is read). `ModelStream` must not keep or
change `contents` (a copy of the history taken under the lock), and must
copy what it sends if the SDK could read it after returning (Python's
`copy.deepcopy` in the fake is the reminder: the core keeps editing its
history).

## 3. How VoiceCore drives a provider turn (VC)

`RespondWith` is `_respond_turn`, statement for statement:

1. `tools := c.Tools()` once; `config := p.TurnRequest(tools, choice)`;
   `toolMap := p.RequestTools(config)`.
2. Loop: `contents` = history (+ `p.RetryNoteTurn()` on the retry's request
   only, never stored); hops++; at `followups == maxToolHops` (after
   resolving 0 → 6, negative → 0) log Python's warning and use
   `p.AnswerNowRequest(config)`.
3. Range over `p.ModelStream(ctx, contents, request)`: first chunk marks
   open and the hop's first output; the last non-nil `Usage` is the hop's.
   For each part: open a unit lazily (`p.NewModelTurn(nil)` appended to
   history); a `KindCall` part first flushes speech before it (Start/Chunk on
   `out`), then is added to the unit, runs (`p.Run`), is filed directly after
   the unit's turn by identity (`p.NewResultsTurn()` inserted once per unit),
   reported as a `tool` step, counted, and marks `awaited` when the tool is
   `NeedsResultNow`; other parts are added to the unit and a `KindText`
   part's text goes through the unit's release (the leaked-call guard).
   `Finished` settles the unit (`Malformed` too) and closes it.
4. After each hop (Python's inner `finally`): report a `model` step (name =
   model, provider = `ProviderName`, first output, `Usage.Counts()`), and
   close a unit the stream left open (a Start with no End is a wire
   violation).
5. Stranded (a call written as text or malformed, nothing real called): retry
   once with the note, then give up (Python's two warnings). Otherwise stop
   unless `awaited` and hops remain.
6. Clean-up (Python's outer `finally`, also on a barge-in): a call whose tool
   never returned (`running`) leaves the context; a unit still held
   (`leaked != false`) is stripped; one `turn:` log line.

Barge-in: Python's GeneratorExit is ctx cancellation here. A Speaker call
returns the turn context's error; `ModelStream` stops on ctx; a tool returning
after ctx was cancelled counts as Python's cancelled tool (no response filed,
the call is dropped) — check `ctx.Err()` after `Run` before filing. A
`SpeechStart`'s unit is enqueued for its finalize only after `out.Start()`
succeeded (Python's "only once the start has been taken").

Heard truth: `OnFinalize` pops the oldest awaiting unit (FIFO, as Python; the
speech id is not used) and reconciles it to `fin.Heard`; with nothing
awaiting, a non-empty `Heard` is the greeting, appended as a model turn.
`_strip`, `_unsay`, `_reconcile`, `_drop_unanswered` as written.

Call guard: reuse `internal/callguard.LooksLikeCall` (Python's
`_looks_like_call`) unchanged. `_Unit._scan` needs where `_SPOKEN_CALL`
matches from a start position with one character of look-behind, and
`_tail_start` / `_may_open_spoken_call`: add them to `internal/callguard` as
new functions (e.g. `SpokenCallIndex(text string, start int) int` in code
points, `TailStart(text string, start int) int`) next to GN's, sharing its
tables; keep `SpokenCall` and `LooksLikeCall` as they are. Positions are code
points, as Python's `len` counts.

Steps: `_report` → `s.ReportStep(voqalize.TurnStep{Kind, Name, Provider,
Duration, FirstOutput, Counts}, nil)` only when `!opts.NoReportSteps &&
s.CanReportSteps()`; an error is logged (Python's `logger.exception`), never
returned. `Duration`/`FirstOutput` from the core's clock, rounded to whole
ms as Python's `round` (half to even) then as `time.Duration`. Counts convert
`int64` → `uint64` (a provider never reports a negative count; a negative
one is logged and left out).

Tools: `InvokeTool` times `run` against `ToolBudget`, recovers a panic as an
error, logs Python's two warnings (`tool %s failed: %s`; `tool %s.%s took
%dms, over the %dms budget; the user waited for it`, where Python's first
`%s` is the brain's class name: Go has no subclass, so it is the layer's
brain type, "GeminiBrain" or "OpenAIBrain", taken from the `ProviderName`
("google" → GeminiBrain, "openai" → OpenAIBrain, else "VoiceCore"); logs are
not compared by the bench), and returns `{"result": v}` / `{"error": …}`. `NewTool[A, R]` builds `Parameters` as Python's
`_portable._schema` does from `voqalize.JSONSchema(A)`: `$defs` inlined into
every `$ref` (the ref node's other keys kept on top), top-level `title`
removed, `properties` set to `{}` when absent; `A = struct{}` gives
`{"type": "object", "properties": {}, "additionalProperties": false}`.
`Fn`/`Call` decode the arguments into A as pydantic validates (wrong JSON
type, missing required field, value outside a `JSONSchemaEnum` or a `limits` tag are errors;
unknown keys ignored; `nil`/empty is `{}`), and keep `Args = *new(A)`,
`Result = *new(R)`.

## 4. The layers (GM, OA)

GM, Gemini's half (`gemini.py`):

- Request: `GenerateContentConfig{SystemInstruction: user Content of the
  prompt, ThinkingConfig: opts.Thinking or &VoiceThinking}`; with tools, each
  declared and `AutomaticFunctionCalling{Disable: true}`. Python hands
  google-genai the bound methods, and google-genai declares each with
  `FunctionDeclaration.from_callable(use_json_schema=True)`: `name`,
  `description` (the docstring), `parameters_json_schema` =
  `{"type": "object", "properties": {"args": <the model's own schema, title
  and description kept>}, "required": ["args"]}` and `response_json_schema`
  from the return annotation (`{"type": "string"}` for `-> str`); a method
  with no parameter declares no parameters and no response schema. GM
  reproduces that from `Tool.Args` / `Tool.Result` (`voqalize.JSONSchema`),
  naming the one parameter `args` (Go has no parameter names; every Voqalize
  example names it `args`), and unwraps `{"args": {...}}` before `Tool.Call`.
  Whole-number floats in a call's args go back to integers
  (`convert_number_values_for_dict_function_call_args`). Verify the exact
  JSON against Python with `parity/.venv` (a probe of `from_callable`).
- Stream: per chunk, every candidate's parts verbatim (`*genai.Part`, so thought
  signatures survive); `_model_part` kinds; `finished` = any candidate has a
  finish reason; `malformed` = finish reason `MALFORMED_FUNCTION_CALL` or
  `MALFORMED_RESPONSE`; usage per `_usage` (a missing cached/thoughts count
  is 0 once the prompt count is reported).
- `AppendToContext` refuses a role other than "user" with Python's message.
- `SystemInstruction`/`SetSystemInstruction`: the config's system instruction
  (Python's `model_copy(update=…)`: the old config is never mutated).

OA, OpenAI's half (`openai.py` + `_portable.py`):

- Context: unexported `turn{role, parts}` with pointer parts mirroring
  Python's dicts (`text`, `reasoning` kept as it came — raw JSON of the
  item, `status` dropped —, `function_call`, `function_call_output`).
- Request: `responses.ResponseNewParams` = Python's `_arguments`: model,
  instructions, input (`_input`: user text, assistant runs of text, reasoning
  only ahead of something it produced, calls, outputs), `stream`, `store:
  false`, tools `{type: function, name, description, parameters: Tool.Parameters,
  strict: false}` + `tool_choice` (`_choice`) when there are tools, and
  reasoning `{effort}` + `include: ["reasoning.encrypted_content"]` when
  `Reasoning` is set; then `opts.RequestOptions` passed to `NewStreaming`.
- Stream: `response.output_text.delta` / `response.refusal.delta` → text;
  `response.output_item.done` function_call → call, reasoning → thought;
  `response.completed` / `response.incomplete` → finished + usage (output
  minus reasoning); `response.failed` and `error` → an error ending the
  stream with Python's message.
- `Run`: `arguments` (JSON object or error), `Tool.Call` against the declared
  tool of that name, `output` = the response as JSON text (`to_json(…,
  fallback=str)`; Go: `encoding/json`, documenting any residue).

## 5. The scripted-client seam

Python's tests stand in for the SDK client one level below the brain
(`client.aio.models.generate_content_stream`, `client.responses.create`),
record every request, and replay scripted events. Go mirrors that exactly:

- `gemini.Models` — `GenerateContentStream(ctx, model, contents, config)
  iter.Seq2[*genai.GenerateContentResponse, error]`; `client.Models`
  satisfies it. A fake records `(model, contents, config)` (deep-copied:
  marshal to JSON at call time) and yields `*genai.GenerateContentResponse`
  values built directly (plain structs), as `engines.py`'s `_GeminiModels`
  does (one hop per request; under `FunctionCallingConfigMode NONE` it drops
  the hop's calls; a final chunk with `FinishReason STOP`).
- `openai.Responses` — `NewStreaming(ctx, params, opts...)
  *ssestream.Stream[responses.ResponseStreamEventUnion]`; `&client.Responses`
  satisfies it. openai-go's event unions decode from JSON, so a fake returns
  `ssestream.NewStream[responses.ResponseStreamEventUnion](dec, nil)` over a
  small `ssestream.Decoder` that yields each scripted event as
  `ssestream.Event{Type: <type>, Data: <event JSON>}`. It records `params`
  (marshalled to JSON: `ResponseNewParams` marshals to the request body) and
  the options.
- Either brain can also run on a real client pointed at an
  `httptest`/`http.RoundTripper` (genai `ClientConfig{HTTPClient, HTTPOptions:
  {BaseURL}}`; openai `option.WithHTTPClient`, `option.WithBaseURL`) serving
  SSE, when a test wants the HTTP body itself. The interface is the bench's
  seam; the transport is optional.
- Context: `internal/voicehook.Context(brain)` renders a brain's history in
  `engines.py`'s `Engine.context` lines (each package registers a renderer
  in `init`). The parity module may import it (its module path is under the
  SDK's, so `internal` is visible).

BL, layer 5: one script per contract test (hops of `Say`/`Call`, tool
behaviour, finalizes, user messages), run by a Python runner on Python's
GeminiBrain and OpenAIBrain with the scripted clients above (Python's
contract engines cover Gemini and interactions only: BL adds an OpenAI engine
on `client.responses`, as `test_openai_brain.py` fakes it) and by a Go runner
on Go's two brains. Compare, Python as reference: the frames sent to
Voqalize (speech units, ids, text, TurnSteps with times normalised), tool
calls with arguments in order, the context lines, and each model request
normalised to JSON (Gemini: contents + config tools/tool_config/thinking;
OpenAI: input + tools + tool_choice). Drive brains through
`voqalize.RunSession` over an in-memory channel (as layer 3 does) so frames
are real; `engines.py`'s `speak`/`silent_call` (which write internals) become
hops in the scripts. The bench uses a fake clock for step durations or
normalises them.

## 6. Decisions the skeleton took (open to the owner)

See the phase-4 skeleton report; each is reversible before builders start:
`go_only interfaces` report rule for `voice.Provider`; forwarding instead of
embedding; `NewTool[A, R]` panicking on a bad A (as `regexp.MustCompile`, the
MCP Go SDK's `AddTool`); `Tool.Args`/`Tool.Result`; the `args` parameter name
on Gemini; `MaxToolHops` negative = Python's 0; `RequestOptions` for
Python's `options`; FIFO finalize matching.

## 7. Differences from Python

Accepted differences, each read and kept; they are what a release note lists
for phase 4. The package docs (`voice`, `gemini`, `openai`) say the same.

The voice core (both layers):

- Turns that run side by side (a new message while the last turn still
  speaks) interleave their frames and TurnSteps in an order that varies run to
  run; Python's event loop fixes one. Each turn's own frames and steps keep
  their order. Accepted since phase 2.
- A barge-in cancels the turn's ctx, so it cannot stop a tool that ignores ctx:
  the tool runs to its end (Python cancels the coroutine at its next await).
  The call still leaves the context, as in Python.
- An integer tool argument beyond int64 is refused as a bad argument; Python's
  int has no bound.
- A tool result that is a map reaches the model with its keys sorted (Go maps
  have no order); a struct keeps its field order.
- A type with a `JSONSchemaEnum` method is a Literal in a tool, an Enum in an
  app event.
- A `default`, `default_factory` or `limits` tag that cannot be read is an error
  in an argument type and passed over in a result type. A default that contains
  itself is an error.
- Finalizes are matched by socket after a redial (`ForgetUnfinalized`).
- The slow-tool warning names the layer (`GeminiBrain.<tool>`,
  `OpenAIBrain.<tool>`, `VoiceCore.<tool>` for another layer), not the brain's
  own type as Python's `type(self).__name__` does.

Gemini:

- With `FlatParams`, arguments are read by `NewTool`'s rules, not isinstance.
- Call arguments are decoded through genai's `map[string]any`: keys sorted
  (also in the error text the model reads) where Python keeps the model's
  order, `1.0` and `1` read the same, and integers beyond 2^53 come back rounded.
- A tool called without its `args` argument answers `show() missing 1 required
  positional argument: 'args'`; Python's says `Concierge.show()`.
- A zero usage count reads as not reported: genai's Go types cannot tell a 0
  from an absent count. A zero prompt or output count is left off the step; a
  zero cached or thinking count is a zero once the prompt count was reported.

Fixed to match Python in the phase-4 fix pass: a call that arrives after a
finalize took its unit out of the context (nothing of it heard, the model still
streaming) runs, files no result, reports no tool step, makes no follow-up
request and ends the turn with an error; an OpenAI argument string starting
with U+FEFF answers json.loads's `Unexpected UTF-8 BOM (decode using
utf-8-sig): line 1 column 1 (char 0)`.
