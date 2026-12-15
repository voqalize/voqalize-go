"""Prints the speaking unit's guard on a fixed set of (text, start) pairs, as
JSON: [[text, start, _SPOKEN_CALL.search(text, start) start or null,
_tail_start(text, start), _may_open_spoken_call(text[start:])], ...].

    parity/.venv/bin/python -I internal/callguard/gen/spoken.py > internal/callguard/testdata/spoken.json

The texts are hand-picked tails plus seeded random strings over the alphabet
cases.py uses, with every start position."""

from __future__ import annotations

import json
import random
import sys

from voqalize.sdk.voice import _SPOKEN_CALL, _may_open_spoken_call, _tail_start

FIXED = [
    "Sure. default", "Sure. certain_", "Sure. `", 'Sure. {"na', "Sure. {", "Sure. <tool",
    "The default", "Use the default", "xdefault", "x default_api:", "Sure, opening it. default_api:read",
    '{  "na', '{"name"  ', "{'tool' ", '{"toolx"', '{"Kall', '{"ſ', '{"İ', "{\"aKg", "<TOOL_C",
    "Certain_tool", "DEFAULT_API", "écertain", "2default", "dubai `", "``", "<function_cal",
    "दुबई वाली ट्रिप खोल रही हूँ, {एक पल}। ", "{　\"tool", "{\x85'arg", "c", "C", "d", "D",
    "{" + " " * 70 + '"na', "a" * 80 + "default",
]

ALPHABET = list("{[<\"' \t\n:._`(abcdefilmnoprstuwy_AN0CD") + [
    "İ", "ı", "ſ", "K", "ß", "　", "\x85", "\x1c", "é", "٠", "一", "द",
]
WORDS = ["name", "tool_call", "default_api", "certain_tool_call", "function", "args", "```",
         "<tool_code", '{"', "{'", "default", "certain"]


def main() -> None:
    rng = random.Random(20261215)
    texts = list(FIXED)
    for _ in range(1500):
        parts = []
        for _ in range(rng.randint(0, 5)):
            if rng.random() < 0.35:
                w = rng.choice(WORDS)
                cut = rng.randint(1, len(w))
                w = w[:cut]
                if rng.random() < 0.3:
                    w = w.upper()
                parts.append(w)
            else:
                parts.append("".join(rng.choice(ALPHABET) for _ in range(rng.randint(1, 3))))
        texts.append("".join(parts))
    out = []
    for t in texts:
        starts = range(len(t) + 1) if len(t) <= 12 else sorted({0, 1, len(t) // 2, len(t) - 1, len(t)})
        for start in starts:
            hit = _SPOKEN_CALL.search(t, start)
            out.append([t, start, None if hit is None else hit.start(), _tail_start(t, start),
                        _may_open_spoken_call(t[start:])])
    json.dump(out, sys.stdout, ensure_ascii=True, indent=0)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
