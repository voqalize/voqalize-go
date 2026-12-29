"""Writes python.json: how the pinned Python SDK declares and reads a field with
each thing pydantic's Field(...) can say, for TestFieldTags* (voice/field_tags_test.go).
Run from the repository root with the parity venv:

    parity/.venv/bin/python -B voice/testdata/field_tags/gen.py > voice/testdata/field_tags/python.json

or let the test run it (PARITY_PYTHON; with PARITY_WRITE_RESULTS=1 it rewrites
the file). For each class below, which the Go test mirrors one for one: what
google-genai declares to Gemini, what _portable declares to OpenAI, the class's
own schema when it is an Action or an AppEvent without a Literal (which
voqalize.JSONSchema writes as an Enum), and for each function its parameters and
what it returns, and for each argument text whether
it is read, and as what.
"""

import asyncio, json, sys, warnings
from enum import Enum, IntEnum
from typing import Any, Literal

warnings.simplefilter("ignore")
from google.genai import types
from pydantic import BaseModel, Field, computed_field
from voqalize.sdk import AppEvent, AppEvents, RTVIMessage
from voqalize.sdk._portable import declare
from voqalize.sdk.actions import Action
from voqalize.sdk.wire import RTVIType

Tone = Literal["soft", "firm"]
Level = Literal[1, 2]
Only = Literal["one"]

# In an event the Go types are Enums, of the same names.
ToneEnum = Enum("Tone", {"SOFT": "soft", "FIRM": "firm"}, type=str)
LevelEnum = IntEnum("Level", {"LOW": 1, "HIGH": 2})
RatioEnum = Enum("Ratio", {"HALF": 0.5, "TWO": 2.0}, type=float)


class DefStr(BaseModel): v: str = "other"
class DefStrQuoted(BaseModel): v: str = 'say "hi", \u0939\u093f 5'
class DefInt(BaseModel): v: int = 3
class DefFloat(BaseModel): v: float = 0.5
class DefFloatInt(BaseModel): v: float = 1
class DefFloatWhole(BaseModel): v: float = 1.0
class DefBool(BaseModel): v: bool = True
class DefNone(BaseModel): v: str | None = None
class DefOptStr(BaseModel): v: str | None = "x"
class DefOptInt(BaseModel): v: int | None = 7
class DefList(BaseModel): v: list[str] = []
class DefListFull(BaseModel): v: list[int] = [1, 2]
class DefListNone(BaseModel): v: list[str] | None = None
class DefDict(BaseModel): v: dict[str, int] = {"a": 1}
class FacList(BaseModel): v: list[str] = Field(default_factory=list)
class FacListFull(BaseModel): v: list[str] = Field(default_factory=lambda: ["a"])
class FacDict(BaseModel): v: dict[str, int] = Field(default_factory=dict)
class FacStr(BaseModel): v: str = Field(default_factory=lambda: "made")

class ReqLit(BaseModel): v: Tone
class ReqOptLit(BaseModel): v: Tone | None
class DefLit(BaseModel): v: Tone = "firm"
class DefLitNone(BaseModel): v: Tone | None = None
class DefLitOpt(BaseModel): v: Tone | None = "soft"
class DefLitInt(BaseModel): v: Level = 2
class OneLit(BaseModel): v: Only
class ListLit(BaseModel): v: list[Tone] = Field(description="Each tone.")
class ListLitNone(BaseModel): v: list[Tone] | None = None
class DictLit(BaseModel): v: dict[str, Tone]
class DescLit(BaseModel): v: Tone | None = Field(default=None, description="Which tone.")

class IntGeLe(BaseModel): v: int = Field(1, ge=1, le=20)
class IntGtLt(BaseModel): v: int = Field(gt=1, lt=3)
class IntOptGe(BaseModel): v: int | None = Field(default=None, ge=1, le=5)
class IntReqOpt(BaseModel): v: int | None = Field(ge=1)
class IntBadDef(BaseModel): v: int = Field(0, ge=1)
class FloatGeLe(BaseModel): v: float = Field(ge=0.5, le=2)
class FloatGtLt(BaseModel): v: float = Field(gt=0, lt=2.5)
class StrLen(BaseModel): v: str = Field(min_length=1, max_length=3)
class StrOptLen(BaseModel): v: str | None = Field(default=None, max_length=3)
class ListLen(BaseModel): v: list[int] = Field(min_length=1, max_length=2)
class ListOptLen(BaseModel): v: list[int] | None = Field(default=None, min_length=1)
class FacListLen(BaseModel): v: list[int] = Field(default_factory=list, max_length=2)
class DictLen(BaseModel): v: dict[str, int] = Field(min_length=1, max_length=1)
class UintLen(BaseModel): v: int = Field(3, ge=2, lt=20)
class MsLen(BaseModel): v: int = Field(5, ge=2, lt=20)
class KeyLit(BaseModel): v: dict[Tone, int]
class KeyLitOne(BaseModel): v: dict[Only, Any]
class KeyLitInt(BaseModel): v: dict[Level, int]
class DefDeep(BaseModel): v: dict[str, dict[str, int]] = {"z": {"y": 1, "b": 2}, "a": {}}
class DefObjects(BaseModel): v: list[dict[str, dict[str, int]]] = [{"z": {"y": 1, "b": 2}, "a": {}}]


