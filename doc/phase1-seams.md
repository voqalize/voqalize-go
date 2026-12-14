# Phase 1 seams

The phase-1 skeleton fixes the exported API (every phase-1 item of
`parity/surface.yaml`, with doc comments and stub bodies) and the internal
seams between the four builders. This file is the contract between them. The
Python SDK (voqalize-agent-sdk 0.18.0, `parity/.venv/lib/python3.12/site-packages/voqalize/`)
is the spec for behaviour; this file only says who owns what and how the parts
meet.

Rules for every builder:

- Do not change an exported name, type or signature without asking: the
  parity bench (`make check`) and the other builders depend on them. Adding
  an exported name means a `surface.yaml` entry (and asking first).
- Stub bodies are `panic("voqalize: not implemented")`. Replace them; do not
  leave a reachable panic.
- No sleeps in tests: waits run on `internal/clock` (below), tests use
  `clock.Fake`.
- Keep internals in `internal/...` or unexported. `gosurface` fails when an
  exported item names an unexported or internal type.

## Who owns what

| Builder | Owns | Uses |
|---|---|---|
| W (wire) | `wire/` bodies (`WireSerializer`, `JSON`, `NewJSON`), `internal/pyjson`, `internal/golden` (`TestGoldenResults`) | `internal/framespb` |
| C (core) | root package bodies (`Session`, the Speaker implementation, the brain adapter, `RunSession`, `Handler`, `ActionPayload`), `internal/runner` | `wire`, `internal/pyjson` (via `wire.NewJSON`), `internal/brainjwt` via `VerifyToken`, `internal/clock` |
| A (auth) | `VerifyToken`, `internal/brainjwt` (`KeyID`, `Mint`, `Verify`) | `github.com/golang-jwt/jwt/v5` |
| K (conformance) | `conformance/` bodies, `cmd/voqalize` | everything above, `internal/brainjwt.Mint`, `internal/clock` |

Allowed new dependencies of the root module: `github.com/coder/websocket`
(C: `Handler`; K: `DirectConnection`, `BrainServer`) and
`github.com/golang-jwt/jwt/v5` (A). Nothing else without asking.

## 1. `wire.Frame` and how the codec dispatches

`wire.Frame` is a sealed interface (`isFrame()` unexported). Its members are
the sixteen frame structs, always as pointers: `*SessionStartFrame`,
`*UserMessageFrame`, `*UserIdleFrame`, `*InterruptionFrame`,
`*FinalizeFrame`, `*SpeechStartFrame`, `*SpeechChunkFrame`, `*SpeechEndFrame`,
`*SpeechCancelFrame`, `*TurnStepFrame`, `*ConfigureFrame` (=
`*ConfigureRequest`, an alias), `*ResponseFrame`, `*RTVIFrame`, `*EndFrame`,
`*CancelFrame`, `*ErrorFrame`. Everyone dispatches with a type switch over
these pointer types.

`WireSerializer` (zero value, stateless, concurrency-safe):

- `Serialize(f)`: a type switch to one encoder per frame type, filling an
  `framespb.Envelope`, then `proto.MarshalOptions{Deterministic: true}`.
  `nil` or an unknown type is `*UnsupportedFrameError`; a value the wire
  cannot carry (a duration below 0 or above `math.MaxUint32` ms, an unknown
  `ErrorCode`/`RTVIType`/`Capability` value, JSON that `json.loads` refuses)
  is `*MalformedFrameError`.
- `Deserialize(b)`: strict, as Python's `deserialize`: no body or an unknown
  body is `*MalformedFrameError`, never `(nil, nil)`.
- `DeserializeMessage(b)`: lenient, as Python's `deserialize_message`: an
  envelope with no known body returns `(nil, nil)` (logged with `log/slog`);
  corrupt bytes still error.
- Every decode failure is a `*MalformedFrameError` (cause in `Unwrap`), as
  Python wraps every decoder exception.

