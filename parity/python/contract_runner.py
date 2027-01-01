"""Layer 5 of the parity bench, Python side (parity/CONTRACT.md, "Layer 5:
adapter contract").

Runs every script in parity/contract/*.json on the pinned Python SDK's two
model brains, GeminiBrain and OpenAIBrain, each with a scripted client one
level below the brain (``client.aio.models.generate_content_stream``,
``client.responses.create``), as the SDK's own contract suite
(tests/contract/engines.py) does for Gemini and tests/unit/test_openai_brain.py
does for OpenAI. Every script is one session through the public
``run_session`` over an in-memory channel, on layer 3's virtual clock, so the
frames are the frames Voqalize would read.

What each step records, and never judges (the report applies the script's
assertions and compares Go with this run):

- ``frames``: what the brain wrote, as protobuf JSON (layer 3's rendering).
- ``tools``: every tool invocation, in order, as ``<name> <args> session=<bool>``.
- ``requests``: every model request, normalized (CONTRACT.md lists the rules).
- ``context``: the brain's context after the step, in engines.py's
  ``Engine.context`` lines.
- ``tools_read``: how many times the brain read its tools during the step.
- ``raised``: for a ``declare`` step, the exception declaring the tools raised.

    parity/.venv/bin/python -I parity/python/contract_runner.py [--write] [--script NAME] [--engine E] [--show]

``--write`` writes parity/contract/results/python.json (what ``make
parity-contract`` runs).
"""

from __future__ import annotations

import argparse
import asyncio
import base64
import copy
import json
import sys
import types as pytypes
from collections.abc import AsyncIterator
from pathlib import Path
from typing import Any, Literal

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "parity" / "python"))

# cases_runner clears $VOQAL* before the SDK is imported (DEFAULT_MODEL reads it).
from cases_runner import (  # noqa: E402
    _CLOSE,
    MemChannel,
    VirtualLoop,
    advance,
    encode,
    finish,
    quiet,
    render,
    settle,
    source,
)
from google.genai import _transformers
from google.genai import types
from openai._models import construct_type
from openai.types.responses import ResponseStreamEvent
from pydantic import BaseModel, Field
from voqalize.sdk import brain as brain_module
from voqalize.sdk import run_session
from voqalize.sdk import voice as voice_module
from voqalize.sdk._portable import declare
from voqalize.sdk.gemini import GeminiBrain, _ready, needs_result_now
from voqalize.sdk.openai import OpenAIBrain

SCRIPTS_DIR = ROOT / "parity" / "contract"
RESULTS = SCRIPTS_DIR / "results" / "python.json"
ENGINES = ("gemini", "openai")
OPENAI_MODEL = "gpt-x"
SYSTEM = "be brief"
CAPABILITIES = [
    "CAPABILITY_SPEECH_CANCEL",
    "CAPABILITY_STRING_CONFIG",
    "CAPABILITY_TURN_STEPS",
    "CAPABILITY_REDIAL",
    "CAPABILITY_LATE",
]


# ─── The three tools (tests/contract/engines.py's Tools) ──────────────────────


class _Section(BaseModel):
    """Which part of the screen to show."""

    name: Literal["glucose", "meals"] = Field(description="Section to show.")


_UNSET = object()


