"""Golden text for the Go conformance kit, written by the Python kit itself.

Run with the parity venv (voqalize-agent-sdk pinned):

    parity/.venv/bin/python conformance/testdata/golden.py > conformance/testdata/golden.json

Go's golden_test.go reads golden.json and checks that the Go kit renders the
same inputs to the same bytes: Report.summary() over synthetic results, the
check functions' failure messages, and the Python value formatting (repr, str,
json.dumps after json.loads) the scenario messages use. With PARITY_PYTHON set
the Go test re-runs this script and fails if golden.json is stale.
"""

from __future__ import annotations

import json
import sys

from voqalize.conformance import checks
from voqalize.conformance.checks import ConformanceError
from voqalize.conformance.driver import Recorded, SpeechObs, Turn, TurnObs
from voqalize.conformance.report import Report, ScenarioResult
from voqalize.sdk.wire import InterruptionFrame, SpeechEndFrame

# ─── report summaries ────────────────────────────────────────────────────────

# Durations are integer nanoseconds (Go's time.Duration); duration_s is what
# Go's Duration.Seconds() computes from them.
def seconds(ns: int) -> float:
    return float(ns // 1_000_000_000) + float(ns % 1_000_000_000) / 1e9


R = dict  # one result: name, passed, ns, error, skipped, skip_reason

NO_GRAMMAR = (
    "needs the reference command grammar — this brain answered the probe with "
    "its own words, which is what any real brain does"
)
GRAMMAR_OFF = "needs the reference command grammar (--no-reference)"
AUTH_OFF = "needs token verification (--no-auth)"

REPORTS: list[list[dict]] = [
    [],
    [R(name="greeting", passed=True, ns=12_345_678)],
    [
        R(name="greeting", passed=True, ns=2_500_000),  # 2.5 ms: half to even → 2
        R(name="single_turn", passed=True, ns=3_500_000),  # 3.5 ms → 4
        R(name="multi_turn", passed=True, ns=500_000),  # 0.5 ms → 0
        R(name="reject_bad_token", passed=True, ns=1_500_000),  # 1.5 ms → 2
        R(name="two_units_one_turn", passed=True, ns=1_234_567_891),
    ],
    [
        R(name="greeting", passed=True, ns=301_000_000),
        R(
            name="single_turn",
            passed=False,
            ns=5_250_123_456,
            error="ConformanceError: turn 2: brain produced no LLM text",
        ),
        R(
            name="heard_truth_multi_interruption",
            passed=False,
            ns=1_000_000_000,
            error="ConformanceError: committed conversation does not match heard-truth\n"
            "  got:      [{'role': 'assistant', 'content': 'hello'}]\n"
            "  expected: []",
        ),
        R(name="multi_turn", passed=False, ns=0, error=None),  # failed, no reason
        R(name="barge_in", passed=False, ns=7, error=""),
    ],
    [
        R(name="greeting", passed=True, ns=10_000_000),
        R(name="single_turn", passed=True, ns=20_000_000),
        R(name="multi_turn", passed=True, ns=30_000_000),
        R(name="two_units_one_turn", passed=False, skipped=True, skip_reason=NO_GRAMMAR),
        R(name="barge_in", passed=False, skipped=True, skip_reason=NO_GRAMMAR),
        R(name="reject_bad_token", passed=False, skipped=True, skip_reason=AUTH_OFF),
        R(name="heard_truth_conversation", passed=False, skipped=True, skip_reason=NO_GRAMMAR),
    ],
    [
        R(name="greeting", passed=False, ns=3_000_000_000, error="TimeoutError: "),
        R(name="barge_in", passed=False, skipped=True, skip_reason=GRAMMAR_OFF),
        R(name="user_idle", passed=False, skipped=True, skip_reason=None),
    ],
    [
        R(name="a_scenario_name_that_is_longer_than_28", passed=True, ns=999_999),
        R(name="exactly_twenty_eight_chars__", passed=True, ns=1_499_999),
        R(name="ünïcødé_name", passed=False, ns=42_000_000, error="ConnectionRefusedError: [Errno 111] Connect call failed ('127.0.0.1', 1)"),
        R(name="", passed=True, ns=60_000_000_000),
    ],
    [R(name="skipped_only", passed=False, skipped=True, skip_reason=GRAMMAR_OFF)],
]


def report_case(rows: list[dict]) -> dict:
    report = Report(
        results=[
            ScenarioResult(
                name=r["name"],
                description="",
                passed=r["passed"],
                duration_s=seconds(r.get("ns", 0)),
                error=r.get("error"),
                skipped=r.get("skipped", False),
                skip_reason=r.get("skip_reason"),
            )
            for r in rows
        ]
    )
    return {
        "results": rows,
        "summary": report.summary(),
        "ok": report.ok,
        "passed": report.passed,
        "failed": report.failed,
        "skipped": report.skipped,
    }


# ─── values: repr / str / json.dumps of json.loads ───────────────────────────

VALUES = [
    "null",
    "true",
    "false",
    "0",
    "-0",
    "12345678901234567890123",
    "1.0",
    "1.5",
    "-2.25",
    "1e16",
    "1e15",
    "123456789012345678",
    "0.0001",
    "0.00001",
    "1.5e-07",
    "1E400",
    "-1e400",
    "NaN",
    "1e-400",
    "0.1",
    "100.0",
    '""',
    '"hello"',
    '"it\'s"',
    '"say \\"hi\\""',
    '"both \' and \\""',
    '"back\\\\slash"',
    '"tab\\tnew\\nline\\rcr"',
    '"\\u0000\\u001f\\u007f"',
    '"caf\\u00e9 \\u00a0nbsp \\u00ad shy"',
    '"\\u2028 sep \\u200b zw"',
    '"emoji \\ud83d\\ude00"',
    '"\\u0100\\uffff"',
    '"\\u0085 next line"',
    "[]",
    "{}",
    '[1, "a", null, true, 2.5, [], {}]',
    '{"role": "assistant", "content": "hello"}',
    '{"b": 1, "a": 2, "b": 3}',
    '{"messages": [{"role": "user", "content": "say banana"}], "app_messages": [], "cancelled": [{"speech_id": 7, "heard": "Here is a hint: ", "generated": "x"}]}',
    '{"nested": {"deep": [{"x": "\\u00e9"}]}}',
]

EQUALITY = [
    ("1", "1.0"),
    ("true", "1"),
    ("false", "0"),
    ("0", "null"),
    ('{"a": 1, "b": 2}', '{"b": 2, "a": 1}'),
    ("[1, 2]", "[2, 1]"),
    ('{"a": [1, {"b": "c"}]}', '{"a": [1.0, {"b": "c"}]}'),
    ('"1"', "1"),
    ("12345678901234567890", "12345678901234567890.0"),
    ("9007199254740993", "9007199254740992.0"),
    ("NaN", "NaN"),
    ("[]", "{}"),
    ('""', "null"),
]


def value_case(text: str) -> dict:
    v = json.loads(text)
    return {"json": text, "repr": repr(v), "str": str(v), "dumps": json.dumps(v), "truthy": bool(v)}


# ─── check messages ──────────────────────────────────────────────────────────


def unit(speech_id: int, texts: list[str], ended: bool = True, cancelled: bool = False) -> SpeechObs:
    return SpeechObs(speech_id, started_t=0.0, ended=ended, texts=list(texts), cancelled=cancelled)


def turn_of(spec: dict) -> Turn:
    return Turn(
        turn_id=spec["turn_id"],
        units=[unit(u["id"], u.get("texts", []), u.get("ended", True)) for u in spec.get("units", [])],
        completed=spec.get("completed", True),
    )


class FakeDriver:
    def __init__(self, turns: list[dict], log: list[str] | None = None) -> None:
        self.turns = {}
        for t in turns:
            io = TurnObs(t["turn_id"])
            io.units = [unit(u["id"], u.get("texts", []), u.get("ended", True)) for u in t.get("units", [])]
            self.turns[t["turn_id"]] = io
        frames = {"interruption": InterruptionFrame(through_turn=2), "end": SpeechEndFrame(speech_id=1)}
        self.log = [Recorded(frames[k], 0.0) for k in (log or [])]


CHECKS = [
    {"check": "brackets_closed", "turn": {"turn_id": 3, "units": [{"id": 4, "texts": ["a"]}, {"id": 5, "ended": False}]}},
    {"check": "brackets_closed", "turn": {"turn_id": 3, "units": [{"id": 4, "texts": ["a"]}]}},
    {"check": "speech_ids_monotonic", "turn": {"turn_id": 2, "units": [{"id": 5}, {"id": 4}]}},
    {"check": "speech_ids_monotonic", "turn": {"turn_id": 2, "units": [{"id": 5}, {"id": 5}]}},
    {"check": "speech_ids_monotonic", "turn": {"turn_id": 2, "units": [{"id": 0}, {"id": 1}]}},
    {"check": "speech_ids_monotonic", "turn": {"turn_id": 2, "units": []}},
    {"check": "bound_to_turn", "turn": {"turn_id": 9}, "driver": {"turns": [{"turn_id": 2}]}},
    {"check": "bound_to_turn", "turn": {"turn_id": 2}, "driver": {"turns": [{"turn_id": 2}]}},
    {"check": "completed", "turn": {"turn_id": 4, "completed": False}},
    {"check": "spoke", "turn": {"turn_id": 4, "units": [{"id": 1}]}},
    {"check": "spoke", "turn": {"turn_id": 4, "units": [{"id": 1, "texts": [""]}]}},
    {"check": "greeting", "turn": None},
    {"check": "greeting", "turn": {"turn_id": 2, "units": [{"id": 1, "texts": ["hi"]}]}},
    {"check": "greeting", "turn": {"turn_id": 1, "units": [{"id": 1}]}},
    {"check": "greeting", "turn": {"turn_id": 1, "units": [{"id": 1, "texts": ["hi"], "ended": False}]}},
    {"check": "watermark_not_echoed", "driver": {"turns": [], "log": ["end", "interruption"]}},
    {"check": "watermark_not_echoed", "driver": {"turns": [], "log": ["end"]}},
    {
        "check": "no_speech_after_barge_in",
        "turn": {"turn_id": 2},
        "forbidden": "NEVER_HEARD_AFTER_BARGE_IN",
        "driver": {"turns": [{"turn_id": 2, "units": [{"id": 3, "texts": ["one. ", "NEVER_HEARD_AFTER_BARGE_IN"]}]}]},
    },
    {
        "check": "no_speech_after_barge_in",
        "turn": {"turn_id": 2},
        "forbidden": "it's",
        "driver": {"turns": [{"turn_id": 2, "units": [{"id": 3, "texts": ["it's"]}]}]},
    },
    {"check": "no_unsolicited_turns", "opened": [2, 3], "driver": {"turns": [{"turn_id": 1}, {"turn_id": 2}, {"turn_id": 7}, {"turn_id": 5}]}},
    {"check": "no_unsolicited_turns", "opened": [], "driver": {"turns": [{"turn_id": 4}]}},
    {"check": "no_unsolicited_turns", "opened": [2], "driver": {"turns": [{"turn_id": 1}, {"turn_id": 2}]}},
    {"check": "conversation_sequence", "state": '{"messages": "nope"}', "expected": "[]"},
    {"check": "conversation_sequence", "state": "{}", "expected": "[]"},
    {"check": "conversation_sequence", "state": "[]", "expected": "[]"},
    {"check": "conversation_sequence", "state": '{"messages": ["x"]}', "expected": "[]"},
    {
        "check": "conversation_sequence",
        "state": '{"messages": [{"role": "assistant", "content": "hello", "extra": 1}, {"role": "user"}]}',
        "expected": '[{"role": "assistant", "content": "hello"}, {"role": "user", "content": "it\'s"}]',
    },
    {
        "check": "conversation_sequence",
        "state": '{"messages": [{"content": "hello", "role": "assistant"}]}',
        "expected": '[{"role": "assistant", "content": "hello"}]',
    },
    {
        "check": "conversation_heard",
        "state": '{"messages": [{"role": "user", "content": "a"}, {"role": "assistant", "content": "b"}]}',
        "expected": '[{"role": "assistant", "content": "c"}]',
    },
    {
        "check": "conversation_heard",
        "state": '{"messages": [{"role": "assistant", "content": "b"}]}',
        "expected": '[{"role": "user", "content": "a"}, {"role": "assistant", "content": "b"}]',
    },
    {"check": "conversation_heard", "state": '{"messages": [1, 2]}', "expected": "[]"},
    {"check": "conversation_heard", "state": '{"messages": {}}', "expected": "[]"},
]


def run_check(case: dict) -> dict:
    name = case["check"]
    try:
        if name in ("conversation_sequence", "conversation_heard"):
            state = json.loads(case["state"])
            expected = json.loads(case["expected"])
            if name == "conversation_sequence":
                checks.check_conversation_sequence(state, expected=expected)
            else:
                checks.check_conversation_heard(state, expected_tail=expected)
        else:
            turn = turn_of(case["turn"]) if case.get("turn") else None
            driver = FakeDriver(case.get("driver", {}).get("turns", []), case.get("driver", {}).get("log"))
            fn = getattr(checks, f"check_{name}")
            if name in ("brackets_closed", "completed", "spoke"):
                fn(turn)
            elif name == "speech_ids_monotonic":
                fn(turn)
            elif name == "bound_to_turn":
                fn(driver, turn)
            elif name == "greeting":
                fn(driver, turn)
            elif name == "watermark_not_echoed":
                fn(driver)
            elif name == "no_speech_after_barge_in":
                fn(driver, turn, forbidden=case["forbidden"])
            elif name == "no_unsolicited_turns":
                fn(driver, opened=set(case["opened"]))
            else:
                raise KeyError(name)
    except ConformanceError as exc:
        return {**case, "error": f"{type(exc).__name__}: {exc}"}
    except Exception as exc:  # noqa: BLE001 - recorded, as the runner does
        return {**case, "error": f"{type(exc).__name__}: {exc}"}
    return {**case, "error": None}


def main() -> None:
    out = {
        "reports": [report_case(rows) for rows in REPORTS],
        "values": [value_case(t) for t in VALUES],
        "equality": [{"a": a, "b": b, "equal": json.loads(a) == json.loads(b)} for a, b in EQUALITY],
        "checks": [run_check(c) for c in CHECKS],
    }
    json.dump(out, sys.stdout, indent=1, ensure_ascii=False)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