Mapping rules the codec implements (see `wire/doc.go`): ids are `uint64`
(golden cases use 2^64-1); `level` and `wire_version` are `uint32`; `X | None`
fields are pointers; `*_ms` fields are `time.Duration` sent as whole
milliseconds (truncated toward zero); deprecated catalog enums
(`tts.voice`, `tts.language`, `stt.language`, `stt.language_tag`) are read and
turned into their id/tag strings using the `voice_id`/`iso_code` options in
the `framespb` descriptor (as Python reads them from its descriptor), never
written; `STTConfig` encodes only `languages` (`Language` alone becomes a
one-element list) and decodes with both `Language` and `Languages` filled;
`ErrorCode` numbers this build does not know decode to `ErrorCodeUnknown`;
`ResponseFrame.Code` is nil for `ERROR_CODE_UNSPECIFIED`; an unknown
`Capability` number is dropped; an unknown RTVI type number is
`*MalformedFrameError`; `CancelFrame.Reason` `""` on the wire decodes to nil.
Go does not apply Python's non-zero constructor defaults (`wire_version 3`,
`level 1`, `accepted True`, `code INTERNAL`, `type SERVER_MESSAGE`); code
that builds frames sets them.

## 2. JSON payloads: `wire.JSON` and `internal/pyjson`

`SessionStartFrame.Init` and `RTVIFrame.Data` are `wire.JSON`, a `[]byte`
holding JSON text, because Python round-trips them through `json.loads` /
`json.dumps` and the bytes on the wire must match Python's.

- Canonical form = the bytes Python's `json.dumps` (default settings) writes.
  Decoding stores the canonical form (`pyjson.Canonical` of the wire string);
  `NewJSON(v)` produces it (`pyjson.Marshal`); `Serialize` re-canonicalizes
  whatever it is given (so `wire.JSON(raw)` from a user is fine), failing on
  text `json.loads` refuses.
