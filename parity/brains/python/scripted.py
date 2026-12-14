"""The scripted test brain of the parity bench's layer 3 (parity/CONTRACT.md,
"Layer 3: frame behavior").

A case file's ``brain`` object says what each hook does; this brain does it and
logs what it saw, in the one format parity/brains/scripted (Go) logs too. The
two must stay line-for-line equivalent: a change to the actions or to the log
format is a change to both, and to the contract.

Each hook looks up its actions by key (the message text, the idle level, the
RTVI id, the speech id, the error code), falling back to ``"*"``. Log entries
are ``[<stream>] <text>``; a stream is one hook invocation's key, so the
runners can compare each stream's order without depending on how two hooks
that ran at once interleave.
"""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncGenerator
from typing import Any

from voqalize.sdk import (
    Action,
    AppEvent,
    AppEvents,
    Brain,
    RequestRejected,
    RTVIType,
    SpeechChunk,
    SpeechEnd,
    SpeechStart,
    TurnStep,
    Unsupported,
    WireError,
)
from voqalize.sdk.wire import (
    AckConfig,
    Config,
    ConfigError,
    IdleConfig,
    LateConfig,
    RedialConfig,
    SttConfig,
    TtsConfig,
)

# ─── The fixed fixtures every case shares ─────────────────────────────────────


class ShowItem(Action):
    """The one action a case dispatches (Go: scripted.ShowItem)."""

    item_id: str
    qty: int
    note: str | None = None


class QuantitySet(AppEvent):
    """An app event with two fields (Go: scripted.QuantitySet)."""

    item_id: str
    quantity: int


class ItemRemoved(AppEvent, name="item_gone"):
    """An app event with a pinned wire name (Go: scripted.ItemRemoved)."""

    item_id: str


EVENTS = AppEvents(QuantitySet, ItemRemoved)


# ─── Log formatting ───────────────────────────────────────────────────────────


def jtext(value: Any) -> str:
    """A value as compact JSON, keys sorted (Go: the same, no HTML escaping)."""
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"), sort_keys=True)


def error_text(exc: BaseException) -> str:
    """``!<Kind>: <message>``, the kind as the bench names it."""
    if isinstance(exc, Unsupported):
        kind = "Unsupported"
    elif isinstance(exc, RequestRejected):
        code = exc.code.value if exc.code is not None else None
        kind = f"RequestRejected(code={jtext(code)})"
    elif isinstance(exc, WireError):
        kind = "WireError"
    elif isinstance(exc, ConfigError):
        kind = "ConfigError"
    elif isinstance(exc, TimeoutError):
        kind = "Timeout"
    else:
        kind = "error"
    return f"!{kind}: {exc}"


def finalize_text(fin: Any) -> str:
    return (
        f"heard={jtext(fin.heard)} generated={jtext(fin.generated)} "
        f"interrupted={jtext(fin.interrupted)}"
    )


# ─── Config from the case's JSON ──────────────────────────────────────────────


def build_config(raw: dict[str, Any]) -> Config:
    """``Config`` from ``{"tts": {...}, "stt": {...}, ...}``, field names as in
    Python. Raises ``ConfigError`` as the constructors do."""
    sections = {
        "tts": TtsConfig,
        "stt": SttConfig,
        "idle": IdleConfig,
        "ack": AckConfig,
        "redial": RedialConfig,
        "late": LateConfig,
    }
    kwargs: dict[str, Any] = {}
    for name, value in raw.items():
        cls = sections[name]
        fields = dict(value)
        if name == "stt" and "languages" in fields:
            fields["languages"] = tuple(fields["languages"])
        kwargs[name] = cls(**fields)
    return Config(**kwargs)


# ─── Gates ────────────────────────────────────────────────────────────────────


class Gates:
    """Named one-shot gates a hook can wait on and a case step opens."""

    def __init__(self) -> None:
        self._events: dict[str, asyncio.Event] = {}

    def _get(self, name: str) -> asyncio.Event:
        if name not in self._events:
            self._events[name] = asyncio.Event()
        return self._events[name]

    def open(self, name: str) -> None:
        self._get(name).set()

    async def wait(self, name: str) -> None:
        await self._get(name).wait()


# ─── The brain ────────────────────────────────────────────────────────────────

# Actions this brain knows; the runner refuses a case naming another.
ACTIONS = frozenset(
    {
        "start",
        "chunk",
        "end",
        "say",
        "raise",
        "gate",
        "await_cut",
        "cancel_speech",
        "send_rtvi",
        "dispatch",
        "end_session",
        "return",
        "configure",
        "report_step",
        "parse_app_event",
    }
)


