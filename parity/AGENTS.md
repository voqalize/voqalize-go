# parity/

The Python–Go parity bench: a separate Go module (`github.com/voqalize/voqalize-go/parity`, `replace ../`)
plus Python scripts run in `parity/.venv`. **`CONTRACT.md` is the binding specification** for every file
format, normalization rule and report error; read the section for the layer you touch.

| Layer | Data | Python side | Go side | Make target (pin) |
|---|---|---|---|---|
| 1 Interface | `surface/{python,go}.json`, `surface.yaml` | `python/surface.py` | `cmd/gosurface` (incl. the CLI) | `parity-python`, `parity-go` |
| 2 Wire | `golden/frames.json`, `golden/go-results.json` | `python/golden.py` | `internal/golden` (SDK module) | `parity-go-golden` |
| 3 Frames | `cases/*.json` | `python/cases_runner.py` + `brains/python/scripted.py` | `internal/cases` + `brains/scripted` | `parity-cases` (`parity-cases-pin`) |
| 3s Stage | `stage/cases/*.json`; gen fixtures `stage/specs` → `stage/expected` | `python/stage_runner.py`, `python/stage_gen.py` | `internal/stagecases` | `parity-stage`, `parity-stage-gen` (`parity-stage-pin`) |
| 4 Calls | `calls/results.json`, `calls/traces/` | Python kit + `brains/python/brain.py` | `cmd/relay`, `cmd/calls`, `brains/go` | `parity-calls` |
| 5 Adapters | `contract/*.json` | `python/contract_runner.py` | `internal/contract` | `parity-contract` (`parity-contract-pin`) |

- **The report** is `cmd/report`, run by `make parity`. It judges everything; runners and Go tests only record raw results, never verdicts. Its error classes are listed in CONTRACT.md "Report".
- **Accepted differences:**
  - Each is a `go_differs` reason in the case or script, plus a pinned Go result under `<layer>/go_differs/`. The report then fails if Go changes in any other way.
  - Accepted differences of the public API live in `surface.yaml`, as `differs` or `not_in_go` with a reason.
- **`surface.yaml`:**
  - `pending` is allowed only while the Go name doesn't exist.
  - `same`/`differs` targets must be kind-compatible.
  - `go_only` covers Go-only names.
  - The header comments record owner decisions.
- **Python runners must pass their own expects first.** Python is the reference, so a case Python fails is a bench bug, not a Go finding.
- **Adding a case:**
  - write the JSON in the layer's format;
  - record its expect from Python, and read it;
  - run Go;
  - if Go differs, fix the SDK, or accept and pin as above.
- **Two turns running at once** must not occur in a layer-5 script: their order is not part of the contract, and the Go runner refuses such a script.
- **Results files are not committed:** `*/results/`, `calls/` and `report.md` are ignored by git. Pins, generated surfaces, golden files and expects are committed.
