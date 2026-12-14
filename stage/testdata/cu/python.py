"""Python's answers for the CU differential test (stage/cu_parity_test.go).

    parity/.venv/bin/python -I stage/testdata/cu/python.py stage/testdata/cu/python.json.gz

Every input is made here, from a fixed seed, and written beside Python's
answer: the Go test replays the inputs and must give the same answers. The
test reruns this script when PARITY_PYTHON is set and fails if the file
differs, so the file is regenerated only on purpose. It is gzipped JSON
(mtime 0): several megabytes of answers as text.

Sections: fold and tokens; sentences; match_label; claim_in; promise_in; and
the CueParser over many texts (English, Spanish, Hindi, Tamil, Japanese,
Thai, Chinese, accents, Python's odd whitespace) x many chunkings x three
parser configurations, recording per feed/flush the spoken text, the cues,
and in order every backstop call, check call, unknown-verb call and log line.
"""

from __future__ import annotations

import gzip
import io
import json
import random
import sys
import unicodedata

from loguru import logger

from voqalize.sdk.stage import cues as cues_mod
from voqalize.sdk.stage.cues import CueParser, RawCue, sentences
from voqalize.sdk.stage.labels import fold, match_label, tokens
from voqalize.sdk.stage.promises import claim_in, promise_in

RNG = random.Random(20261214)

WORDS = {
    "en": "the rooms rates calendar open show you I'll I'm let me opening dates nights now here it is "
    "look at this one two three four five lovely view suite garden deluxe price $39.99 pricing".split(),
    "es": "el la las habitaciones calendario abro reviso voy a revisar estoy buscando déjame mostrarte "
    "tarifas fechas noches sí aquí está Música sección Ñuñoa EL CHALTÉN".split(),
    "hi": "यह हमारा सबसे अच्छा कमरा है कीमत यहाँ हिंदी देखिए आपका स्वागत".split(),
    "ta": "இது எங்கள் சிறந்த அறை விலை இங்கே தமிழ் கொ கௌ வணக்கம்".split(),
    "ja": "ここが 一番人気の お部屋です 料金は こちら ガ が が ｶﾞ".split(),
    "th": "ห้องพัก นี้ ราคา ที่นี่ สวัสดี".split(),
    "zh": "这是 我们 最好的 房间 价格 在这里".split(),
    "odd": ["ＲＯＯＭＳ", "ﬁle", "Straße", "İstanbul", "ǅemal", "ȩ́", "각",
            "ΣΑΣ", "\U0001F44D\U0001F3FD", "ཱི", "x y", "①", "ࢗ"],
}
ENDS = [".", "!", "?", "…", "।", "॥", "。", "！", "？", ",", ";", ":", ""]
SPACES = [" ", " ", " ", "  ", "\t", "\n", "\x1c", "\x1f", "\x85", " ", "　", " ", "\r\n"]
VERBS = ["page", "show", "faq", "pick", "go"]
CUES = [
    "{show: Rooms}", "{page: /}", "{faq}", "{pick: Size | Large|Blue }", "{Show: Suite}", "{ show :x }",
    "{show: Exámenes de Resonancia}", "{show: कमरे}", "{show: 客室}", "{go: அறை}", "{faq: Can I cancel?}",
    "{mood: happy}", "{wave}", '{"name": "x"}', "{show: a|b|c|d|e}", "{pick: a||b}", "{show: " + "x" * 81 + "}",
    "{show: " + "क" * 80 + "}", "{show: " + "क" * 81 + "}", "{s: x}", "{abcdefghijklm: x}", "{abcdefghijkl: x}",
    "{show:\nx}", "{show: x\ry}", "{show: {x}", "{{show: x}}", "{show 1}", "{}", "{ }", "}", "{show: Gone}",
    "{pick: Nope|x}", "{show:\x1cRooms\x1c}", "{　show　: Rooms}", "{show:  Rooms }",
    "{show: tab\there}", "{show: Rooms", "{sho", "{",
]
TEXTS = [
    "{page: /}{show: How Potion works} It takes three steps. {show: Train video AI} First, you train the AI on you.",
    "{pick: Size |  Large|Blue } Done, it's large and blue.",
    "Here. {faq} We go.",
    'Hello {mood: happy} there {"name": "x"} friend.',
    "Open { " + "word " * 55 + "and on.",
    "Ends with {sho",
    "Hola, ¿cómo estás?  Bien.\nSí. $39.99 total…",
    "{show: A}{faq: B} {show: C} One two three four.",
    "Here is the FAQ. {faq: Can I cancel anytime?}",
    "{show: Rooms} Every one of our rooms looks out across the bay to the mountains.",
    "{show: Rooms}  Every\n room   here.",
    "{show: Exámenes de Resonancia} Así se agenda tu exámen.",
    "{show: कमरे} यह हमारा सबसे अच्छा कमरा है। {show: कीमत} कीमत यहाँ है।",
    "{show: 客室}ここが一番人気のお部屋です。{show: 料金}料金はこちら。",
    "Plans start low. {show: Pricing plans} Thirty-nine dollars a month.",
    "Look here. {show: Rooms} The rooms.",
    "{page: /sales} Hi. Reps wake up dormant leads, too. Want pricing?",
    "Our rooms {faq: Q} are lovely to see now.",
    "{show: அறை} இது எங்கள் சிறந்த அறை. {go: விலை} விலை இங்கே உள்ளது. சரியா?",
    "{show: ห้องพัก}ห้องพักนี้ราคาดีมากที่สุดในเมือง {show: ราคา}ราคาที่นี่",
    "{show: 房间}这是我们最好的房间。价格在这里！{faq}好吗？",
    "{show: Gone} {show: Here} {pick: Nope|x} {faq: Q} One two three four. {pick: a|b} Then more words here.",
    "Wait…  {show: Rooms}\x1cthe\x1frooms\x85are　here. Next line. {faq}",
    "Price $39.99. {show: Price} It's 3.5 stars! Really?! {show: Stars}Yes.\r\nOK.",
    "{show: Rooms}",
    "",
    "   ",
    "{faq}{faq}{faq}",
    "Text with } a stray close and { an open that is closed}.",
    "{show: x} " + "verylongword" * 6 + " tail words here.",
    "Café {show: ﬁle} ＲＯＯＭＳ ǅemal İstanbul ΣΑΣ. {pick: ȩ́|각} done here now.",
    "{SHOW: Rooms} Mixed {Faq} case verbs here, really.",
    "Long sentence without an end and a cue {show: Mid} placed right in the middle of the many words",
]