class Leaf(BaseModel):
    """A leaf."""

    x: int = Field(1, ge=1, description="How many.")
    tone: Tone = "soft"
    tags: list[str] = Field(default_factory=list)


class Nested(BaseModel): v: Leaf
class NestedNone(BaseModel): v: Leaf | None = Field(default=None, description="Maybe a leaf.")
class NestedFac(BaseModel): v: Leaf = Field(default_factory=Leaf)
class NestedList(BaseModel): v: list[Leaf] = Field(min_length=1)


class Computed(BaseModel):
    v: int = 2

    @computed_field
    @property
    def total(self) -> int:
        """Twice."""
        return self.v * 2


class ComputedAct(Action):
    v: int = 2

    @computed_field
    @property
    def total(self) -> int:
        """Twice."""
        return self.v * 2


class Empty(BaseModel): pass


class EmptyDoc(BaseModel):
    """Nothing to say."""


class EmptyAct(Action):
    """End it."""


class Described(BaseModel): v: str | None = Field(None, description=f"One of: {', '.join(['a', 'b'])}.")

class Act(Action):
    v: Tone = "firm"
    n: int = Field(1, ge=1)
    note: str | None = None


class LeafEvent(AppEvent):
    v: int = Field(3, ge=1, le=9)
    leaf: Leaf = Field(default_factory=Leaf)
    leaves: list[Leaf] = Field(default_factory=list)


class PlainEvent(AppEvent):
    v: int = Field(3, ge=1, le=9)
    note: str | None = Field(default=None, max_length=2)
    path: list[str] = Field(default_factory=list, max_length=2)


class TabEvent(AppEvent):
    v: ToneEnum
    other: ToneEnum | None = None
    level: LevelEnum = 1
    tones: list[ToneEnum] = Field(default_factory=list)


class LevelEvent(AppEvent): v: LevelEnum
class LevelsEvent(AppEvent): v: list[LevelEnum] | None = None
class RatioEvent(AppEvent): v: RatioEnum
class KeyEvent(AppEvent): v: dict[LevelEnum, int]
class KeyToneEvent(AppEvent): v: dict[ToneEnum, int]


class Result(BaseModel):
    """What it found."""

    n: int = Field(3, ge=1)
    tone: Tone = "soft"
    names: list[str] = Field(default_factory=list, max_length=2)
    leaf: Leaf
    why: str = Field(description="In a word.")

    @computed_field
    @property
    def total(self) -> int:
        return self.n


MODELS = [
    DefStr, DefStrQuoted, DefInt, DefFloat, DefFloatInt, DefFloatWhole, DefBool, DefNone, DefOptStr,
    DefOptInt, DefList, DefListFull, DefListNone, DefDict, FacList, FacListFull, FacDict, FacStr,
    ReqLit, ReqOptLit, DefLit, DefLitNone, DefLitOpt, DefLitInt, OneLit, ListLit, ListLitNone, DictLit, DescLit,
    IntGeLe, IntGtLt, IntOptGe, IntReqOpt, IntBadDef, FloatGeLe, FloatGtLt, StrLen, StrOptLen,
    ListLen, ListOptLen, FacListLen, DictLen, UintLen, MsLen, KeyLit, KeyLitOne, KeyLitInt, DefDeep, DefObjects,
    Nested, NestedNone, NestedFac, NestedList, Computed, ComputedAct, Empty, EmptyDoc, EmptyAct, Described, Act, LeafEvent, PlainEvent, TabEvent,
    LevelEvent, LevelsEvent, RatioEvent, KeyEvent, KeyToneEvent,
]

