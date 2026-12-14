"""Prints the leaked-call guard's verdicts on a fixed set of texts, as JSON:
[[text, looks_like_call (true, false or null), spoken_call], ...].

    parity/.venv/bin/python -I internal/callguard/gen/cases.py > internal/callguard/testdata/cases.json

The texts are hand-picked openings plus seeded random strings over an
alphabet of the characters the guard reads (heads, wrappers, case variants
Python folds, Unicode whitespace and word characters)."""

from __future__ import annotations

import json
import random
import sys

from voqalize.sdk.voice import _SPOKEN_CALL, _looks_like_call

FIXED = [
    "", " ", "\x1c", "{", "{s", "{show", "{show:", "{show: Rooms} Here they are.",
    "```", "``", "`", "tool", "Tool_call", "TOOL_CODE x", "certain_tool_call",
    "functions.x", "functions", "Default", "default_api", "DEFAULT_API:x",
    "print(default_api", "print(", '{"name": "x"}', "{'tool': 1}", '{"nam', '{"name',
    '{"name"', "[{'args':", "<tool_call>", "read_screen(", "open it", "Hello there",
    "  　 {name: x", "{ \t\n\r name: x", "[[[", "'''", "\"name\"", "<name:",
    "<a_b", "{n2:", "{9:", "ſtool", "Key", "İtool", "ı", "ﬁle",
    "ﬀunction_call", "ẞ", "Nıce", "Of course. {show: Rooms} Here they are.",
    "Of course. ``` x", "Of course. <TOOL_CALL", "Of course. <tooL_code", "Of course. <function_cal",
    "Of course. certain_tool_call", "Of course. xcertain_tool_call", "Of course. écertain_tool_call",
    "Of course. 2default_api:", "Of course. _default_api.", "Of course. -default_api.x",
    "Of course. default_api", "Of course. default_apı:", "Of course. DEFAULT_APİ.",
    "Of course. {\"name\": 1}", "Of course. {  'Arguments' :", "Of course. {　\"tool\" :",
    "Of course. {\"tool' :", "Of course. {\"toolx\":", "Of course. { name:", "Of course. {\"ſ\":",
    "Of course. {\"actıon\":", "Of course. {\"parameter\":", "Of course. {\"call\"\x85:",
    "Of course. {\"CALL\"\x1c:", "Of course. {\"args\"",
]

ALPHABET = list("{[<\"' \t\n:._`(abcdefilmnoprstuwy_AN0") + [
    "İ", "ı", "ſ", "K", "ﬁ", "ß", "　", "\x85", "\x1c",
    "é", "ñ", "́", "٠", "一", " ",
]
WORDS = ["name", "tool_call", "default_api", "certain_tool_call", "function", "args", "```", "<tool_code"]


def main() -> None:
    rng = random.Random(20261214)
    texts = list(FIXED)
    for _ in range(4000):
        parts = []
        for _ in range(rng.randint(0, 6)):
            if rng.random() < 0.3:
                w = rng.choice(WORDS)
                if rng.random() < 0.3:
                    w = w.upper()
                parts.append(w)
            else:
                parts.append("".join(rng.choice(ALPHABET) for _ in range(rng.randint(1, 4))))
        texts.append("".join(parts))
    out = [[t, _looks_like_call(t), _SPOKEN_CALL.search(t) is not None] for t in texts]
    json.dump(out, sys.stdout, ensure_ascii=True, indent=0)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
