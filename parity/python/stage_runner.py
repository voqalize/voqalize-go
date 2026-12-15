"""Layer 3s of the parity bench, Python side (parity/CONTRACT.md, "Layer 3s:
Stage cases").

Runs every case in parity/stage/cases/*.json against the pinned Python SDK's
Stage director (voqalize.sdk.stage.Stage) on a fake clock, and records
everything the director did in each step: the speech it passed on through
``cued``, every action it dispatched (payload bytes), every callback it made
(resolve, backstop, on_drop, on_progress, on_unkept, on_landed, fits), what
the step returned, and every log line the stage package wrote.

    parity/.venv/bin/python -I parity/python/stage_runner.py [--write] [--case NAME] [--show] [--record]

``--write`` writes parity/stage/results/python.json (what ``make
parity-stage`` runs; the report then judges, so it exits 0 on a mismatch).
Without it the exit code is 1 when a case does not match its ``expect``
(Python is the reference: such a case is wrong). ``--record`` writes what
Python did into the case files as their ``expect`` (review the diff).
"""

from __future__ import annotations

import argparse
import asyncio
import json
import os
import re
import sys
from pathlib import Path
from typing import Any

for _name in [k for k in os.environ if k.startswith("VOQAL")]:
    del os.environ[_name]

from loguru import logger  # noqa: E402
from voqalize.sdk.events import (  # noqa: E402
    RTVIMessage,
    RTVIType,
    SpeechChunk,
    SpeechEnd,
    SpeechStart,
)
from voqalize.sdk.stage import (  # noqa: E402
    Folded,
    Landing,
    Mirror,
    Move,
    MoveClass,
    MoveSet,
    RawCue,
    Refused,
    Stage,
    StagePageEvents,
    StageProgress,
    StageResult,
    landed_ask,
    load_spec,
    match_label,
)

ROOT = Path(__file__).resolve().parents[2]
CASES_DIR = ROOT / "parity" / "stage" / "cases"
RESULTS = ROOT / "parity" / "stage" / "results" / "python.json"
SOURCE_FILE = ROOT / "parity" / "PIN"

#: The fake clock starts here (seconds); every reading is START + us / 1e6.
START_S = 1000.0
CLASSES = ("look", "navigate", "reversible", "confirmed")


def dumps(v: Any) -> str:
    """JSON as Python's json.dumps writes it by default (the Go side: pyjson.Dump)."""
    return json.dumps(v)


def ms(seconds: float) -> int:
    return round(seconds * 1000)


class Clock:
    """Counts whole microseconds: a step on the 125 ms grid reads exactly
    (``advance_us`` steps off the grid are for rounding cases only)."""

    def __init__(self) -> None:
        self.us = 0

    def __call__(self) -> float:
        return START_S + self.us / 1_000_000


class Stop(Exception):
    """Ends a watch step after its sleeps."""


# ─── Rendering, one convention for both runners ──────────────────────────────


def r_result(r: StageResult) -> dict[str, Any]:
    return {
        "call_ref": r.call_ref,
        "move": r.move,
        "outcome": r.outcome,
        "detail": r.detail,
        "refused": [{"arg": x.arg, "why": x.why, "options": list(x.options)} for x in r.refused],
        "moved": r.moved,
        "ms": r.ms,
        "fired": r.fired,
        "received_ms": r.received_ms,
        "queued_ms": r.queued_ms,
        "fired_ms": r.fired_ms,
        "ringed_ms": r.ringed_ms,
        "lag_ms": r.lag_ms,
        "late": r.late,
    }


def r_progress(p: StageProgress) -> dict[str, Any]:
    return {"call_ref": p.call_ref, "move": p.move, "phase": p.phase, "ms": p.ms}


def r_folded(f: Folded) -> dict[str, Any]:
    return {"slice": f.slice, "version": f.version, "note": f.note, "changed": f.changed, "ask": f.ask}


def r_raw(c: RawCue) -> dict[str, Any]:
    return {
        "verb": c.verb,
        "args": list(c.args),
        "at": c.at,
        "before": c.before,
        "unit": c.unit,
        "auto": c.auto,
        "resolved": None if c.resolved is None else list(c.resolved),
        "sentence": c.sentence,
    }


def r_args(args: Any) -> Any:
    if args is None:
        return None
    return {k: args[k] for k in sorted(args)}


