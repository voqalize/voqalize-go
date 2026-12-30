# AGENTS.md

This file provides guidance to coding agents (Claude Code, Codex, Cursor and others) when working with code in this repository.

The AGENTS.md files form a tree. This root file holds what applies everywhere. Each folder's AGENTS.md
adds only what is specific to that folder and never repeats this one. Read this file first, then the one
for the folder you are changing.

| Folder | What it is |
|---|---|
| (root, package `voqalize`) | brains, sessions, hosting, tokens, actions and app events; described below |
| [`wire/`](wire/AGENTS.md) | frames, `Config`, the byte-exact serializer, the Cortex transport types |
| [`stage/`](stage/AGENTS.md) | Stage: cues, the director, specs and kits, the Mirror, `stage gen/check/schema` |
| [`voice/`](voice/AGENTS.md) | `VoiceCore`, the `Provider` interface and tools: the model-backed brain core |
| [`gemini/`](gemini/AGENTS.md), [`openai/`](openai/AGENTS.md) | `GeminiBrain` and `OpenAIBrain`, each a `voice.Provider` |
| [`conformance/`](conformance/AGENTS.md) | the conformance kit and its reference brain |
| [`cmd/voqalize/`](cmd/voqalize/AGENTS.md) | the `voqalize` CLI |
| [`internal/`](internal/AGENTS.md) | the parts that copy Python's exact behaviour (JSON, Unicode, JWT, the session engine…) |
| [`parity/`](parity/AGENTS.md) | the Python–Go parity bench (its own Go module) |
| `doc/` | design records per phase: `phase1-seams.md` (core), `phase3-seams.md` (Stage), `phase4-seams.md` (voice/adapters) |

## What this repo is

The Go brain SDK for Voqalize (`github.com/voqalize/voqalize-go`): a Go port of the Python SDK
`voqalize-agent-sdk`. **Python is the reference.** Every public Python name has a Go counterpart, a
recorded difference, or a recorded reason it is not in Go. The parity bench in `parity/` proves this,
and CI runs it.

The current pin is in `parity/PIN` (`voqalize-agent-sdk==0.18.0`). The wire schema in
`proto/voqalize/frames/frames.proto` is a byte-exact copy of the matching voqalize tag in `proto/PIN`.
Never edit the proto by hand.

## Commands

The module needs Go 1.26 or newer (`go 1.26.0`). CI tests on 1.26.x and 1.27.x. Use nothing newer than 1.26.

```sh
go build ./... && go vet ./...                 # SDK module
(cd parity && go build ./... && go vet ./...)  # parity module (separate go.mod)
go test -race ./...                            # SDK tests
go test -race -run TestName ./stage            # one test
test -z "$(gofmt -l .)"                        # CI fails on any unformatted file
make generate                                  # regenerate internal/framespb from the proto
make parity-python                             # create parity/.venv (uv, Python 3.12, pinned SDK)
make check                                     # what CI's parity job runs; must end "Result: PASS (0 errors)"
```

`make check` fails when a regenerated file differs from the committed one. Commit regenerated files
(`parity/surface/go.json`, `parity/golden/go-results.json`, …) together with the change that caused them.
The bench's own targets are described in `parity/AGENTS.md`.

**Environment variables used by tests:**
- `PARITY_PYTHON`: tests that compare against the real Python SDK skip without it. Set it to `1` (meaning `parity/.venv`) or to an **absolute** interpreter path. Example: `PARITY_PYTHON=$PWD/parity/.venv/bin/python go test ./stage`.
- `PARITY_WRITE_RESULTS=1`: rewrites committed Python fixture files from a fresh Python run. Use it only on purpose, and review the diff.

## The root package (`voqalize`)

- **`brain.go`:** `Brain` needs only `OnUserMessage`. Each optional hook (`Greeter`, `IdleHandler`, `RTVIHandler`, `Finalizer`, `ErrorHandler`, `SessionStarter`, `SessionEnder`) is its own one-method interface, found with a type check. A brain speaks through the `Speaker` interface it is handed; anything with `Start`/`Chunk`/`End` can wrap it.
- **`adapter.go`, `core.go`, `session.go`:** adapt one session's frames to the brain's hooks, on top of `internal/runner`. Ordering guarantees to keep:
  - the greeting finishes before any later turn or app message;
  - `OnRTVI` calls run one at a time, in arrival order;
  - nothing queued runs after teardown;
  - teardown waits for every hook.
- **`hosting.go`, `host.go`, `serve.go`:**
  - `RunSession` and `Handler` check the token and `ExpectAgent` first, then call the `BrainFactory` with the verified `Identity`.
  - `Serve` runs many sessions over one Cortex connection. A reconnect tears down only after each queued SessionStart reached its brain.
- **`app_events*.go`, `tool_args_lax.go`:** strict keys, with pydantic's lax value rules. `tool_args_lax.go` lends that reader to `voice` through `internal/laxhook`.
- **`auth.go`, `claims.go`:** `VerifyToken`, `PublicKeys`.
- **`schema.go`, `field_tags.go`:** `JSONSchema`, byte-equal to pydantic's for the same model. The `default`, `default_factory` and `limits` struct tags and `jsonschema:"-"` say what pydantic's `Field(...)` says; the schema writes them and the lax reader obeys them. The same generator writes a tool's argument model through `internal/laxhook` (an enum type is then a `Literal`).
- **`log.go`, `context.go`:** every SDK log line inside a session must use the session's ctx (`slog.*Context`), so `NewLogHandler` adds `session_id` and `agent_id`.

Root tests use the fake Voqalize in `harness_test.go`. Inside a check passed to `v.until`, the harness lock is already held, so read `v.log` directly.

## Rules for changes

- **Python decides behaviour.** When Go and Python disagree, change Go to match, unless the difference is accepted. To accept one:
  - give it a reason (in `parity/surface.yaml`, or as `go_differs` in a case or script);
  - pin it (`make *-pin`);
  - document it in the package doc or the seams doc.

  Never pin a difference you haven't read.
- **Exported names:** adding or renaming one needs a `parity/surface.yaml` entry (or a `go_only` entry with a reason of at least 8 characters), then `make parity-go`.
- **Timing:** tests use `internal/clock` or `testing/synctest`, never sleeps. Run concurrency-sensitive tests with `-race -count=N`.
- **Dependencies:** the root module depends only on protobuf, coder/websocket, genai and openai-go/v4. Ask before adding any other.
- **gofmt and doc comments:** gofmt rewrites ` ``x`` ` in doc comments into curly quotes, so use single backticks.
- **Known limits:** Go refuses integers beyond int64, and its strings cannot hold lone surrogates (they become U+FFFD). Both are documented; don't emulate Python here.
- **Matching a new Python SDK release:**
  - bump `parity/PIN` and `parity/python/requirements.txt`;
  - copy the new proto and update `proto/PIN`;
  - run `make check`.

  Each new Python item then shows up as unlisted: add it, or mark it pending.
- **Releases:**
  - `CHANGELOG.md` lists every change a customer can notice, and what to do about it.
  - Tag `vX.Y.Z` on `main` after CI is green.
  - `v0.1.0` is retracted in `go.mod`; never reuse a released version.
  - The module is pre-1.0, so the API may change between minor versions.