class ScriptedBrain(Brain):
    def __init__(self, script: dict[str, Any], log: list[str], gates: Gates) -> None:
        self._script = script
        self._log_list = log
        self._gates = gates
        self._last_id: int | None = None

    # ─── Helpers ────────────────────────────────────────────────────────

    def _log(self, stream: str, text: str) -> None:
        self._log_list.append(f"[{stream}] {text}")

    def _actions(self, hook: str, key: str) -> list[dict[str, Any]]:
        table = self._script.get(hook, {})
        if key in table:
            return table[key]
        return table.get("*", [])

    async def _do(self, session: Any, stream: str, a: dict[str, Any], msg: Any = None) -> Any:
        """One action that is not speech. Returns a greeting for ``return``."""
        do = a["do"]
        if do == "raise":
            raise RuntimeError(a.get("message", "boom"))
        if do == "gate":
            await self._gates.wait(a["name"])
        elif do == "await_cut":
            await asyncio.Event().wait()
        elif do == "cancel_speech":
            sid = self._last_id if a.get("id") in (None, "last") else a["id"]
            try:
                fin = await session.cancel_speech(sid)
            except Exception as exc:
                self._log(stream, f"cancel_speech {sid} {error_text(exc)}")
            else:
                self._log(stream, f"cancel_speech {sid} -> {finalize_text(fin)}")
        elif do == "send_rtvi":
            try:
                session.send_rtvi(RTVIType(a["type"]), a.get("data"), id=a.get("id"))
            except Exception as exc:
                self._log(stream, f"send_rtvi {error_text(exc)}")
        elif do == "dispatch":
            session.dispatch(ShowItem(**a["action"]))
        elif do == "end_session":
            session.end(a.get("reason") or "agent_ended")
        elif do == "return":
            return a.get("text", "")
        elif do == "configure":
            try:
                await session.configure(build_config(a["config"]))
            except Exception as exc:
                self._log(stream, f"configure {error_text(exc)}")
            else:
                self._log(stream, "configure -> accepted")
        elif do == "report_step":
            try:
                session.report_step(TurnStep(**a["step"]), turn_id=a.get("turn_id"))
            except Exception as exc:
                self._log(stream, f"report_step {error_text(exc)}")
        elif do == "parse_app_event":
            event = EVENTS.parse(msg) if msg is not None else None
            if event is None:
                self._log(stream, "app_event none")
            else:
                self._log(
                    stream,
                    f"app_event {type(event).__voqal_event__} {jtext(event.model_dump(mode='json'))}",
                )
        else:
            raise ValueError(f"the scripted brain cannot {do!r} here")
        return None

    async def _run(self, session: Any, stream: str, actions: list[dict[str, Any]], msg: Any = None) -> Any:
        """A hook that cannot speak: run its actions, log a cut."""
        result = None
        try:
            for a in actions:
                result = await self._do(session, stream, a, msg)
        except asyncio.CancelledError:
            self._log(stream, "cut")
            raise
        return result

    async def _speak(
        self, session: Any, stream: str, called: str, actions: list[dict[str, Any]]
    ) -> AsyncGenerator[Any, None]:
        """A speaking hook. Logged when its body starts running, so a turn the
        SDK closes before driving it logs nothing."""
        self._log(stream, called)
        try:
            for a in actions:
                do = a["do"]
                if do == "start":
                    start = SpeechStart()
                    yield start
                    self._last_id = start.speech_id
                    self._log(stream, f"start -> {start.speech_id}")
                elif do == "chunk":
                    yield SpeechChunk(a["text"])
                elif do == "end":
                    yield SpeechEnd()
                elif do == "say":
                    start = SpeechStart()
                    yield start
                    self._last_id = start.speech_id
                    self._log(stream, f"start -> {start.speech_id}")
                    yield SpeechChunk(a["text"])
                    yield SpeechEnd()
                else:
                    await self._do(session, stream, a)
        except GeneratorExit:
            # The SDK refused what we yielded and closed us.
            self._log(stream, "closed")
            raise
        except asyncio.CancelledError:
            self._log(stream, "cut")
            raise

    # ─── Hooks ──────────────────────────────────────────────────────────

    async def on_session_start(self, session: Any) -> None:
        caps = sorted(c.value for c in session.capabilities)
        self._log("session_start", f"called init={json.dumps(session.init)} capabilities={jtext(caps)}")
        await self._run(session, "session_start", self._actions("session_start", "*"))

    async def greet(self, session: Any) -> str | None:
        self._log("greet", "called")
        return await self._run(session, "greet", self._actions("greet", "*")) or None

    def on_user_message(self, session: Any, msg: Any) -> AsyncGenerator[Any, None]:
        stream = f"message {msg.text}"
        return self._speak(
            session, stream, f"called language={jtext(msg.language)}", self._actions("message", msg.text)
        )

    def on_user_idle(self, session: Any, idle: Any) -> AsyncGenerator[Any, None]:
        stream = f"idle {idle.level}"
        return self._speak(
            session, stream, f"called idle_ms={idle.idle_ms}", self._actions("idle", str(idle.level))
        )

    async def on_rtvi(self, session: Any, msg: Any) -> None:
        key = msg.id if msg.id is not None else "-"
        stream = f"rtvi {key}"
        self._log(stream, f"called type={msg.type.value} data={jtext(msg.data)}")
        await self._run(session, stream, self._actions("rtvi", key), msg)

    async def on_finalize(self, session: Any, fin: Any) -> None:
        stream = f"finalize {fin.speech_id}"
        self._log(stream, f"called {finalize_text(fin)}")
        await self._run(session, stream, self._actions("finalize", str(fin.speech_id)))

    async def on_error(self, session: Any, error: Any) -> None:
        stream = f"error {error.code.value}"
        self._log(stream, f"called fatal={jtext(error.fatal)} message={jtext(error.message)}")
        await self._run(session, stream, self._actions("error", error.code.value))

    async def on_session_end(self, session: Any) -> None:
        self._log("session_end", "called")
        await self._run(session, "session_end", self._actions("session_end", "*"))
