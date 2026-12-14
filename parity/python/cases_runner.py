"""Layer 3 of the parity bench, Python side (parity/CONTRACT.md, "Layer 3:
frame behavior").

Runs every case in parity/cases/*.json against the pinned Python SDK: one
session per case through the public ``run_session`` over an in-memory channel,
on an event loop whose clock moves only when a case says so (or, at the end,
to the next timer when nothing else can run). After each step it lets the
session settle (no callback ready to run), then takes the frames the brain
wrote and the scripted brain's log.

    parity/.venv/bin/python parity/python/cases_runner.py [--write] [--case NAME] [--show]

``--write`` writes parity/cases/results/python.json (what ``make
parity-cases`` runs; the report then judges, so it exits 0 on a mismatch).
Without it the exit code is 1 when a case does not match its ``expect``
(Python is the reference: such a case is wrong, or the pin moved). A case the
runner cannot run at all stops it (exit 1, via SystemExit). ``--record``
writes what Python did into the case files as their ``expect``, for a new or
changed case (review the diff); ``--fmt`` rewrites them in their layout. Also a pytest module:
``pytest parity/python/cases_runner.py`` runs one test per case.
"""

from __future__ import annotations

import argparse
import asyncio
import heapq
import json
import os
import sys
import types
import warnings
from pathlib import Path
from typing import Any

for _name in [k for k in os.environ if k.startswith("VOQAL")]:
    del os.environ[_name]

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "parity" / "brains" / "python"))

from google.protobuf import json_format  # noqa: E402
from loguru import logger  # noqa: E402
from scripted import ACTIONS, Gates, ScriptedBrain  # noqa: E402
from voqalize.sdk import brain as brain_module  # noqa: E402
from voqalize.sdk import run_session  # noqa: E402
from voqalize.sdk.wire import _frames_pb2 as pb  # noqa: E402

CASES_DIR = ROOT / "parity" / "cases"
RESULTS = CASES_DIR / "results" / "python.json"
SOURCE_FILE = ROOT / "parity" / "PIN"

# Steps that end the session; a case's last step must be one of them.
ENDING = ("end", "cancel")


# ─── A clock that moves only when told ────────────────────────────────────────


class VirtualLoop(asyncio.SelectorEventLoop):
    """``time()`` is a number the runner moves, so ``wait_for(…, 10)`` waits
    for a step, not ten seconds."""

    def __init__(self) -> None:
        super().__init__()
        self.now = 0.0

    def time(self) -> float:
        return self.now

    def next_timer(self) -> float | None:
        live = [h.when() for h in self._scheduled if not h.cancelled()]  # type: ignore[attr-defined]
        return min(live) if live else None

    def busy(self) -> bool:
        return bool(self._ready)  # type: ignore[attr-defined]


async def settle() -> None:
    """Run until no callback is ready: everything left is waiting on a step,
    a timer, or another task that is itself waiting."""
    loop = asyncio.get_running_loop()
    assert isinstance(loop, VirtualLoop)
    quiet = 0
    while quiet < 3:
        await asyncio.sleep(0)
        quiet = 0 if loop.busy() else quiet + 1


async def advance(seconds: float) -> None:
    """Move the clock, firing each timer at its own time and settling after
    each, as Go's synctest bubble does."""
    loop = asyncio.get_running_loop()
    assert isinstance(loop, VirtualLoop)
    target = loop.now + seconds
    while True:
        nxt = loop.next_timer()
        if nxt is None or nxt > target:
            break
        loop.now = max(loop.now, nxt)
        await settle()
    loop.now = target
    await settle()


# ─── The in-memory socket ─────────────────────────────────────────────────────

_CLOSE = object()


class MemChannel:
    """``run_session``'s Channel. ``recv`` raises once the case closes it;
    ``send`` blocks while writes are held."""

    def __init__(self) -> None:
        self.inbox: asyncio.Queue[Any] = asyncio.Queue()
        self.out: list[bytes] = []
        self.release: asyncio.Event | None = None

    async def send(self, data: bytes) -> None:
        while self.release is not None:
            await self.release.wait()
        self.out.append(bytes(data))

    async def recv(self) -> bytes:
        item = await self.inbox.get()
        if item is _CLOSE:
            self.inbox.put_nowait(_CLOSE)
            raise ConnectionError("closed by the case")
        return item

    def take(self) -> list[bytes]:
        out, self.out = self.out, []
        return out


def render(data: bytes) -> Any:
    """One frame the brain wrote, as protobuf JSON (proto field names)."""
    env = pb.Envelope()
    try:
        env.ParseFromString(data)
    except Exception as exc:  # pragma: no cover - the SDK writes valid bytes
        return {"(undecodable)": data.hex(), "error": str(exc)}
    return json_format.MessageToDict(env, preserving_proto_field_name=True)


def encode(frame: dict[str, Any]) -> bytes:
    return json_format.ParseDict(frame, pb.Envelope()).SerializeToString()


# ─── One case ─────────────────────────────────────────────────────────────────


