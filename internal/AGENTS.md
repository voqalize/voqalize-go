# internal/

The packages that reproduce Python's exact behaviour, plus the SDK's private seams. Most have a Python
generator or oracle. The committed tables are regenerated only with `PARITY_PYTHON` set, and a test fails
when they are stale.

| Package | Copies | Regenerate / check |
|---|---|---|
| `pyjson` | Python `json.loads`/`json.dumps`: key order, float repr, `\uXXXX` escapes, NaN, BOM errors; `DumpWith`, `FormatFloatPydantic` | `testdata/gen_python_table.py`, `gen_dumpwith.py` |
| `pyunicode` | Unicode 15.0 categories, case folding, normal forms, whitespace, `repr`, from Python's `unicodedata` (Go's own tables are newer) | `gen/gen.py` → `tables.go`; `gen/oracle.py` |
| `pystr` | pydantic's titles (`str.title()` rules) and def/type names for generics (`Box_str_`, `list[int]`); `IsSpace` | `TestFieldTitlesAreCurrent` (under `PARITY_PYTHON`) |
| `brainjwt` | RS256 token checks and minting as PyJWT does them, using only the standard library | `testdata/gen_python_cases.py`; live check `pyverify.py` |
| `callguard` | the leaked-call guard (call-like text, spoken calls, held tails) | `gen/gen.py`, `cases.py`, `spoken.py` |
| `tsgen` | TypeScript for `voqalize types`, read statically with `go list` + `go/types` | `testdata/py/*` vs `testdata/go/*` pairs |
| `runner` | the session engine: two lanes each way, drop rules, one consumer | port of `engine.py`; no generator |
| `transport` | Cortex connect/reconnect/keepalive; reconnect waits until `Recv` has drained the old socket | port of `wire/transport.py` |
| `framespb` | protobuf stubs | `make generate`; never edit |
| `golden` | `TestGoldenResults`: writes Go's raw wire results for layer 2 | `make parity-go-golden` |
| `clock` | the real clock and the fake clock tests use | — |
| `laxhook`, `voicehook`, `sessionhook` | seams: the root's lax reader and tool schemas for `voice` and `gemini`; what `NewTool` read of a tool's types, for `gemini`; a `VoiceCore` history rendered for tests and the bench; which socket a `Session` is, for `voice` | — |

**Unicode:** never use Go's `unicode` package where Python's behaviour matters. Go has Unicode 17 and Python 3.12 has Unicode 15, and the two differ on a few characters. Use `pyunicode`.