class Tools:
    """engines.py's three tools, recording each invocation with its arguments
    and whether the session was reachable from inside it."""

    def __init__(self, *args: Any, **kwargs: Any) -> None:
        super().__init__(*args, **kwargs)
        self.invoked: list[str] = []
        self.read_tools = 0
        # The script's brain options.
        self.show_returns: Any = _UNSET
        self.note_in_show: str | None = None
        self.respond_with_opt: str | None = None
        self.say_line_opt: dict[str, Any] | None = None
        self.gated = False
        self.gates: Gates | None = None

    def on_user_message(self, session: Any, msg: Any) -> Any:
        if self.respond_with_opt is None and self.say_line_opt is None:
            return super().on_user_message(session, msg)  # type: ignore[misc]
        return self._scripted_turn(session, msg)

    async def _scripted_turn(self, session: Any, msg: Any) -> Any:
        from voqalize.sdk.voice import ToolChoice
        self.append_note(msg.text)  # type: ignore[attr-defined]
        if self.say_line_opt is not None:
            async for e in self.say_line(self.say_line_opt["line"], remember=self.say_line_opt.get("remember", False)):  # type: ignore[attr-defined]
                yield e
        rw = self.respond_with_opt
        if rw is None:
            gen = self.respond(session)  # type: ignore[attr-defined]
        else:
            if rw == "none":
                choice = ToolChoice.NONE
            elif rw.startswith("only:"):
                choice = ToolChoice.only(rw[5:])
            else:
                choice = ToolChoice.AUTO
            gen = self.respond_with(session, tools=choice)  # type: ignore[attr-defined]
        async for e in gen:
            yield e

    def _note(self, name: str, args: dict[str, Any]) -> None:
        try:
            seen = self.session is not None  # pyright: ignore[reportAttributeAccessIssue]
        except RuntimeError:
            seen = False
        self.invoked.append(f"{name} {_compact(args)} session={'true' if seen else 'false'}")

    @property
    def tools(self) -> list[Any]:
        self.read_tools += 1
        if self.gated:
            return [self.show, self.ping, self.boom, self.slow, self.lag]
        return [self.show, self.ping, self.boom]

    async def show(self, args: _Section) -> str:
        """Put a section of the screen in front of the caller."""
        self._note("show", args.model_dump())
        if self.note_in_show is not None:
            self.append_note(self.note_in_show)  # type: ignore[attr-defined]
        if self.show_returns is not _UNSET:
            return self.show_returns
        return "shown"

    @needs_result_now
    async def ping(self) -> str:
        """Say hello to nothing in particular."""
        self._note("ping", {})
        return "pong"

    @needs_result_now
    async def boom(self) -> str:
        """Fail."""
        self._note("boom", {})
        raise ValueError("kaboom")

    async def slow(self) -> str:
        """Take a while."""
        self._note("slow", {})
        assert self.gates is not None
        await self.gates.get("tool").wait()
        return "done"

    @needs_result_now
    async def lag(self) -> str:
        """Take a while, then answer."""
        self._note("lag", {})
        assert self.gates is not None
        await self.gates.get("tool").wait()
        return "late"


class SyncTools(Tools):
    """test_a_sync_tool_is_refused's brain: one tool that is not a coroutine."""

    @property
    def tools(self) -> list[Any]:
        self.read_tools += 1
        return [self.blocking]

    def blocking(self) -> str:
        """Not a coroutine."""
        return "ok"


def special_floats(v: Any) -> Any:
    """show_returns' {"$float": "nan" | "inf" | "-inf"} is that float (JSON
    has none)."""
    if isinstance(v, dict):
        if set(v) == {"$float"}:
            return float(v["$float"])
        return {k: special_floats(x) for k, x in v.items()}
    if isinstance(v, list):
        return [special_floats(x) for x in v]
    return v


def _compact(v: Any) -> str:
    return json.dumps(v, separators=(",", ":"), sort_keys=True, ensure_ascii=False)


# ─── Hops ─────────────────────────────────────────────────────────────────────


class Gates:
    def __init__(self) -> None:
        self._events: dict[str, asyncio.Event] = {}

    def get(self, name: str) -> asyncio.Event:
        return self._events.setdefault(name, asyncio.Event())

    def open(self, name: str) -> None:
        self.get(name).set()


def hop_of(raw: Any) -> dict[str, Any]:
    """A script hop: a list of items, or {"items", "usage", "finish"}."""
    if isinstance(raw, list):
        return {"items": raw, "finish": "stop"}
    return {"items": raw.get("items", []), "usage": raw.get("usage"), "finish": raw.get("finish", "stop")}


def no_calls(hop: dict[str, Any]) -> dict[str, Any]:
    """What a model does when it may not call: it answers instead (engines.py)."""
    return {**hop, "items": [i for i in hop["items"] if "call" not in i]}