def r_landing(l: Landing) -> dict[str, Any]:
    return {
        "move": l.move.id,
        "call_ref": l.call_ref,
        "elapsed_ms": ms(l.seconds),
        "result": None if l.result is None else r_result(l.result),
        "event": l.event,
        "args": r_args(l.args),
        "cue_args": list(l.cue_args),
    }


def r_running(x: Any) -> dict[str, Any]:
    return {
        "move": x.move.id,
        "call_ref": x.call_ref,
        "phase": x.phase,
        "elapsed_ms": ms(x.seconds),
        "shown": x.shown,
    }


def r_handled(v: Any) -> Any:
    if v is None:
        return None
    if isinstance(v, StageResult):
        return {"result": r_result(v)}
    if isinstance(v, StageProgress):
        return {"progress": r_progress(v)}
    if isinstance(v, Folded):
        return {"folded": r_folded(v)}
    raise SystemExit(f"handle returned {v!r}")


# ─── One case ────────────────────────────────────────────────────────────────


class Run:
    def __init__(self, case: dict[str, Any]) -> None:
        self.case = case
        self.events: list[str] = []
        self.log: list[str] = []
        self.clock = Clock()
        self.dispatches = 0
        opts = case.get("options", {})
        self.fail_on = set(opts.get("dispatch_fails", []))
        self.landed_lines = opts.get("on_landed")
        # Callbacks that call the Stage back: per callback, one step per call.
        self.reenter = {k: list(v) for k, v in opts.get("reenter", {}).items()}
        if "spec" in case:
            spec = load_spec(json.dumps(case["spec"]))
            moves = spec.move_set()
            mirror = Mirror(spec) if case.get("mirror") else None
        else:
            moves = MoveSet(
                Move(
                    id=m["id"],
                    verb=m.get("verb"),
                    cls=MoveClass(m["class"]),
                    args=tuple(m.get("args", ())),
                    say=m.get("say", ""),
                    claims=tuple(m.get("claims", ())),
                    objects=tuple(m.get("objects", ())),
                )
                for m in case["moves"]
            )
            mirror = None
        kw: dict[str, Any] = {}
        if "result_timeout_ms" in opts:
            kw["result_timeout_s"] = opts["result_timeout_ms"] / 1000
        if "result_timeouts_ms" in opts:
            by_class = {MoveClass(k): v / 1000 for k, v in opts["result_timeouts_ms"].items()}
            if "result_timeout_ms" in opts:
                # Both (Go sets ResultTimeout and ResultTimeouts): Python's
                # one mapping, every class at the one number, then the map.
                by_class = {MoveClass(c): opts["result_timeout_ms"] / 1000 for c in CLASSES} | by_class
            kw["result_timeout_s"] = by_class
        if "resolve" in opts:
            kw["resolve"] = self.resolve
        if "backstop" in opts:
            kw["backstop"] = self.backstop
        if "on_landed" in opts:
            kw["on_landed"] = self.on_landed
        self.stage = Stage(
            dispatch=self.dispatch,
            moves=moves,
            on_drop=self.on_drop,
            on_progress=self.on_progress,
            on_unkept=self.on_unkept,
            mirror=mirror,
            clock=self.clock,
            **kw,
        )

    # The brain's side: every callback records itself.

    def dispatch(self, action: Any) -> None:
        self.dispatches += 1
        self.events.append(f"dispatch {type(action).__voqal_action__} {dumps(action.to_payload())}")
        self.nested("dispatch")
        if self.dispatches in self.fail_on:
            raise RuntimeError("dispatch failed")

    def resolve(self, move: Move, args: list[str]) -> list[str] | None:
        out: list[str] | None = list(args)
        for rule in self.case["options"]["resolve"].get("rules", []):
            if "move" in rule and rule["move"] != move.id:
                continue
            if "args" in rule and rule["args"] != args:
                continue
            to = rule["to"]
            out = [a.upper() for a in args] if to == "upper" else (None if to is None else list(to))
            break
        self.events.append(f"resolve {dumps({'move': move.id, 'args': args})} -> {dumps(out)}")
        self.nested("resolve")
        return out

    def backstop(self, sentence: str, index: int, placed: Any) -> list[Any]:
        got: list[list[Any]] = []
        for rule in self.case["options"]["backstop"]:
            if "index" in rule and rule["index"] != index:
                continue
            if "contains" in rule and rule["contains"] not in sentence:
                continue
            if rule.get("placed") == "none" and placed:
                continue
            if rule.get("placed") == "some" and not placed:
                continue
            got = [list(c) for c in rule["add"]]
            break
        shown = {"sentence": sentence, "index": index, "placed": [[v, list(a)] for v, a in placed]}
        self.events.append(
            f"backstop {dumps(shown)} -> {dumps([[c[0], c[1], c[2] if len(c) > 2 else 0] for c in got])}"
        )
        self.nested("backstop")
        return [tuple(c) for c in got]

    def on_drop(self, raw: RawCue, why: str) -> None:
        self.events.append(f"on_drop {dumps({'cue': r_raw(raw), 'why': why})}")
        self.nested("on_drop")

    def on_progress(self, p: StageProgress) -> None:
        self.events.append(f"on_progress {dumps(r_progress(p))}")
        self.nested("on_progress")

    def on_unkept(self, move: Move, phrase: str, sentence: str) -> None:
        self.events.append(f"on_unkept {dumps({'move': move.id, 'phrase': phrase, 'sentence': sentence})}")
        self.nested("on_unkept")

    def on_landed(self, landing: Landing) -> str | None:
        line = self.landed_lines.get(landing.move.id)
        self.events.append(f"on_landed {dumps(r_landing(landing))} -> {dumps(line)}")
        self.nested("on_landed")
        return line

    def nested(self, cb: str) -> None:
        """Runs the next step options.reenter scripts for callback cb, from
        inside the callback (the Stage called back while it is in a call)."""
        q = self.reenter.get(cb)
        if not q:
            return
        step = q.pop(0)
        if step is None:
            return
        key = next(k for k in step if k not in ("note", "expect"))
        self.events.append(f"nested {key}")
        coro = self.act(step)
        try:
            coro.send(None)
        except StopIteration as e:
            out = e.value
        else:
            raise SystemExit("a nested step awaited")
        if out is not _NOTHING:
            self.events.append(f"nested return {dumps(out)}")

    # Steps.

    async def step(self, step: dict[str, Any]) -> dict[str, Any]:
        self.events = []
        start = len(self.log)
        try:
            out = await self.act(step)
        except Exception as e:  # what escaped the Stage (recorded, then the next step)
            self.events.append(f"raised {type(e).__name__} {dumps(str(e))}")
            out = _NOTHING
        if out is not _NOTHING:
            self.events.append(f"return {dumps(out)}")
        return {"events": self.events, "log": self.log[start:]}

    async def act(self, step: dict[str, Any]) -> Any:  # noqa: C901, PLR0911, PLR0912
        st = self.stage
        if "turn" in step:
            await self.turn(step["turn"])
            return _NOTHING
        if "page" in step:
            # A string is the data's JSON text (for NaN and Infinity, which a
            # case file cannot hold as JSON values).
            data = step["page"]
            if isinstance(data, str):
                data = json.loads(data)
            msg = RTVIMessage(type=RTVIType.UI_EVENT, data=data)
            ev = StagePageEvents.parse(msg)
            self.events.append(f"parsed {type(ev).__voqal_event__ if ev is not None else 'none'}")
            if ev is None:
                return _NOTHING
            return r_handled(st.handle(ev))
        if "advance_ms" in step:
            self.clock.us += step["advance_ms"] * 1000
            return _NOTHING
        if "advance_us" in step:
            self.clock.us += step["advance_us"]
            return _NOTHING
        if "send" in step:
            s = step["send"]
            args = s.get("args")
            if isinstance(args, list):  # [name, value] pairs, a name may repeat
                args = dict(args)
            try:
                return st.send(s["move"], args, when=s.get("when", "now"), queue=s.get("queue", True))
            except Refused as e:
                return {"error": "refused", "move": e.move, "call_ref": e.call_ref, "why": e.why, "message": str(e)}
            except KeyError:
                return {"error": "unknown_move"}
            except RuntimeError as e:
                return {"error": "error", "message": str(e)}
        if "cue" in step:
            c = step["cue"]
            raw = RawCue(
                verb=c["verb"],
                args=tuple(c.get("args", ())),
                at=c.get("at", ""),
                before=c.get("before", 0),
                unit=c.get("unit", 0),
                auto=c.get("auto", False),
                resolved=None if c.get("resolved") is None else tuple(c["resolved"]),
                sentence=c.get("sentence", ""),
            )
            try:
                return st.cue(raw)
            except RuntimeError as e:
                return {"error": "error", "message": str(e)}
        if "landed" in step:
            land = step["landed"]
            fits = None
            if "fits" in land:
                refs = land["fits"]

                def fits(l: Landing) -> bool:
                    ok = l.call_ref in refs
                    self.events.append(f"fits {dumps(r_landing(l))} -> {dumps(ok)}")
                    self.nested("fits")
                    return ok

            return st.landed(land["moves"], event=land.get("event"), call_ref=land.get("call_ref"), fits=fits)
        if "expire" in step:
            return [r_result(r) for r in st.expire()]
        if "abandon" in step:
            a = step["abandon"]
            got = st.abandon(a["call_ref"], a.get("detail"))
            return None if got is None else r_result(got)
        if "holding" in step:
            after = step["holding"].get("after_ms")
            got = st.holding() if after is None else st.holding(after / 1000)
            return [r_running(x) for x in got]
        if "running" in step:
            return [r_running(x) for x in st.running()]
        if "take_lines" in step:
            return st.take_lines()
        if "reaction" in step:
            return st.reaction()
        if "take_reaction" in step:
            return st.take_reaction()
        if "visitor_spoke" in step:
            st.visitor_spoke()
            return _NOTHING
        if "begin_turn" in step:
            st.begin_turn()
            return _NOTHING
        if "end_turn" in step:
            return [{"move": u.move.id, "phrase": u.phrase, "sentence": u.sentence} for u in st.end_turn()]
        if "state" in step:
            due = st.next_deadline()
            h = st.hello
            return {
                "busy": st.busy,
                "queued": st.queued,
                "next_deadline_ms": None if due is None else ms(due - START_S),
                "lines_waiting": st.lines_waiting,
                "hello": None
                if h is None
                else {"runtime": h.runtime, "contract": h.contract, "url": h.url, "title": h.title},
                "timeouts_ms": {c: ms(st.timeout(MoveClass(c))) for c in CLASSES},
            }
        if "move_of" in step:
            m = st.move_of(step["move_of"])
            return None if m is None else m.id
        if "shown" in step:
            return st.shown(step["shown"])
        if "mirror" in step:
            mirror = st.mirror
            assert mirror is not None, "a mirror step needs \"mirror\": true"
            sid = step["mirror"]
            value = mirror.value(sid)
            return {
                "slices": list(mirror.slices),
                "version": mirror.version(sid) if sid in mirror.slices else None,
                "value": None if value is None else dumps(value),
                "read": mirror.read(sid),
            }
        if "watch" in step:
            await self.watch(step["watch"])
            return _NOTHING
        if "landed_ask" in step:
            return landed_ask(step["landed_ask"])
        if "match_label" in step:
            m = step["match_label"]
            return match_label(m["want"], m["options"])
        raise SystemExit(f"{self.case['name']}: unknown step {step}")

    async def turn(self, units: list[Any]) -> None:
        events: list[Any] = []
        for unit in units:
            chunks, end = (unit, True) if isinstance(unit, list) else (unit["chunks"], unit.get("end", True))
            events.append(SpeechStart())
            events += [SpeechChunk(c) for c in chunks]
            if end:
                events.append(SpeechEnd())

        async def source() -> Any:
            for e in events:
                if isinstance(e, SpeechStart):
                    self.events.append("in start")
                elif isinstance(e, SpeechChunk):
                    self.events.append(f"in chunk {dumps(e.text)}")
                else:
                    self.events.append("in end")
                yield e

        try:
            async for e in self.stage.cued(source()):
                if isinstance(e, SpeechStart):
                    self.events.append("speak start")
                elif isinstance(e, SpeechChunk):
                    self.events.append(f"speak chunk {dumps(e.text)}")
                else:
                    self.events.append("speak end")
        except RuntimeError as e:
            self.events.append(f"error {dumps(str(e))}")

    async def watch(self, w: dict[str, Any]) -> None:
        left = w["sleeps"]

        async def sleep(seconds: float) -> None:
            nonlocal left
            if left == 0:
                raise Stop
            left -= 1
            d = ms(seconds)
            self.events.append(f"sleep {d}")
            self.clock.us += d * 1000

        def on_expired(r: StageResult) -> None:
            self.events.append(f"expired {dumps(r_result(r))}")
            self.nested("on_expired")

        kw: dict[str, Any] = {"sleep": sleep}
        if "poll_ms" in w:
            kw["poll_s"] = w["poll_ms"] / 1000
        try:
            await self.stage.watch(on_expired, **kw)
        except Stop:
            pass