def random_text() -> str:
    langs = list(WORDS)
    lang = RNG.choice(langs)
    out: list[str] = []
    for _ in range(RNG.randint(3, 30)):
        r = RNG.random()
        if r < 0.15:
            out.append(RNG.choice(CUES))
        elif r < 0.2:
            lang = RNG.choice(langs)
        else:
            out.append(RNG.choice(WORDS[lang]))
        r = RNG.random()
        if r < 0.15:
            out.append(RNG.choice(ENDS))
        if lang in ("ja", "th", "zh") and RNG.random() < 0.6:
            continue
        out.append(RNG.choice(SPACES))
    return "".join(out)


def chunkings(text: str) -> list[list[str]]:
    out = [[text]]
    if len(text) > 1:
        out.append(list(text))
        out.append([text[i : i + 3] for i in range(0, len(text), 3)])
    for _ in range(3):
        cuts = sorted(RNG.sample(range(1, len(text)), min(len(text) - 1, RNG.randint(1, 8)))) if len(text) > 1 else []
        bounds = [0, *cuts, len(text)]
        out.append([text[a:b] for a, b in zip(bounds, bounds[1:])])
    braces = [0]
    for i, c in enumerate(text):
        if c in "{}":
            braces += [i, i + 1]
    braces.append(len(text))
    parts = [text[a:b] for a, b in zip(braces, braces[1:]) if b > a]
    if parts and parts != [text]:
        out.append(parts)
    # The empty chunk is a chunk too.
    out.append(["", *out[-1], ""])
    return out


AUTO_RULES = [
    {"has": "rooms", "cues": [["show", ["Rooms"], None]]},
    {"has": "dormant", "cues": [["show", ["Re-engage dormant leads"], None]]},
    {"has": "two", "cues": [["pick", ["Two", "Words"], 7], ["wave", [], None]]},
    {"has": "कीमत", "cues": [["show", ["कीमत"], 4]]},
    {"has": "இது", "cues": [["go", ["அறை"], -3], ["faq", [], 10_000]]},
    {"has": "料金", "cues": [["show", ["料金"], 2]]},
    {"has": "Here", "cues": [["faq", ["Here", "there"], 1], ["page", ["/"], 0]]},
    {"has": "Price", "cues": [["show", ["Price"], 5]]},
]


