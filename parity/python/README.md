# Python side of the parity bench

The scripts here read the pinned Python SDK (`parity/PIN`, with its `gemini`,
`openai` and `litellm` extras) and write the files the Go side is measured
against:

| Script | Writes | What |
|---|---|---|
| `surface.py` | `parity/surface/python.json` | every public module, class, member, function, constant, enum value, CLI command and flag, found by runtime introspection |
| `golden.py` | `parity/golden/frames.json` | one case per wire frame shape: constructor fields as JSON and the hex bytes `WireSerializer` writes; every case must round-trip through the SDK's own deserializer or the script fails |
| `stage_gen.py` | `parity/stage/expected/` | the gen fixture set (gate 4 of phase 3): Python's own `voqalize stage gen`, `stage check`, `types --scene` and `stage schema` on every spec of `parity/stage/specs/`, plus each spec's `model_dump` tree and canonical text; `stage/gen_test.go` and `cmd/voqalize/stage_test.go` compare Go byte for byte (`make parity-stage-gen`) |
| `cases_runner.py` | `parity/cases/results/python.json` (`--write`) | layer 3: runs every `parity/cases/*.json` through `run_session` with the scripted brain (`parity/brains/python/scripted.py`) on a virtual clock; `--record` fills a case's `expect` from what Python did (review the diff). Also a pytest module. See CONTRACT.md, "Layer 3" |
| `stage_runner.py` | `parity/stage/results/python.json` (`--write`) | layer 3s: runs every `parity/stage/cases/*.json` through the Stage director (`voqalize.sdk.stage.Stage`) on a fake clock, recording speech, dispatches, callbacks, returns and log lines; `--record` fills a case's `expect` from what Python did (review the diff). See CONTRACT.md, "Layer 3s" |

Both are deterministic and hermetic: they delete every `VOQAL*` environment
variable before importing the SDK, so the same SDK gives byte-identical files
on any machine.

## Regenerate

From the repository root, with [uv](https://docs.astral.sh/uv/):

```sh
uv venv --python 3.12 parity/.venv
VIRTUAL_ENV=parity/.venv uv pip sync parity/python/requirements.txt
parity/.venv/bin/python parity/python/surface.py
parity/.venv/bin/python parity/python/golden.py
```

`--check` on either script writes nothing and exits 1 when the committed file
is stale (CI uses this).

## Moving the pin

Edit `parity/PIN`, then recompile the lock and regenerate both files:

```sh
echo "voqalize-agent-sdk[gemini,litellm,openai]==$(cut -d= -f3 parity/PIN)" \
  | uv pip compile --python-version 3.12 --universal --generate-hashes \
      --custom-compile-command "see parity/python/README.md" - -o parity/python/requirements.txt
```

## Reading the output

`python.json` ids are the shortest public import path; other public paths of
the same object are in `aliases`. Members inherited from an SDK base class are
listed under each subclass too (inherited from stdlib, pydantic or `Enum`
bases are not). Properties and `self.x` attributes are kind `attribute`;
dataclass and pydantic fields are kind `field`. Beyond `__all__`, the surface
lists documented names (`DOCUMENTED`), every SDK class or alias reachable from
a listed signature, field, base or constant (printed as "listed by
reachability", with the functions a reached module's `__all__` exports),
container/operator dunders, `__str__`/`__repr__` written in SDK source,
`VoiceCore`'s provider-layer hooks, and the `voice` helpers provider layers
use (`VoiceCore._invoke_tool`, `voice._RETRY_TEXT`, ...). Class signatures name
generic bases with their arguments (`class(Brain, Generic[M, R])`). A class's `value` holds its Action/AppEvent wire name and pydantic
`model_config`; field constraints follow the type in brackets. The contract's
"What Python counts as public" has the full rules. CLI ids are the command line
as typed: `cli:voqalize stage gen --py`, `cli:python -m voqalize.conformance
--timeout`; a positional is `<dest>`. argparse's own `-h/--help` is left out.

In `frames.json`, `fields` are constructor keyword arguments (left out means
default). Enum fields (`code`, RTVI `type`, `capabilities`) hold the enum
value. In the config fields typed `Voice | str` and `Language | str`, a JSON
string is passed as a string and `{"enum": "Language", "value": "hi"}` is the
enum member: they encode differently (`tts.language` vs `tts.language_tag`).
`init` and RTVI `data` keep the key order written in the file, because the SDK
writes them with `json.dumps` defaults (insertion order, `", "`/`": "`
separators, `\uXXXX` escapes for non-ASCII) and that text is in the bytes.

Every round-trip case also has `decoded`: what the SDK's strict `deserialize`
returns for `hex`, every frame field, enums (`Voice`/`Language` too) as their
plain value. The script fails unless `decoded` re-encodes to `hex` (a
`Language` member on `tts`, which decodes to its plain tag, is put back as the
member for that check).

Cases named `decode_*` are decode-only (`"decode_only": true`): bytes built by
hand with the pb2 module for what a newer Voqalize may send. Their `expect` /
`expect_error` (strict `deserialize`) and `expect_lenient` /
`expect_lenient_error` (lenient `deserialize_message`, only when it differs)
are what the SDK returned when the script ran; see the contract's
"Decode-only cases".
