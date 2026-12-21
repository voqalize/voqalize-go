# AGENTS.md

This file provides guidance to coding agents (Claude Code, Codex, Cursor and others) when working with code in this repository.

## What this repo is

The Go brain SDK for Voqalize (`github.com/voqalize/voqalize-go`): a Go port of the Python SDK
`voqalize-agent-sdk`. **Python is the reference.** Every public Python name has a Go counterpart, a
recorded difference, or a recorded reason it is not in Go. A Python–Go parity bench in `parity/`
proves this, and CI runs it.

The current pin is in `parity/PIN` (`voqalize-agent-sdk==0.18.0`). The wire schema in
`proto/voqalize/frames/frames.proto` is a byte-exact copy of the matching voqalize tag in
`proto/PIN`. Never edit the proto by hand.

## Commands

The module needs Go 1.26 or newer (`go 1.26.0`). CI tests on 1.26.x and 1.27.x. Use nothing newer than 1.26.

```sh
go build ./... && go vet ./...              # SDK module
(cd parity && go build ./... && go vet ./...)  # parity module (separate go.mod)
go test -race ./...                         # SDK tests
go test -race -run TestName ./stage         # one test
test -z "$(gofmt -l .)"                     # CI fails on any unformatted file
make generate                               # regenerate internal/framespb from the proto (scripts/generate.sh)
```

**The parity bench** (see the top of `Makefile` for every target):

```sh
make parity-python   # creates parity/.venv (uv, Python 3.12, pinned SDK) and regenerates Python outputs
make check           # what CI runs: regenerate everything, fail if committed outputs changed,
                     # run layers 3/3s/4/5 when parity/.venv exists, then the report
make parity          # report only (stdout + parity/report.md); Result must be PASS (0 errors)
```

`make check` fails when a regenerated file differs from the committed one. Commit regenerated files
(`parity/surface/go.json`, `parity/golden/go-results.json`, …) together with the change that caused them.

**Environment variables used by tests:**
- `PARITY_PYTHON`: tests that run the real Python SDK skip without it. Set it to `1` (meaning `parity/.venv`) or to an **absolute** path to a Python interpreter. Example: `PARITY_PYTHON=$PWD/parity/.venv/bin/python go test ./stage`.
- `PARITY_WRITE_RESULTS=1`: rewrites committed Python fixture files from a fresh Python run. Use it only on purpose.
- `PARITY_PIN_GO=1`: set by the `*-pin` make targets.

## Architecture

**Packages** (one module; the parity bench is a second module in `parity/`):
- **Root `voqalize`:**
  - `Brain` (only `OnUserMessage` is required; each optional hook is its own one-method interface found by a type check: `Greeter`, `IdleHandler`, `RTVIHandler`, `Finalizer`, `ErrorHandler`, `SessionStarter`, `SessionEnder`);
  - the `Speaker` interface a brain speaks through;
  - `Session`;
  - hosting: `Handler` (an `http.Handler`), `RunSession`, `Serve` over Cortex;
  - token checks, actions and `AppEvents`, logging, `JSONSchema`.
- **`wire`:** frames, `Config` and its `Validate`, and `WireSerializer`, which must produce Python's exact bytes. It also holds the Cortex `Wire`/`MultiplexedWire` transport types.
- **`stage`:** Python's `voqalize.sdk.stage`, all 74 names in one flat package.
- **`voice`:** the public `VoiceCore` and its `Provider` interface. **`gemini`** and **`openai`** implement `Provider` (`GeminiBrain` on google.golang.org/genai, `OpenAIBrain` on openai-go/v4 Responses).
- **`conformance`** plus **`cmd/voqalize`:** the conformance kit and the `voqalize` CLI (`conformance`, `types`, `stage gen|check|schema`).
- **`internal/`:** the parts that copy Python's behaviour.
  - `runner`: the session engine (two lanes each way, drop rules).
  - `pyjson`: Python `json.loads`/`json.dumps` semantics.
  - `pyunicode`: Unicode 15 tables generated from Python's `unicodedata`.
  - `brainjwt`: RS256 checks matching PyJWT.
  - `tsgen`: TypeScript generation for `voqalize types`.
  - `callguard`, `voicehook`, `laxhook`, `clock`.

**Design records:** `doc/phase1-seams.md`, `doc/phase3-seams.md` and `doc/phase4-seams.md` describe:
- the internal seams between packages;
- the Python→Go mapping rules (None→pointer or "", durations→`time.Duration`, Python defaults);
- the accepted differences from Python.

Read the relevant one before changing a package.

**The parity bench** (rules in `parity/CONTRACT.md`):

| Layer | What it compares | Where |
|---|---|---|
| 1 Interface | every public Python item vs Go's exported API, matched through `parity/surface.yaml` (each item `same`, `differs` with a reason, or `not_in_go` with a reason; Go-only names under `go_only`) | `parity/surface/{python,go}.json`, `parity/cmd/gosurface` |
| 2 Wire bytes | golden frames from Python's serializer; Go writes raw results and the report judges | `parity/golden/` |
| 3 Frame behaviour | shared cases on both SDKs over an in-memory channel, fake clock | `parity/cases/` |
| 3s Stage | shared Stage director cases | `parity/stage/cases/` |
| 4 Full calls | both conformance kits × both reference brains, through a recording relay | `parity/calls/`, `parity/cmd/relay` |
| 5 Adapters | the contract scripts on both SDKs' GeminiBrain/OpenAIBrain with scripted model clients | `parity/contract/` |

The Python side of each layer is written under `parity/python/`; the Go runners live under `parity/internal/`.

## Rules for changes

- **Python decides behaviour.** When Go and Python disagree, change Go to match, unless the difference is accepted. To accept one:
  - give it a reason in `surface.yaml`, or a `go_differs` reason in the case or script;
  - run the matching `make *-pin` target, so the report holds Go to the pinned result;
  - document it in the package doc or the seams doc.
  
  Never pin a difference you haven't read.
- **Adding or renaming an exported Go name** needs a `surface.yaml` entry, or a `go_only` entry with a reason of at least 8 characters, then `make parity-go`. The report fails on unlisted names, on a `pending` entry whose Go name already exists, and on kind mismatches.
- **CLI flags in `cmd/voqalize`** must use the statically readable form described in CONTRACT.md: `fs.<Type>Var` with literal arguments, and positionals declared with `//parity:positional`. The bench reads them without running the code.
- **Timing:** tests use `internal/clock` or `testing/synctest`, never sleeps. Run concurrency-sensitive tests with `-race -count=N`.
- **Dependencies:** the root module depends only on protobuf, coder/websocket, genai and openai-go/v4. Ask before adding any other.
- **gofmt and doc comments:** gofmt rewrites ` ``x`` ` in doc comments into curly quotes. Use single backticks (this matters for `voqalize types` output).
- **Unsupported values:** Go refuses integers beyond int64, and strings cannot hold lone surrogates (they become U+FFFD). This is documented; don't try to emulate Python here.
- **Version bumps:** to match a new Python SDK release, bump `parity/PIN` and `parity/python/requirements.txt`, and copy the new proto with `proto/PIN`. Then run `make check`. Each new Python item shows up as unlisted, and you add it or mark it pending.
- **Releases:**
  - Tag `vX.Y.Z` on `main`.
  - `v0.1.0` is retracted in `go.mod`; never reuse a released version.
  - The module is pre-1.0, so the API may change between minor versions.