def make_auto(calls: list):
    def auto(sentence: str, index: int, placed):
        calls.append(["auto", sentence, index, [[v, list(a)] for v, a in placed]])
        out = []
        for rule in AUTO_RULES:
            if rule["has"] in sentence:
                for verb, args, offset in rule["cues"]:
                    out.append((verb, list(args)) if offset is None else (verb, list(args), offset))
        return out

    return auto


def make_check(calls: list):
    def check(raw: RawCue):
        calls.append(["check", cue(raw)])
        if raw.args and raw.args[0] in ("Gone", "Nope"):
            return None
        if raw.verb == "show":
            return RawCue(raw.verb, raw.args, raw.at, raw.before, raw.unit, resolved=tuple(reversed(raw.args)))
        if raw.verb == "pick":
            return RawCue(raw.verb, raw.args, raw.at, raw.before, raw.unit, resolved=())
        if raw.verb == "page":
            return RawCue(raw.verb, ("/".join(raw.args),), raw.at, raw.before, raw.unit)
        return raw

    return check


def cue(c: RawCue) -> list:
    return [c.verb, list(c.args), c.at, c.before, c.unit, c.auto,
            None if c.resolved is None else list(c.resolved), c.sentence]


CONFIGS = {
    "plain": {"auto": False, "check": False, "unit": 0},
    "auto": {"auto": True, "check": False, "unit": 1},
    "checked": {"auto": True, "check": True, "unit": 2},
}


def run_parser(config: dict, chunks: list[str]) -> list:
    events: list = []
    sink = logger.add(lambda m: events.append(["log", m.record["level"].name, m.record["message"]]), level="DEBUG")
    try:
        p = CueParser(
            VERBS,
            make_auto(events) if config["auto"] else None,
            unit=config["unit"],
            on_unknown=lambda c: events.append(["unknown", cue(c)]),
            check=make_check(events) if config["check"] else None,
        )
        steps = []
        for c in [*chunks, None]:
            text, got = p.feed(c) if c is not None else p.flush()
            steps.append([text, [cue(x) for x in got], events[:]])
            events.clear()
        return steps
    finally:
        logger.remove(sink)


def fold_strings() -> list[str]:
    out = [w for ws in WORDS.values() for w in ws]
    out += ["EL CHALTÉN", "Ñuñoa’s", "हिंदी", "Está en la sección Música, ¿sí?", "யह", "  ...", "", "it's", "o'neil’s",
            "ΩÅ ﬃ ① ㎏ ﷺ", "ガ が が ｶﾞ ﾊﾟ", "ཱཱཱིྀུ", "ą́ q̣̇", "ǰ ŉ ᾳ",
            "Ελληνικά ΆΈΉ", "Tiếng Việt có dấu", "עִבְרִית", "العَرَبِيَّة", "\U00016D63\U00016D67ࢗᲉ"]
    pool = [chr(c) for c in range(0x20, 0x250)] + [chr(c) for c in range(0x300, 0x370)] + [
        chr(c) for c in range(0x900, 0x980)] + [chr(c) for c in range(0xB80, 0xC00)] + [
        chr(c) for c in range(0x3040, 0x3100)] + [chr(c) for c in range(0xFF00, 0xFFA0)] + list(" '’-_.,\t　")
    for _ in range(300):
        out.append("".join(RNG.choice(pool) for _ in range(RNG.randint(1, 14))))
    return out


LABELS = ["Rooms", "ROOMS", "Room service", "EL CHALTÉN", "El Chaltén Lodge", "Pricing plans", "FAQ", "Suite Deluxe",
          "Suite Standard", "Deluxe Room with View", "Garden Suite", "Family Room", "कमरे", "कमरा", "客室", "料金",
          "Exámenes de Resonancia", "Música", "...", "", "ＲＯＯＭＳ", "Rooms!", "rooms", "Café Olé", "cafe ole bar",
          "இது அறை", "a b c d", "b c d e"]
WANTS = ["el chalten", "rooms", "Rooms!", "Pricing", "Suite", "the deluxe room view", "rooftop bar", "  ...", "कमरे",
         "客室", "examenes", "musica", "room", "cafe", "cafe ole", "b c", "a b c", "इது", "suite deluxe"]