def gemini_args(item: dict[str, Any]) -> dict[str, Any]:
    """Gemini declares a tool's one model parameter as "args"
    (FunctionDeclaration.from_callable), so the model's call carries
    {"args": {...}}; a tool with no arguments gets {}."""
    if "raw_args" in item:
        return json.loads(item["raw_args"])
    args = item.get("args") or {}
    return {"args": args} if args else {}


def openai_arguments(item: dict[str, Any]) -> str:
    """OpenAI declares the parameters flat: the arguments are the tool's own,
    as JSON text."""
    if "raw_args" in item:
        return item["raw_args"]
    return _compact(item.get("args") or {})


# ─── Engine: Gemini ───────────────────────────────────────────────────────────


class _NoClient:
    vertexai = False


def _strip(node: Any, keep: bool = False) -> Any:
    """Gemini's normalization: drop keys whose value is null, "", false, {} or []
    (Go's genai omits them: omitempty), except inside a call's args, a
    response, or a JSON schema, which are user data and kept as they are."""
    if isinstance(node, dict):
        out = {}
        for k, v in node.items():
            data = keep or k in USER_DATA
            v = _strip(v, data)
            if not keep and v in (None, "", False, {}, []):
                continue
            out[k] = v
        return out
    if isinstance(node, list):
        return [_strip(v, keep) for v in node]
    return node


USER_DATA = ("args", "response", "parametersJsonSchema", "responseJsonSchema", "parameters", "response_json_schema")


def gemini_request(model: str, contents: list[types.Content], config: types.GenerateContentConfig) -> dict[str, Any]:
    """One generate_content_stream call, normalized (CONTRACT.md, "Layer 5")."""
    if config.tools:
        assert config.automatic_function_calling and config.automatic_function_calling.disable, "AFC must be off"
    decls: list[Any] = []
    for tool in _transformers.t_tools(_NoClient(), list(config.tools or [])):  # type: ignore[arg-type]
        for fd in tool.function_declarations or []:
            decls.append(fd.model_dump(mode="json", by_alias=True, exclude_none=True))
    rest = config.model_copy(update={"tools": None, "automatic_function_calling": None})
    cfg = rest.model_dump(mode="json", by_alias=True, exclude_none=True)
    si = cfg.pop("systemInstruction", None)
    if isinstance(si, dict):
        si = "".join(p.get("text", "") for p in si.get("parts") or [])
    out_cfg: dict[str, Any] = {"systemInstruction": si or ""}
    if decls:
        out_cfg["tools"] = decls
    out_cfg.update(cfg)
    return _strip(
        {
            "model": model,
            "contents": [c.model_dump(mode="json", by_alias=True, exclude_none=True) for c in contents],
            "config": out_cfg,
        }
    )


class _GeminiModels:
    """Stands in for ``client.aio.models``: one scripted hop per request
    (engines.py's _GeminiModels, plus usage, finish reasons and gates)."""

    def __init__(self, hops: list[Any], gates: Gates) -> None:
        self._hops = [hop_of(h) for h in hops]
        self._gates = gates
        self.requests: list[dict[str, Any]] = []

    async def generate_content_stream(self, *, model: str, contents: Any, config: Any) -> Any:
        self.requests.append(gemini_request(model, list(contents), config))
        hop = self._hops.pop(0) if self._hops else {"items": [], "finish": "stop"}
        mode = config.tool_config and config.tool_config.function_calling_config
        if mode and mode.mode == types.FunctionCallingConfigMode.NONE:
            hop = no_calls(hop)
        gates = self._gates

        async def gen() -> Any:
            for i, item in enumerate(hop["items"]):
                if "wait" in item:
                    await gates.get(item["wait"]).wait()
                    continue
                if "raise" in item:
                    raise RuntimeError(item["raise"])
                if "chunk" in item:
                    parts = [p for j, sub in enumerate(item["chunk"]) for p in _gemini_parts(f"call_{i}_{j}", sub)]
                    yield _gemini_chunk(parts)
                    continue
                for part in _gemini_parts(f"call_{i}", item):
                    yield _gemini_chunk([part])
            if hop["finish"] in ("failed", "error"):
                raise RuntimeError("stream broke")
            if hop["finish"] != "none":
                yield _gemini_chunk([], finish=hop["finish"], usage=hop.get("usage"))

        return gen()