def load_cases() -> list[dict[str, Any]]:
    cases = []
    for path in sorted(CASES_DIR.glob("*.json")):
        case = json.loads(path.read_text())
        if case.get("name") != path.stem:
            raise SystemExit(f"{path}: name {case.get('name')!r} is not the file name")
        cases.append(case)
    return cases


def check_case(case: dict[str, Any]) -> None:
    """What the runners need of a case (the report checks the full schema)."""
    if not case.get("steps") or case["steps"][-1] != {**case["steps"][-1], "close": True}:
        raise SystemExit(f"{case['name']}: the last step must be {{\"close\": true}}")
    for hook, table in case.get("brain", {}).items():
        for key, actions in table.items():
            for a in actions:
                if a.get("do") not in ACTIONS:
                    raise SystemExit(f"{case['name']}: brain.{hook}.{key}: unknown action {a!r}")


async def run_case(case: dict[str, Any]) -> dict[str, Any]:
    loop = asyncio.get_running_loop()
    assert isinstance(loop, VirtualLoop)
    check_case(case)
    channel = MemChannel()
    log: list[str] = []
    gates = Gates()
    brain = ScriptedBrain(case.get("brain", {}), log, gates)
    task = asyncio.create_task(
        run_session(
            channel,
            brain=lambda: brain,
            session_id="s",
            allow_unverified=True,
            inbound_queue_maxsize=case.get("inbound_queue_size"),
        )
    )
    await settle()
    steps: list[dict[str, Any]] = []
    taken = 0
    last = len(case["steps"]) - 1
    for i, step in enumerate(case["steps"]):
        if "send" in step:
            channel.inbox.put_nowait(encode(step["send"]))
        elif "send_hex" in step:
            channel.inbox.put_nowait(bytes.fromhex(step["send_hex"]))
        elif "open" in step:
            gates.open(step["open"])
        elif "advance_ms" in step:
            await advance(step["advance_ms"] / 1000)
        elif "hold_writes" in step:
            if step["hold_writes"]:
                channel.release = asyncio.Event()
            elif channel.release is not None:
                channel.release.set()
                channel.release = None
        elif "close" in step:
            channel.inbox.put_nowait(_CLOSE)
        else:
            raise SystemExit(f"{case['name']}: step {i + 1}: no action")
        was_running = not task.done()
        if i == last:
            ended = await finish(task)
        else:
            await settle()
        new, taken = log[taken:], len(log)
        res: dict[str, Any] = {"frames": [render(b) for b in channel.take()], "log": new}
        if was_running and task.done():
            res["returned"] = True
        steps.append(res)
    if not task.done():
        task.cancel()
        channel.release and channel.release.set()
        await asyncio.gather(task, return_exceptions=True)
    return {"name": case["name"], "steps": steps, "ended": ended}


async def finish(task: asyncio.Task[None]) -> str:
    """Wait for the session to end, moving the clock to the next timer while
    nothing else can run. A session nothing can end any more is "hung"."""
    loop = asyncio.get_running_loop()
    assert isinstance(loop, VirtualLoop)
    while True:
        await settle()
        if task.done():
            break
        nxt = loop.next_timer()
        if nxt is None:
            return "hung"
        loop.now = max(loop.now, nxt)
    return "ok" if task.exception() is None else "error"


def run_one(case: dict[str, Any]) -> dict[str, Any]:
    loop = VirtualLoop()
    saved_time = brain_module.time
    # The session places a turn's steps on the monotonic clock: make it ours.
    brain_module.time = types.SimpleNamespace(monotonic=loop.time)  # type: ignore[assignment]
    try:
        return loop.run_until_complete(run_case(case))
    finally:
        brain_module.time = saved_time
        loop.close()


# ─── Comparing with expect ────────────────────────────────────────────────────


def streams(log: list[str]) -> dict[str, list[str]]:
    out: dict[str, list[str]] = {}
    for entry in log:
        stream = entry[1 : entry.index("]")] if entry.startswith("[") and "]" in entry else ""
        out.setdefault(stream, []).append(entry)
    return out


def differences(case: dict[str, Any], got: dict[str, Any]) -> list[str]:
    """Where ``got`` differs from the case's expect (the rule the Go report
    applies too: frames in order, the log per stream, the ending)."""
    diffs = []
    for i, (step, res) in enumerate(zip(case["steps"], got["steps"], strict=True)):
        want = step.get("expect", {})
        if want.get("frames", []) != res["frames"]:
            diffs.append(f"step {i + 1}: frames: want {want.get('frames', [])}, got {res['frames']}")
        if streams(want.get("log", [])) != streams(res["log"]):
            diffs.append(f"step {i + 1}: log: want {want.get('log', [])}, got {res['log']}")
        if want.get("returned", False) != res.get("returned", False):
            diffs.append(f"step {i + 1}: returned: want {want.get('returned', False)}, got {res.get('returned', False)}")
    if case.get("ended", "ok") != got["ended"]:
        diffs.append(f"ended: want {case.get('ended', 'ok')}, got {got['ended']}")
    return diffs


def quiet() -> None:
    logger.remove()
    warnings.simplefilter("ignore")


# ─── Writing a case file ──────────────────────────────────────────────────────

