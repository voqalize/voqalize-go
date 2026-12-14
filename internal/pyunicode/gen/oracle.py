"""Python's answers for internal/pyunicode's tests (run with parity/.venv/bin/python -I).

    oracle.py cases        the committed cases (testdata/cases.json) on stdout
    oracle.py eval         a JSON list of strings on stdin -> each one's answers, as JSON
    oracle.py pool         the code points random strings draw from, as JSON
    oracle.py every        one line per code point: hex, then each answer as hex code points

Every answer: unicodedata.normalize NFC/NFD/NFKC/NFKD, str.casefold, repr,
str.split(), str.strip(); for one code point also unicodedata.category,
str.isspace and str.isprintable.
"""

from __future__ import annotations

import json
import random
import sys
import unicodedata

#: Code points the random strings draw from: scripts whose normalization is
#: hard (reordering, exclusions, multi-part vowels, Hangul), case folding's
#: special cases, Python's whitespace, and code points Unicode 16/17 assign
#: (unassigned, so Cn and untouched, in Python's 15.0.0).
POOL_RANGES = (
    (0x20, 0x7E), (0x1C, 0x1F), (0x85, 0x85), (0xA0, 0x17F), (0x1C4, 0x1CC), (0x300, 0x36F),
    (0x345, 0x345), (0x370, 0x3FF), (0x400, 0x45F), (0x591, 0x5C7), (0x610, 0x61A),
    (0x900, 0x97F), (0x9BC, 0x9D7), (0xB3C, 0xB57), (0xB80, 0xBFF), (0xCBC, 0xCD6),
    (0xD3E, 0xD57), (0xDCA, 0xDDF), (0xE30, 0xE4E), (0xF40, 0xF8F), (0x1000, 0x102F),
    (0x1100, 0x1112), (0x1161, 0x1175), (0x11A8, 0x11C2), (0x1B00, 0x1B44), (0x1E00, 0x1EFF),
    (0x1F00, 0x1FFF), (0x2000, 0x2069), (0x2100, 0x2183), (0x2460, 0x24FF), (0x3000, 0x3003),
    (0x3040, 0x30FF), (0x3131, 0x318E), (0x3300, 0x33FF), (0xAC00, 0xAC40), (0xD7A0, 0xD7A3),
    (0xF900, 0xF90F), (0xFB00, 0xFB4F), (0xFDFA, 0xFDFB), (0xFF01, 0xFF9F), (0x11099, 0x110AB),
    (0x1112E, 0x11134), (0x1D15E, 0x1D164), (0x1D400, 0x1D40F), (0x1F3FB, 0x1F3FF), (0x2F800, 0x2F80F),
    # Assigned after Unicode 15.0.0 (Go 1.27 knows them; Python 3.12 does not).
    (0x0897, 0x0897), (0x1C89, 0x1C8A), (0xA7CB, 0xA7CD), (0x105C0, 0x105C5), (0x16D40, 0x16D6C),
    (0x11380, 0x113C9), (0x1E5D0, 0x1E5DA), (0x1FAE9, 0x1FAE9),
    # Unassigned, private use, non-characters.
    (0x378, 0x379), (0xE000, 0xE002), (0xFFFE, 0xFFFF), (0xE0001, 0xE0001),
)

HANDPICKED = (
    "",
    "EL CHALT\u00c9N",
    "\u00d1u\u00f1oa\u2019s",
    "\u0939\u093f\u0902\u0926\u0940",
    "\uff32\uff2f\uff2f\uff2d\uff33",
    "Stra\u00dfe \u01c5emal \u0130stanbul \u03a3\u0391\u03a3 \u0149 \u01f0 \u1fb3 \ufb03",
    "e\u0301\u0327 a\u0328\u0301 \u1e9b\u0323 q\u0307\u0323",
    "\u0f73\u0f75\u0f81 \u0f71\u0f72\u0f74",
    "\U0001d15e\U0001d15f \U0001d160 \U0001d15f\U0001d16e",
    "\u0b47\u0b3e \u0b47\u0b57 \u0dd9\u0dcf\u0dca",
    "\u1100\u1161\u11a8 \uac00\u11a8 \u1100\u1161\u0300\u11a8",
    "\u30ac \u304c \u304b\u3099 \uff76\uff9e \uff8a\uff9f",
    "\u3000 \u00a0\u2028\u2029\x1c\x1d\x1e\x1f\x85\u180e\u200b\ufeff",
    "\u0bf8 \u0ba4\u0bae\u0bbf\u0bb4\u0bcd \u0b95\u0bca \u0b95\u0bc6\u0bbe \u0b95\u0bcc",
    "\U0001F44D\U0001F3FD \U0001F468\u200d\U0001F469",
    "\u2460\u3392\u33c4 \ufdfa \u2126\u212b \U0001D400",
    "\U00016D63\U00016D67 \u0897 \u1c89",
    "'quote' \"double\" \\back\\ \t\n\r \x7f \x00",
)


def pool() -> list[int]:
    out: list[int] = []
    for lo, hi in POOL_RANGES:
        out.extend(range(lo, hi + 1))
    return out


def answers(s: str) -> dict[str, object]:
    return {
        "in": s,
        "nfc": unicodedata.normalize("NFC", s),
        "nfd": unicodedata.normalize("NFD", s),
        "nfkc": unicodedata.normalize("NFKC", s),
        "nfkd": unicodedata.normalize("NFKD", s),
        "casefold": s.casefold(),
        "repr": repr(s),
        "split": s.split(),
        "strip": s.strip(),
    }


def cases() -> None:
    rng = random.Random(15_0_0)
    cps = pool()
    inputs = list(HANDPICKED)
    for _ in range(600):
        inputs.append("".join(chr(rng.choice(cps)) for _ in range(rng.randint(1, 12))))
    json.dump(
        {"unicode": unicodedata.unidata_version, "cases": [answers(s) for s in inputs]},
        sys.stdout,
        ensure_ascii=True,
        indent=0,
    )
    sys.stdout.write("\n")


def hexes(s: str) -> str:
    return " ".join(f"{ord(c):X}" for c in s)


def every() -> None:
    w = sys.stdout.write
    for cp in range(0x110000):
        if 0xD800 <= cp <= 0xDFFF:
            continue
        c = chr(cp)
        w(
            f"{cp:X}\t{hexes(unicodedata.normalize('NFC', c))}\t{hexes(unicodedata.normalize('NFD', c))}"
            f"\t{hexes(unicodedata.normalize('NFKC', c))}\t{hexes(unicodedata.normalize('NFKD', c))}"
            f"\t{hexes(c.casefold())}\t{unicodedata.category(c)}\t{int(c.isspace())}"
            f"\t{int(c.isprintable())}\t{hexes(repr(c))}\n"
        )


def main() -> None:
    mode = sys.argv[1]
    if mode == "cases":
        cases()
    elif mode == "eval":
        json.dump([answers(s) for s in json.load(sys.stdin)], sys.stdout, ensure_ascii=True)
    elif mode == "pool":
        json.dump(pool(), sys.stdout)
    elif mode == "every":
        every()
    else:
        raise SystemExit(f"unknown mode {mode!r}")


if __name__ == "__main__":
    main()
