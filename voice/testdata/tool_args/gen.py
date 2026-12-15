"""Writes pydantic.json: what the pinned Python SDK's portable Tool.call does
with each of a few hundred argument objects, for TestToolArgumentsMatchPydantic
(voice/tool_lax_test.go). Run from the repository root with the parity venv:

    parity/.venv/bin/python -B voice/testdata/tool_args/gen.py > voice/testdata/tool_args/pydantic.json

or let the test run it (PARITY_PYTHON=parity/.venv/bin/python; with
PARITY_WRITE_RESULTS=1 it rewrites the file). Each case is one model (the Go
test mirrors each class one for one) and the JSON text the model sent; the
result is whether the tool ran and, if so, the arguments it was handed,
model_dump(exclude_defaults=True) as json.dumps writes it. Error texts are
not compared (Go's are its own).
"""
import asyncio, json, sys, warnings
from typing import Literal

warnings.simplefilter("ignore")
from pydantic import BaseModel
from voqalize.sdk._portable import declare
from voqalize.sdk.actions import Action


class Inner(BaseModel):  # a plain nested model: extra keys ignored
    x: int


class InnerA(Action):  # a nested Action: extra keys forbidden
    x: int


class TStr(BaseModel): v: str
class TInt(BaseModel): v: int
class TFloat(BaseModel): v: float
class TBool(BaseModel): v: bool
class TOpt(BaseModel): v: int | None
class TDef(BaseModel): v: int = 0
class TDefNone(BaseModel): v: str | None = None
class TList(BaseModel): v: list[int]
class TDict(BaseModel): v: dict[str, int]
class TNested(BaseModel): v: Inner
class TNestedA(BaseModel): v: InnerA
class TLit(BaseModel): v: Literal["soft", "firm"]
class TLitInt(BaseModel): v: Literal[1, 2]
class TTwo(BaseModel):
    item_id: str
    quantity: int
class TAct(Action): v: int  # an Action as the argument model: extra keys forbidden


MODELS = [TStr, TInt, TFloat, TBool, TOpt, TDef, TDefNone, TList, TDict, TNested, TNestedA,
          TLit, TLitInt, TTwo, TAct]

VALUES = [
    '1', '0', '-3', '1.0', '1.5', '2.0', '1e3', '1e20', '-0.0', '9223372036854775807',
    '9223372036854775808', 'NaN', 'Infinity', '-Infinity',
    '"1"', '"2"', '" 2 "', '"1.0"', '"1.5"', '"1_000"', '"1e3"', '"abc"', '""', '"inf"', '"nan"',
    'true', 'false', '"true"', '"yes"', '"off"', '"0"', 'null',
    '[]', '[1, "2", 3.0]', '[1, "x"]', '{}', '{"x": 1}', '{"x": "1", "y": 2}', '{"a": "3", "b": true}',
    '"soft"', '"Soft"', '"firm"',
]

TEXTS = ['{}', '{"V": 1}', '{"v": 1, "extra": 1}', '{"item_id": "sku-1", "quantity": "3"}',
         '{"item_id": 7, "quantity": 3}', '{"item_id": "a", "quantity": 2.5}',
         '{"item_id": "a", "quantity": 2, "note": "x"}', '{"v": 1, "v": "2"}']


def tool_for(model):
    async def fn(args: model) -> str:  # type: ignore[valid-type]
        """Echo."""
        raise _Ran(args)
    fn.__annotations__["args"] = model
    return declare(fn)


class _Ran(Exception):
    def __init__(self, args):
        self.got = args


async def run(model, text):
    tool = tool_for(model)
    try:
        await tool.call(json.loads(text))
    except _Ran as r:
        return {"ok": True, "value": json.dumps(r.got.model_dump(exclude_defaults=True))}
    except Exception:
        return {"ok": False}
    raise AssertionError("the tool neither ran nor refused")


async def main():
    out = []
    for model in MODELS:
        texts = ['{"v": %s}' % v for v in VALUES] + TEXTS
        for text in texts:
            r = await run(model, text)
            out.append({"model": model.__name__, "args": text, **r})
    json.dump(out, sys.stdout, indent=1)
    sys.stdout.write("\n")


asyncio.run(main())
