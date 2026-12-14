# Parity bench. See parity/CONTRACT.md.
#
#   make parity          report: python.json + go.json + surface.yaml + golden -> stdout, parity/report.md
#   make parity-python   regenerate parity/surface/python.json and parity/golden/frames.json
#   make parity-go       regenerate parity/surface/go.json
#   make generate        regenerate Go code from proto (scripts/generate.sh)
#   make check           regenerate everything, fail if committed outputs changed, then report

GO     ?= go
UV     ?= uv
PYTHON ?= 3.12

VENV    := parity/.venv
VENV_PY := $(VENV)/bin/python
OUTPUTS := parity/surface parity/golden

.PHONY: parity parity-python parity-go generate check

parity:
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

generate:
	./scripts/generate.sh

check: parity-python parity-go
	@if [ -n "$$(git status --porcelain --untracked-files=all -- $(OUTPUTS))" ]; then \
		echo "Generated parity outputs differ from the committed ones. Run 'make parity-python parity-go' and commit:"; \
		git status --short --untracked-files=all -- $(OUTPUTS); \
		git --no-pager diff --stat -- $(OUTPUTS); \
		exit 1; \
	fi
	$(MAKE) parity
