"""Writes dumpwith.json: values (JSON text) and what Python's json.dumps
writes for each with the keyword arguments DumpOptions stands for.
Run: parity/.venv/bin/python -I internal/pyjson/testdata/gen_dumpwith.py > internal/pyjson/testdata/dumpwith.json
"""
import json

VALS = [
    r'{"b":[1,2.0,{"z":null,"a":true}],"a":{},"c":[],"é":"ñ\u2028\u007f\u0001\t\"\\","d":[[]],"0":-0.0,"big":123456789012345678901234567890,"f":1e16,"Z":NaN,"ä":"x","\ud83d\ude00":1}',
    "[]",
    "{}",
    '"x"',
    "[1,[2,[3]]]",
    '{"k":{"k":{"k":[{}]}}}',
    r'"\ud83d\ude00 \u00e9 \ud800"',
    "1.5e-7",
]
OPTS = [
    {},
    {"indent": 2},
    {"indent": 2, "ensure_ascii": False},
    {"separators": (",", ":"), "ensure_ascii": False, "sort_keys": True},
    {"indent": 4, "sort_keys": True},
    {"separators": (",", ":")},
    {"indent": 1, "separators": (",", ":"), "ensure_ascii": False},
]
out = []
for v in VALS:
    for o in OPTS:
        if "\\ud800" in v and o.get("ensure_ascii") is False:
            continue  # Python writes the lone surrogate itself: not UTF-8
        out.append(
            {
                "in": v,
                "opts": {
                    "indent": o.get("indent", 0),
                    "compact": "separators" in o,
                    "noascii": o.get("ensure_ascii", True) is False,
                    "sort": o.get("sort_keys", False),
                },
                "want": json.dumps(json.loads(v), **o),
            }
        )
print(json.dumps(out, ensure_ascii=True, indent=1))