CASE_KEYS = ("name", "about", "invariant", "phase", "inbound_queue_size", "go_differs", "brain", "steps", "ended")
STEP_KEYS = ("send", "send_hex", "open", "advance_ms", "hold_writes", "close", "note", "expect")


def _one(value: Any) -> str:
    return json.dumps(value, ensure_ascii=False)


def format_case(case: dict[str, Any]) -> str:
    """A case as its file holds it: one action, frame or log entry per line."""
    unknown = set(case) - set(CASE_KEYS)
    if unknown:
        raise SystemExit(f"{case['name']}: unknown keys {sorted(unknown)}")
    out = ["{"]
    fields = []
    for key in CASE_KEYS:
        if key not in case:
            continue
        value = case[key]
        if key == "brain":
            hooks = []
            for hook, table in value.items():
                keys = []
                for k, actions in table.items():
                    inner = ",\n".join(f"        {_one(a)}" for a in actions)
                    keys.append(f"      {_one(k)}: [\n{inner}\n      ]" if actions else f"      {_one(k)}: []")
                hooks.append(f"    {_one(hook)}: {{\n" + ",\n".join(keys) + "\n    }")
            fields.append('  "brain": {\n' + ",\n".join(hooks) + "\n  }")
        elif key == "steps":
            steps = []
            for step in value:
                parts = []
                for sk in STEP_KEYS:
                    if sk not in step:
                        continue
                    if sk != "expect":
                        parts.append(f"      {_one(sk)}: {_one(step[sk])}")
                        continue
                    exp = step["expect"]
                    eparts = []
                    for ek in ("frames", "log"):
                        items = exp.get(ek, [])
                        if items:
                            body = ",\n".join(f"          {_one(x)}" for x in items)
                            eparts.append(f"        {_one(ek)}: [\n{body}\n        ]")
                    if exp.get("returned"):
                        eparts.append('        "returned": true')
                    parts.append('      "expect": {' + ("\n" + ",\n".join(eparts) + "\n      }" if eparts else "}"))
                steps.append("    {\n" + ",\n".join(parts) + "\n    }")
            fields.append('  "steps": [\n' + ",\n".join(steps) + "\n  ]")
        else:
            fields.append(f"  {_one(key)}: {_one(value)}")
    out.append(",\n".join(fields))
    out.append("}")
    return "\n".join(out) + "\n"


def record(case: dict[str, Any], got: dict[str, Any]) -> None:
    """Write what Python did into the case file as its expect."""
    for step, res in zip(case["steps"], got["steps"], strict=True):
        exp: dict[str, Any] = {}
        if res["frames"]:
            exp["frames"] = res["frames"]
        if res["log"]:
            exp["log"] = res["log"]
        if res.get("returned"):
            exp["returned"] = True
        step["expect"] = exp
    if got["ended"] != "ok":
        case["ended"] = got["ended"]
    else:
        case.pop("ended", None)
    (CASES_DIR / f"{case['name']}.json").write_text(format_case(case))


# ─── pytest ───────────────────────────────────────────────────────────────────


def pytest_generate_tests(metafunc: Any) -> None:
    if "case" in metafunc.fixturenames:
        cases = load_cases()
        metafunc.parametrize("case", cases, ids=[c["name"] for c in cases])


def test_case(case: dict[str, Any]) -> None:
    quiet()
    diffs = differences(case, run_one(case))
    assert not diffs, "\n".join(diffs)


# ─── Command line ─────────────────────────────────────────────────────────────


def source() -> str:
    pin = SOURCE_FILE.read_text().strip()
    return pin.replace("==", " ")


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--write", action="store_true", help="write parity/cases/results/python.json")
    ap.add_argument("--case", action="append", default=[], help="run only this case (repeatable)")
    ap.add_argument("--show", action="store_true", help="print each case's result as JSON")
    ap.add_argument(
        "--record",
        action="store_true",
        help="write what Python did into the case files as their expect (review the diff)",
    )
    ap.add_argument("--fmt", action="store_true", help="rewrite the case files in their canonical layout")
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
        elif args.fmt:
            (CASES_DIR / f"{case['name']}.json").write_text(format_case(case))
        diffs = differences(case, got)
        mark = "PASS" if not diffs else "FAIL"
        print(f"{mark} {case['name']}")
        for d in diffs:
            print(f"    {d}")
        if diffs:
            failed += 1
        if args.show:
            print(json.dumps(got, indent=2, ensure_ascii=False))
    print(f"{len(cases) - failed} of {len(cases)} cases match their expect")
    if args.write:
        RESULTS.parent.mkdir(parents=True, exist_ok=True)
        doc = {"source": source(), "cases": sorted(results, key=lambda r: r["name"])}
        RESULTS.write_text(json.dumps(doc, indent=2, ensure_ascii=False, sort_keys=True) + "\n")
        print(f"wrote {RESULTS.relative_to(ROOT)}")
    # With --write the report judges (a mismatch is its "case python fails");
    # exit 1 only when used by hand.
    return 1 if failed and not args.write else 0


if __name__ == "__main__":
    sys.exit(main())
