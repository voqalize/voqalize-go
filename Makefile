# Parity bench. See parity/CONTRACT.md.
#
#   make parity            regenerate go.json, then report: python.json + go.json + surface.yaml + golden
#                          -> stdout, parity/report.md
#   make parity-python     regenerate parity/surface/python.json and parity/golden/frames.json
#   make parity-go         regenerate parity/surface/go.json
#   make parity-go-golden  regenerate parity/golden/go-results.json (Go test TestGoldenResults; absent until it exists)
#   make parity-calls      layer 4: both kits x both brains through the relay -> parity/calls/results.json + traces/
#                          (needs parity/.venv; REPEAT=N runs the matrix N times and compares the repeats)
#   make generate          regenerate Go code from proto (scripts/generate.sh)
#   make check             regenerate everything, fail if committed outputs changed, run parity-calls
#                          when parity/.venv exists, then report

GO     ?= go
UV     ?= uv
PYTHON ?= 3.12

VENV    := parity/.venv
VENV_PY := $(VENV)/bin/python
OUTPUTS := parity/surface parity/golden

REPEAT ?= 1

.PHONY: parity parity-python parity-go parity-go-golden parity-calls generate check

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

# Layer 4 (parity/CONTRACT.md, "Layer 4"). Writes parity/calls/ (not
# committed); the report reads parity/calls/results.json when it exists.
parity-calls: $(VENV)/.installed
	cd parity && $(GO) run ./cmd/calls -root "$(CURDIR)" -python "$(CURDIR)/$(VENV_PY)" -repeat $(REPEAT)

generate:
	./scripts/generate.sh

check: parity-python parity-go parity-go-golden
	@if [ -n "$$(git status --porcelain --untracked-files=all -- $(OUTPUTS))" ]; then \
		echo "Generated parity outputs differ from the committed ones. Run 'make parity-python parity-go parity-go-golden' and commit:"; \
		git status --short --untracked-files=all -- $(OUTPUTS); \
		git --no-pager diff --stat -- $(OUTPUTS); \
		exit 1; \
	fi
	@if [ -d $(VENV) ]; then $(MAKE) parity-calls; else rm -f parity/calls/results.json; echo "No $(VENV): layer 4 not run"; fi
	$(MAKE) parity
