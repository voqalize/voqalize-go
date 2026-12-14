"""Write python_table.json: what CPython's json module does, for pyjson's tests.

    parity/.venv/bin/python -I internal/pyjson/testdata/gen_python_table.py

Deterministic (fixed seed). Sections:
- loads: {"in": text, "out": json.dumps(json.loads(text))} or {"in": text, "error": true}
- floats: {"bits": "<16 hex digits of the IEEE double>", "out": json.dumps(x)}
- strings: {"cps": [code points], "out": json.dumps(the str)}; lone surrogates included
- isspace: every code point for which str.isspace() is true
"""

import json
import math
import random
import struct
import sys
from pathlib import Path

rng = random.Random(20261214)

HANDWRITTEN = [
    "", " ", "null", "true", "false", "NaN", "Infinity", "-Infinity", "nan", "-NaN", "+1", "inf",
    "0", "-0", "-0.0", "0.0", "1", "-1", "01", "1.", ".5", "1e", "1e+", "1E5", "1e-5", "1.0e5", "1E+2",
    "1.50", "1e400", "-1e400", "1e-400", "2.5e-324", "5e-324", "1.7976931348623157e308",
    "1e16", "1e15", "1e-4", "1e-5", "0.0001", "0.00001", "123456789012345678901234567890",
    "123456789012345678901234567890.5", "9007199254740993", "9007199254740993.0",
    "1" * 4300, "1" * 4301, "-" + "1" * 4300, "-" + "1" * 4301, "1" * 5000 + ".0",
    "﻿{}", "{}﻿", " \t\n\r1 \t\n\r", "\x0c1", "\x0b1", " 1", "1 ",
    '"\\ud800"', '"\\udc00"', '"\\ud800\\u0041"', '"\\ud83d\\ude00"', '"\\uD83D\\uDE00"',
    '"\\ud800\\ud800\\udc00"', '"\\udc00\\ud800"', '"\\ud800\\u12"', '"\\ud800\\uzzzz"', '"\\ud800\\"',
    '"\\u12"', '"\\u00e9"', '"\\u0000"', '"\\x41"', '"\\a"', '"\\/"', '"\t"', '"\x7f"', '"\x1f"',
    '"\\b\\f\\n\\r\\t\\"\\\\"', '"<a href=\'x\'>&</a>"', '"  "', '"😀👍🏽"', '"é"',
    '"unterminated', '"\\', "[1,]", "[,1]", "[1 2]", "{\"a\" 1}", "{\"a\":1,}", "{,}", "{1:2}",
    "{'a':1}", '{"a":1,"a":2,"b":3,"a":4}', '{"a" : 1 , "b":2}', '{"é": 1, "é": 2}',
    "[]", "{}", "[[]]", "[{}]", "[1, [2, [3, {\"x\": [null, true, false]}]]]",
    "[NaN, Infinity, -Infinity]", '{"nan": NaN}', "[-]", "[--1]", "[1e5e5]", "1 2", "[1] x",
    "tru", "nul", "falsey", "nulll", "[true false]",
]


def rand_number() -> str:
    k = rng.random()
    if k < 0.3:
        return str(rng.randint(-10**rng.randint(0, 30), 10**rng.randint(0, 30)))
    if k < 0.5:
        sign = rng.choice(["", "-"])
        intpart = rng.choice(["0", str(rng.randint(1, 10**rng.randint(1, 20)))])
        frac = "." + "".join(rng.choice("0123456789") for _ in range(rng.randint(1, 25))) if rng.random() < 0.8 else ""
        exp = ""
        if rng.random() < 0.5:
            exp = rng.choice("eE") + rng.choice(["", "+", "-"]) + str(rng.randint(0, 340))
        return sign + intpart + frac + exp
    if k < 0.8:
        x = struct.unpack("<d", rng.getrandbits(64).to_bytes(8, "little"))[0]
        if math.isnan(x) or math.isinf(x):
            x = 1.0
        return repr(x) if rng.random() < 0.5 else ("%.*e" % (rng.randint(0, 20), x))
    return rng.choice(["NaN", "Infinity", "-Infinity", "0", "-0", "-0.0", "1e16", "1e-7", "100000000000000000000"])


def rand_cp() -> int:
    k = rng.random()
    if k < 0.4:
        return rng.randint(0x20, 0x7e)
    if k < 0.5:
        return rng.randint(0, 0x1f)
    if k < 0.55:
        return 0x7f
    if k < 0.75:
        return rng.randint(0x80, 0xffff)
    if k < 0.85:
        return rng.randint(0xd800, 0xdfff)
    return rng.randint(0x10000, 0x10ffff)