def sentence_parts() -> str:
    lead = RNG.choice(["", "I'll", "I’ll", "I will", "let me", "Let's", "I'm going to", "I am about to", "we'll",
                       "I'm", "I am", "we're", "voy a", "Vamos a", "déjame", "permíteme", "deja que", "estoy",
                       "estamos", "te", "Sí,", "I", "I've", "I opened", "you'll"])
    cond = RNG.choice(["", "", "", "", "", "", "If you like,", "When ready", "si quieres,", "Si,", "cuando puedas"])
    neg = RNG.choice(["", "", "", "", "", "", "", "not", "never", "no", "won't", "can't"])
    adv = " ".join(RNG.choice(["just", "quickly", "now", "really", "also"]) for _ in range(RNG.choice([0, 0, 0, 1, 2, 3])))
    verb = RNG.choice(["open", "opening", "show", "showing", "check", "pull up", "selecting", "abrir", "revisar",
                       "mostrarte", "buscando", "abriendo", "abro", "reviso", "Ábro", "muestro", "tell you more about",
                       "reading you", "book", "opened", "ver", "verlas", "ponerlas"])
    gap = " ".join(RNG.choice(["the", "las", "el", "three", "Atacama", "your", "lodge", "and", "its"])
                   for _ in range(RNG.choice([0, 1, 1, 2, 3, 4])))
    obj = RNG.choice(["calendar", "calendars", "availability", "dates", "rooms", "room", "rates", "nights", "parties",
                      "party", "boxes", "calendario", "habitaciones", "habitacion", "habitación", "fechas", "tarifas",
                      "check in date", "check in dates", "Calendar", "CALENDARIO", "noches"])
    tail = RNG.choice(["", " for you", " now", " de Atacama", "?", "."])
    return " ".join(x for x in (cond, lead, adv, neg, verb, gap, obj) if x) + tail


OBJECT_SETS = [
    ["calendar", "availability", "dates", "days", "nights", "rooms", "rates", "prices", "calendario",
     "disponibilidad", "fechas", "noches", "habitaciones", "tarifas", "precios"],
    ["room", "habitacion"],
    ["party", "box", "check in date"],
    ["el calendario", "tarifa"],
    ["…"],
    [],
]
CLAIMS = ["opening the * calendar", "checking availability", "abro el calendario", "reviso la disponibilidad",
          "opening it", "opening *", "* calendar *", "the * * rooms", "check * date", "ábro el CALENDARIO", "x"]


def main() -> None:
    texts = TEXTS + [random_text() for _ in range(90)]
    runs = []
    for ti, text in enumerate(texts):
        for name, config in CONFIGS.items():
            for chunks in chunkings(text):
                runs.append({"config": name, "text": ti, "chunks": chunks, "steps": run_parser(config, chunks)})
    folds = fold_strings()
    sentence_texts = texts + ["a.\x1cb", "x。y", "Wait… what?! Yes.\n\nNo", "1.5 and 2. And", "हाँ। नहीं॥ ठीक"]
    matches = []
    for want in WANTS:
        matches.append([want, LABELS, match_label(want, LABELS)])
        for _ in range(12):
            opts = RNG.sample(LABELS, RNG.randint(0, 6))
            if RNG.random() < 0.3 and opts:
                opts.append(RNG.choice(opts))
            matches.append([want, opts, match_label(want, opts)])
    said = [sentence_parts() for _ in range(700)]
    promises = [[objs, s, promise_in(tuple(objs), s)] for s in said for objs in OBJECT_SETS[:4]]
    promises += [[objs, s, promise_in(tuple(objs), s)] for s in said[:20] for objs in OBJECT_SETS[4:]]
    claims = [[c, s, claim_in(c, s)] for s in said[:300] for c in CLAIMS]
    buf = io.StringIO()
    json.dump(
        {
            "python": sys.version.split()[0],
            "unicode": unicodedata.unidata_version,
            "verbs": VERBS,
            "configs": CONFIGS,
            "auto_rules": AUTO_RULES,
            "max_cue": cues_mod.MAX_CUE,
            "texts": texts,
            "fold": [[s, fold(s), tokens(s)] for s in folds],
            "sentences": [[s, sentences(s)] for s in sentence_texts],
            "match": matches,
            "claims": claims,
            "promises": promises,
            "runs": runs,
        },
        buf,
        ensure_ascii=False,
        separators=(",", ":"),
    )
    buf.write("\n")
    with open(sys.argv[1], "wb") as f, gzip.GzipFile(fileobj=f, mode="wb", mtime=0, filename="") as gz:
        gz.write(buf.getvalue().encode())


if __name__ == "__main__":
    logger.remove()
    main()