_NOTHING = object()


def run_one(case: dict[str, Any]) -> dict[str, Any]:
    async def go() -> dict[str, Any]:
        run = Run(case)
        sink = logger.add(
            lambda m: run.log.append(f"{m.record['level'].name} {m.record['message']}"),
            level="DEBUG",
            format="{message}",
            filter="voqalize.sdk.stage",
        )
        try:
            steps = [await run.step(s) for s in case["steps"]]
        finally:
            logger.remove(sink)
        return {"name": case["name"], "steps": steps}

    return asyncio.run(go())


# ─── Cases, results, comparison ──────────────────────────────────────────────


def load_cases() -> list[dict[str, Any]]:
    return [json.loads(p.read_text(encoding="utf-8")) for p in sorted(CASES_DIR.glob("*.json"))]


def differences(case: dict[str, Any], got: dict[str, Any]) -> list[str]:
    """The comparison rule (the Go side: parity/internal/stagecases.Compare)."""
    out: list[str] = []
    for i, (step, res) in enumerate(zip(case["steps"], got["steps"], strict=True), 1):
        exp = step.get("expect", {})
        for key in ("events", "log"):
            want, have = exp.get(key, []), res[key]
            if want != have:
                n = next(
                    (j for j in range(max(len(want), len(have))) if j >= len(want) or j >= len(have) or want[j] != have[j]),
                    0,
                )
                w = want[n] if n < len(want) else "(nothing)"
                h = have[n] if n < len(have) else "(nothing)"
                out.append(f"step {i}: {key} item {n + 1}: want {w}, got {h}")
    return out


