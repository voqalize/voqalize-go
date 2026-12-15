# Phase 3 seams

The phase-3 skeleton fixes the exported API of package `voqalize/stage` (every
phase-3 item of `parity/surface.yaml`: all 74 names of Python's
`voqalize.sdk.stage` and their members, plus the Go-only constructors, option
structs and constants), the `voqalize stage gen|check|schema` and `voqalize
types --scene` CLI declarations, and the internal seams between the five
builders. This file is the contract between them. The Python SDK
(voqalize-agent-sdk 0.18.0, `make parity-python` →
`parity/.venv/lib/python3.12/site-packages/voqalize/sdk/stage/`) is the spec
for behaviour, and `~/Desktop/voqalize/worktrees/phase3-plan.md` the plan;
this file only says who owns what, how the parts meet, and the mapping rules
the skeleton chose.

Rules for every builder (as in phase 1):

- Do not change an exported name, type or signature without asking: the
  parity bench (`make check`) and the other builders depend on them. Adding
  an exported name means a `surface.yaml` entry (and asking first).
- Stub bodies are `panic("voqalize: not implemented")`. Replace them; leave no
  reachable panic. Unexported state is yours to add (each stub struct says
  "the rest of the state is X's").
- No sleeps in tests. The Stage takes its clock as `StageOptions.Clock` and
  `WatchOptions.Sleep`, so tests (and the bench) drive time themselves;
  `internal/clock.Fake` or a `testing/synctest` bubble for the rest. `-race`.
- No new dependency of the root module (the plan): no `golang.org/x/text`
  either (see "Unicode" below). `go 1.26` stays the floor.
- Keep internals in `internal/...` or unexported. `gosurface` fails when an
  exported item names an unexported or internal type.
- Log with `log/slog` where Python logs with loguru, same level and the same
  text (Python's `{!r}` as Python's repr: `internal/pystr`). The Stage and
  the CueParser log to `opts.Logger` (nil: `slog.Default()`); the Mirror to
  `slog.Default()`.

## Who owns what

