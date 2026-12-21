# stage/

Python counterpart: `voqalize.sdk.stage`, all 74 public names in one flat Go package. The design and the
mapping rules are in `doc/phase3-seams.md`; read it before changing a file here. The parity checks are
layer 3s (`parity/stage/cases`) and the gen fixtures (`parity/stage/specs` → `parity/stage/expected`).

| Files | Python | Notes |
|---|---|---|
| `cues.go`, `labels.go`, `promises.go` | `cues.py`, `labels.py`, `promises.py` | text-exact; positions count code points; Unicode via `internal/pyunicode` (Python's 15.0 tables, not Go's) |
| `director.go`, `director_internal.go`, `speaker.go` | `director.py` | `Stage`, `Cued` speaker; callbacks run with the lock released and may call the Stage back |
| `spec.go`, `spec_tree.go`, `kits.go`, `moves.go`, `policy.go` | `spec.py`, `moves.py`, `policy.py` | spec reading follows pydantic's lax rules and validators in Python's order; kits embedded as `stage.Kits` |
| `state.go` | `state.py` | `Mirror`; "unchanged" uses Python's `==` (key order ignored, `1 == 1.0`, a re-sent NaN is equal) |
| `wire.go` | `wire.py` | Stage messages; `StageMove.Args` is ordered `ToolArgs`, so the tool's argument order reaches the page |
| `gen.go`, `check.go` | `gen.py`, `check.py` | TypeScript, page JSON, prompt and findings byte-equal to Python's; `RenderGo` writes Go instead of Python |
| `pyformat.go`, `pyrepr.go`, `pyupper.go` | — | ports of Python's `str.format_map`, `repr` and `str.upper` for note text and log lines |

- **Log lines** keep Python's loguru text, including Python type names (`dict`, `str`). Stage case logs are compared line by line.
- **Durations** are `time.Duration`, and wire fields carry `unit:"ms"`.
- **Zero options** (`ResultTimeout`, `Poll`) mean the default. That is a pinned difference.
- **Python's own tests** are ported in `*_test.go` (from `tests/unit/stage/`). The differential fixtures and their Python generators are in `testdata/`:
  - `spec_corpus.py`
  - `cu/python.py`, gzipped output
- `stage gen --go` output must compile. `TestRenderGoCompilesAndRuns` builds it.