- `Init`: nil encodes as `{}`; `""` on the wire decodes as `{}` (Python's
  `json.loads(m.init) if m.init else {}`). `Data`: nil encodes as `null`; `""`
  on the wire decodes as nil (Python's `None`).
- `internal/pyjson` reads like `json.loads` (duplicate keys: first position,
  last value; `NaN`/`Infinity`/`-Infinity`; big integers; lone surrogates) and
  writes like `json.dumps` (`", "`/`": "`, `ensure_ascii`, float `repr`). Its
  ordered tree (`nil`, `bool`, `pyjson.Number`, `string`, `[]any`,
  `pyjson.Object`) is what `internal/golden` renders in the expect convention
  and what the conformance kit compares when it must keep key order. It is
  internal: the public surface is only `wire.JSON`, `wire.NewJSON`,
  `JSON.Decode` (encoding/json into the caller's types), `String`,
  `MarshalJSON`, `UnmarshalJSON`.
- `voqalize.ActionPayload(a)` is `wire.NewJSON(a)` after checking that `a` is
  a struct or pointer to one. The action's wire name is computed in the root
  package (unexported helper): an `ActionName() string` method if the type has
  one, else the type name in snake_case with Python's two regexes
  (`(.)([A-Z][a-z]+)` then `([a-z0-9])([A-Z])`, lowercased). `Session.Dispatch`
  sends `{"command": name, "payload": payload}` built as a `pyjson.Object` so
  the key order is Python's.

## 3. Runner ↔ Session ↔ Speaker

```
Channel (bytes) ──runner.Codec──▶ FrameConn ──runner.Serve──▶ Runner (lanes, one consumer)
                                                                 │ HandleFrame / SettleResponse / Close
                                                                 ▼
                                             root: brainAdapter (unexported) ──▶ Brain hooks
                                                   │ owns *Session, turns, watermark
                                                   ▼
                                             Session / speaker ──Emitter.Send──▶ Runner out-lanes ──▶ writer
```

`internal/runner` (C) is the Python `engine` and `serve_channel`, and knows
frames, not brains:

- `Emitter{ Send(wire.Frame) }`: never blocks; the runner implements it.
- `Adapter{ HandleFrame(ctx, f); SettleResponse(*wire.ResponseFrame); Close(ctx) }`:
  the brain side. `HandleFrame` gets every inbound frame but Response, from
  one goroutine, priority lane first, plus the runner's congestion
  `ErrorFrame`s (code `overload`, non-fatal, one per episode per direction).
  `SettleResponse` is called from the reader and must not block.
- `Factory func(Emitter) Adapter`, `Options{BulkMax, PriorityMax}`, `New`,
  `Enqueue`, `Send`, `Ready`, `PopOut`, `Run`, `Done`, `IsPriority`,
  `IsDroppable`, as documented in `internal/runner/runner.go`.
- `ByteConn` has `voqalize.Channel`'s method set; `Codec(ByteConn) FrameConn`
  plugs in `wire.WireSerializer`; `Serve(ctx, FrameConn, Factory, Options)`
  runs reader + writer + consumer. Tests of the runner use an in-memory
  `FrameConn` and need no codec, so C does not wait for W.

The root package (C) holds the rest, unexported:

- the brain adapter (Python `_BrainAdapter`) implements `runner.Adapter`: it
  builds the `*Session` on SessionStart, checks the wire version (fatal
  `ErrorFrame` `wire_version`, then End), runs `SessionStarter` then
  `Greeter` (a failure: fatal `ErrorFrame` `internal`, then End), starts one
  goroutine per turn with a context the watermark cancels, routes Finalize
  (settle first, then `Finalizer`), RTVI (`RTVIHandler` on its own goroutine),
  Error (`ErrorHandler`), and runs `SessionEnder` in `Close`;
- `*Session` holds the `runner.Emitter`, the speech-id and request-id
  sequences, open/settled/cancelled units (64 settled kept) and the
  `CancelSpeech` waiters (bounded by `RequestTimeout` on a `clock.Clock`);
- the Speaker given to a speaking hook is per turn: `Start` mints the id
  (positive, increasing per session; `int64` in the brain API, converted to
  the wire's `uint64`) and sends `SpeechStartFrame{SpeechID, TurnID}`;
  `Chunk`/`End` emit synchronously, so each returns after the SDK consumed
  it; after the turn's context is cancelled they return its error; after
  `CancelSpeech` they drop silently (Python `_withhold_end` rules); an open
  unit left by a returning or failing hook is closed with `SpeechEndFrame`;
  `Start` inside an open unit returns 0 and poisons the turn (the next call
  returns `*WireError`).
- `RunSession` = verify (A's `VerifyToken`), `ExpectAgent` check, warn once
  when `ExpectAgent` is empty, call the `BrainFactory` with the `Identity`,
  then `runner.Serve(ctx, runner.Codec(ch), factory, opts)`. `Handler`
  accepts the WebSocket (coder/websocket), reads `session_id` and
  `Authorization`, closes 1008 without a session id and 4000 on
  `ErrSessionRejected`, wraps the socket as a `Channel` (a text message reads
  as empty and is skipped) and calls the same code path, closing 1000 at the
  end.

Inject a `clock.Clock` or test hooks through unexported fields or
unexported constructors used by in-package tests; nothing about them is
exported.

## 4. Identity, the brain factory and tokens

- `voqalize.BrainFactory func(ctx, Identity) (Brain, error)` runs once per
  session, after the token check and before SessionStart is read.
  `Identity{AgentID}` is the verified `agent_id` claim; empty under
  `AllowUnverified`. `Session.AgentID()` returns the same value.
- `internal/brainjwt` (A) holds both halves of the token: `Verify` (what
  `VerifyToken` calls: kid-first key order, RS256, `iss` "pygato", `aud`
  "brain", required `exp`/`aud`/`iss`, `sub` == session id, `Bearer ` prefix
  in any case), `Mint` (what `conformance.MintVoqalizeToken` and the
  `ScenarioContext` call: claims `iss`, `aud`, `sub`, `kind`, `agent_id`,
  `organization_id` = `"organization_conformance"`, `iat`, `exp`, header
  `kid`), and `KeyID`. `VerifyToken` wraps every rejection with
  `ErrSessionRejected`.
- `PublicKeys()` returns the embedded production key (already implemented).
  `RunOptions.PublicKeys == nil` means those keys; a non-nil empty list with
  `AllowUnverified` false is an error, as in Python.

## 5. The conformance driver and how it records

- `VoqalizeDriver` owns one `*DirectConnection` and a reader goroutine. The
  reader decodes each payload with `WireSerializer.DeserializeMessage`
  (skipping nil frames), takes the driver's mutex, stamps the frame with the
  driver clock (`clock.Clock.Now()`), appends `Recorded{Frame, At}` to the
  log in arrival order, routes it (speech units into `TurnObs`/`SpeechObs`,
  RTVI, errors, steps, configure requests answered per `Reject`,
  `RejectCodes`, `Withhold`, SpeechCancel cut per `HeardOnCancel`), and wakes
  waiters (a condition the waits select on together with clock timers). The
  log holds brain→Voqalize frames only, as Python's does.
- Accessors (`Log`, `RTVI`, `UICommands`, `Errors`, `Requests`, `Cancels`,
  `Steps`, `Turns`) return copies taken under the mutex. The configuration
  fields are read under the same mutex, so a scenario may set them between
  driver calls.
- Waits are soft, as in Python's `_wait_for`/`_quiesce`: a timeout returns
  what was seen. Times are `time.Duration`; `0` means the default.
- Layer-4 traces (Python vs Go, frames both ways per scenario) are not
  recorded by the driver: the recording relay `parity/cmd/relay` sits between
  driver and brain (step 3).
- For unit tests without sockets, K may give the driver an unexported
  payload-connection interface that `*DirectConnection` satisfies.
- Report text must match Python byte for byte: `Report.Summary`,
  `ScenarioResult.Error` as `"<ClassName>: <message>"` (Go error types map to
  Python class names: `*ConformanceError` → `ConformanceError`, a timeout →
  `TimeoutError`, ...), durations printed as Python's `{ms:.0f}` (round half
  to even).
- `cmd/voqalize conformance` parses the same flags as
  `python -m voqalize.conformance` (already declared), prints
  `Report.Summary()`, exits 0 unless a scenario failed (1), 2 on usage errors
  (Python argparse's `parser.error` exit code).
- `conformance.Catalog` is filled in (names, descriptions, tags,
  `RequiresReference` from Python's CATALOG); each `Run` is a stub `scn*`
  function in `conformance/catalog.go`.

## 6. `internal/clock`

`Clock{Now; NewTimer}`, `Timer{C; Stop}`, `clock.Real`, and `clock.Fake`
(`NewFake`, `Advance`, `Pending`) are implemented and tested. Use them for
every timeout in the runner, the Session (`CancelSpeech`) and the driver
(timeouts, quiet windows, `SpeakDelay`, timestamps). `Pending()` lets a test
wait until the code under test has started its timer before advancing.

## 7. The golden test

`internal/golden/golden_test.go` holds `TestGoldenResults`, which skips today.
W replaces the skip: read `parity/golden/frames.json` (repo root = the first
directory upward holding `parity/go.mod`), build each case's frame from
`fields` (applying Python's non-zero defaults), encode (lowercase hex), decode
`hex` strictly and leniently, render in the expect convention, and write
`parity/golden/go-results.json` only when `PARITY_WRITE_RESULTS=1`; parts
exempt as `not_in_go` in `surface.yaml` `golden:` are left out. Then commit
the file (`make parity-go-golden`).

## Open questions (owner input may be needed)

These are choices the skeleton made that the plan did not settle:

1. `Speaker.Start() (int64, error)` (orchestrator, 2026-12-14): Start inside an open unit, or after the turn was cut, returns an error; a wrapping Speaker can fail too.
2. Brain ids are `int64` (`Speaker.Start`, `Finalize.SpeechID`,
   `Session.CancelSpeech`); the wire structs use the protobuf `uint64`.
3. `Greet` returns `(string, error)`, `""` = silent; `OnSessionEnd` returns
   an error that is only logged.
4. Python `T | None` maps to `*T` on the wire types and `RequestRejected.Code`,
   but `Session.AgentID()`, `ScenarioResult.Error/Traceback/SkipReason` and
   close codes use `""`/0 for None.
5. `RunSession(ctx, ch, newBrain, RunOptions{SessionID, Token, ...})` and
   `Handler(newBrain, HandlerOptions{...})`: two option structs.
6. `Identity` carries only `AgentID` (not the session id).
7. `Action` is `any` (a struct with an optional `ActionName()`), checked at
   run time by `ActionPayload`.
8. `WireSerializer` keeps Python's method names (`Serialize`, `Deserialize`,
   `DeserializeMessage`) from `surface.yaml` rather than the plan's
   `Encode`/`Decode`/`DecodeLenient`.
9. Driver keyword arguments became option structs with inverted booleans
   (`NoFinalize`, `NoWaitForSpeech`, `NoAuth`) so zero values are the defaults.
10. The CLI entries in `surface.yaml` stay `pending`: `gosurface` does not
    list Go CLI commands or flags, so they cannot be marked same yet.
