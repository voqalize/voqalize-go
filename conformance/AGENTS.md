# conformance/

Python counterpart: `voqalize.conformance`. The two kits must give the **same verdict and exit code for the
same brain**. Report text is compared byte for byte with Python's, including how Python's `repr`/`str`
print values.

- **Kit parts:**
  - `catalog.go`, `scenarios.go`, `checks.go`: the 17 scenarios, with Python's names, tags, requires-reference flags and failure messages.
  - `driver.go`, `observe.go`: plays Voqalize (signs tokens with `internal/brainjwt`, sends frames, records).
    - Turns expose a live view of their units, which heard-truth scenarios read after the dump wait, as Python does.
    - A reader that dies on an undecodable frame or a failed send stops the run: `RunSuite` returns an error, and the CLI exits 1.
- **Reference brain and reporting:**
  - `reference.go`: the reference brain (command grammar: `Grammar*` constants, plus the dump backchannel).
  - `report.go`: `RunSuite`, `Run(t, url, opts)` for `go test`, and `FailOnSkip`, which is Go-only.
  - `pyvalue.go`: Python-style value formatting for messages.
- **`testdata/`:**
  - `golden.py` writes `golden.json`, the report text and check messages taken from Python's own functions. `TestGoldenFresh` fails if it is stale.
  - `faultbrain.py` is a raw-wire brain with switchable faults. `TestFaultBrainParityPython` runs both kits against it.
  - `pyref.py` starts Python's reference brain for end-to-end tests.
- **End-to-end tests** (`e2e_test.go`) need `PARITY_PYTHON` for the Python sides. They run Go kit vs Python brain, Python kit vs Go brain, and Go vs Go. The full matrix through a relay is layer 4 (`make parity-calls`).