def _gemini_parts(prefix: str, item: dict[str, Any]) -> list[types.Part]:
    """An item's parts, a call's id ``<prefix>_<name>``."""
    if "say" in item:
        parts = [types.Part(text=c) for c in item["say"] if c]
    elif "thought" in item:
        parts = [types.Part(text=item["thought"], thought=True)]
    else:
        parts = [
            types.Part(
                function_call=types.FunctionCall(id=f"{prefix}_{item['call']}", name=item["call"], args=gemini_args(item))
            )
        ]
    if "signature" in item and parts:
        parts[0].thought_signature = base64.b64decode(item["signature"])
    return parts


def _gemini_chunk(parts: list[types.Part], *, finish: str | None = None, usage: Any = None) -> types.GenerateContentResponse:
    reason: Any = None
    if finish == "stop":
        reason = types.FinishReason.STOP
    elif finish == "malformed":
        reason = types.FinishReason.MALFORMED_FUNCTION_CALL
    elif finish and finish.isupper():
        reason = finish  # a raw Gemini finish reason, set below as it is
    meta = None
    if usage:
        # The API omits a zero count (proto3 JSON), so google-genai reads None
        # (and Go's genai, whose counts are plain int32, reads 0 as absent).
        meta = types.GenerateContentResponseUsageMetadata(
            prompt_token_count=usage.get("input") or None,
            cached_content_token_count=usage.get("cached_input") or None,
            candidates_token_count=usage.get("output") or None,
            thoughts_token_count=usage.get("reasoning") or None,
        )
    return types.GenerateContentResponse(
        candidates=[types.Candidate(content=types.Content(role="model", parts=parts), finish_reason=reason)],
        usage_metadata=meta,
    )


class _GeminiClient:
    def __init__(self, hops: list[Any], gates: Gates) -> None:
        self.aio = self
        self.models = _GeminiModels(hops, gates)


class GeminiCoach(Tools, GeminiBrain):
    greeting: str | None = None

    async def greet(self, session: Any) -> str | None:
        return self.greeting


class GeminiSyncCoach(SyncTools, GeminiBrain):
    pass


def gemini_context(brain: Any) -> list[str]:
    """engines.py's GeminiEngine.context."""
    out: list[str] = []
    for content in brain._history:
        kind = "user" if content.role == "user" else "model"
        if not content.parts:
            out.append(f"{kind}: ")
        for part in content.parts or []:
            if part.text:
                out.append(f"{kind}: {part.text}")
            elif part.function_call:
                args = json.dumps(part.function_call.args or {}, sort_keys=True)
                out.append(f"call: {part.function_call.name}{args}")
            elif part.function_response:
                body = part.function_response.response or {}
                got = body.get("error", body.get("result"))
                out.append(f"result: {part.function_response.name} -> {got}")
    return out


# ─── Engine: OpenAI ───────────────────────────────────────────────────────────