| Builder | Owns (files) | Ports (Python tests in `tests/unit/stage`) |
|---|---|---|
| SP spec | `stage/policy.go`, `stage/moves.go`, `stage/spec.go`, `stage/spec_tree.go`, `stage/kits.go`, `stage/kits/` (never edited: byte copies of Python's), `internal/pyjson/dump.go` (new), `cmd/voqalize/stage_schema.go` | `test_moves.py`, `test_kits.py`, `test_spec.py` (all but its gen/CLI tests) |
| CU cues | `stage/cues.go`, `stage/labels.go`, `stage/promises.go`, `internal/pyunicode/` (new, see "Unicode") | `test_cues.py`, `test_labels.py`, `test_promises.py` |
| DI director | `stage/director.go`, `stage/speaker.go` (new: the Cued Speaker), `stage/state.go`, `stage/wire.go`; the `unit:"ms"` rule in root `app_events_lax.go` and `internal/pyjson/marshal.go` | `test_director.py`, `test_director_live.py`, `test_landing.py`, `test_react.py`, `test_state.py` |
| GN gen | `stage/gen.go`, `stage/check.go`, `internal/callguard/` (bodies), `cmd/voqalize/stage.go`, `cmd/voqalize/types.go` (`--scene`), `cmd/voqalize/main.go` root usage/help (now listing `stage`), the gen fixture set and its Python generator | `test_check.py`, `test_example.py`, the gen/CLI tests of `test_spec.py` |
| BL bench | the Stage case layer under `parity/` (format, Python runner, Go runner, report section, `parity/CONTRACT.md` section, Makefile target), `--fail-on-skip` (`cmd/voqalize/main.go` conformance flags + `conformance`) | — |

Each builder writes its own tests next to its files (`stage/<file>_test.go`).
For a Python test that cannot apply in Go, write the reason in the Go test
file as a comment naming the Python test (`// test_x: not ported: <reason>`):
gate 2 counts each Python test as ported or reasoned.

Shared files with more than one builder touching them, by region:
`cmd/voqalize/main.go` (GN: the `stage` dispatch, root usage/help and its
tests; BL: the conformance flag list and help), `Makefile` (GN:
`parity-stage-gen`; BL: `parity-stage`), `parity/surface.yaml` (whoever adds
a name; the skeleton already lists every name). Keep edits to your region.

## Package layout

One flat package `voqalize/stage`: Python's submodules are files.

| Python | Go file | Builder |
|---|---|---|
| `stage/__init__.py` docstring | `stage/doc.go` (the mapping rules below, for users) | — |
| `policy.py` | `policy.go` (`MoveClass`, `Delivery`, `Policy`, `Policies`, `Cueable`) | SP |
| `moves.py` | `moves.go` (`Move`, `MoveSet`, `MaxArgs`, `MaxToolArgs`) | SP |
| `spec.py` | `spec.go`, `spec_tree.go`, `kits.go` | SP |
| `cues.py` | `cues.go` | CU |
| `labels.py` | `labels.go` | CU |
| `promises.py` | `promises.go` (`ClaimGap` lives here, as in Python) | CU |
| `wire.py` | `wire.go` | DI |
| `state.py` | `state.go` | DI |
| `director.py` | `director.go` (+ `speaker.go`) | DI |
| `gen.py` | `gen.go` | GN |
| `check.py` | `check.go` | GN |
| `voice._CALL_KEYS`, `_looks_like_call`, `_SPOKEN_CALL` | `internal/callguard` | GN (`CallKeys` is already filled in) |
| `cli.py` `stage` / `types --scene` | `cmd/voqalize/stage.go`, `stage_schema.go`, `types.go` | GN, SP (schema) |

## 1. SP → everyone: the spec and the moves

- `Move` is a plain struct; `Move.Validate()` holds every `Move.__post_init__`
  rule with Python's ValueError text. It uses `Tokens` (CU) for the
  object/claim word rule and `internal/callguard.CallKeys` for the verb rule.
  Until CU lands, SP's tests of those two rules wait for the integration
  branch (or SP tests them with ASCII words only, which `Tokens` keeps as
  they are).
- `NewMoveSet`/`MoveSet.Add` validate each move then check id and verb
  uniqueness with Python's messages. The zero `MoveSet` is usable (lazy maps).
  `Verbs()` is sorted. `All()` yields in insertion order.
- `LoadSpec(data)`: strict decoding = pydantic's `model_validate_json` over
  the whole document: an unknown key, a key in another case, a wrong type
  (pydantic's JSON-mode strictness for str/int/bool: a JSON string is not an
  int) is refused; `extra="forbid"` everywhere; every `Field` constraint
  (`pattern`, `ge`, `le`), every `Literal`, every `model_validator` in
  Python's order (mode="before" kit merge first, then field validation, then
  each model's after-validator bottom-up, then `StageSpec._unique`). Error
  text: the Python ValueError message where a validator raises one; for the
  rest, a message naming the JSON path and the problem (pydantic's exact
  ValidationError text is not reproduced: a documented residue).
- Kit merge (`_with_kits`) runs on the parsed tree (`internal/pyjson`) before
  typed decoding, exactly as Python merges dicts: the kit's parts dumped with
  `exclude_defaults`, the comparison "same part" done by decoding the
  document's part and comparing typed values.
- Defaults: decoding fills Python's non-zero defaults in explicitly
  (`ArgSpec.Type`/`FieldSpec.Type` "string", `ItemSpec.Type` `ScalarString`,
  `SliceSpec.Window` 20, `EventSpec.Op` "merge", `EventSpec.React` "note").
  Every method also reads a zero value as that default, so a spec literal
  built in Go behaves the same.
- `ArgSpec.Default` (`Value`): `int64` for a JSON integer, `float64` for a
  JSON float (a number with `.`, `e` or `E`), `string`, `bool`, nil. An
  integer outside int64 is refused (Python takes any int: residue, document
  it in the test).
- `PluginSpec.Deadline` is read from `deadline_ms` (whole ms) and written back
  as whole ms.
- `(*StageSpec).tree() pyjson.Object` (stub in `spec_tree.go`) is the seam to
  GN: `model_dump(mode="json", by_alias=True, exclude_defaults=True)`, keys in
  field order, `$schema` kept when set. `Canonical` = `tree()` minus
  `$schema`, written with `pyjson.DumpWith(…, {Compact: true, NoASCII: true,
  SortKeys: true})`. Note pydantic's `exclude_defaults` compares with `==`:
  `1.0 == 1` and `True == 1`, so a float default `0.0` and so on follow
  Python's equality, not Go's types.
- `internal/pyjson.DumpWith` (stub in `dump.go`): json.dumps with indent,
  separators, ensure_ascii and sort_keys. GN uses it for `RenderJSON` /
  `RenderTypeScript` (`{Indent: 2, NoASCII: true}`), SP for `stage schema`.
- `SpecSchema()` returns pydantic's `model_json_schema(by_alias=True,
  mode="validation")` of `StageSpec` with `$schema` and `title` first, as
  `wire.JSON` in json.dumps default form with Python's key order. Generate it
  by code that mirrors pydantic's rules, and pin it with a test comparing
  against Python's output (the gen fixture set holds `stage.schema.json`).
- `LoadKit(id)` reads `Kits` (embed of `stage/kits/*.json`, byte-identical to
  Python's: their sha256 are in python.json's `KITS_DIR` value) and wraps
  `ErrNoKit`.
- `Policies`, `ResultTimeouts`, `PluginClasses`, `PluginDeadlines` are filled
  in by the skeleton (values equal Python's). Read-only by convention.

## 2. CU: cues, labels, promises

- Positions are code points. `CueParser` keeps the unit's said text as
  `[]rune` (or tracks rune offsets) so `Before`, `pos`, `AtChars`, `MaxCue`,
  `MaxArg`, `_clip` and `_word_start` count as Python's `len` and slicing do.
- Regexes: Python's `str.split()` (no argument) splits on Unicode whitespace
  incl. `\x1c-\x1f` and `\x85`; `str.isspace`, `str.strip()` the same set;
  `re` `\s` (str pattern) is Unicode whitespace too. Port each exactly (Go's
  `strings.Fields`/`unicode.IsSpace` differ on `\x1c-\x1f`): put the Python
  whitespace set in `internal/pyunicode`.
- `_CUE` is DOTALL and its verb group is `[A-Za-z]+` (lowercased after);
  `_parse` rules as written.
- `CueParserOptions.Check` returns `(RawCue, bool)`; the parser keeps
  `RawCue.Resolved` non-nil when set (`[]string{}` for a no-argument cue).
- `AutoCue.Offset` 0 = Python's two-tuple; `_word_start` clamps.
- `Fold` = NFKC, `casefold`, U+2019→`'`, NFD, drop U+0300–U+036F, NFC.
  `Tokens` splits on Python's `unicodedata.category(c)[0] in "LMN"` or `'`.
- `MatchLabel` dedupes options keeping first order (`dict.fromkeys`), Dice
  as float64 (`2*len(a&b)/(len(a)+len(b))`, compared with `==` to the best,
  as Python does).
- Promises: port the tables (`_ANY_VERB`, `_ING`, `_INFINITIVE`, `_GERUND`,
  `_ES_VERBS`, `_NOT`, `_IF`, `_SI_IF`) and the regexes as written; `_LEADS`
  order matters (first lead that yields verbs wins).

### Unicode

Python 3.12 (the bench's pin) has Unicode 15.0.0; Go 1.27's `unicode` is
17.0.0, and NFKC/NFD/NFC need `golang.org/x/text`, a new dependency the plan
forbids. So CU generates the tables from Python itself:
`internal/pyunicode` holds generated Go tables (decomposition and
composition for NFC/NFD/NFKC/NFKD, casefold mappings, general category's
first letter, Python's whitespace set) written by a script in
`internal/pyunicode/gen/` (Python, run with `parity/.venv/bin/python -I`,
from `unicodedata` 15.0.0), checked in, with a test that reruns the script
when the venv exists and fails on a difference, and a fuzz test against
Python on random strings. Only the code points that matter need tables
(everything else is identity), but the decomposition data must be complete.
This makes Go agree with Python code point for code point, so no residue is
expected; record anything found in this file.

Found (CU): no residue. `internal/pyunicode` matches Python 3.12.5 on every
code point (NFC/NFD/NFKC/NFKD, casefold, category, isspace, isprintable,
repr) and on random strings; `stage/testdata/cu/python.json.gz` (2895 parser
runs, fold/tokens, sentences, match_label, claim_in, promise_in) matches in
full. Two notes, both Python's own behaviour and kept: the parser's spoken
text depends on chunking (spaces/tabs opening a chunk after a said space are
skipped, so "a  b" fed per character speaks "a b"); and a Go chunk that is
not valid UTF-8 reads its bad bytes as U+FFFD. `pyunicode.Repr` is Python's
repr(str) for every builder's `{!r}`.

## 3. DI: director, state, wire

### Wire messages

- Actions (`StageCue`, `StageMove`): `ActionName()` pins the name;
  `voqalize.ActionPayload` writes them; field order = Python's. No
  `omitempty`: every field is sent. The Stage always sets non-nil `Args` and
  `When` ("now" when the caller gave "").
- App events (`StageResult`, `StageProgress`, `StageHello`, `StageEvent`):
  `EventName()` pins the name; read by `StageEvents` / `StagePageEvents`
  (`*voqalize.AppEvents`, filled in by the skeleton). Python fields with a
  default are `omitzero` (optional on decode); `X | None` is a pointer.
- Literal fields (`Outcome`, `Fired`, `Phase`, `By`) have `UnmarshalText`
  refusing any other value (the lax reader hands a type with UnmarshalText
  to encoding/json, which calls it for a JSON string and refuses anything
  else). `StageEvent.By` "" reads as "visitor".
- `Refusal.UnmarshalJSON` reads strictly (no extra key, exact case, `arg` and
  `why` required strings, `options` an optional list of strings, null
  refused), because the root reader ignores unknown keys in a nested struct
  that is not an action or event.
- `StageEvent.Data` is `map[string]wire.JSON` so numbers keep int/float. The
  root lax reader stores a raw type's value (`pyjson.IsRaw`, e.g.
  `wire.JSON`) as `pyjson.Dump` writes it, so NaN/Infinity are kept, as in
  Python's `Any` (documented on `AppEvents.Parse`).
- **`unit:"ms"`** (DI, root): a `time.Duration` (or `*time.Duration`) field
  tagged `unit:"ms"` travels as whole milliseconds. Reading (root
  `app_events_lax.go`): Python's lax int rules, times `time.Millisecond`,
  refusing an overflow. Writing (`internal/pyjson/marshal.go` `toTree`): the
  duration truncated toward zero to whole ms, as an integer. Document it on
  `voqalize.AppEvent`/`Action` and in `cmd/voqalize`'s types doc
  (`internal/tsgen`/`JSONSchema` already type a Duration as an integer).
  `PluginSpec.Deadline` uses the same tag for SP's dump.

### State (`Mirror`)

- `NewMirror(spec)`; values kept as an ordered tree (`pyjson.Object`) so int
  vs float, key order (`{**before, **kept}`) and `_say`'s `str()` (Python's
  `str(2.0)` is `2.0`, `str(True)` is handled first as yes/no) match.
  `_keep`'s type checks follow Python's `isinstance` (a bool is not a number;
  an int is a number; a float is not an integer).
- `note.format_map(_Blank)` (`stage/pyformat.go`): `{name}`, `{{`/`}}`,
  `!r`/`!s`/`!a`, `[int]` indexing and str format specs as Python (tested
  against the venv); what Python raises on is an error, which Fold logs,
  leaving the note out (Python raises after folding). Missing names format
  as "". The note's first letter is upper-cased with Python's own table
  (`stage/pyupper.go`, generated: ß is SS, Unicode 15.0.0).
- "Unchanged" is Python's `==` over the trees (any key order, 1 == 1.0 ==
  True, NaN equal to NaN: live Python reads each page message with
  `json.loads`, which gives every NaN as one float object, and `==` of two
  dicts or lists takes the same object as equal, so NaN sent again is
  unchanged).
- `Value` returns the slice as `wire.JSON` (json.dumps default form).
- A lone surrogate from the page (kept as WTF-8 in the tree) is one U+FFFD
  per code point in `Read`, `Value`, notes and logs; Python keeps it.
- `Version` of an undeclared slice is 0 (Python: KeyError).

### Director (`Stage`)

- `NewStage(dispatch, moves, opts)`; `opts.Clock` (nil: `time.Now`) is the
  only clock; timeouts from `ResultTimeouts`, then `opts.ResultTimeout` for
  every class when not 0, then `opts.ResultTimeouts` per class (Python's
  `result_timeout_s=0` is every class 0 in `opts.ResultTimeouts`; Go's
  `ResultTimeout` 0 means the default).
- One mutex; every exported method takes it. Every callback (Dispatch,
  Resolve, OnDrop, OnProgress, OnUnkept, OnLanded, Fits; the parser's Check,
  OnUnknown and Backstop) runs in Python's order on the caller's goroutine
  with the mutex released around it (orchestrator override, parity: Python
  lets a callback call the Stage back). A callback sees the state Python's
  would at that point; a move another goroutine settles meanwhile is not
  settled twice (a result whose move was abandoned or expired while OnLanded
  ran comes back Late; Expire skips a flight settled while dispatching).
- `Cued(out)` returns an unexported Speaker (`speaker.go`): `Start` — if a
  unit was opened before in this turn's Speaker, unit++ and append "\n" to
  the turn's said text — makes a fresh parser via the director's parser
  factory and calls `out.Start()`; `Chunk(text)` feeds the parser, sends the
  released cues (`Cue` for each; a Dispatch error is returned at once,
  before the text is passed on, as Python raises before it yields the
  text), appends the speakable text to the turn's said text and calls
  `out.Chunk` when non-empty; `End` flushes, sends,
  passes the rest on, then `out.End()`. A Chunk before any Start is fed to
  the unit-0 parser Python creates up front and passed on (out then errors).
- The parser factory: `NewCueParser(s.moves.Verbs(), CueParserOptions{Auto:
  opts.Backstop, Unit: unit, OnUnknown: <drop unknown_verb>, Check: <s.check,
  which runs _admit and returns raw with Resolved set>, Logger:
  opts.Logger})`. The Speaker holds no lock while it feeds the parser;
  `check`, `OnUnknown` and `Cue` take the Stage's lock themselves (and
  release it around user callbacks). The unit-0 parser is made when first
  needed (Python makes it up front: same behaviour).
- `Handle(ev)`: accept `StageResult`, `*StageResult`, … (value or pointer);
  return values (`StageResult`, `StageProgress`, `Folded`) or nil.
  `model_copy(update=…)` is a struct copy.
- `Send(move, args ToolArgs, opts)`: `ToolArgs` (ordered name/value pairs,
  orchestrator override: the tool's order on the wire, payload bytes equal
  Python's; a name twice counts once at its first place with its last
  value, as `dict(pairs)`). A bad `When` or a value that is not an
  `ArgValue` (nil, string, bool, any int kind, float32/64, `[]string`, named
  types of those kinds) fails as Python's StageMove does: after the move is
  minted, registered (and made the running move when serial) and logged, so
  call_refs count as Python's (override). A queued move's error, raised by
  Python out of handle/expire, is logged at error level (Go-only line).
  `Refused` comparisons use Python's dict equality of args (`1 == 1.0 ==
  True`, exact int/float comparison, NaN unequal).
- `Watch(ctx, onExpired, opts)`: `wait = Poll` or `min(Poll, max(0,
  due-now))`; `opts.Sleep` (nil: a real timer honouring ctx).
- `_reacted_at = -inf`: a "never reacted" flag.
- Logging: every loguru line of director.py, same text; floats as Python
  formats them (`{:.0f}` rounds half to even).

## 4. GN: gen, check, CLI

- `PageSpec`/`RenderJSON`/`RenderTypeScript`/`RenderPrompt` are byte-equal to
  Python's for every spec in the fixture set. Build them from SP's
  `(*StageSpec).tree()`, dropping keys as `page_spec` does, and write with
  `pyjson.DumpWith`.
- `RenderGo(spec, pkg, source, command)`: Go's counterpart of
  `render_python` (no Python counterpart to byte-compare). Contents: header
  `// Code generated from <source> by "voqalize stage gen". DO NOT EDIT.` and
  the command; `package <pkg or spec.ID>`; `const SpecSHA256`; the spec
  (canonical JSON in a raw string, loaded once with `stage.LoadSpec` into
  `var Spec = must(...)` or equivalent); one `<Camel>Args` struct per move
  with json tags (required → value, optional/default → pointer or
  `omitzero` + a doc line naming the default; enums as typed string
  constants); one `var <Camel> = stage.Move{...}` per move (names as
  `_names`: last part, or the whole id when two share it); `Moves` (a
  `*stage.MoveSet`); `PromptLines []string`; for slices, a `SliceID` type
  with its constants and a `ReadRequest` struct. gofmt-formatted (run
  `go/format` on the output). A Go keyword is never a problem (fields are
  exported). Text Go refuses even in a comment (NUL, a BOM, bytes that are
  not UTF-8) is written as an escape. RenderGo returns an error when
  `go/format` cannot read the file (a `--go-package` that is not an
  identifier), never an unformatted file. Add a test that compiles the output of
  every fixture (`go vet` on a temp module, or `go/types` with the stage
  package importer).
- `CheckSpec(spec, budget)` with Python's order and messages; `_guard` uses
  `internal/callguard` (`LooksLikeCall`, `SpokenCall`), which GN ports from
  `voice.py` exactly (`_CALL_HEADS`, `_WRAPPERS`, `_IDENTIFIER`,
  `_SPOKEN_CALL`, casefold of the opening). Phase 4's VoiceCore will call
  the same package.
- CLI: argparse behaviour as `parseTypes` does it (prefixes, `--opt=value`,
  `-ovalue`, `--`, `-h`, unrecognized arguments reported by the root parser,
  exit 2 on usage errors), messages and outputs as `cli.py`'s
  `_stage_gen`/`_stage_check`/`_spec_or_exit`/`_write`/`_tally` (stderr
  lines `"<n> moves → <out>"`), with `--go`/`--go-package` in place of
  `--py`, and Go's "is not a valid Stage Spec" message carrying the Go error
  text. The `command` string in headers is Python's form with `--go`. Root
  usage/help list `stage`; the `invalid choice` message names `'types',
  'stage', 'conformance'` in the order Go's parser declares them (update
  `TestRootIsArgparses`). `voqalize types --scene SPEC -o OUT` = `stage gen
  SPEC --go OUT`; without `-o` it is Python's SystemExit message.
- Fixtures (gate 4): `parity/stage/specs/*.json` (the two kits wrapped in
  specs, the example `scene.json` from the Python repo's
  `examples/stage_shop`, and specs covering every field, default and
  validator branch, non-ASCII text, floats/ints in defaults, every check
  finding), a Python script `parity/python/stage_gen.py` writing
  `parity/stage/expected/<name>.{ts,json,prompt,check}` and
  `stage.schema.json` with the pinned SDK, a `make parity-stage-gen` target
  (part of `make check`'s generated outputs), and a Go test comparing
  byte for byte.

## 5. BL: the Stage case layer and --fail-on-skip

- Format (document in `parity/CONTRACT.md`, "Layer 3s: Stage cases"): one
  JSON file per case under `parity/stage/cases/`: the moves (or a fixture
  spec path), `StageOptions` that are data (timeouts, a scripted resolve
  table, a scripted backstop table, a mirror from the spec), and steps:
  `turn` (units of chunks fed through `Cued` over a recording Speaker),
  `page` (an RTVI ui-event JSON parsed with `StagePageEvents` and handed to
  `Handle`), `advance` (ms on the fake clock), `send`, `landed`, `expire`,
  `abandon`, `holding`, `take_lines`, `reaction`, `take_reaction`,
  `visitor_spoke`, `begin_turn`, `end_turn`, `running`. What each step
  records: speech passed on, actions dispatched (payload bytes from
  `ActionPayload` / `Action.to_payload` + json.dumps), return values
  rendered in one JSON convention (durations as ms numbers, None/nil as
  null), callback calls (`on_drop`, `on_progress`, `on_unkept`,
  `on_landed`).
- Python runner (`parity/python/stage_runner.py`, a fake `clock` and the
  `cued` generator driven by the steps) and Go runner (a test in
  `parity/internal/stagecases`, `StageOptions.Clock` on a fake time). Results
  `parity/stage/results/{python,go}.json` (not committed); the report
  compares and adds a section; accepted differences pinned like layer 3's
  `go_differs`.
- `--fail-on-skip`: a `voqalize conformance` flag (bool, default false,
  usage "exit 1 when a scenario is skipped"), Go-only: add it to the FlagSet,
  the options list and the help text, a `go_only` entry for `cli:voqalize
  conformance --fail-on-skip`, and the matching field on
  `conformance.SuiteOptions` for `conformance.Run` (a skip fails the test),
  covered by `SuiteOptions`' existing go_only entry. Note the Python
  follow-up in the handoff.

## 6. Python default / None mapping (the rules the skeleton chose)

1. Durations are `time.Duration`, instants `time.Time`, unit suffix dropped;
   on the wire `unit:"ms"`. Python's `float` seconds from the clock become
   Durations from `opts.Clock`.
2. `X | None` on the wire messages → pointer (`StageResult.Detail`,
   `Fired`, the `*_ms` timings, `StageEvent.CallRef`). Elsewhere → the zero
   value where it can never be a real value: `Move.Verb` "", `Running.Phase`
   "", `Refused.CallRef` "", `Folded.Note` "", `Folded.Ask` "",
   `StageSpec.Schema` "", `Landing.Result` nil, `Landing.Args` nil (a cue),
   `ArgSpec.Default` nil.
3. nil vs non-nil empty slice is meaningful (Python's None vs ()) for
   `RawCue.Resolved`, `ArgSpec.Enum`, `FieldSpec.Enum`, `ItemSpec.Enum`,
   `FieldSpec.Fields`, `KitUse.Moves`: keep non-nil-ness when copying
   (`slices.Clone` keeps it).
4. Returns of `X | None` → `(X, bool)` (`MatchLabel`, `PromiseIn`,
   `MoveSet.Get/ByVerb`, `StageSpec.Slice/Event/Get`, `Stage.MoveOf`,
   `Stage.Abandon`, `Stage.Hello`, `Stage.NextDeadline`, `Mirror.Fold`,
   `Mirror.Value`, `CheckCue`, `Resolve`); or "" where "" is never a value
   (`Stage.Cue` and `Send` call_refs, `Busy`, `Queued`, `Reaction`,
   `TakeReaction`, `Landed`, `OnLanded`); `Handle` returns `any` (nil).
5. KeyError → `(zero, false)`, `ErrNoKit`, `ErrUnknownMove`, or 0
   (`Mirror.Version`). ValueError while building → an error return
   (`Move.Validate`, `NewMoveSet`, `MoveSet.Add`, `LoadSpec`).
6. Python defaults that are not Go zero values: spec fields (decoding fills
   them; zero reads as them), `StageEvent.By` ("" = visitor),
   `StageMove.When` (the Stage sets "now"), `Folded.Changed` (the Mirror
   sets it), `SliceSpec.Window`. Keyword-argument defaults become: option
   structs whose zero value is Python's default (`SendOptions.NoQueue` for
   `queue=True`, `WatchOptions.Poll` 0 = 250 ms), or an explicit argument
   the caller passes the constant for (`Holding(HoldingLine)`,
   `CheckSpec(spec, PromptBudgetTokens)`).
7. Read-only Python mappings (`POLICY`, `RESULT_TIMEOUTS`) are exported Go
   maps, read-only by convention.
8. Text positions and lengths are code points.

## Open questions (owner input may be needed)

Choices the skeleton made that the plan did not settle:

1. **Wire durations**: `StageResult.Took` etc. are `time.Duration` (owner
   decision) and travel as ms through a new struct tag `unit:"ms"` that the
   root JSON reader/writer honour (a root change, DI). The alternative was a
   stage-only `Millis` type (not a `time.Duration`).
2. **`StageEvent.Data` is `map[string]wire.JSON`** (to keep Python's
   int/float distinction, which the Mirror's checks and notes depend on),
   not `map[string]any`.
3. **`Stage.Handle(ev) any`**: one method returning a StageResult,
   StageProgress or Folded value (or nil), rather than four typed methods.
4. **Callbacks run with the Stage unlocked, in Python's order, and may call
   it back** (orchestrator override of the skeleton's "under the lock").
5. **`NewStage(dispatch func(voqalize.Action) error, moves *MoveSet, opts)`**:
   dispatch returns an error (so `s.Dispatch` fits directly); `Cue`, `Send`
   and the Cued Speaker return Dispatch's error.
6. **`StageOptions.Logger` and `CueParserOptions.Logger`** (Go-only fields):
   so a brain's Stage logs carry the session; Python logs inside the session
   context.
7. **`RenderGo(spec, pkg, source, command)` and `--go-package`** (Go-only
   flag; package defaults to the spec's id).
8. **`LoadSpec([]byte)` + `LoadSpecFile(path)`**, with no mapping form
   (Python's `load_spec` takes str | Path | Mapping).
9. **`StageMove.Args`, `Send`'s args and `Landing.Args` are `ToolArgs`**
   (ordered pairs; orchestrator override: Python keeps the tool's order and
   so does the wire). Go-only names `ToolArg`, `ToolArgs` (Get,
   MarshalJSON, UnmarshalJSON keeping the order).
10. **`Send` fails a bad ArgValue after minting and registering**, as Python
    does (orchestrator override of the skeleton's "before minting").
11. **`Mirror.Value` returns `wire.JSON`**, and `Mirror.Version` of an
    undeclared slice is 0 (Python raises KeyError).
12. **Unicode tables generated from Python** (`internal/pyunicode`) instead
    of `golang.org/x/text` + Go's Unicode 17: exact parity, no new
    dependency, but a table generator to maintain (rerun when the pinned
    Python moves to a new Unicode version).
13. **Typed constants for every Literal** (`OutcomeApplied`, `FiredAnchor`,
    `ScalarString`, `DroppedUnresolved`, …: 31 go_only names) and
    `UnmarshalText` on the four Literal types the page sends; anonymous
    Literals (`EventSpec.Op`, `React`, `Policy.TellsModel`, `Finding.Level`,
    `StageMove.When`, `Refused.Why`, `ArgSpec.Type`) stay plain strings.
14. **`--fail-on-skip` is specified here but declared by BL** (flag, help,
    `SuiteOptions.FailOnSkip`, go_only entries), since it is an
    implementation of the conformance CLI rather than a Stage name.