_LONE_SURROGATE = re.compile("[\ud800-\udfff]")


def utf8_json(v: Any) -> str:
    """Two-space JSON in UTF-8, a lone surrogate (which no UTF-8 text holds)
    written as its \\udXXX escape (as json.dumps with ensure_ascii writes it).
    A case must not put a high and a low surrogate side by side: read back,
    the two escapes are one code point, in Python and in Go alike."""
    text = json.dumps(v, indent=2, ensure_ascii=False)
    return _LONE_SURROGATE.sub(lambda m: f"\\u{ord(m.group()):04x}", text) + "\n"


def format_case(case: dict[str, Any]) -> str:
    """The case file's layout: two-space JSON, each expect line on its own line."""
    return utf8_json(case)


def record(case: dict[str, Any], got: dict[str, Any]) -> None:
    for step, res in zip(case["steps"], got["steps"], strict=True):
        exp: dict[str, Any] = {}
        if res["events"]:
            exp["events"] = res["events"]
        if res["log"]:
            exp["log"] = res["log"]
        step["expect"] = exp
    (CASES_DIR / f"{case['name']}.json").write_text(format_case(case), encoding="utf-8")


def source() -> str:
    return SOURCE_FILE.read_text().strip().replace("==", " ")


def quiet() -> None:
    logger.remove()


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--write", action="store_true", help="write parity/stage/results/python.json")
    ap.add_argument("--case", action="append", default=[], help="run only this case (repeatable)")
    ap.add_argument("--show", action="store_true", help="print each case's result as JSON")
    ap.add_argument("--record", action="store_true", help="write what Python did into the case files as their expect")
    args = ap.parse_args()
    quiet()
    cases = load_cases()
    if args.case:
        cases = [c for c in cases if c["name"] in args.case]
    results = []
    failed = 0
    for case in cases:
        got = run_one(case)
        results.append(got)
        if args.record:
            record(case, got)
        diffs = differences(case, got)
        print(f"{'PASS' if not diffs else 'FAIL'} {case['name']}")
        for d in diffs:
            print(f"    {d}")
        failed += bool(diffs)
        if args.show:
            print(json.dumps(got, indent=2, ensure_ascii=False))
    print(f"{len(cases) - failed} of {len(cases)} Stage cases match their expect")
    if args.write:
        RESULTS.parent.mkdir(parents=True, exist_ok=True)
        doc = {"source": source(), "cases": sorted(results, key=lambda r: r["name"])}
        RESULTS.write_text(utf8_json(doc), encoding="utf-8")
        print(f"wrote {RESULTS.relative_to(ROOT)}")
    return 1 if failed and not args.write else 0


if __name__ == "__main__":
    sys.exit(main())
