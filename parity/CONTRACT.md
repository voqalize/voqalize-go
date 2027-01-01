# Parity bench formats

The parity bench proves the Go SDK matches the Python SDK, which is always the
reference. This file defines every file the bench reads or writes. The Python
release the bench compares against is pinned in `parity/PIN`
(`voqalize-agent-sdk==0.19.0`); the wire definition is
`proto/voqalize/frames/frames.proto` from the matching voqalize tag
(`proto/PIN`).

| File | Written by | Committed |
|---|---|---|
| `parity/surface/python.json` | `parity/python/surface.py` (`make parity-python`) | yes |
| `parity/golden/frames.json` | `parity/python/golden.py` (`make parity-python`) | yes |
| `parity/surface/go.json` | `parity/cmd/gosurface` (`make parity-go`) | yes |
| `parity/surface.yaml` | people (and the bump PR) | yes |
| `parity/golden/go-results.json` | Go test `TestGoldenResults` (`make parity-go-golden`, from phase 1) | yes, once it exists |
| `parity/cases/*.json` | people (`cases_runner.py --record` fills `expect`) | yes |
| `parity/cases/go_differs/*.json` | Go test `TestCaseResults` with `PARITY_PIN_GO=1` (`make parity-cases-pin`), run deliberately | yes |
| `parity/cases/results/python.json` | `parity/python/cases_runner.py --write` (`make parity-cases`) | no (CI artifact) |
| `parity/cases/results/go.json` | Go test `TestCaseResults` (`make parity-cases`) | no (CI artifact) |
| `parity/stage/cases/*.json` | people (`stage_runner.py --record` fills `expect`) | yes |
| `parity/stage/cases/go_differs/*.json` | Go test `TestStageResults` with `PARITY_PIN_GO=1` (`make parity-stage-pin`), run deliberately | yes |
| `parity/stage/results/python.json` | `parity/python/stage_runner.py --write` (`make parity-stage`) | no (CI artifact) |
| `parity/stage/results/go.json` | Go test `TestStageResults` in `parity/internal/stagecases` (`make parity-stage`) | no (CI artifact) |
| `parity/contract/*.json` | people | yes |
| `parity/contract/go_differs/*.json` | Go test `TestContractResults` with `PARITY_PIN_GO=1` (`make parity-contract-pin`), run deliberately | yes |
| `parity/contract/results/python.json` | `parity/python/contract_runner.py --write` (`make parity-contract`) | no (CI artifact) |
| `parity/contract/results/go.json` | Go test `TestContractResults` in `parity/internal/contract` (`make parity-contract`) | no (CI artifact) |
| `parity/calls/results.json`, `parity/calls/traces/` | `parity/cmd/calls` (`make parity-calls`) | no (CI artifact) |
| `parity/report.md` | `parity/cmd/report` (`make parity`) | no (CI artifact + job summary) |

`make check` regenerates the generated files (`go-results.json` too, once the
Go test exists), fails if they differ from the committed ones, runs the
layer 3 cases (`make parity-cases`), the layer 3s Stage cases (`make
parity-stage`), the layer 4 calls (`make
parity-calls`) and the layer 5 contract scripts (`make parity-contract`) when `parity/.venv` exists (it always does in CI, where `make
parity-python` creates it; without it the old results are removed and
layers 3, 3s, 4 and 5 read "not run"), then runs the report. `make parity` regenerates `go.json` before reporting, so a local run
cannot pass on a stale `go.json`. CI (`.github/workflows/parity.yml`) runs
`make check` on every pull request and on pushes to `main`.

## Surface JSON (`python.json` and `go.json`), identical schema

```json
{
  "language": "python",
  "source": "voqalize-agent-sdk 0.19.0",
  "items": [
    {"id": "voqalize.sdk.Brain.on_user_message",
     "kind": "method",
     "parent": "voqalize.sdk.Brain",
     "signature": "async (self, session: Session, message: UserMessage) -> AsyncIterator[Speech]"
    }
  ]
}
```

- `language`: `"python"` or `"go"`.
- `source`: `"voqalize-agent-sdk 0.19.0"` for Python;
  `"github.com/voqalize/voqalize-go@<git describe or 'dev'>"` for Go.
- Item fields:
  - `id` (string, unique).
  - `kind`: one of `module class interface struct function method field
    attribute constant enum enum_value exception type cli_command cli_flag`.
  - `parent`: id of the enclosing item, `null` at top level. When not null it
    must be another item's id.
  - `signature`: normalized text, `""` if n/a.
  - `value` (optional): enum/constant literal value as text; omitted otherwise.
  - `aliases` (optional, Python): other public import paths of the same name.
- No other fields: the report decodes these files strictly.
- `items` must be non-empty (empty or missing is an **input** error).
- `items` sorted by `id`; output is deterministic (same input, byte-identical
  file), 2-space indent, trailing newline.
- Python ids are the dotted import path where the name is publicly exported
  (the shortest public path; a name re-exported in several public modules is
  listed once, at its canonical module, with the other paths in `aliases`).
  An alias is not an id: `surface.yaml` keys must be the canonical id.
- Go ids: `<pkgpath-relative-to-module>.<Name>[.<Member>]`, root package
  written `voqalize`, e.g. `voqalize.Brain.OnUserMessage`, `voqalize/stage.Move`.
- `parity/cmd/gosurface` fails (exit 1, no file written) when a listed Go
  item's type refers to a type of the module that is not listed (unexported,
  or in an `internal` package): an exported function taking or returning
  it, an exported field, method, variable or constant of it, a type built
  on it, or a type-parameter constraint. Embedding such a type, or an
  exported alias of it, is fine: its members are listed where it is embedded
  or aliased. It also lists the module for `linux/amd64`, `darwin/arm64` and
  `windows/amd64` and fails, naming the differing items, unless the three
  lists are identical, so API behind a build constraint cannot hide.
- Before listing, `gosurface` reads the module tree itself, regardless of
  build constraints, and fails (naming every file or directory) when:
  - a non-test `.go` file of a listed package (not `internal`, not
    `package main`) that none of the three platforms compiles, with
    `CGO_ENABLED=0` (so: cgo files, `//go:build cgo`, custom tags such as
    `//go:build mytag` or `ignore`, other GOOS/GOARCH by tag or file name),
    declares an exported top-level name: a constant, variable, type,
    function, or a method of an exported type. A whole package no listed
    platform builds counts too. Exception: the file holds a line comment
    `//parity:platform-only <reason>` whose reason follows the reason rule
    (see `surface.yaml`); such a file's API is deliberately not listed;
  - a directory whose name starts with `_` or `.` holds `.go` files at any
    depth (Go ignores such directories, so their code is listed nowhere);
  - a directory other than `parity/` holds a `go.mod` (a nested module is a
    different module; its API would be listed nowhere).
  `testdata` directories are skipped, and `.git`.

### What Python counts as public

Modules: `voqalize.sdk`, `voqalize.sdk.wire`, `voqalize.sdk.stage`,
`voqalize.sdk.voice`, `voqalize.sdk.gemini`, `voqalize.sdk.openai`,
`voqalize.sdk.litellm`, `voqalize.sdk.gemini_interactions`,
`voqalize.sdk.actions`, `voqalize.sdk.app_events`, `voqalize.sdk.events`,
`voqalize.sdk.session`, `voqalize.sdk.brain`, `voqalize.conformance`, plus any
other non-underscore submodule found by walking the package (each module
walked is listed as kind `module`).

- Module public names = `__all__` if defined, else names not starting with `_`
  that are defined in that module (not imported).
- Documented names: module-level names the public docs use in code although no
  `__all__` exports them are public too. They are an explicit, commented
  allowlist in `surface.py` (`DOCUMENTED`), each with its doc citation; today
  `voqalize.sdk.brain.REQUEST_TIMEOUT_S` (reference/brain.md:264,288).
- Reachability: every SDK class or type alias reachable from a listed item is
  listed too, even when no `__all__` exports it and even when it is private
  (`_`-prefixed class or module). Reachable means named in a listed signature
  (parameter or return type), field type, property type, base class, type
  alias value, or the type of a listed constant. It is a fixed-point walk:
  listing a class lists its members, which can reach more. Such an item's id is
  its defining module plus qualified name (`voqalize.sdk.stage.spec.Reaction`);
  its module is listed as kind `module` when it was not already, together with
  the functions that module's `__all__` exports and no other path lists
  (`voqalize.sdk._portable.declare`). A plain
  module-level alias (`Scalar = Literal[...]`) is found from the annotation
  source, since the runtime annotation holds only its expansion. `surface.py`
  prints what the walk added.
- Class members: public methods (incl. async, classmethod, staticmethod,
  properties), dataclass/pydantic fields with type and default, enum members
  with values. Exclude `_`-prefixed members and members inherited unchanged
  from stdlib/pydantic/Enum bases, except:
  - container and operator protocols an SDK class defines (`__getitem__`,
    `__contains__`, `__iter__`, `__len__`, `__add__`, `__call__`, context
    managers, ...; the set is `PROTOCOL_DUNDERS`), listed as kind `method`;
  - `__str__` and `__repr__` written in the SDK's own source (not those
    `dataclass` or pydantic generate), listed as kind `method`
    (`stage.check.Finding.__str__`);
  - provider-layer hooks: the `_`-prefixed methods `VoiceCore` defines under
    its "The provider layer" comment (sdk/voice.py), which a provider layer
    implements. All of them are listed under `VoiceCore`; under a subclass,
    those it or an SDK base below `VoiceCore` overrides;
  - provider-layer helpers: what a provider layer (an SDK module defining a
    `VoiceCore` subclass: sdk/gemini.py, sdk/_portable.py) uses of
    sdk/voice.py beyond the hooks. The `_`-prefixed `VoiceCore` methods its
    subclasses call on `self` are listed under `VoiceCore` only, kind `method`
    (`VoiceCore._invoke_tool`); the `_`-prefixed names it imports from
    `voqalize.sdk.voice` are listed under that module by their own kind
    (`voice._RETRY_TEXT` constant, `voice._require_async` function,
    `voice._Unit` class with its members).