VALUES = [
    "null", "true", "false", "0", "1", "2", "3", "5", "6", "9", "10", "20", "21", "-1", "0.5", "0.4999", "1.0", "2.0",
    "2.5", "2.4999", "NaN", "Infinity", "-Infinity", '""', '"1"', '"20"', '"21"', '"a"', '"abc"', '"abcd"',
    '"\\u0939\\u093f\\u0928"', '"\\u0939\\u093f\\u0928\\u0926"', '"\\ud83d\\ude00\\ud83d\\ude00\\ud83d\\ude00"', '"soft"', '"firm"', '"Firm"', '"one"', '"zzz"',
    '"2"', '"2.0"', '" 1 "', '"01"', '"1.5"', '"0.50"', '{"1": 2}', '{"01": 1, "2.0": 3}', '{"3": 1}', '{"soft": 1}', '{"one": null}', '["1", 2]',
    "[]", "[1]", "[1, 2]", "[1, 2, 3]", '["a"]', '["soft"]', '["soft", "zzz"]', "[{}]", '[{"x": 0}]', '[{"tone": "zzz"}]',
    "{}", '{"a": 1}', '{"a": 1, "b": 2}', '{"a": "soft"}', '{"x": 4}', '{"x": 0}', '{"x": 2, "tone": "firm", "tags": ["t"], "extra": 1}',
]
TEXTS = [
    "{}", '{"other": 1}', '{"v": 1, "total": 5}', '{"n": 0}', '{"n": 2, "note": "x"}',
    '{"v": "soft", "other": "zzz"}', '{"v": "soft", "other": "firm", "level": 2}', '{"v": "soft", "level": 3}',
    '{"v": "soft", "level": "2"}', '{"v": "soft", "tones": ["zzz"]}', '{"v": 3, "leaf": {"x": 0}}', '{"v": 3, "leaf": {"tone": "firm"}, "leaves": [{}]}',
]


def tool(model):
    async def show(args: model) -> str:  # type: ignore[valid-type]
        """Show."""
        raise _Read(args)

    show.__annotations__["args"] = model
    return show


class _Read(Exception):
    def __init__(self, args):
        self.args_read = args


def compact(tree):
    return json.dumps(tree, ensure_ascii=False, separators=(",", ":"))


def shown(value):
    return json.dumps(value.model_dump(mode="python"))


def read(model, text):
    try:
        args = json.loads(text)
        if issubclass(model, AppEvent):
            if not isinstance(args, dict):
                return "skipped"  # an event reads any other payload as {}
            data = {"event": model.__voqal_event__, "payload": args}
            got = AppEvents(model).parse(RTVIMessage(type=RTVIType.UI_EVENT, data=data))
            return None if got is None else shown(got)
        asyncio.run(declare(tool(model)).call(args))
    except _Read as ran:
        return shown(ran.args_read)
    except ValueError:
        return None


async def flat(sku: str, quantity: int = 1, tone: Tone = "firm", leaves: list[Leaf] = [], note: str | None = None) -> str:
    """Flat."""
    return "ok"


async def seek(start_sec: int = 0) -> str:
    """Seek."""
    return "ok"


async def named(action: Act) -> str:
    """Named."""
    return "ok"


async def place(z: list[Leaf], leaf: Leaf, extra: Any, maybe: Leaf | None, tone: Tone, nested: Nested, note: Any = None) -> Result:
    """Place."""


async def alone(leaf: Leaf) -> list[Result]:
    """Alone."""


async def anything(extra: Any) -> dict[str, Result | None]:
    """Anything."""


def declared(fn):
    return types.FunctionDeclaration.from_callable_with_api_option(callable=fn, use_json_schema=True)


from loguru import logger

logger.remove()
# As a tool's argument the Go twin of one of these has Literals: only read here.
ENUM_EVENTS = (TabEvent, LevelEvent, LevelsEvent, RatioEvent, KeyEvent, KeyToneEvent)
out = []
for m in MODELS:
    f = types.FunctionDeclaration.from_callable_with_api_option(callable=tool(m), use_json_schema=True)
    texts = ["[]", "1", "null"] + TEXTS + ['{"v": %s}' % v for v in VALUES]
    out.append({
        "name": m.__name__,
        "gemini": "" if m in ENUM_EVENTS else compact(f.parameters_json_schema),
        "openai": "" if m in ENUM_EVENTS else json.dumps(declare(tool(m)).parameters),
        "schema": json.dumps(m.model_json_schema()) if m in (ComputedAct, EmptyAct, PlainEvent, *ENUM_EVENTS) else "",
        "reads": {t: read(m, t) for t in texts},
    })
out = {"models": out, "params": {f.__name__: compact(declared(f).parameters_json_schema) for f in (flat, seek, named, place, alone, anything)},
       "results": {f.__name__: compact(declared(f).response_json_schema) for f in (flat, place, alone, anything)}}
json.dump(out, sys.stdout, indent=0, ensure_ascii=False)
print()
