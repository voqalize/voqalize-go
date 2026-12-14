# Parity bench formats

The parity bench proves the Go SDK matches the Python SDK, which is always the
reference. This file defines every file the bench reads or writes. The Python
release the bench compares against is pinned in `parity/PIN`
(`voqalize-agent-sdk==0.18.0`); the wire definition is
`proto/voqalize/frames/frames.proto` from the matching voqalize tag
(`proto/PIN`).

| File | Written by | Committed |
|---|---|---|
| `parity/surface/python.json` | `parity/python/surface.py` (`make parity-python`) | yes |
| `parity/golden/frames.json` | `parity/python/golden.py` (`make parity-python`) | yes |
| `parity/surface/go.json` | `parity/cmd/gosurface` (`make parity-go`) | yes |
| `parity/surface.yaml` | people (and the bump PR) | yes |
| `parity/golden/go-results.json` | a Go test (from phase 1) | yes, once it exists |
| `parity/report.md` | `parity/cmd/report` (`make parity`) | no (CI artifact + job summary) |

`make check` regenerates the three generated files, fails if they differ from
the committed ones, then runs the report. CI (`.github/workflows/parity.yml`)
runs `make check`.

## Surface JSON (`python.json` and `go.json`), identical schema

```json
{
  "language": "python",
  "source": "voqalize-agent-sdk 0.18.0",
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
- `source`: `"voqalize-agent-sdk 0.18.0"` for Python;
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
- `items` sorted by `id`; output is deterministic (same input, byte-identical
  file), 2-space indent, trailing newline.
- Python ids are the dotted import path where the name is publicly exported
  (the shortest public path; a name re-exported in several public modules is
  listed once, at its canonical module, with the other paths in `aliases`).
  An alias is not an id: `surface.yaml` keys must be the canonical id.
- Go ids: `<pkgpath-relative-to-module>.<Name>[.<Member>]`, root package
  written `voqalize`, e.g. `voqalize.Brain.OnUserMessage`, `voqalize/stage.Move`.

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
- Class members: public methods (incl. async, classmethod, staticmethod,
  properties), dataclass/pydantic fields with type and default, enum members
  with values. Exclude `_`-prefixed members and members inherited unchanged
  from stdlib/pydantic/Enum bases.
- Exceptions: kind `exception`.
- CLI: the `voqalize` console script and `python -m voqalize.conformance`:
  every subcommand (`cli_command`) and flag (`cli_flag`, signature =
  metavar/type/default, value = first sentence of the help text), found by
  walking the argparse parsers.

## Golden frames (`parity/golden/frames.json`)

```json
{"source": "voqalize-agent-sdk 0.18.0",
 "cases": [{"name": "session_start", "direction": "to_brain", "frame": "SessionStartFrame",
            "fields": {"session_id": "s1"}, "hex": "0a02…"}]}
```

- `source` must equal `python.json`'s `source`.
- `name` unique; `direction` is `to_brain` or `from_brain`; `frame` is the
  frame class name; `fields` are the constructor args as JSON; `hex` is the
  bytes from Python's `WireSerializer`.
- Cases cover at least every frame type the SDK's serializer handles, plus edge
  cases (empty/None fields, unicode, every Config section alone and together,
  every RTVIType, every ErrorCode, capabilities).
- Sorted by `name`, deterministic.

## Go golden results (`parity/golden/go-results.json`)

Written by a Go test that runs the Go codec over every case in `frames.json`.
The file is optional: while it does not exist, every golden case is
**pending**.

```json
{"cases": [
  {"name": "session_start", "encode": "same", "decode": "same"},
  {"name": "speech_chunk_unicode", "encode": "differs", "decode": "same",
   "detail": "byte 7: got 0x12, want 0x1a"}
]}
```

- `name`: a case name from `frames.json`, unique. A name not in `frames.json`
  is an error (stale result).
- `encode`: `same` if Go encodes `fields` into exactly `hex`, else `differs`.
- `decode`: `same` if Go decodes `hex` back into exactly `fields`, else
  `differs`.
- `detail` (optional): free text explaining a `differs`.
- A case is **same** when both are `same`, **differs** (an error) when either
  is `differs`, and **pending** when it has no entry. Any other value is an
  error.
- Sorted by `name`, deterministic, 2-space indent, trailing newline.

## `parity/surface.yaml`

```yaml
python: voqalize-agent-sdk 0.18.0
items:
  voqalize.sdk.Brain:            {status: pending, phase: 1, go: voqalize.Brain}
  voqalize.sdk.litellm.LiteLLMBrain: {status: not_in_go, reason: "LiteLLM is a Python-only library (D1)"}
  voqalize.sdk.Brain.on_user_message: {status: differs, go: voqalize.Brain.OnUserMessage, reason: "Speaker passed in (D2)"}
go_only:
  voqalize.Speaker: {reason: "D2"}
```

- `python`: the Python release Go matches (D4). Must equal `python.json`'s
  `source`.
- `items`: keyed by Python id. Fields: `status`, `phase`, `go`, `reason`. No
  other keys; duplicate keys are an error.

| status | `phase` | `go` | `reason` |
|---|---|---|---|
| `same` | not allowed | required, must exist in `go.json` | optional |
| `differs` | not allowed | required, must exist in `go.json` | required |
| `pending` | required, 1-4 | optional (planned name; need not exist yet) | optional |
| `not_in_go` | not allowed | not allowed | required |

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

## Report (`make parity`, `parity/cmd/report`)

```
go run ./cmd/report [-root DIR] [-python parity/surface/python.json] [-go parity/surface/go.json]
  [-surface parity/surface.yaml] [-golden parity/golden/frames.json]
  [-go-results parity/golden/go-results.json] [-out parity/report.md]
```

Paths are relative to `-root` (default: the nearest directory at or above the
working directory that contains `parity/go.mod`). `-out ""` writes no file.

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
    `go_only` key that is also a `go` target.
  - **schema**: a `surface.yaml` entry breaking the table above, a `go_only`
    without `reason`, or a missing `python` header. Unknown keys, duplicate
    keys or wrong types make the file unreadable (exit 1, no report).
  - **version mismatch**: `surface.yaml` `python` differs from `python.json`
    `source`.
  - **input**: a surface file with the wrong `language`, a duplicate or empty
    id, an unknown `kind`, a `parent` that is not an item, or items not sorted.
- Layer 2
  - **golden differs**: a case Go encodes or decodes differently.
  - **stale go result**: a `go-results.json` name not in `frames.json`.
  - **golden schema**: duplicate/empty names, bad `direction`, empty `frame`,
    unsorted cases, or an `encode`/`decode` value other than `same`/`differs`.
  - **golden source**: `frames.json` `source` differs from `python.json`'s.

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
- Layer 2: count of same / differs / pending cases, and a per-frame table.
- Layers 3-5: "not started".
- Each layer lists its errors.
- Exit 1 on any error (or unreadable input), else 0. `parity/report.md` is
  written even when there are errors, so CI can show it.

Phase 0 expected: 0.0% same, 0 errors, every golden case pending.