def openai_events(hop: dict[str, Any], gates: Gates) -> list[Any]:
    """A hop as the Responses API streams it, in JSON, read by the openai
    package's own lenient constructor (what it does with each SSE event)."""
    events: list[Any] = []
    seq = 0

    def ev(body: dict[str, Any]) -> None:
        nonlocal seq
        events.append({**body, "sequence_number": seq})
        seq += 1

    ev({"type": "response.created", "response": {"id": "resp_1", "object": "response", "status": "in_progress", "output": []}})
    for i, item in enumerate(hop["items"]):
        if "wait" in item:
            events.append(("wait", item["wait"]))
        elif "raise" in item:
            events.append(("raise", item["raise"]))
        elif "say" in item:
            if "phase" in item:
                message = {"type": "message", "id": f"msg_{i}", "role": "assistant", "status": "in_progress", "content": []}
                ev({"type": "response.output_item.added", "output_index": i, "item": {**message, "phase": item["phase"]}})
            for c in item["say"]:
                ev(
                    {
                        "type": "response.output_text.delta",
                        "item_id": f"msg_{i}",
                        "output_index": i,
                        "content_index": 0,
                        "delta": c,
                        "logprobs": [],
                    }
                )
        elif "thought" in item:
            ev(
                {
                    "type": "response.output_item.done",
                    "output_index": i,
                    "item": {
                        "type": "reasoning",
                        "id": f"rs_{i}",
                        "summary": [],
                        "encrypted_content": item["thought"],
                        "status": "completed",
                    },
                }
            )
        else:
            ev(
                {
                    "type": "response.output_item.done",
                    "output_index": i,
                    "item": {
                        "type": "function_call",
                        "id": f"fc_{i}",
                        "call_id": f"call_{i}_{item['call']}",
                        "name": item["call"],
                        "arguments": openai_arguments(item),
                        "status": "completed",
                    },
                }
            )
    if hop["finish"] == "failed":
        ev({"type": "response.failed", "response": {"id": "resp_1", "object": "response", "status": "failed", "output": [],
            "error": {"code": "server_error", "message": "The model is down — sorry"}}})
        return events
    if hop["finish"] == "error":
        ev({"type": "error", "code": "rate_limit_exceeded", "message": "Slow down — please", "param": None})
        return events
    if hop["finish"] != "none":
        usage = hop.get("usage")
        body: dict[str, Any] = {"id": "resp_1", "object": "response", "status": "completed", "output": []}
        typ = "response.completed"
        if hop["finish"] == "incomplete":
            typ = "response.incomplete"
            body["status"] = "incomplete"
        if usage:
            body["usage"] = {
                "input_tokens": usage.get("input", 0),
                "input_tokens_details": {"cached_tokens": usage.get("cached_input", 0)},
                "output_tokens": usage.get("output", 0) + usage.get("reasoning", 0),
                "output_tokens_details": {"reasoning_tokens": usage.get("reasoning", 0)},
                "total_tokens": usage.get("input", 0) + usage.get("output", 0) + usage.get("reasoning", 0),
            }
        ev({"type": typ, "response": body})
    return events


class _Responses:
    """Stands in for ``client.responses``: one scripted response per request
    (test_openai_brain.py's _Responses, with the events in the API's JSON)."""

    def __init__(self, hops: list[Any], gates: Gates) -> None:
        self._hops = [hop_of(h) for h in hops]
        self._gates = gates
        self.requests: list[dict[str, Any]] = []

    async def create(self, **kwargs: Any) -> AsyncIterator[Any]:
        # As the API serialises it: the brain goes on editing its context.
        self.requests.append(json.loads(json.dumps(kwargs)))
        hop = self._hops.pop(0) if self._hops else {"items": [], "finish": "stop"}
        if kwargs.get("tool_choice") == "none":
            hop = no_calls(hop)
        events = openai_events(hop, self._gates)
        gates = self._gates

        async def gen() -> Any:
            for e in events:
                if isinstance(e, tuple):
                    if e[0] == "raise":
                        raise RuntimeError(e[1])
                    await gates.get(e[1]).wait()
                    continue
                yield construct_type(type_=ResponseStreamEvent, value=copy.deepcopy(e))  # type: ignore[arg-type]

        return gen()


class _OpenAIClient:
    def __init__(self, hops: list[Any], gates: Gates) -> None:
        self.responses = _Responses(hops, gates)


class OpenAICoach(Tools, OpenAIBrain):
    greeting: str | None = None

    async def greet(self, session: Any) -> str | None:
        return self.greeting


class OpenAISyncCoach(SyncTools, OpenAIBrain):
    pass


