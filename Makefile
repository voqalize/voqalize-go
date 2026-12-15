# Parity bench. See parity/CONTRACT.md.
#
#   make parity            regenerate go.json, then report: python.json + go.json + surface.yaml + golden
#                          -> stdout, parity/report.md
#   make parity-python     regenerate parity/surface/python.json and parity/golden/frames.json
#   make parity-stage-gen  regenerate parity/stage/expected/ (Python's `voqalize stage` output for every spec of
#                          parity/stage/specs; the gen fixture set, compared byte for byte by Go's tests)
#   make parity-go         regenerate parity/surface/go.json
#   make parity-go-golden  regenerate parity/golden/go-results.json (Go test TestGoldenResults; absent until it exists)
#   make parity-cases      layer 3: the shared frame-behavior cases (parity/cases) on both SDKs
#                          -> parity/cases/results/{python,go}.json (needs parity/.venv)
#   make parity-cases-pin  pin Go's result of every go_differs case -> parity/cases/go_differs/ (committed;
#                          run only after reading the difference: the report then errors if Go changes)
#   make parity-stage      layer 3s: the shared Stage cases (parity/stage/cases) on both SDKs' Stage director
#                          -> parity/stage/results/{python,go}.json (needs parity/.venv)
#   make parity-stage-pin  pin Go's result of every go_differs Stage case -> parity/stage/cases/go_differs/
#                          (committed; run only after reading the difference)
#   make parity-contract   layer 5: the shared adapter contract scripts (parity/contract) on both SDKs' GeminiBrain
#                          and OpenAIBrain -> parity/contract/results/{python,go}.json (needs parity/.venv)
#   make parity-contract-pin  pin Go's run of every go_differs script engine -> parity/contract/go_differs/
#                          (committed; run only after reading the difference)
#   make parity-calls      layer 4: both kits x both brains through the relay -> parity/calls/results.json + traces/
#                          (needs parity/.venv; REPEAT=N runs the matrix N times and compares the repeats)
#   make generate          regenerate Go code from proto (scripts/generate.sh)
#   make check             regenerate everything, fail if committed outputs changed, run parity-cases
#                          parity-stage, parity-calls and parity-contract when parity/.venv exists, then report

GO     ?= go
UV     ?= uv
PYTHON ?= 3.12

VENV    := parity/.venv
VENV_PY := $(VENV)/bin/python
OUTPUTS := parity/surface parity/golden parity/stage/expected

REPEAT ?= 1

.PHONY: parity parity-python parity-stage-gen parity-go parity-go-golden parity-cases parity-cases-pin parity-stage parity-stage-pin parity-calls parity-contract parity-contract-pin generate check

# Depends on parity-go so a local run cannot pass on a stale go.json.
parity: parity-go
	cd parity && $(GO) run ./cmd/report -root "$(CURDIR)"

# The venv is rebuilt when the pinned requirements change.
$(VENV)/.installed: parity/python/requirements.txt parity/PIN
	$(UV) venv --allow-existing --python $(PYTHON) $(VENV)
	$(UV) pip install --python $(VENV_PY) -r parity/python/requirements.txt
	touch $@

parity-python: $(VENV)/.installed
	$(VENV_PY) parity/python/surface.py
	$(VENV_PY) parity/python/golden.py

# The gen fixture set (doc/phase3-seams.md, section 4): stage_gen.py runs
# Python's own CLI from the repository root.
parity-stage-gen: $(VENV)/.installed
	$(VENV_PY) -I parity/python/stage_gen.py

parity-go:
	cd parity && $(GO) run ./cmd/gosurface

# Runs the SDK module's TestGoldenResults (parity/CONTRACT.md, "Go golden
# results"), which writes go-results.json when PARITY_WRITE_RESULTS=1: what Go
# encoded and decoded, never a verdict (the report compares). The old file is
# removed first and the test cache bypassed, so the file is exactly what the
# current code writes; with no such test there is no file, and every golden
# case is pending (an error once surface.yaml sets golden_required: true).
parity-go-golden:
	rm -f parity/golden/go-results.json
	PARITY_WRITE_RESULTS=1 $(GO) test -count=1 -run '^TestGoldenResults$$' ./...