def rand_string_literal() -> str:
    out = ['"']
    for _ in range(rng.randint(0, 12)):
        cp = rand_cp()
        k = rng.random()
        if 0xd800 <= cp <= 0xdfff or cp < 0x20 or k < 0.3:
            if cp > 0xffff:
                cp -= 0x10000
                out.append("\\u%04x\\u%04X" % (0xd800 + (cp >> 10), 0xdc00 + (cp & 0x3ff)))
            else:
                out.append(("\\u%04x" if rng.random() < 0.5 else "\\u%04X") % cp)
        elif chr(cp) in '"\\':
            out.append("\\" + chr(cp))
        elif k < 0.4:
            out.append(rng.choice(["\\n", "\\t", "\\r", "\\b", "\\f", "\\/", '\\"', "\\\\"]))
        else:
            out.append(chr(cp))
    out.append('"')
    return "".join(out)


def ws() -> str:
    return "".join(rng.choice(" \t\n\r") for _ in range(rng.choice([0, 0, 0, 1, 2])))


def rand_value(depth: int) -> str:
    k = rng.random()
    if depth > 2 or k < 0.45:
        return rng.choice([rand_number, rand_string_literal, lambda: rng.choice(["null", "true", "false"])])()
    if k < 0.7:
        return "[" + ws() + ("," + ws()).join(rand_value(depth + 1) + ws() for _ in range(rng.randint(0, 3))) + "]"
    keys = [rand_string_literal() if rng.random() < 0.5 else '"%s"' % rng.choice("abcde") for _ in range(rng.randint(0, 4))]
    return "{" + ws() + ("," + ws()).join(k + ws() + ":" + ws() + rand_value(depth + 1) + ws() for k in keys) + "}"


def mutate(s: str) -> str:
    s = list(s)
    for _ in range(rng.randint(1, 3)):
        op = rng.random()
        i = rng.randint(0, len(s))
        if op < 0.4 and s:
            del s[min(i, len(s) - 1)]
        elif op < 0.8:
            s.insert(i, rng.choice(list('{}[],:"\\ 0-.eE+aNI\x00\x1f') + ["é"]))
        elif s:
            s[min(i, len(s) - 1)] = rng.choice(list('{}[],:" 1x'))
    return "".join(s)


def has_raw_surrogate(s: str) -> bool:
    return any(0xd800 <= ord(c) <= 0xdfff for c in s)


def loads_entry(text: str) -> dict:
    try:
        v = json.loads(text)
        return {"in": text, "out": json.dumps(v)}
    except (ValueError, RecursionError):
        return {"in": text, "error": True}


def main() -> None:
    texts = list(HANDWRITTEN)
    for _ in range(1500):
        texts.append(ws() + rand_value(0) + ws())
    for _ in range(1200):
        texts.append(mutate(rand_value(0)))
    texts.append("[" * 9993 + "]" * 9993)
    texts = [t for t in texts if not has_raw_surrogate(t)]
    loads = [loads_entry(t) for t in texts]
    # The depth entry is Go's MaxDepth, measured inside WireSerializer; plain
    # json.loads here reaches a few levels deeper, so record it as accepted.
    loads[-1] = {"in": texts[-1], "out": json.dumps(json.loads(texts[-1]))}

    floats = []
    specials = [0.0, -0.0, 1.0, -1.0, 0.1, 1.5, 1e16, 1e15, 9999999999999998.0, 1e-4, 1e-5, 0.00012, 1e22, 1e21,
                5e-324, 2.2250738585072014e-308, 1.7976931348623157e308, float("nan"), float("inf"), float("-inf"),
                123456789.0, 1234567890123456.0, 12345678901234567.0, 0.3, 2 / 3, 1e100, 1e-100]
    specials += [10.0 ** e for e in range(-30, 31)] + [-(10.0 ** e) * 1.25 for e in range(-30, 31)]
    for x in specials:
        floats.append(x)
    for _ in range(2500):
        x = struct.unpack("<d", rng.getrandbits(64).to_bytes(8, "little"))[0]
        floats.append(x)
    for _ in range(1000):
        floats.append(round(rng.uniform(-1e6, 1e6), rng.randint(0, 8)))
    float_rows = [{"bits": struct.pack(">d", x).hex(), "out": json.dumps(x)} for x in floats]

    strings = [[0x7f], [0xd800], [0xdfff], [0xd800, 0xdc00], [0x1f600], [0x2028], [0], [0x22, 0x5c, 0x2f],
               list(range(0, 0x80)), [0xfffd], [0xffff], [0x10ffff]]
    for _ in range(800):
        strings.append([rand_cp() for _ in range(rng.randint(0, 10))])
    string_rows = [{"cps": cps, "out": json.dumps("".join(map(chr, cps)))} for cps in strings]

    isspace = [c for c in range(0x110000) if chr(c).isspace()]
    doc = {"python": sys.version.split()[0], "loads": loads, "floats": float_rows, "strings": string_rows,
           "isspace": isspace}
    out = Path(__file__).with_name("python_table.json")
    out.write_text(json.dumps(doc, indent=0, separators=(",", ":")) + "\n")
    print(f"wrote {out}: {len(loads)} loads, {len(float_rows)} floats, {len(string_rows)} strings")


if __name__ == "__main__":
    main()