def openai_context(brain: Any) -> list[str]:
    """The voicehook lines for OpenAI's turns: text parts as ``<kind>: <text>``
    (kind "model" for a model turn, else "user"), a call with its arguments
    re-dumped with sorted keys, a function_call_output under the name of the
    call it answers (found by call_id), a turn with no parts as ``<kind>: ``.
    A reasoning item renders nothing, like any part engines.py has no line for."""
    names = {
        p.get("call_id"): p.get("name")
        for t in brain._history
        for p in t.parts
        if p.get("type") == "function_call"
    }
    out: list[str] = []
    for turn in brain._history:
        kind = "model" if turn.role == "model" else "user"
        if not turn.parts:
            out.append(f"{kind}: ")
        for p in turn.parts:
            t = p.get("type")
            if t == "text":
                if p.get("text"):
                    out.append(f"{kind}: {p['text']}")
            elif t == "function_call":
                try:
                    args = json.loads(p.get("arguments") or "{}")
                except ValueError:
                    args = p.get("arguments")
                out.append(f"call: {p.get('name')}{json.dumps(args, sort_keys=True)}")
            elif t == "function_call_output":
                body = json.loads(p.get("output") or "{}")
                got = body.get("error", body.get("result")) if isinstance(body, dict) else body
                out.append(f"result: {names.get(p.get('call_id'), '')} -> {got}")
    return out


# ─── One script on one engine ─────────────────────────────────────────────────


def build(engine: str, script: dict[str, Any], gates: Gates) -> tuple[Any, Any]:
    opts = script.get("brain", {})
    kwargs: dict[str, Any] = {"system_instruction": SYSTEM}
    if "max_tool_hops" in opts:
        kwargs["max_tool_hops"] = opts["max_tool_hops"]
    if opts.get("no_report_steps"):
        kwargs["report_steps"] = False
    hops = script.get("hops", [])
    sync = opts.get("sync_tool", False)
    if engine == "gemini":
        client = _GeminiClient(hops, gates)
        brain = (GeminiSyncCoach if sync else GeminiCoach)(client=client, **kwargs)
        return brain, client.models
    if "reasoning" in opts:
        kwargs["reasoning"] = opts["reasoning"]
    client = _OpenAIClient(hops, gates)
    brain = (OpenAISyncCoach if sync else OpenAICoach)(client=client, model=OPENAI_MODEL, **kwargs)
    return brain, client.responses


def declare_tools(engine: str, brain: Any) -> list[str]:
    """Each tool as the layer declares it, raising where it refuses one."""
    if engine == "gemini":
        return [fn.__name__ for fn in (_ready(fn) for fn in brain.tools)]
    return [declare(fn).name for fn in brain.tools]