# Layer 3 (parity/CONTRACT.md, "Layer 3: frame behavior"). Writes
# parity/cases/results/ (not committed): what each SDK did for every case,
# never a verdict; the report compares both with the cases' expect.
parity-cases: $(VENV)/.installed
	rm -f parity/cases/results/python.json parity/cases/results/go.json
	$(VENV_PY) parity/python/cases_runner.py --write
	cd parity && PARITY_WRITE_RESULTS=1 $(GO) test -count=1 -run '^TestCaseResults$$' ./internal/cases

# Pins Go's result of each go_differs case (parity/CONTRACT.md, "Accepted
# differences are pinned"). Deliberate: the pins are committed, and the report
# holds Go to them.
parity-cases-pin:
	cd parity && PARITY_PIN_GO=1 $(GO) test -count=1 -run '^TestCaseResults$$' ./internal/cases

# Layer 3s (parity/CONTRACT.md, "Layer 3s: Stage cases"). Writes
# parity/stage/results/ (not committed): what each SDK's Stage did for every
# case, never a verdict. A case Go cannot run yet (a Stage body still a stub)
# is listed pending in go.json.
parity-stage: $(VENV)/.installed
	rm -f parity/stage/results/python.json parity/stage/results/go.json
	$(VENV_PY) -I parity/python/stage_runner.py --write
	cd parity && PARITY_WRITE_RESULTS=1 $(GO) test -count=1 -run '^TestStageResults$$' ./internal/stagecases

# Pins Go's result of each go_differs Stage case (deliberate: the pins are
# committed, and the report holds Go to them).
parity-stage-pin:
	cd parity && PARITY_PIN_GO=1 $(GO) test -count=1 -run '^TestStageResults$$' ./internal/stagecases

# Layer 4 (parity/CONTRACT.md, "Layer 4"). Writes parity/calls/ (not
# committed); the report reads parity/calls/results.json when it exists.
parity-calls: $(VENV)/.installed
	cd parity && $(GO) run ./cmd/calls -root "$(CURDIR)" -python "$(CURDIR)/$(VENV_PY)" -repeat $(REPEAT)

# Layer 5 (parity/CONTRACT.md, "Layer 5: adapter contract"). Writes
# parity/contract/results/ (not committed): each SDK's run of every script on
# GeminiBrain and OpenAIBrain, never a verdict. A run Go cannot do yet (a
# phase-4 body still a stub) is listed pending in go.json.
parity-contract: $(VENV)/.installed
	rm -f parity/contract/results/python.json parity/contract/results/go.json
	$(VENV_PY) -I parity/python/contract_runner.py --write
	cd parity && PARITY_WRITE_RESULTS=1 $(GO) test -count=1 -run '^TestContractResults$$' ./internal/contract

# Pins Go's run of each go_differs script engine (deliberate: the pins are
# committed, and the report holds Go to them).
parity-contract-pin:
	cd parity && PARITY_PIN_GO=1 $(GO) test -count=1 -run '^TestContractResults$$' ./internal/contract

generate:
	./scripts/generate.sh

check: parity-python parity-stage-gen parity-go parity-go-golden
	@if [ -n "$$(git status --porcelain --untracked-files=all -- $(OUTPUTS))" ]; then \
		echo "Generated parity outputs differ from the committed ones. Run 'make parity-python parity-stage-gen parity-go parity-go-golden' and commit:"; \
		git status --short --untracked-files=all -- $(OUTPUTS); \
		git --no-pager diff --stat -- $(OUTPUTS); \
		exit 1; \
	fi
	@if [ -d $(VENV) ]; then $(MAKE) parity-cases; else rm -f parity/cases/results/*.json; echo "No $(VENV): layer 3 not run"; fi
	@if [ -d $(VENV) ]; then $(MAKE) parity-stage; else rm -f parity/stage/results/*.json; echo "No $(VENV): layer 3s not run"; fi
	@if [ -d $(VENV) ]; then $(MAKE) parity-calls; else rm -f parity/calls/results.json; echo "No $(VENV): layer 4 not run"; fi
	@if [ -d $(VENV) ]; then $(MAKE) parity-contract; else rm -f parity/contract/results/*.json; echo "No $(VENV): layer 5 not run"; fi
	$(MAKE) parity