- Exceptions: kind `exception`.
- CLI: the `voqalize` console script and `python -m voqalize.conformance`:
  every subcommand (`cli_command`) and flag (`cli_flag`, signature =
  metavar/type/default, value = first sentence of the help text), found by
  walking the argparse parsers.

  Go's side: `gosurface` reads `cmd/voqalize` statically (`go/ast`, every
  non-test `.go` file, build constraints ignored; no such directory, no
  CLI items). The root command is `cli:voqalize` (value: first sentence of
  the package doc). Each `flag.NewFlagSet("voqalize <sub> ...", ...)`, name
  a string literal, is a command `cli:voqalize <sub> ...` whose parent is
  the name without its last word (intermediate commands with no FlagSet of
  their own are listed too) and whose value is the first sentence of the
  doc comment of the function creating it. **A CLI flag must be declared
  as `fs.<Type>Var(&v, "name", <default>, "usage")` or `fs.<Type>("name",
  <default>, "usage")` with literal args in `cmd/voqalize`**, where `fs`
  is a variable assigned `flag.NewFlagSet(...)` in the same function (or
  at package level), `<Type>` is `Bool String Int Int64 Uint Uint64
  Float64 Duration`, name and usage are string literals (or `+` of them)
  and the default is a literal (string, number, `true`/`false`, optionally
  negated). It is listed as `cli:<command> --<longest name>`, signature
  `names=<-x,--name> type=<Go type> default=<literal>` (strings re-quoted,
  a float always with a decimal: `names=--timeout type=float64
  default=5.0`), value the first sentence of the usage as `flag` prints it
  (first pair of backquotes removed). Flags of one FlagSet sharing a `&v`
  are one flag with several names (they must agree on type and default).
  `gosurface` fails, naming file and line, on any flag it cannot read that
  way: `Var`/`Func`/`BoolFunc`/`TextVar`, a non-literal argument, a flag on
  `flag.CommandLine` (package-level `flag.<Type>`), a flag-defining call on
  a receiver that is not such a FlagSet variable, two FlagSets for one
  command, a flag declared twice.

  `flag` has no positional arguments, so **a positional argument is
  declared with a directive** in the comment directly above the line of
  its command's `flag.NewFlagSet` call (the command parses it by hand):
  `//parity:positional <name> <nargs> <help>`, name lower-case letters,
  digits, `-` and `_`, nargs `1` (exactly one: argparse's default), `?`,
  `*`, `+` or an integer N ≥ 2. It is a `cli_flag` listed as
  `cli:<command> <name>` (angle brackets, as surface.py lists an argparse
  positional's dest), signature `""` for `1` and `nargs=<nargs>` otherwise
  (surface.py's rendering), value the first sentence of help. `gosurface`
  fails on a malformed directive, one not directly above a NewFlagSet
  call (a blank line between counts), or a positional declared twice.
  `cmd/voqalize`'s tests check each directive against the command's
  `--help`.

  Report rule (**cli flag differs**, layer 1): a `same` entry whose Python
  and Go items are both `cli_flag` must have equal names (dashes stripped,
  as a set) and equal type and default after normalisation; a signature
  that does not normalise is the same error. `differs` is not checked. A
  positional (a signature with no `names=`) normalises to `positional
  nargs=<nargs>` (`1` when absent): Python's may carry only `nargs`,
  `metavar` (ignored), `type=str` and `default=None` besides, and its
  nargs must be one a directive can say; a positional and a flag never
  match.
  Normalised form `<type>[ = <default>]`, default omitted when it is the
  zero/unset value of a `str` or `bool`:

  | Python (`surface.py`) | Go (`gosurface`) | normalised |
  |---|---|---|
  | `names=--x` (store, no type), `default=None`/`''`/absent | `type=string default=""` | `str` |
  | `default='AppEvent'` | `type=string default="AppEvent"` | `str = "AppEvent"` |
  | `action=storetrue nargs=0` (default `False`) | `type=bool default=false` | `bool` |
  | `action=storetrue nargs=0 default=True`, `action=storefalse nargs=0` | `type=bool default=true` | `bool = true` |
  | `type=int default=800` | `type=int`/`int64 default=800` | `int = 800` |
  | `type=int` with no default (`None`) | (none: Go has no unset int) | `int = None` |
  | — | `type=uint`/`uint64` | `uint = <n>` |
  | `type=float default=5.0` (or `5`) | `type=float64 default=5.0` | `float = 5.0` |
  | — | `type=time.Duration default=<n>` | `duration = <n>` |

  `metavar` is ignored (help display only). A Python `nargs` (other than
  `store_true`'s 0), `choices`, `required`, any other action (`count`,
  `append`, ...), another type, or no names (a positional) does not
  normalise: such a flag can only be `differs`.

How Python items read:

- Hermetic: `surface.py` and `golden.py` delete every `VOQAL*` environment
  variable before importing the SDK. A constant read from the environment
  (`NAME = os.environ.get("VAR", default)`) has signature `<type> (env VAR)`
  and the literal default as `value` (`gemini.DEFAULT_MODEL`).
- Annotations are resolved in their module (forward refs and quoted names
  included). An annotation written as source text (`from __future__ import
  annotations`) keeps the names the author wrote, with quotes removed;
  one held as an object is rendered from the object.
- Field constraints follow the type in brackets, sorted by name, strings as
  JSON strings: `str [pattern="^[a-z][a-z0-9_]*$"]`, `int [ge=1, le=100] = 20`.
- A class's signature names its bases as written, generic arguments included:
  `class(Brain, Generic[M, R]) (...)`, `class(VoiceCore[Content,
  GenerateContentConfig]) (...)`.
- A class's `value` is `; `-separated: first its wire name when it is an
  `Action` (`action=stage_cue`) or `AppEvent` (`event=stage_result`), then its
  pydantic `model_config` settings that change behaviour, in this order when
  set: `extra=<v>`, `frozen`, `populate_by_name`, `strict`,
  `validate_assignment`, `use_enum_values`, `arbitrary_types_allowed`.
  Example: `action=stage_cue; extra=forbid; populate_by_name`.
- A base whose `__init_subclass__` takes class keywords appends them to its
  signature: `pydantic(BaseModel) () subclass(*, name: str | None = None)`.
- Constant values: JSON when plain data; an `AppEvents` instance is
  `{"<wire name>": "<class>"}`; a pydantic instance is
  `Class(field=value, ...)` over the fields that were set only;
  `conformance.CATALOG` is `[{"name", "requires_reference", "tags"}]` in
  catalog order; `stage.KITS_DIR` is `{"<kit id>": {"sha256": "<hex of the kit
  file's bytes>", "version": "<version>"}}` of the kits shipped there. An
  `AppEvents` value (`StageEvents`) keeps registration order, the order
  iterating it gives (not sorted). A path is never a value.

## Golden frames (`parity/golden/frames.json`)

```json
{"source": "voqalize-agent-sdk 0.19.0",
 "cases": [{"name": "session_start", "direction": "to_brain", "frame": "SessionStartFrame",
            "fields": {"session_id": "s1"}, "hex": "0a02…"}]}
```

- `source` must equal `python.json`'s `source`.
- `name` unique; `direction` is `to_brain` or `from_brain`; `frame` is the
  frame class name; `fields` are the constructor args as JSON; `hex` is the
  bytes from Python's `WireSerializer`.
- `decoded` (every round-trip case, never a decode-only one): what strict
  `WireSerializer.deserialize(hex)` returns, in the `expect` convention below
  (every field of the frame; enum members, `Voice` and `Language` included,
  as their plain value: `"hi"`, never `{"enum": ...}`). `fields` stays the
  constructor args. Computed by running the SDK; `golden.py` fails unless
  `decoded`, built back into a frame, re-encodes to `hex`. The one exception
  it allows: a `Language` member on `tts` decodes to its plain tag, which
  encodes to `tts.language_tag`; such a case must re-encode to `hex` once
  that value is the member again.
- Cases cover at least every frame type the SDK's serializer handles, plus edge
  cases (empty/None fields, unicode, every Config section alone and together,
  every RTVIType, every ErrorCode, every Language on `tts` and `stt`,
  capabilities).
- `cases` must be non-empty (empty or missing is a **golden schema** error).
- Sorted by `name`, deterministic.

### Decode-only cases

What a newer Voqalize may send that no frame encodes to: unknown bodies and
fields, enum numbers this build does not know, zero values, JSON text the SDK
reads (`""`, `NaN`/`Infinity`, duplicate or combining-sequence keys, not an
object, invalid), invalid UTF-8, truncated bytes; and what an older brain may
send in a Request: no op, the deprecated catalog enums (`tts.voice` by its
`OMNIVOICE` number, `tts.language`/`stt.language` numbers, known and
unknown) and the deprecated `stt.language_tag`, with and without a tts
language. Names start `decode_`; `direction` is the way such a frame travels
(`from_brain` for a Request, else `to_brain`).

```json
{"name": "decode_unknown_body", "direction": "to_brain", "frame": "Envelope",
 "fields": {}, "hex": "ba3e020801", "decode_only": true,
 "expect_error": "MalformedFrameError", "expect_lenient": null}
```

- `decode_only`: `true`. `hex` was built by hand with the pb2 module (plus raw
  unknown fields), not by the SDK's encoder: there is no encode check.
- `frame`: the frame class the bytes are about, or `"Envelope"` when they carry
  no known body.
- `fields`: informational only, the envelope as protobuf itself reads the bytes
  (`json_format.MessageToDict`, proto field names: int64 as strings, enums by
  name, unknown fields not shown; `{}` when protobuf cannot parse them).
- Exactly one of:
  - `expect`: what strict `WireSerializer.deserialize` returns, every field of
    the frame (nested config sections too, all their fields), as JSON: enum
    members as their plain value (`Voice`/`Language` too, `"hi"`),
    `capabilities` a sorted list, tuples as lists, `init`/`data` as decoded
    with their key order, `TurnStepFrame.counts` (a protobuf map) with its
    keys sorted by code point. A non-finite float, which JSON cannot hold, is
    `{"nonfinite": "NaN" | "Infinity" | "-Infinity"}`.
  - `expect_error`: the class name of the exception `deserialize` raises.
- When lenient `deserialize_message` behaves differently, exactly one of:
  - `expect_lenient`: what it returns, same convention; `null` means it
    skipped the envelope (returned `None`).
  - `expect_lenient_error`: the class name of the exception it raises.
  When neither is present, lenient decoding equals strict.
- Every `expect*` value is computed by running the SDK, never written by hand.
- Report rules: a decode-only case has exactly one of `expect`/`expect_error`
  and at most one of `expect_lenient`/`expect_lenient_error`, and no
  `decoded`; a case without `decode_only` has none of the four and has
  `decoded` (a JSON object). `hex` is lowercase. `expect` is a JSON object; `expect_lenient`
  is a JSON object or `null`; error names are non-blank. Breaking these rules
  is a **golden schema** error. These keys, and no others, are added; the
  report decodes strictly.

## Go golden results (`parity/golden/go-results.json`)

Written by the Go test `TestGoldenResults`, which runs the Go codec over
every case in `frames.json` and records what Go did. The test does **not**
decide same or differs: the report compares. The file is optional unless
`surface.yaml` sets `golden_required: true`.

```json
{"cases": [
  {"name": "session_start", "hex": "0a02…", "decoded": {"session_id": "s1", "…": "…"}},
  {"name": "decode_truncated", "error": "wire: unexpected EOF", "decoded_lenient": null},
  {"name": "tts_language_hi", "decoded": {"tts": {"language": "hi", "…": "…"}}}
]}
```

- `name`: a case name from `frames.json`, unique. A name not in `frames.json`
  is an error (**stale go result**).
- `hex`: Go's encoding of the case's `fields`, lowercase hex. Required on a
  round-trip case, unless its encode part is exempt as `not_in_go`, where it
  must be absent; never on a decode-only case.
- `decoded` / `error`: what Go's strict decode of the case's `hex` (the
  Python bytes) gave: `decoded` is the frame as a JSON object in the
  `expect` convention (every field; enum fields hold the plain value, e.g.
  `"hi"`; `capabilities` a sorted list; non-finite floats
  `{"nonfinite": …}`); `error` is Go's error text when the decode failed.
  Exactly one is present (`"decoded": null` counts as absent), unless the
  decode part is exempt as `not_in_go`, where neither may be.
- `decoded_lenient` / `error_lenient`: only on a decode-only case whose
  `frames.json` entry has `expect_lenient` or `expect_lenient_error`, and
  there exactly one is present: `decoded_lenient` is Go's lenient decode
  (`null` = skipped the envelope), `error_lenient` its error text.
- No other keys (the old `encode`/`decode`/`detail` verdict keys are
  unknown keys). Error texts are non-blank. JSON objects may not repeat a
  key. Breaking any of these is a **golden schema** error, and the case is
  then not compared (nor reported missing). An unknown or repeated key is
  reported, not a load failure, so the report is still written; a value of
  the wrong type still makes the file unreadable.
- Sorted by `name` (unsorted is an error), deterministic, 2-space indent,
  trailing newline.

How the report compares (per case, per part):

- **encode** (round-trip cases): same when the bytes of `hex` equal the
  bytes of the `frames.json` `hex`. Else differs; the detail names the first
  differing byte and both lengths.
- **decode**: same when the strict result matches, and, when the case has
  `expect_lenient*`, the lenient result matches too. A result matches when
  both decoded and their JSON is deep-equal (objects by key, in any order;
  arrays by position; numbers by exact value, so `1` equals `1.0`), or both
  failed. Error class names are not compared, only whether decoding failed.
  Expected values: round trip, the `frames.json` `decoded`; decode only,
  `expect` / `expect_error` and `expect_lenient` / `expect_lenient_error`
  (`expect_lenient: null` matches `decoded_lenient: null`). The detail of a
  difference lists every differing JSON path (`$.tts.language: got "en",
  want "hi"`, `$.init.b: missing in Go, want 1`, `$.extra: got 1, not in
  Python`; at most 8, then "and N more").
- An exempted part (`surface.yaml` `golden:`) is shown in the report's
  "Exempt" list with its reason: `not_in_go` parts are not compared; a
  `differs` part is compared and, if it differs, listed with its detail but
  not counted as an error.
- A case's result: **differs** if any part differs (not exempt; an error),
  else **pending** if any part has no result yet, else **exempt** if any
  part is exempt, else **same**.
- Missing results: without the file every case is pending. With
  `golden_required: true`, a missing file is an error, and so is a case
  with no entry (**missing go result**), unless all its parts are exempt as
  `not_in_go`. With `golden_required: false` (phase 0) a missing entry is
  pending.

### The test that writes it

- One test, `func TestGoldenResults(t *testing.T)`, in a package under
  `internal/` of the SDK module (`github.com/voqalize/voqalize-go`).
- It reads `parity/golden/frames.json`, finding the repository root by
  walking up from its package directory to the first directory that holds
  `parity/go.mod`.
- When the environment has `PARITY_WRITE_RESULTS=1` it writes
  `parity/golden/go-results.json` with a result for every case (except
  parts exempt as `not_in_go` in `surface.yaml` `golden:`, whose keys it
  leaves out); otherwise it writes nothing.
- It records what Go did and never judges it: it passes whatever Go
  produced, and the report decides same or differs. It fails only when it
  cannot do its job (unreadable `frames.json`, a write error).
- `make parity-go-golden` removes the old file, then runs, from the
  repository root, `PARITY_WRITE_RESULTS=1 go test -count=1 -run
  '^TestGoldenResults$' ./...`. Until the test exists this writes no file and
  every case stays pending; once it exists, `make check` fails if the
  regenerated file differs from the committed one, like the other generated
  files.

## `parity/surface.yaml`

```yaml
python: voqalize-agent-sdk 0.19.0
items:
  voqalize.sdk.Brain:            {status: pending, phase: 1, go: voqalize.Brain}
  voqalize.sdk.litellm.LiteLLMBrain: {status: not_in_go, reason: "LiteLLM is a Python-only library (D1)"}
  voqalize.sdk.Brain.on_user_message: {status: differs, go: voqalize.Brain.OnUserMessage, reason: "Speaker passed in (D2)"}
  voqalize.sdk.SpeechStart: {status: differs, go: voqalize.Speaker.Start, reason: "a Speaker method, not a class (D2)",
    kind_ok: "Go starts speech with a method call (D2)"}
go_only:
  voqalize.Speaker: {reason: "Go streams speech through a Speaker (D2)"}
golden_required: false
golden:
  configure_tts_language_hi: {part: encode, status: not_in_go, reason: "Go has no Language enum; Go sends tts.language_tag"}
```

- `python`: the Python release Go matches (D4). Must equal `python.json`'s
  `source`.
- `golden_required` (optional, default `false`): when `true`,
  `go-results.json` must exist and hold a result for every golden case (see
  "Go golden results"). Phase 0 sets `false`.
- `items`: keyed by Python id. Fields: `status`, `phase`, `go`, `reason`,
  `kind_ok`. No other keys; duplicate keys are an error.
- `golden` (optional): exemptions for golden cases, keyed by `frames.json`
  case name: `{part: encode|decode|both, status: not_in_go|differs, reason:
  "…"}`, all three required. `not_in_go`: Go does not do that part; Go's
  result must then hold nothing for it (encode: no `hex`; decode: no
  `decoded`/`error`/lenient keys), else **exempt but present**. `differs`:
  the part is compared and a difference is shown but is not an error. A
  name not in `frames.json` is an error (**stale golden key**); `part:
  encode` or `both` on a decode-only case, or a bad `part`/`status`/
  `reason`, is a **golden schema** error. The decode part covers strict and
  lenient decoding.
- The file is exactly one YAML document: a second document (any `---`
  after the first, even an empty one) makes the file unreadable.
- Reason rule, for every `reason` (when given, and where required),
  `kind_ok`, `go_only` reason and `golden:` reason: at least 8 characters
  after removing Unicode whitespace and format characters (category Cf,
  e.g. U+200B, U+FEFF), so an empty-looking reason cannot pass.

| status | `phase` | `go` | `reason` | `kind_ok` |
|---|---|---|---|---|
| `same` | not allowed | required, must exist in `go.json` | optional | optional |
| `differs` | not allowed | required, must exist in `go.json` | required | optional |
| `pending` | required, 1-4 | optional (planned name; need not exist yet) | optional | optional |
| `not_in_go` | not allowed | not allowed | required | not allowed |

- Inheritance: an item whose `parent` chain (in `python.json`) reaches an
  entry marked `not_in_go` inherits `not_in_go` and need not be listed. This
  applies to members of a class and to everything under a module. An
  inheriting item may still be listed, but only as `not_in_go`; any other
  status is a conflict error.
- `go_only`: keyed by Go id, field `reason` (required). Items under a
  `go_only` item (by `parent` chain in `go.json`) inherit it. A `go_only` key
  must exist in `go.json` and must not also be the `go` of any entry.
- A Go item counts as listed when it is the `go` of any entry (any status,
  including `pending`) or is, or is under, a `go_only` key. Members of a Go
  type that is a `go` target do not inherit: each needs its own entry.
- A `go_only` key may not be a package (a `go.json` item of kind `module`):
  list the package's items instead (**schema** error).
- A `same`/`differs` entry's `go` may not be, or be under (by `parent`
  chain in `go.json`), a `go_only` key (**conflict**). Exception, **go_only
  interfaces**: when the nearest `go_only` ancestor is an `interface` (a Go
  method set with no single Python item, such as `voqalize/voice.Provider`,
  whose methods are Python's `VoiceCore._*` provider-layer hooks), a member
  of it may be the `go` of a `same`/`differs` entry; its other members still
  inherit `go_only`. The interface itself still may not be a `go` target.
- At most one entry may be `same` for a given `go` target; other entries
  mapping to the same Go item must be `differs`, with their reason
  (**conflict**).
- A `pending` entry whose `go` already exists in `go.json` is an error
  (**pending but in Go**: mark it `same` or `differs`).
- Kind compatibility: a `same`/`differs` entry's Python kind must fit its
  Go item's kind (as `gosurface` writes it), else **kind mismatch**, unless
  the entry has `kind_ok: "<reason>"` saying why the mapping is right.
  `kind_ok` on an entry whose kinds fit is also a **kind mismatch** (remove
  it); it is not allowed with `not_in_go` (**schema**), and allowed on
  `pending` (checked once the Go item exists).

  | Python kind | Go kinds allowed |
  |---|---|
  | `module` | `module` |
  | `class`, `struct`, `enum`, `exception`, `type`, `interface` | `struct`, `interface`, `type`, `exception`, `enum`, `attribute` whose type is not a func (a constructor, function or func variable, goes under `go_only`) |
  | `method`, `function` | `method`, `function`, `field` whose type is a func, `interface` that is a method set (signature `interface`, not a constraint) |
  | `field`, `attribute` | `field`, `method`, `attribute`, `constant` |
  | `constant`, `enum_value` | `constant`, `attribute` |
  | `cli_command` | `cli_command` |
  | `cli_flag` | `cli_flag` |

  A Go item "whose type is a func" has a func type literal, or a named
  func type of this module (`type Fn func()`, generic or not) or an alias
  of one (`type A = Fn`), resolved through `go.json`; a pointer to a func,
  or another module's func type, is not.

## Report (`make parity`, `parity/cmd/report`)

```
go run ./cmd/report [-root DIR] [-python parity/surface/python.json] [-go parity/surface/go.json]
  [-surface parity/surface.yaml] [-golden parity/golden/frames.json]
  [-go-results parity/golden/go-results.json] [-cases parity/cases]
  [-cases-python parity/cases/results/python.json] [-cases-go parity/cases/results/go.json]
  [-stage parity/stage/cases] [-stage-python parity/stage/results/python.json]
  [-stage-go parity/stage/results/go.json]
  [-contract parity/contract] [-contract-python parity/contract/results/python.json]
  [-contract-go parity/contract/results/go.json]
  [-calls parity/calls/results.json] [-out parity/report.md]
```

Paths are relative to `-root` (default: the nearest directory at or above the
working directory that contains `parity/go.mod`). `-out ""` writes no file;
`-cases ""` reads no layer 3; `-stage ""` reads no layer 3s; `-contract ""`
reads no layer 5.

Errors (each fails the run):

- Layer 1
  - **unlisted**: a `python.json` item with no entry that does not inherit
    `not_in_go`.
  - **missing in Go**: a `same`/`differs` entry whose `go` is not in `go.json`.
  - **unlisted Go item**: a `go.json` item that is no entry's `go` and not
    under `go_only`.
  - **stale yaml key**: an `items` key not in `python.json`.
  - **stale go_only key**: a `go_only` key not in `go.json`.
  - **conflict**: a non-`not_in_go` entry under a `not_in_go` ancestor; a
    `go_only` key that is also a `go` target; a `same`/`differs` `go` target
    that is, or is under, a `go_only` key (except a member of a `go_only`
    interface, see above); a Go item that is the `go` of more
    than one `same` entry.
  - **pending but in Go**: a `pending` entry whose `go` exists in `go.json`.
  - **schema**: a `surface.yaml` entry breaking the table above, a reason
    or `kind_ok` breaking the reason rule, `kind_ok` on `not_in_go`, a
    `go_only` without `reason`, a `go_only` key that is a package, or a
    missing `python` header. Unknown keys, duplicate keys, wrong types or
    more than one YAML document make the file unreadable (exit 1, no
    report).
  - **kind mismatch**: a `same`/`differs` entry whose Python kind does not
    fit its Go item's kind (table above) and has no `kind_ok`, or has
    `kind_ok` although the kinds fit.
  - **version mismatch**: `surface.yaml` `python` differs from `python.json`
    `source`.
  - **input**: a surface file with the wrong `language`, a duplicate or empty
    id, an unknown `kind`, a `parent` that is not an item, items not sorted,
    or empty/missing `items`.
- Layer 2
  - **golden differs**: a part (encode or decode) of a case that Go does
    differently, not exempted as `differs`; one error per part, its message
    the detail (first differing byte; differing JSON paths).
  - **stale go result**: a `go-results.json` name not in `frames.json`.
  - **missing go result**: with `golden_required: true`, `go-results.json`
    is absent, or has no result for a `frames.json` case that has a part
    not exempt as `not_in_go`.
  - **exempt but present**: a result for a part exempt as `not_in_go`.
  - **stale golden key**: a `surface.yaml` `golden:` key not in
    `frames.json`.
  - **golden schema**: in `frames.json`, empty/missing `cases`,
    duplicate/empty names, bad `direction`, empty `frame` (round-trip cases),
    unsorted cases, `hex` that is not lowercase hex, a round-trip case without
    `decoded` (a JSON object) or a decode-only case with it, decode-only keys
    breaking their rules, or a JSON object with a repeated key; in
    `go-results.json`, any break of the rules in "Go golden results";
    in `surface.yaml` `golden:`, a bad `part`/`status`/`reason`, or `part:
    encode|both` on a decode-only case.
  - **golden source**: `frames.json` `source` differs from `python.json`'s.
- Layer 3 (see "Layer 3: frame behavior")
  - **case python fails**: Python's result does not match the case's
    `expect` (Python is the reference: the case, or the pin, is wrong).
  - **case differs**: Go's result does not match, and the case has no
    `go_differs`.
  - **go_differs but same**: Go matches a case marked `go_differs` (remove
    the mark).
  - **case differs from its pin**: a `go_differs` case whose Go result is
    not its pinned Go result (`parity/cases/go_differs/<name>.json`) by the
    comparison rule: a new difference hiding inside an accepted one.
  - **go_differs without pin**: a `go_differs` case that Go runs and that
    differs, with no pinned Go result.
  - **stale pin**: a pin that names no case, or a case without `go_differs`.
  - **missing case result**: a results file exists but has no result for a
    case (for Go: one the Go brain can run).
  - **stale case result**: a result names no case.
  - **case source**: `results/python.json` `source` differs from
    `python.json`'s.
  - **invariant without case**: one of the nine wire.md invariants no case
    names.
  - A case file breaking the schema, or a results file that does not decode
    (unknown key, wrong type), is unreadable input (exit 1, no report).
- Layer 3s (see "Layer 3s: Stage cases"; printed as `[layer 3s]`)
  - **stage case python fails**, **stage case differs**, **stage go_differs
    but same**, **stage case differs from its pin**, **stage go_differs
    without pin**, **stale stage pin**, **missing stage case result** (for
    Go: neither a result nor a `pending` entry), **stale stage case result**
    (a result or a pending entry naming no case), **stage case source**: as
    layer 3's classes of the same name.
  - **stage topic without case**: a topic of the fixed list no case covers.
  - A case file breaking the schema, or a results file that does not decode,
    is unreadable input (exit 1, no report).
- Layer 5 (see "Layer 5: adapter contract")
  - **contract python fails**: Python's run of a script on an engine fails
    one of the script's assertions (Python is the reference: the script is
    wrong, or the pin moved).
  - **contract differs**: Go's run differs from Python's (the comparison
    rule), and the script has no `go_differs` for that engine; the message
    is every difference, then the assertions Go's run fails.
  - **contract go_differs but same**, **contract differs from its pin**,
    **contract go_differs without pin**, **stale contract pin**: as layer
    3's classes of the same name, per script engine
    (`go_differs/<name>.<engine>.json`).
  - **missing contract result**: a results file exists but has no run of a
    script engine (for Go: neither a run nor a `pending` entry; a
    `python_only` script needs none).
  - **stale contract result**: a run or pending entry naming no script
    engine, or a Go run of a `python_only` script.
  - **contract source**: `results/python.json` `source` differs from
    `python.json`'s.
  - **contract test without script**: one of the 21 tests of
    `test_brain_contract.py` no script carries, or more than one does.
  - **contract clause without script**: a clause no script is the test of.
  - A script breaking the schema, or a results file or pin that does not
    decode, is unreadable input (exit 1, no report).
- Layer 4 (only when `parity/calls/results.json` exists; see "Layer 4")
  - **call differs**: one per `differs` cell, named `<group>/<scenario>`,
    its message the aspect and the detail.
  - **calls bench**: one per entry of `results.json` `errors`.
  - An unreadable `results.json` (bad JSON, an unknown key, a cell whose
    aspect is not in `aspects` or whose status is not `same`, `differs` or
    `n/a`) fails the run (exit 1, no report), like the other inputs.

Output:

- stdout: a plain-text table; `parity/report.md`: the same content in
  Markdown. Both are deterministic (no timestamps; everything sorted).
- Header: Python source, Go source, `surface.yaml` `python`, and
  `Result: PASS (0 errors)` or `Result: FAIL (N errors)`.
- Layer 1: count per Python status (`same`, `differs`, `pending`,
  `not_in_go`, `not_in_go (inherited)`, and when non-zero `unlisted` and
  `invalid entry`), pending count per phase 1-4, Go item counts (go target,
  `go_only`, `go_only (inherited)`, unlisted), and
  **% same = same / Python items whose status is not `not_in_go` (listed or
  inherited)**, one decimal.
- Layer 2: count of same / differs / exempt / pending cases, one column
  each for round-trip and decode-only cases plus the total; then a per-frame
  table for round-trip cases and, when there are any, a separate per-frame
  table for decode-only cases (frame `(none)` when empty); then the list of
  exempted parts with their reasons (and, for an exempt `differs` part that
  differs, the detail).
- Layer 3: how many cases Python matches; per Go result (`same`,
  `differs`, `exempt`: differs under `go_differs` exactly as pinned, `pending`: the Go brain
  cannot run it yet, `not run`: no Go results) a count; one row per case
  (case, invariant, phase, Python `pass`/`FAIL`/`not run`, Go result); then
  each `exempt` case with its reason and the differences.
- Layer 3s: how many Stage cases Python matches; how many Go cases are
  pending; per Go result a count; one row per case (case, topics, Python,
  Go); then each `exempt` case with its reason and the differences.
- Layer 4: "not run" when `results.json` is absent; else how many cells
  differ, the kit runs (passed / failed / skipped / exit), one table per
  brain group (scenario × aspect: `same`, `differs`, `n/a`), and the relay's
  notes.
- Layer 5: how many script runs Python passes; how many Go runs are
  pending; per Go result (`same`, `differs`, `exempt`, `pending`, `not run`,
  `n/a`: a `python_only` script) a count; one row per script and engine
  (script, engine, clause, Python `pass`/`FAIL`/`not run`, Go result, and
  whether Go's run passes the script's assertions); then each `exempt` run
  with its reason and the differences, and each `n/a` with its reason.
- Each layer lists its errors.
- Exit 1 on any error (or unreadable input), else 0. `parity/report.md` is
  written even when there are errors, so CI can show it.

Phase 0 expected: 0 errors, `golden_required: false`, every golden case
pending (no `go-results.json`) or, when all its parts are exempt as
`not_in_go`, exempt. `go.json` holds only the root package `voqalize`, so the
`surface.yaml` entry mapped to it is `same` and any other Python module
mapped to it is `differs` (a pending entry on an existing Go item is an
error); everything else is pending.

## Layer 4: full calls (`make parity-calls`)

Layer 4 runs the conformance suite with both kits against both SDKs' brains,
every call through a recording relay, and checks that the four runs agree:
on the verdict of each scenario, and on what crossed the wire.

### The pieces

- `parity/cmd/relay` (`parity/internal/relay`): a WebSocket relay between a
  conformance driver and a brain. Per accepted connection it dials the
  brain first, with the same path, query and `Authorization` header (the
  only header either kit sends), so a refused upgrade reaches the driver
  as the same HTTP status; then it forwards every message both ways byte
  for byte, keeping its type (binary or text), and forwards the first
  close frame with its code and reason. Codes a close frame cannot carry
  (1005, 1006, 1015) go on as 1000, with a note in the trace; a connection
  that ends without a close frame ends the other side the same way. Each
  message is recorded after it is forwarded (one JSON object per line,
  `parity/internal/calltrace.Event`): the connection number (accept order,
  from 1), a per-connection sequence number, milliseconds since the
  connection opened, the kind (`open`, `rejected`, `frame`, `text`,
  `close`, `drop`), the direction (`d2b` driver to brain, `b2d` brain to
  driver), and for a frame its type and fields as decoded by the SDK's wire
  codec (`wire.WireSerializer.DeserializeMessage`, forward-compatible as the
  read loops are: `(unknown)` for a body this build does not know,
  `(undecodable)` with the codec's error for bytes that do not parse, both
  with the bytes in hex). Field names are those of `frames.proto`,
  durations in milliseconds, JSON values (`init`, RTVI `data`) as their
  exact text. `open` records the path, the query and the bearer token's
  JOSE header and claims (decoded, not verified; never the signature).
  Only the first side to close is recorded; the other side's close is its
  echo.
- `parity/brains/python/brain.py` and `parity/brains/go` (`go run
  ./brains/go`): `{reference|plain} <public-key.pem>` serves one brain on
  an ephemeral localhost port, verifying tokens against the key, prints
  the URL as one line and runs until stdin closes. `reference` is the
  kit's reference brain (`ConformanceBrain`,
  `conformance.NewConformanceBrain`); `plain` implements only
  `on_user_message` / `OnUserMessage`, answering every turn with one unit,
  "Happy to help with that." (no greeting, no other hook).
- `parity/cmd/calls`: builds the Go kit (`cmd/voqalize`) and the Go brain,
  mints one keypair, and runs 8 kit runs: {Python kit `python -I -m
  voqalize.conformance`, Go kit `voqalize conformance`} × {Python brain, Go
  brain} × {reference, plain}, each with `--brain-url <relay>
  --private-key <key>` and no other flag (so both kits probe for the
  grammar, and the auth scenario runs), each against a fresh brain process
  and a fresh relay. `-repeat N` runs the whole matrix N times. Writes
  `parity/calls/traces/<repeat>-<group>-<kit>-kit-<brain>-brain.jsonl`
  (raw trace) and `.txt` (the kit's output), then `results.json`. It
  exits 1 only when the bench cannot run (a build, a brain or a kit does
  not start, a kit exits 2 or prints no scenario lines); everything else
  is a result.

### One connection per scenario

Each scenario opens exactly one connection, after the previous one closed,
and the grammar probe opens one before them (both kits: `run_suite` /
`RunSuite` probe when no `--reference`/`--no-reference` is given;
`ScenarioContext.connect` / `Connect` is called once per scenario,
`reject_bad_token` included, whose connection the brain closes with 4000; a
skipped scenario opens none). So connection 1 is the probe and connection
k+1 is the k-th scenario that ran, in catalog order. The runner checks this
on every run: the number of connections must be 1 + the scenarios that ran,
and connection 1 must carry the probe's `UserMessage` `say
conformance-probe`; otherwise it is a bench error.

### Normalization

Each connection's events are normalized before comparing. Rules, each with
the reason the dropped value may vary between runs:

1. **Timing dropped**: `t_ms` and `seq` go. Each direction keeps its own
   order; the interleaving of the two directions goes (it depends on
   scheduling: whether a brain frame is read before or after the driver's
   next frame is timing, not behavior).
2. **Session id** (random per connection, `conf-` + 12 hex): the
   `session_id` query parameter, `SessionStart.session_id` and the token's
   `sub` become `<session>` when they equal the connection's query
   `session_id`; a value that does not equal it stays, so a kit that sent
   mismatched ids would show.
3. **Token times** (wall clock): `iat` and `exp` become one claim
   `exp-iat` (the TTL, 60 in both kits). Every other claim and header field
   stays (`iss`, `aud`, `kind`, `agent_id`, `organization_id`, `alg`,
   `typ`).
4. **Key id** (the keypair is minted per run; `reject_bad_token` mints a
   second, random key): `kid` becomes `<key N>`, N numbering the distinct
   kids of one kit run in order of first appearance, so the bench key and
   the wrong key stay apart.
5. **Speech ids relative to the session**: every `speech_id`
   (`SpeechStart`, `SpeechChunk`, `SpeechEnd`, `SpeechCancel`, `Finalize`)
   becomes `id - first + 1`, `first` being the id of the connection's first
   brain `SpeechStart`. An offset, not a renumbering, so gaps and reuse stay
   visible. (Both SDKs number units per session from 1 today, so this rule
   changes nothing in the current traces; it keeps a process-wide counter
   from reading as a difference.)
6. **TurnStep timings** (measured): `start_ms` and `duration_ms` go;
   `first_output_ms` becomes `<present>` when present. The reference
   brains send no TurnStep today.
7. **Codec error wording**: in an `(undecodable)` event's error,
   `proto:` followed by U+00A0 becomes `proto: `. protobuf-go picks one of
   the two per binary on purpose (its `internal/detrand`), so the same bytes
   decoded by two builds of the relay word the error differently.
8. **Relay details**: a `drop` keeps only its kind (the error text is the
   OS's); notes go (they are listed in `results.json` `notes` instead).

Kept as they are: frame types, frame order per direction, turn ids, texts
(speech, heard, user), languages, capabilities and wire version, error
codes, messages and the fatal flag, RTVI types, ids and payload text (key
order and spacing included), request ids, close codes and reasons, refused
upgrade statuses, the path and every other query parameter.

A normalized event is one line, the kind or frame type then its fields as
JSON with sorted keys, e.g. `SpeechChunk {"speech_id":1,"text":"hello"}`.

### Comparison (`results.json`)

Groups: `reference` (the reference brains) and `plain` (the plain brains),
each with four runs: Python kit + Python brain (PP), Python kit + Go brain
(PG), Go kit + Python brain (GP), Go kit + Go brain (GG). Rows: `(probe)`,
then every catalog scenario in order. Aspects (cells):

| Aspect | Compares | Why this pair |
|---|---|---|
| `verdict` | the mark (PASS / FAIL / SKIP) and failure message of PP, PG, GP, GG | all four must agree |
| `brain frames, Python kit` | brain → driver events, PP vs PG | same driver, so the brains must answer alike |
| `brain frames, Go kit` | brain → driver events, GP vs GG | same |
| `driver frames, Python brain` | driver → brain events, PP vs GP | same brain, so the kits must drive alike |
| `driver frames, Go brain` | driver → brain events, PG vs GG | same |
| `same across repeats` (only with `-repeat` > 1) | each run's verdict and both directions, repeat 1 vs every later repeat | a value that varies run to run without being timing is a finding |

A cell is `same`, `differs` (with the first differing event of each side,
or the differing verdicts), or `n/a` (no call in either run: a skipped
scenario; the probe has no verdict). Together the four trace cells make the
four runs' normalized traces of a scenario equal.

`results.json`:

```json
{
  "repeats": 1,
  "aspects": ["verdict", "brain frames, Python kit", "..."],
  "runs": [{"group": "reference", "kit": "python", "brain": "go", "exit": 0,
            "passed": 17, "failed": 0, "skipped": 0}],
  "groups": [{"name": "reference", "scenarios": [
    {"name": "greeting", "cells": {"verdict": {"status": "same"},
      "brain frames, Python kit": {"status": "differs", "detail": "event 3 of 5/5 differs: ..."}}}]}],
  "notes": [],
  "errors": []
}
```

`runs` are the first repeat's. Bench `errors`:

- a connection count or probe that breaks "One connection per scenario";
- a reference run in which any scenario did not pass (the reference brains
  are conformant by definition);
- a plain run that did not run 4 scenarios (greeting, single_turn,
  multi_turn, reject_bad_token) and skip 13;
- the two kits' printed reports for the same brain differing (durations
  masked as `(N ms)`), first differing line.

Expected today: 0 differences, 0 bench errors; reference runs 17 passed;
plain runs 3 passed, 1 failed (`greeting`: the plain brain does not greet,
which both kits fail the same way), 13 skipped.

## Layer 3: frame behavior (`make parity-cases`)

Layer 3 drives one session per case through each SDK's public entry point
with the same frames in, and checks that the same frames come out and the
brain's hooks see the same things. Python is the reference: every case must
pass on Python first, and a Go result that differs is a finding (reported,
or accepted by the case's `go_differs`), never a reason to edit the case.

### The pieces

- `parity/cases/<name>.json`: one case per file (below).
- The scripted test brain, in each language: `parity/brains/python/scripted.py`
  and `parity/brains/scripted` (Go). The case's `brain` says what each hook
  does; the brain does it and logs what it saw, in one format. The two are
  line-for-line equivalents; a change to an action or the log is a change to
  both and to this section.
- Runners. Python: `parity/python/cases_runner.py` (a script, and a pytest
  module: `pytest parity/python/cases_runner.py`), each case one
  `run_session(channel, brain=..., session_id="s", allow_unverified=True,
  inbound_queue_maxsize=...)` over an in-memory channel, on an event loop
  whose `time()` moves only when the runner moves it (the session's
  `time.monotonic` is that clock too). Go: the test `TestCaseResults` in
  `parity/internal/cases`, each case one `voqalize.RunSession(ctx, ch,
  factory, RunOptions{SessionID: "s", AllowUnverified: true,
  InboundQueueSize: ...})` over an in-memory `Channel`, inside a
  `testing/synctest` bubble (the bubble's clock is the fake clock: the SDK
  exports no clock to inject, and inside the bubble its real timers run in
  virtual time).
- Both runners record what happened and never judge; `parity/internal/cases`
  holds the one comparison rule, which the report applies to both.

### A step, and "settled"

The runner starts the session, lets it settle, then runs the steps in order.
Each step does one thing as Voqalize would, lets the session settle, and
records what came out during it. *Settled* means no part of the session can
run without something from outside: Python, no callback is ready on the loop
(checked three times in a row); Go, `synctest.Wait()` (every goroutine of the
bubble durably blocked). A wait on a timer counts as blocked: time moves only
in an `advance_ms` step, or at the very end.

| Step key | What the runner does |
|---|---|
| `send` | sends one Envelope, given as protobuf JSON (the arm name and its fields, proto field names: `{"user_message": {"turn_id": 2, "text": "hi"}}`), encoded with the protobuf library (`json_format.ParseDict` / `protojson.Unmarshal`), not with the SDK |
| `send_hex` | sends these bytes as one message (unknown bodies, unknown fields, bytes that do not parse) |
| `open` | opens a gate a hook may be waiting on (`{"do": "gate"}`) |
| `advance_ms` | moves the clock that far, firing each timer due on the way at its own time and settling after each |
| `hold_writes` | `true`: the channel's `send` blocks (the socket takes no writes); `false`: it takes them again |
| `close` | the channel's `recv` fails from now on (the socket closed). Required, and only as the last step |

Exactly one of these per step; `note` (optional) is a comment. After the last
step the runner waits for `run_session` / `RunSession` to return, moving the
clock to the next timer whenever the session is settled; if it is settled
with no timer left, the session is `hung` (the runner then cancels it; what
the cancelling does is not recorded).

### Case files

```json
{
  "name": "inv_watermark_one_way",
  "about": "An Interruption cuts every turn through its watermark ...",
  "invariant": "watermark_one_way",
  "phase": 2,
  "inbound_queue_size": 2,
  "go_differs": "why Go may differ (at least 8 characters)",
  "brain": {"message": {"long": [{"do": "start"}, {"do": "await_cut"}]}},
  "steps": [
    {"send": {"user_message": {"turn_id": 2, "text": "long"}},
     "expect": {"frames": [{"speech_start": {"speech_id": "1", "turn_id": "2"}}],
                "log": ["[message long] called language=\"\"", "[message long] start -> 1"]}},
    {"close": true, "expect": {"log": ["[session_end] called"], "returned": true}}
  ],
  "ended": "ok"
}
```

- `name` (the file name without `.json`), `about` (non-blank), `brain` and
  `steps` are required; no other keys than these (an unknown key is an error).
- `invariant`: the wire.md invariant ("### Invariants") the case is the named
  test of, one of `session_start_first`, `brackets_balance`,
  `one_speech_id_per_unit`, `speech_names_its_turn`, `watermark_one_way`,
  `one_response_per_request`, `floor_free_outside_turn`,
  `heard_text_is_delivered_prefix`, `one_finalize_per_bracket`. Every one of
  the nine must be named by some case.
- `phase`: the Go phase that brings what the case needs; absent means 1.
  Informational: whether Go runs a case is decided by its actions (below).
- `inbound_queue_size`: `inbound_queue_maxsize` / `InboundQueueSize`
  (absent: the default). In Python it bounds both directions' bulk lanes.
- `go_differs`: Go's difference on this case is known; the report lists it
  with this reason and does not count it as an error, as long as Go's result
  is exactly its pin (below). Write "Open finding" in the reason until the
  owner accepts the difference.
- `ended`: how `run_session` / `RunSession` ended: `ok` (default: returned
  normally), `error` (raised / returned an error), `hung`.
- `expect` of each step: `frames` (what the brain wrote, in order, each the
  Envelope decoded by the protobuf library and rendered as protobuf JSON with
  proto field names: `json_format.MessageToDict(...,
  preserving_proto_field_name=True)` / `protojson` `UseProtoNames`; so 64-bit
  ids are strings, enums their names, zero values left out), `log` (the
  scripted brain's entries), `returned` (`true` when the session returned
  during this step). Absent keys mean empty / false.
- `expect` is recorded from Python (`cases_runner.py --record`) and then
  reviewed by a person against what the case claims; never written to make
  Go pass.

### The scripted brain

`brain` maps a hook to a table of key → actions; `"*"` is the fallback key.

| Hook | Key | Log stream | First log entry |
|---|---|---|---|
| `session_start` | `*` | `session_start` | `called init=<init as Python's json.dumps writes it> capabilities=<sorted values, JSON>` |
| `greet` | `*` | `greet` | `called` (returns the last `return` action's text; none or `""` = silent) |
| `message` | the message text | `message <text>` | `called language=<JSON string>` |
| `idle` | the level | `idle <level>` | `called idle_ms=<n>` |
| `rtvi` | the RTVI id (`-` for none) | `rtvi <id>` | `called type=<RTVI type> data=<data as JSON, keys sorted>` |
| `finalize` | the speech id | `finalize <id>` | `called heard=<JSON> generated=<JSON> interrupted=<bool>` |
| `error` | the error code value | `error <code>` | `called fatal=<bool> message=<JSON>` |
| `session_end` | `*` | `session_end` | `called` |

An entry is `[<stream>] <text>`. A speaking hook (`message`, `idle`) logs
`called` when its body starts running, so a turn the SDK never starts logs
nothing. JSON in the log is compact with sorted keys and non-ASCII kept
(Python `json.dumps(v, separators=(",", ":"), sort_keys=True,
ensure_ascii=False)`; Go `encoding/json` without HTML escaping); cases keep
texts ASCII.

Actions (`{"do": "<action>", ...}`):

| Action | Fields | What it does / logs |
|---|---|---|
| `start` | | opens a unit; logs `start -> <id>` |
| `chunk` | `text` | speaks text in the open unit |
| `end` | | closes the open unit |
| `say` | `text` | `start`, `chunk`, `end` |
| `raise` | `message` (default `boom`) | the hook fails with this message |
| `gate` | `name` | waits until a step opens the gate |
| `await_cut` | | waits until the hook is cancelled |
| `cancel_speech` | `id` (a number, or `"last"`: the last id `start` returned) | logs `cancel_speech <id> -> heard=… generated=… interrupted=…` or `cancel_speech <id> !<Kind>: <message>` |
| `send_rtvi` | `type` (RTVI name), `data` (any JSON, sent as written), `id` | logs only a refusal: `send_rtvi !<Kind>: <message>` |
| `dispatch` | `action`: `ShowItem` fields | dispatches `ShowItem{item_id: str, qty: int, note: str \| None = None}` |
| `end_session` | `reason` | `session.end(reason)` / `Session.End(reason)` |
| `return` | `text` | `greet` returns this text |
| `configure` | `config`: Python's constructor fields per section (`{"tts": {"voice": …, "language": …}, "stt": {"languages": […], "patience": …}, "idle": {"timeout_ms": …}, "ack": {…}, "redial": {…}, "late": {…}}`) | logs `configure -> accepted` or `configure !<Kind>: <message>` (phase 2) |
| `report_step` | `step`: `TurnStep` fields (`kind`, `name`, `duration_ms`, `provider`, `start_ms`, `first_output_ms`, `counts`); `turn_id` | logs only a refusal: `report_step !<Kind>: <message>` (phase 2) |
| `parse_app_event` | (only in `rtvi`) | parses the message with `AppEvents(QuantitySet, ItemRemoved)` (`QuantitySet{item_id: str, quantity: int}`, `ItemRemoved{item_id: str}` pinned as `item_gone`); logs `app_event <wire name> <fields as JSON>` or `app_event none` (phase 2) |

A hook cancelled while it waits (`gate`, `await_cut`, `cancel_speech`, a
`configure`) logs `cut` and stops. A speaking hook whose speech the SDK
refuses stops and logs `closed` (Python: the SDK closed the generator at the
refused `yield`; Go: a Speaker call returned an error while the turn was not
cut; a Speaker error on a cut turn is `cut`). `<Kind>` is `Unsupported`,
`RequestRejected(code=<JSON code or null>)`, `WireError`, `ConfigError`,
`Timeout` (Python `TimeoutError`, Go `context.DeadlineExceeded`) or `error`
(anything else); the message is `str(exc)` / `err.Error()`.

The Go brain lists the actions it can do with this build (`scripted.Supported`);
since phase 2 that is every action above (`configure`, `report_step` and
`parse_app_event` came with the Go SDK's `Configure`, `ReportStep` and
`AppEvents`). A case using an action the Go brain cannot do is not run in Go:
its Go result is `pending`. Adding an action: implement it in both scripted
brains exactly as the table says (with the error kinds), add it to
`Supported`, and the cases run.

### Results (`parity/cases/results/{python,go}.json`)

```json
{"source": "voqalize-agent-sdk 0.19.0",
 "cases": [{"name": "inv_watermark_one_way",
            "steps": [{"frames": [...], "log": [...], "returned": true}],
            "ended": "ok"}]}
```

`source` is the pin (Python) or `github.com/voqalize/voqalize-go@dev` (Go);
one result per case run, sorted by name, one step result per step. No other
keys. Not committed: `make parity-cases` writes both (`make check` runs it
when `parity/.venv` exists) and CI uploads them.

### Accepted differences are pinned (`parity/cases/go_differs/`)

A `go_differs` mark exempts one known difference, not the whole case. Each
such case has a committed pin, `parity/cases/go_differs/<name>.json`: Go's
result for it, in the results format (`{"name", "steps", "ended"}`, each
step's log grouped by stream so the file is the same on every run). The
report holds Go's result to the pin by the comparison rule below; any
difference from the pin is an error (**case differs from its pin**), so a
regression in a step the accepted difference does not touch (a Cancel losing
its lane priority in `lane_cancel_overtakes_queued_finalize`, whose accepted
difference is only when the session returns) fails the bench.

`make parity-cases-pin` rewrites the pins from the current Go build (the Go
test `TestCaseResults` with `PARITY_PIN_GO=1`) and removes the pin of any
case without `go_differs`. Run it only on purpose: after adding or changing a
`go_differs` case, or when the accepted difference itself changes, and
review the pin's diff like an `expect`.

### Comparison

A result matches a case when, step by step: the frames are equal, in order
(JSON equality: objects by key, numbers by value); each log stream's entries
are equal and in order, while the order *between* streams is not compared
(two hooks running at once may log in either order; that is scheduling, not
behavior); `returned` is equal; and `ended` is equal. Frame order across
hooks running at once is compared, so a case keeps one hook speaking per step
(the steps, gates and settling make it so).

## Layer 3s: Stage cases (`make parity-stage`)

Layer 3s drives the Stage director (`voqalize.sdk.stage.Stage`, Go
`stage.NewStage`) of both SDKs with the same model text stream, the same page
answers and the same clock, and checks that everything observable comes out
the same: the speech passed on through the Cued speaker, every action
dispatched (payload bytes), every callback the director makes, what each
call returns (landing lines, drops, refusals, unkept promises, folds, notes,
timers and deadlines) and every log line of the stage package. Python is the
reference: every case must pass on Python, and a Go result that differs is a
finding (reported, or accepted by `go_differs` and pinned), never a reason to
edit the case. The director is synchronous, so unlike layer 3 there is no
settling and no scheduling: both orders (events and log) are compared.

### The pieces

- `parity/stage/cases/<name>.json`: one case per file (below).
- Python runner `parity/python/stage_runner.py` (`--write`, `--record`,
  `--case NAME`, `--show`): one `Stage(dispatch=…, moves=…, clock=…, …)` per
  case on a fake clock (a callable returning `1000.0 + ms / 1000`), its
  `cued` generator fed one event at a time, `watch` with a fake `sleep`.
- Go runner: the test `TestStageResults` in `parity/internal/stagecases`, one
  `stage.NewStage(dispatch, moves, StageOptions{Clock: fake.Now, Logger: …})`
  per case on an `internal/clock.Fake`, `Cued` over a recording Speaker,
  `Watch` with a fake `WatchOptions.Sleep`. A case that reaches a Stage body
  still panicking `voqalize: not implemented` is not a result: go.json lists
  it under `pending` with where it stopped, and the report shows it
  `pending`, so the layer lights up as the bodies land. Any other panic is
  recorded as the step's last event (`panic "<message>"`) and ends the case.
- `parity/internal/stagecases` holds the schema, the comparison rule and the
  pins; the report applies them.

### Case files

```json
{
  "name": "serial_queue",
  "about": "Serial moves go one at a time ...",
  "topics": ["move_classes", "policy"],
  "go_differs": "Open finding: ... (optional, at least 8 characters)",
  "moves": [{"id": "core.page", "verb": "page", "class": "navigate", "args": ["path"],
             "say": "", "claims": [], "objects": []},
            {"id": "cart.add", "class": "confirmed", "args": ["product"]}],
  "options": {"result_timeouts_ms": {"look": 1500}},
  "steps": [{"send": {"move": "core.page", "args": {"path": "/rooms"}},
             "expect": {"events": ["dispatch stage_move {...}", "return \"c1\""],
                        "log": ["INFO stage: c1 move core.page {'path': '/rooms'} (now)"]}}]
}
```

- Required: `name` (the file name), `about`, `topics` (non-empty, each one
  of `cue_streaming`, `unknown_verb`, `drops`, `resolve`, `backstop`,
  `move_classes`, `policy`, `refusals`, `result_timeouts`, `late`,
  `progress`, `abandon`, `holding`, `watch`, `landing`, `unkept`, `labels`,
  `mirror`, `notes`, `react`, `hello`, `dispatch_error`; every topic must be
  covered by some case), `steps`, and exactly one of `moves` (a move without
  `verb` is tool-only) and `spec` (a Stage Spec document, loaded with
  `load_spec(text)` / `stage.LoadSpec`; its moves; with `"mirror": true` the
  Stage gets `Mirror(spec)` / `NewMirror(spec)`). No other keys.
- `options` (all optional): `result_timeout_ms` (Python's one number, Go
  `ResultTimeout`) and/or `result_timeouts_ms` (by class; Python's mapping,
  Go `ResultTimeouts`). Both is a Go configuration (`ResultTimeouts`
  overrides `ResultTimeout` per class); Python gets the one mapping it
  amounts to: every class at the one number, then the by-class map.
  `resolve` (`{"rules": [{"move"?, "args"?,
  "to"}]}`: the first rule whose move id and exact arguments match decides;
  `to` is a list of arguments, `null` to drop the cue, or `"upper"`; none
  keeps them); `backstop` (rules `{"index"?, "contains"?, "placed"?:
  "none"|"some", "add": [[verb, [args]] or [verb, [args], offset]]}`: the
  first rule matching the sentence's index, text and whether the model
  placed cues in it returns its cues; none returns none); `on_landed` (move
  id → line or `null`: present means the Stage has an `on_landed`);
  `dispatch_fails` (1-based dispatch counts whose dispatch raises / returns
  the error `dispatch failed`); `reenter` (callback → a list of steps, or
  `null`, one per call of that callback, in order: the step runs from inside
  the callback, so the Stage is called back while it is in a call; calls
  past the list run none; callbacks: `dispatch`, `resolve`, `backstop`,
  `on_drop`, `on_progress`, `on_unkept`, `on_landed`, `fits`, `on_expired`
  (a watch's)). `on_drop`, `on_progress` and `on_unkept` are always set
  (they only record otherwise).
- **Time**: every `advance_ms`, timeout and `after_ms` is a multiple of 125
  ms, so every reading of Python's float clock is exact (multiples of 1/8 s)
  and a deadline that falls exactly on a step compares the same in both.
  `advance_us` (whole microseconds, any) steps off the grid, for what
  rounds to whole ms (1.6 ms logs 2): Python's clock reading is then
  inexact, so such a case keeps clear of a half-ms tie, where Python may
  round either way. Both runners render a duration as whole ms rounded to
  the nearest (exact on the grid).

Steps (exactly one action key, an optional `note`, and `expect`):

| Step | Value | What the runner does | Returns |
|---|---|---|---|
| `turn` | units: `[chunks]` (Start, the chunks, End) or `{"chunks": [...], "end": false}` (never ended) | one `cued` / `Cued` over a recording speaker for the whole turn; stops at an error | — |
| `page` | the RTVI `ui-event` data (`{"event": ..., "payload": ...}`), or that data's JSON text as a string (for `NaN` and `Infinity`, which Go's case reader refuses as values) | `StagePageEvents.parse` / `Parse` (its own logs are not recorded), then `handle` / `Handle` | what handle returned |
| `advance_ms` | ms | moves the clock | — |
| `advance_us` | µs | moves the clock off the 125 ms grid (see Time) | — |
| `send` | `{"move", "args"?, "when"?, "queue"?}` (an integer arg is an int / int64, above int64 a uint64, above that a `*big.Int`, which Go refuses; a float a float / float64; `args` as `[[name, value], ...]` pairs may repeat a name: Python gets `dict(pairs)`, Go the pairs as they are) | `send` / `Send` | the call_ref, `null` when queued, or an error object |
| `cue` | a RawCue's fields (`resolved` absent = None / nil) | `cue` / `Cue` | the call_ref or `null` |
| `landed` | `{"moves", "event"?, "call_ref"?, "fits"?: [call_refs]}` | `landed` / `Landed`, `fits` answering true for those call_refs | the line or `null` |
| `expire` | `true` | `expire` / `Expire` | the results |
| `abandon` | `{"call_ref", "detail"?}` | `abandon` / `Abandon` | the result or `null` |
| `holding` | `{"after_ms"?}` (absent: the default) | `holding` / `Holding(HoldingLine)` | the moves |
| `running` | `true` | `running` / `Running` | the moves |
| `take_lines` | `true` | `take_lines` / `TakeLines` | the lines |
| `reaction`, `take_reaction` | `true` | as named | the ask or `null` |
| `visitor_spoke`, `begin_turn` | `true` | as named | — |
| `end_turn` | `true` | `end_turn` / `EndTurn` | the unkept promises |
| `state` | `true` | reads `busy`, `queued`, `next_deadline` (ms after the clock's start), `lines_waiting`, `hello`, `timeout` of each class | an object |
| `move_of`, `shown` | a call_ref | as named | the move id or `null`; a bool |
| `mirror` | a slice id | reads the mirror: `slices`, `version` (only for a declared slice), `value` (its json.dumps text) and `read` | an object |
| `watch` | `{"sleeps": n, "poll_ms"?}` | `watch` / `Watch` with a fake sleep that records each wait, moves the clock by it, and ends the watch on call n+1 | — |
| `landed_ask` | a line | `landed_ask` / `LandedAsk` | the text |
| `match_label` | `{"want", "options"}` | `match_label` / `MatchLabel` | the option or `null` |

What a step records, in order, in `events` (each JSON value written as
Python's default `json.dumps` writes it: `pyjson.Dump` in Go):

- `in start`, `in chunk <text>`, `in end`: the turn's input, as it is fed;
  `speak start`, `speak chunk <text>`, `speak end`: what the director passed
  on; `error <message>`: the error that stopped a turn.
- `dispatch <action name> <payload>`: the action's payload bytes
  (`json.dumps(action.to_payload())` / `ActionPayload`).
- `resolve {"move", "args"} -> <args or null>`; `backstop {"sentence",
  "index", "placed"} -> [[verb, args, offset]]`; `on_drop {"cue", "why"}`;
  `on_progress <progress>`; `on_unkept {"move", "phrase", "sentence"}`;
  `on_landed <landing> -> <line or null>`; `fits <landing> -> <bool>`;
  `sleep <ms>`; `expired <result>`; `parsed <event name or none>`.
- `nested <step key>` then, when it returns something, `nested return
  <value>`: a step `options.reenter` ran from inside a callback, where the
  callback's own event stands.
- `raised <exception type> <message>` (Python only): an exception escaped
  the Stage; the step then returns nothing. Go returns errors rather than
  raising, so such a case is a Go difference to read; a Go panic is the
  step's last event, `panic <message>`, and ends the case.
- `return <value>` last, for a step that returns something.

Rendered values: a StageResult as `{call_ref, move, outcome, detail,
refused: [{arg, why, options}], moved, ms, fired, received_ms, queued_ms,
fired_ms, ringed_ms, lag_ms, late}` (every field, None/nil as `null`,
durations as whole ms); a StageProgress `{call_ref, move, phase, ms}`; a
Folded `{slice, version, note, changed, ask}` ("" as `null`); a RawCue
`{verb, args, at, before, unit, auto, resolved, sentence}`; a Running
`{move, call_ref, phase, elapsed_ms, shown}`; a Landing `{move, call_ref,
elapsed_ms, result, event, args (keys sorted), cue_args}`; what `handle`
returned as `{"result": …}`, `{"progress": …}`, `{"folded": …}` or `null`;
an error from `send` as `{"error": "refused", move, call_ref, why,
message}`, `{"error": "unknown_move"}` or `{"error": "error", message}`.

`log`: every line the stage package logged during the step, `<LEVEL>
<message>` with loguru's level names (Go: slog Debug/Info/Warn/Error as
DEBUG/INFO/WARNING/ERROR), from the Stage's logger, its parsers and the
Mirror (Go: `StageOptions.Logger` and `slog.Default()`).

`expect` is recorded from Python (`stage_runner.py --record`) and reviewed by
a person against what the case claims; never written to make Go pass.

Case files and `python.json` are UTF-8 JSON (Python's `ensure_ascii=False`),
except that a lone surrogate, which Python's str holds and no UTF-8 text
can, is written as its `\udXXX` escape. The Go side reads `events` and `log`
with pyjson, which keeps a lone surrogate (WTF-8) rather than turning it
into U+FFFD as encoding/json does, so a Go U+FFFD never compares equal to
Python's surrogate.

### Results, pins, comparison

`parity/stage/results/{python,go}.json`: `{"source", "cases": [{"name",
"steps": [{"events", "log"}]}], "pending": [{"name", "why"}]}` (`pending`
only from Go), sorted by name; not committed. A result matches a case when,
step by step, `events` and `log` are equal and in order. A `go_differs`
case's Go result is pinned in `parity/stage/cases/go_differs/<name>.json`
(`make parity-stage-pin`, run deliberately after reading the difference) and
held to the pin by the same rule, as in layer 3.

## Layer 5: adapter contract (`make parity-contract`)

Layer 5 holds both SDKs' model brains — GeminiBrain and OpenAIBrain — to
what every brain owes Voqalize: the nine clauses of the Python SDK's
`tests/contract/test_brain_contract.py` (21 tests, run there per engine by
`tests/contract/engines.py`), plus the scripts below them. Each clause is a
shared script of neutral hops; each script runs on both SDKs' brains with a
scripted model client one level below the brain, through a real session, and
the bench records everything observable: the frames sent to Voqalize, every
tool invocation with its arguments, every model request (normalized, below),
the context after each step, how often the tools were read. Python is the
reference: its run must pass every assertion of its script, and Go's run must
equal Python's run (the comparison rule); a Go run that differs is a finding
(reported, or accepted by `go_differs` and pinned), never a reason to edit
the script.

The nine clauses (`test_brain_contract.py`'s docstring), and `steps`:

1. A unit of speech opens lazily and always closes.
2. Every call is answered.
3. A tool that raises is answered with the failure, not dropped.
4. A turn ends (`max_tool_hops`).
5. The method is the declaration (name and description reach the model).
6. A tool runs in the turn, with the session (and, in Python, `async def`
   or refused).
7. `tools` is read once per turn.
8. Heard truth: cut off keeps the delivered prefix; heard by nobody drops
   the unit; finalizes match units first in, first out; a finalize with
   nothing awaiting is the greeting.
9. Every request extends the last.
- `steps`: every request reports a model TurnStep and every tool a tool
  TurnStep, with the API's usage counts (the plan's gate names TurnSteps;
  the Python suite does not).

### The pieces

- `parity/contract/<name>.json`: one script per file (below). The 21 tests
  are the scripts whose `test` names them; the rest go beyond the suite
  where a clause was thin (several calls in one hop after speech, the
  answer-now request at `max_tool_hops`, `max_tool_hops=0`, the default
  `max_tool_hops`, a call written as text before and after speech began
  (in its own chunk or the speech's, twice in a row, after a malformed
  reply), a malformed reply, a stream that never finishes, fails, raises
  mid-speech, ends `response.incomplete` or `MAX_TOKENS`, barge-ins at
  every point of a turn (mid-unit, on a held opening, before a call runs,
  while an awaited or unawaited tool runs, during a follow-up), several
  parts in one Gemini chunk, an empty reply, an unknown tool, arguments
  the schema refuses or that are not an object, tool results of every
  JSON shape (large numbers, NaN and infinities, nested unicode, null),
  usage counts and tool steps, report steps off, reasoning parts and
  Gemini thought signatures carried back, `respond_with`, `say_line`,
  notes and the system instruction changed between and inside turns).
- Python runner `parity/python/contract_runner.py` (`--write`, `--script
  NAME`, `--engine E`, `--show`): each script on each engine is one
  `run_session(channel, brain=..., session_id="s", allow_unverified=True)`
  over layer 3's in-memory channel and virtual clock (`cases_runner.py`),
  with `voqalize.sdk.brain.time` and `voqalize.sdk.voice.time` both reading
  that clock. Gemini: `GeminiBrain(client=…, system_instruction="be
  brief")` (the model is `DEFAULT_MODEL`; the runner clears `$VOQAL*`) over
  a fake `client.aio.models` that is `engines.py`'s `_GeminiModels` (one hop
  per request, one chunk per part, a final chunk with the finish reason;
  automatic function calling must be off). OpenAI (Python's contract suite
  has no OpenAI engine): `OpenAIBrain(client=…, system_instruction="be
  brief", model="gpt-x")` over a fake `client.responses.create` in
  `test_openai_brain.py`'s style, except that each event is the Responses
  API's JSON read by the openai package's own lenient constructor
  (`openai._models.construct_type`), so Python and Go read the same bytes.
  The brain is `engines.py`'s `Tools` mixed in front of the layer's class.
- Go runner: the test `TestContractResults` in `parity/internal/contract`
  (`PARITY_WRITE_RESULTS=1` writes go.json, `PARITY_PIN_GO=1` the pins):
  each run one `voqalize.RunSession` over an in-memory `Channel` inside a
  `testing/synctest` bubble (layer 3's arrangement), the brain a struct
  embedding `*gemini.GeminiBrain` (`gemini.New` over a scripted
  `gemini.Models`) or `*openai.OpenAIBrain` (`openai.New` over a scripted
  `openai.Responses` whose stream is `ssestream.NewStream` over a decoder
  yielding the same event JSON), with `Greet` defined when the script
  greets. The context is `internal/voicehook.Context` of the embedded
  brain. A run that reaches something still panicking `voqalize: not
  implemented` (the constructor, or a hook whose panic the SDK recovers and
  logs) is listed under `pending` with where it stopped; the report shows
  it `pending`, so the layer lights up as the phase-4 bodies land. Any
  other recovered panic is recorded in the step's `panics`.
- `parity/internal/contract` holds the schema, the assertions, the
  comparison rule and the pins; the report applies them.

The three tools, in both runners (`engines.py`'s):

| Tool | Arguments | Marked needs-result-now | Returns |
|---|---|---|---|
| `show` "Put a section of the screen in front of the caller." | `_Section` "Which part of the screen to show.": `name`, one of `glucose`, `meals`, "Section to show." (Go: struct `_Section`, enum type `Name`, so titles match) | no | `"shown"` |
| `ping` "Say hello to nothing in particular." | none | yes | `"pong"` |
| `boom` "Fail." | none | yes | raises / returns the error `kaboom` |
| `slow` "Take a while." (only with `gated_tools`) | none | no | waits for the gate `tool` (or the turn's cancellation), then `"done"` |
| `lag` "Take a while, then answer." (only with `gated_tools`) | none | yes | waits for the gate `tool` (or the turn's cancellation), then `"late"` |

`show` returns the script's `show_returns` instead of `"shown"` when it has
one (Go: as `any`, so the declaration's result type stays the string's), and
appends `note_in_show` as a note while it runs when the script has one.

Each records `<name> <args as compact sorted JSON> session=<true|false>`
(whether the session was reachable from inside the tool).

### Script files

```json
{
  "name": "a_silent_tool_hop_is_never_reconciled",
  "about": "A hop that only called a tool awaits no finalize ...",
  "clause": "8",
  "test": "test_a_silent_tool_hop_is_never_reconciled",
  "engines": ["gemini"],
  "python_only": "why Go cannot run it at all",
  "go_differs": {"openai": "why Go's run on this engine may differ (Open finding: … until accepted)"},
  "brain": {"max_tool_hops": 3, "greet": "hi", "no_report_steps": true, "reasoning": "low"},
  "hops": [[{"call": "ping"}], [{"say": ["there are three options this morning"]}]],
  "steps": [{"user": "hello"}, {"finalize": {"unit": 1, "heard": "there are three"}}],
  "assert": [{"check": "calls_in_context", "equals": ["call: ping{}"]},
             {"check": "said_last", "equals": "there are three"}]
}
```

- Required: `name` (the file name), `about`, `clause` (one of `1`…`9`,
  `steps`), `hops`, `steps` (non-empty), `assert` (non-empty). Each of the
  21 tests is some script's `test`, exactly once, and every clause has a
  script. No other keys.
- `engines`: absent is both. `python_only` (at least 8 characters): Go
  cannot run the script at all (Go's result `n/a`); with no `go_differs`.
  `go_differs` (engine → reason, at least 8 characters): as layer 3's, per
  engine.
- `brain`: `max_tool_hops` (absent: the default; 0 is Python's 0, Go's
  negative `MaxToolHops`), `no_report_steps` (Python `report_steps=False`,
  Go `NoReportSteps`), `greet` (what `greet` returns), `reasoning` (OpenAI
  only), `sync_tool` (a brain whose one tool is synchronous; Python only),
  and:
  - `respond_with`: `none`, `auto` or `only:<tool>`; each user turn then
    appends the user's text as a note and answers with
    `respond_with(tools=ToolChoice.NONE | AUTO | only(<tool>))` (Go
    `RespondWith` with `ToolChoiceNone`, `ToolChoiceAuto`,
    `ToolChoiceOnly`).
  - `say_line`: `{"line", "remember"?}`; each user turn then appends the
    user's text as a note, speaks the line with `say_line(line,
    remember=…)` (Go `SayLine`), then responds (`respond`, or as
    `respond_with` says).
  - `show_returns`: what `show` returns, any JSON. `{"$float": "nan" |
    "inf" | "-inf"}` stands for that float (JSON has none). A number with
    a fraction or an exponent is a float on both sides (Go: `float64`); an
    integer stays as written (Go: `json.Number`, so integers beyond 2^53
    and int64 survive).
  - `note_in_show`: a note `show` appends while it runs.
  - `gated_tools`: adds `slow` and `lag` (the tools table).
- A **hop** is one model response, used by the next request of the session
  (hops run out: the empty reply). Either a list of items, or `{"items",
  "usage"?, "finish"?}`; `finish` is one of:
  - `stop` (default);
  - `malformed` (Gemini `MALFORMED_FUNCTION_CALL`);
  - `none` (the stream ends with no finishing event);
  - `failed` (OpenAI `response.failed` with error `server_error`; Gemini:
    the stream raises `stream broke` after the items);
  - `error` (OpenAI an `error` event, `rate_limit_exceeded`; Gemini: as
    `failed`);
  - `incomplete` (OpenAI `response.incomplete`; the script must run on
    OpenAI only);
  - any other value in capitals: a raw Gemini finish reason (`MAX_TOKENS`,
    `SAFETY`, …) on the finishing chunk; the script must run on Gemini
    only.

  `usage` is `{"input", "cached_input", "output", "reasoning"}` in the
  voice core's names, reported on the finishing event (Gemini
  `usage_metadata`: prompt, cached content, candidates, thoughts, a zero
  count left out, as the API's proto3 JSON leaves it out and as Go's genai,
  whose counts are plain `int32`, cannot tell it from absent; OpenAI
  `usage`: `input_tokens`, `cached_tokens`, `output_tokens` = output +
  reasoning, `reasoning_tokens`, zeros included). Items, exactly one key
  each (`signature` and `phase` aside):
  - `{"say": [chunks]}`: each chunk its own stream event (Gemini: a chunk
    with one text part, an empty chunk none; OpenAI:
    `response.output_text.delta`).
  - `{"call": name, "args"?: {...}}` or `{"call": name, "raw_args":
    "<json text>"}`: a function call with id `call_<i>_<name>` (`i` the
    item's index in the hop). The arguments are the tool's own; each engine
    sends them as its API declares the tool: Gemini wraps non-empty
    arguments as `{"args": {...}}` (google-genai declares the one model
    parameter under its name, `args`) and sends `{}` otherwise; OpenAI sends
    them flat, as compact JSON text with sorted keys. `raw_args` is sent as
    it is (Gemini: parsed).
  - `{"thought": text}`: a reasoning part (Gemini `Part(text, thought=True)`;
    OpenAI a `reasoning` output item with this `encrypted_content`).
  - `{"wait": gate}`: the stream stops here until a step opens the gate (or
    the turn is cancelled).
  - `{"raise": message}`: the stream raises here (Python `RuntimeError`,
    Go the iterator's / decoder's error); nothing after it is streamed.
  - `{"chunk": [items]}` (Gemini only): `say`, `call` and `thought` items
    as the parts of one stream chunk, each string of a `say` one text part,
    the j-th item's call with id `call_<i>_<j>_<name>`.
  - `"signature": base64` beside a `say`, `call` or `thought`: the Gemini
    `thought_signature` of the item's first part (OpenAI ignores it).
  - `"phase": name` beside a `say` (the script must run on OpenAI only):
    what OpenAI calls the message, `commentary` or `final_answer`. The
    stream then opens the message with a `response.output_item.added` that
    carries it. Without one, no such event is sent.
  When a request may not call a tool (Gemini tool config mode `NONE`, OpenAI
  `tool_choice` `"none"`), the fake drops the hop's calls, as `engines.py`
  does: the model answers instead. OpenAI's stream starts with
  `response.created` and ends with `response.completed` (or as `finish`
  says).
- A **step**, exactly one key (and an optional `note`). Before the first,
  each runner sends `session_start` (session `s`, turn 1, wire version 3,
  capabilities speech_cancel, string_config, turn_steps, redial, late) and
  records it as step 0.
  - `{"user": text}`: a `user_message` with the next turn id (2, 3, …).
  - `{"finalize": {"unit": n, "heard": text}}`: a `finalize` for the n-th
    unit the session started (in `speech_start` order, the greeting
    included), or `{"speech_id": id, "heard": text}`.
  - `{"open": gate}`, `{"interrupt": true}` (an `interruption` through the
    current turn), `{"declare": true}` (declare the tools as the layer
    does — Gemini `_ready`, OpenAI `_portable.declare` — and record what it
    raised; Python only).
  - `{"set_system": text}`: set the brain's system instruction (Python
    `brain.system_instruction = text`, Go `SetSystemInstruction`).
  - `{"append_note": text}`: append a note to the brain's context
    (`append_note` / `AppendNote`).
  - `{"advance": seconds}` (positive): move the clock, firing each timer at
    its own time and settling after each (layer 3's `advance_ms`; Go
    sleeps inside the bubble).
  `engines.py`'s direct `speak` and `silent_call` are hops here: a unit
  spoken is a `say` hop answered by a `finalize` step; a silent call is a
  `call` hop of an awaited tool, so the turn asks again.

After each step the runner lets the session settle (layer 3's rule) and
records:

| Key | What |
|---|---|
| `frames` | what the brain wrote, as protobuf JSON with proto field names (layer 3's rendering) |
| `tools` | the tool invocations during the step |
| `requests` | the model requests during the step, normalized (below) |
| `context` | the brain's whole context after the step, in `engines.py`'s `Engine.context` lines (`internal/voicehook`): `user: <text>`, `model: <text>` per text part (a thought part with text included, as `engines.py` writes it), `call: <name><json.dumps(args, sort_keys=True)>`, `result: <name> -> <error or result>`, `<kind>: ` for a turn with no parts. OpenAI's turns, which `engines.py` does not cover: a results turn is `user`; a call's arguments are its JSON text parsed and re-dumped; a result is named after the call it answers (by `call_id`); a reasoning item renders nothing |
| `tools_read` | how many times the brain read its tools during the step |
| `raised` | a `declare` step's exception, `<Type>: <message>` |
| `panics` | Go only: panics the SDK recovered from a hook |

and, once the steps are done, closes the channel and records how the session
`ended` (`ok`, `error`, `hung`), as layer 3.

### Normalization

Times are not normalized: both runners freeze the clock for the whole run
(Python's virtual loop, and the session's and the voice core's monotonic
reading it; Go's synctest bubble, which the voice core's real clock reads),
so every TurnStep's `start_ms` and `duration_ms` are 0 on both sides and
`first_output_ms` is 0 exactly when a first output came (absent when none).
Speech ids and turn ids are compared as they are: both runners send the
same frames.

Model requests are recorded when the fake is called (Python deep-copies by
serializing then; Go marshals then), so later edits of the context never
show. Then:

- **OpenAI**: the request body as the API would read it. Python: the keyword
  arguments of `responses.create`, through `json.dumps` (they are the body).
  Go: `json.Marshal(params)` (`ResponseNewParams` marshals to the body),
  plus `"stream": true`, which `NewStreaming` always adds to the body and
  which the params therefore never carry. Nothing else is touched: OpenAI
  reads an absent key and a zero value differently (`store`), so a dropped
  `false` is a real difference. The scripts set no `RequestOptions` /
  `options` (those patch the body outside the params).
- **Gemini**: `{"model", "contents", "config"}` in the API's camelCase JSON:
  Python `model_dump(mode="json", by_alias=True, exclude_none=True)` of each
  `Content`, Go `json.Marshal` of each `*genai.Content` (genai's JSON tags
  are the API's names). The config:
  - `tools`: the function declarations of every tool, flattened into one
    list. Python hands google-genai callables, which it declares on the way
    out (`_transformers.t_tools`, `FunctionDeclaration.from_callable(…,
    use_json_schema=True)`, Gemini API, not Vertex) and merges into one
    `Tool`; the runner calls that same transformer. Go builds the
    `*genai.Tool` values itself; how many `Tool` objects carry the
    declarations is not compared (the API reads them alike). Anything a Go
    `Tool` holds besides declarations is kept as `{"(other tool)": …}`.
  - `systemInstruction`: its text (Python keeps a `str`, which google-genai
    turns into a user Content on the way out; Go holds the `*genai.Content`).
  - `automaticFunctionCalling` is dropped from Python's: it is google-genai's
    client-side switch and never reaches the API (Go's genai has no
    automatic function calling at all). The fake asserts it is off whenever
    tools are declared, as `engines.py` does.
  - Every other config field is compared as it is
    (`thinkingConfig`, `toolConfig`, …).
  - Then, on both sides, every key whose value is null, `""`, `false`, `{}`
    or `[]` is dropped: Go's genai types are `omitempty` throughout (a
    `Part{Text: ""}`, `Thought: false`, a `FunctionCall` with empty `Args`
    marshal to nothing), and the API reads an absent and an empty field
    alike. The rule does not reach inside user data — `args`, `response`,
    `parametersJsonSchema`, `responseJsonSchema` — where a value is the
    user's and is compared as it is (only the key itself goes when its
    value is empty).
- Frames, tool invocations, context lines and the declare error are not
  normalized.

### Assertions

Each `assert` item is `{"check", …, "engines"?}`; `engines` limits it. The
checks, evaluated by `parity/internal/contract` on any run (Python's must
pass them all; the report also shows whether Go's does):

| Check | Fields | Holds when |
|---|---|---|
| `shape` | `step`, `equals` | the step's speech, as `engines.py`'s `shape` (`[`, each chunk's text, `]`), equals |
| `units` | `equals` | the units are balanced (below) and there are that many |
| `units_balance` | | every `speech_start` has its `speech_end` before the next start, none left open |
| `tools` | `equals` | the invocations over the run, without the session flag, equal |
| `tool_count_max` | `name`, `max` | that tool ran at most `max` times |
| `unanswered` | | in the final context no call lacks a result (`test_brain_contract.py`'s `_unanswered`) |
| `result_has` | `all` | a `result:` line of the final context contains all the strings |
| `declare` | `equals` | the first request declares exactly these names with these descriptions |
| `declared_every_request` | `equals` | every request declares these names, in order (and one went out) |
| `session_seen` | | a tool ran, and every tool ran with the session |
| `tools_read` | `step`, `equals` | the tools were read that many times in the step |
| `said`, `said_last` | `equals` | the final context's `model:` lines equal / end with |
| `context`, `calls_in_context` | `equals` | the final context / its `call:` lines equal |
| `requests_extend` | `order` | each request's text (Gemini: every part's text; OpenAI: every input message's content) starts with the previous request's, and the last holds `order` in order (`engines.py`'s `sent_text`) |
| `requests` | `equals` and/or `min` | the number of requests |
| `raised` | `step`, `contains` | the step's `raised` contains it |
| `answer_now` | `request` | that request, and no other, may not call a tool (Gemini tool config `NONE`, OpenAI `tool_choice` `"none"`) |
| `retry_note` | `request` | that request, and no other, ends with the retry note (`voice.RetryText`), and the note is not in the final context |
| `turn_steps` | `equals` | the TurnSteps sent, `model` or `tool <name>` each, equal |
| `step_counts` | `index`, `equals` | the n-th TurnStep's counts equal (protobuf JSON: counts are strings) |

### Results, pins, comparison

`parity/contract/results/{python,go}.json`: `{"source", "runs": [{"name",
"engine", "steps": [{"frames", "tools", "requests", "context",
"tools_read", "raised"?, "panics"?}], "ended"}], "pending": [{"name",
"engine", "why"}]}` (`pending` only from Go), sorted by name and engine; not
committed (CI uploads them as the `parity-contract` artifact). A Go run
matches Python's when, step by step, the frames are equal and in order (JSON
equality), the tool invocations are equal and in order, the requests are
equal and in order (JSON equality: objects by key, numbers by value), the
context lines are equal, `tools_read`, `raised` and `panics` are equal; and
`ended` is equal (a difference in a JSON value names up to four differing
paths, so one does not hide the next). A `go_differs` engine's Go run is pinned in
`parity/contract/go_differs/<name>.<engine>.json` (`make
parity-contract-pin`, run deliberately after reading the difference) and
held to the pin by the same rule.

### Turns one at a time

A script never sends a user message while the previous turn may still run
(a `wait` gate not yet opened, a gated tool still waiting) unless an
`interrupt` ended that turn first. Python runs a session's turns one after
another; Go runs a turn that starts while another is still there side by
side, so the order of the two turns' frames, tool invocations and requests
is not fixed in Go's run (an accepted difference, not something a script
compares). Go's runner enforces the rule: it counts the turns inside
`OnUserMessage` and fails the script (`TestContractResults`) when one starts
while another is still there. A scenario that needs two turns at once would
compare each turn's records as a multiset; no committed script needs that.

`a_sync_tool_is_refused` is `python_only`: Go has no synchronous/asynchronous
split (every `voice.Tool`'s `Fn` runs in the turn's goroutine and takes its
ctx), so a tool that would hold the event loop cannot be written.