async def run_script(script: dict[str, Any], engine: str) -> dict[str, Any]:
    gates = Gates()
    brain, client = build(engine, script, gates)
    if "greet" in script.get("brain", {}):
        brain.greeting = script["brain"]["greet"]
    bo = script.get("brain", {})
    if "show_returns" in bo:
        brain.show_returns = special_floats(copy.deepcopy(bo["show_returns"]))
    if "note_in_show" in bo:
        brain.note_in_show = bo["note_in_show"]
    if "respond_with" in bo:
        brain.respond_with_opt = bo["respond_with"]
    if "say_line" in bo:
        brain.say_line_opt = bo["say_line"]
    brain.gated = bool(bo.get("gated_tools"))
    brain.gates = gates
    context = gemini_context if engine == "gemini" else openai_context
    channel = MemChannel()
    task = asyncio.create_task(
        run_session(channel, brain=lambda: brain, session_id="s", allow_unverified=True)
    )
    await settle()
    starts: list[str] = []  # speech ids, in the order their units started
    turn = 1
    steps: list[dict[str, Any]] = []
    plan = [{"start": True}, *script["steps"]]
    for step in plan:
        raised = None
        invoked, read, asked = len(brain.invoked), brain.read_tools, len(client.requests)
        if "start" in step:
            channel.inbox.put_nowait(
                encode({"session_start": {"session_id": "s", "turn_id": 1, "wire_version": 3, "capabilities": CAPABILITIES}})
            )
        elif "user" in step:
            turn += 1
            channel.inbox.put_nowait(encode({"user_message": {"turn_id": turn, "text": step["user"]}}))
        elif "finalize" in step:
            fin = step["finalize"]
            sid = fin.get("speech_id")
            if sid is None:
                sid = int(starts[fin["unit"] - 1])
            channel.inbox.put_nowait(encode({"finalize": {"speech_id": sid, "heard_text": fin.get("heard", "")}}))
        elif "open" in step:
            gates.open(step["open"])
        elif "set_system" in step:
            brain.system_instruction = step["set_system"]
        elif "append_note" in step:
            brain.append_note(step["append_note"])
        elif "advance" in step:
            await advance(step["advance"])
        elif "interrupt" in step:
            channel.inbox.put_nowait(encode({"interruption": {"through_turn": turn}}))
        elif "declare" in step:
            try:
                declare_tools(engine, brain)
            except Exception as exc:  # noqa: BLE001 - recorded, not judged
                raised = f"{type(exc).__name__}: {exc}"
        else:
            raise SystemExit(f"{script['name']}: unknown step {step!r}")
        await settle()
        frames = [render(b) for b in channel.take()]
        for f in frames:
            if "speech_start" in f:
                starts.append(f["speech_start"]["speech_id"])
        res: dict[str, Any] = {
            "frames": frames,
            "tools": brain.invoked[invoked:],
            "requests": client.requests[asked:],
            "context": context(brain),
            "tools_read": brain.read_tools - read,
        }
        if raised is not None:
            res["raised"] = raised
        steps.append(res)
    channel.inbox.put_nowait(_CLOSE)
    ended = await finish(task)
    if not task.done():
        task.cancel()
        await asyncio.gather(task, return_exceptions=True)
    return {"name": script["name"], "engine": engine, "steps": steps, "ended": ended}


def run_one(script: dict[str, Any], engine: str) -> dict[str, Any]:
    loop = VirtualLoop()
    saved = brain_module.time, voice_module.time
    # The session and the voice core read the monotonic clock: make it ours,
    # so every duration is the virtual one (0: nothing advances it).
    clock = pytypes.SimpleNamespace(monotonic=loop.time)
    brain_module.time = clock  # type: ignore[assignment]
    voice_module.time = clock  # type: ignore[assignment]
    try:
        return loop.run_until_complete(run_script(script, engine))
    finally:
        brain_module.time, voice_module.time = saved
        loop.close()


def load_scripts() -> list[dict[str, Any]]:
    out = []
    for path in sorted(SCRIPTS_DIR.glob("*.json")):
        script = json.loads(path.read_text())
        if script.get("name") != path.stem:
            raise SystemExit(f"{path}: name {script.get('name')!r} is not the file name")
        out.append(script)
    if not out:
        raise SystemExit(f"no scripts in {SCRIPTS_DIR}")
    return out


def engines_of(script: dict[str, Any]) -> list[str]:
    return list(script.get("engines", ENGINES))


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--write", action="store_true", help="write parity/contract/results/python.json")
    ap.add_argument("--script", action="append", default=[], help="run only this script (repeatable)")
    ap.add_argument("--engine", action="append", default=[], help="run only this engine (repeatable)")
    ap.add_argument("--show", action="store_true", help="print each result as JSON")
    args = ap.parse_args()
    quiet()
    scripts = load_scripts()
    if args.script:
        scripts = [s for s in scripts if s["name"] in args.script]
    runs = []
    for script in scripts:
        for engine in engines_of(script):
            if args.engine and engine not in args.engine:
                continue
            got = run_one(script, engine)
            runs.append(got)
            print(f"ran {script['name']} [{engine}] ended={got['ended']}")
            if args.show:
                print(json.dumps(got, indent=2, ensure_ascii=False))
    if args.write:
        RESULTS.parent.mkdir(parents=True, exist_ok=True)
        doc = {"source": source(), "runs": sorted(runs, key=lambda r: (r["name"], r["engine"]))}
        RESULTS.write_text(json.dumps(doc, indent=2, ensure_ascii=False, sort_keys=True) + "\n")
        print(f"wrote {RESULTS.relative_to(ROOT)}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
