"""Writes python.json: a tool's response ({"result": …} / {"error": …}) as the
pinned Python SDK's two adapters send it, for openai's TestOutputMatchesPython
and gemini's TestSentResponseMatchesPython (pyjson's TestFormatFloatPydantic
reads the float sweep). Run from the repository root:

    parity/.venv/bin/python -B testdata/tool_output/gen.py > testdata/tool_output/python.json

or let openai's test run it (PARITY_PYTHON=parity/.venv/bin/python;
PARITY_WRITE_RESULTS=1 rewrites the file).

- "openai": _portable.output(response): pydantic_core.to_json(response,
  fallback=str), the function_call_output text.
- "gemini": the FunctionResponse.response google-genai sends:
  convert_to_dict(Part.model_dump(exclude_none=True)), json.dumps'd.
- "floats": [hex of the float64's bits, to_json(float)] for a sweep of
  magnitudes, pydantic-core's float format.

Each case's value is built from the classes below; the Go tests mirror them
one for one. Dicts are built with their keys in sorted order (a Go map's
keys come sorted; Python keeps insertion order: the documented residue).
"""
import json, math, random, struct, sys
from typing import Any

from pydantic import BaseModel
from google.genai import _common, types
from voqalize.sdk._portable import output


class Inner(BaseModel):
    b: float | None = None
    a: int = 1


class Res(BaseModel):
    zeta: str = "é<&>"
    alpha: float = 1e20
    inner: Inner = Inner()
    when: list[float] = [3.0, 1e-7, 1e16, 0.1, float("nan"), float("inf"), -0.0, 1e-5]
    d: dict[str, Any] = {"a": None, "n": float("nan"), "z": [None, 2.5]}
    opt: str | None = None


NAN, INF = float("nan"), float("inf")
CASES = {
    "str": {"result": "héllo <b>&\u001f\u007f/\"\\ 😀"},
    "int": {"result": 3},
    "big_int": {"result": 12345678901234567},
    "float_whole": {"result": 3.0},
    "float_big": {"result": 1e20},
    "float_small": {"result": 1e-7},
    "float_tiny": {"result": 1e-5},
    "nan": {"result": NAN},
    "inf": {"result": -INF},
    "none": {"result": None},
    "bool": {"result": True},
    "list": {"result": [1, 2.5, None, "x", NAN]},
    "dict": {"result": {"a": None, "m": [1.5, None], "z": 1}},
    "model": {"result": Res()},
    "models": {"result": [Res(), Inner(b=2.0)]},
    "dict_of_models": {"result": {"m": Inner(), "n": NAN}},
    "error": {"error": "boom é <x>"},
}


def gemini(resp):
    part = types.Part(function_response=types.FunctionResponse(id="c1", name="t", response=resp))
    d = _common.encode_unserializable_types(_common.convert_to_dict(part.model_dump(exclude_none=True)))
    return json.dumps(d["function_response"]["response"])


def floats():
    rnd = random.Random(20261215)
    vals = [0.0, -0.0, 1.0, 0.1, 1e-5, 1e-6, 1.5e-6, 9.999e-6, 1e-7, 1e15, 1e16, 1.5e16, 1e20, 5e-324,
            1.7976931348623157e308, float(2 ** 53), float(2 ** 53 + 2), 1 / 3, 123456.789, 1e-310]
    for _ in range(3000):
        e = rnd.uniform(-320, 308)
        vals.append(rnd.choice([1, -1]) * rnd.random() * 10 ** e)
    for _ in range(500):
        vals.append(struct.unpack("<d", rnd.getrandbits(64).to_bytes(8, "little"))[0])
    out = []
    for v in vals:
        if math.isnan(v) or math.isinf(v):
            continue
        out.append([struct.pack(">d", v).hex(), output({"v": v})[5:-1]])
    return out


doc = {"cases": {k: {"openai": output(v), "gemini": gemini(v)} for k, v in CASES.items()}, "floats": floats()}
json.dump(doc, sys.stdout, indent=1, ensure_ascii=False)
sys.stdout.write("\n")
