"""Writes pydantic.json: what the pinned Python SDK's AppEvents.parse returns
for each of a few thousand RTVI messages, for TestAppEventsMatchPydanticTable
(app_events_table_test.go). Run from the repository root with the parity venv:

    parity/.venv/bin/python testdata/app_events/gen.py > testdata/app_events/pydantic.json

The messages are the fixed cases below (one per rule that once differed) and
random ones from fixed seeds (the review's fuzz generators), so the file is
deterministic for one pin. Bodies are ASCII (non-ASCII as \\u escapes), so Go
and Python read the same text. The Go types in the test mirror the classes
here one for one.
"""
import json, math, random, struct, sys, warnings

warnings.simplefilter("ignore")
from pydantic import BaseModel
from loguru import logger

logger.remove()
from voqalize.sdk.actions import Action
from voqalize.sdk.app_events import AppEvent, AppEvents
from voqalize.sdk.events import RTVIMessage
from voqalize.sdk.wire import RTVIType


class Inner(BaseModel):  # a plain nested model: extra keys ignored
    x: int


class InnerF(AppEvent):  # a nested AppEvent: extra keys forbidden
    x: int


class InnerA(Action):  # a nested Action: extra keys forbidden
    x: int


class EStr(AppEvent, name="e_str"): v: str
class EInt(AppEvent, name="e_int"): v: int
class EFloat(AppEvent, name="e_float"): v: float
class EBool(AppEvent, name="e_bool"): v: bool
class EOptReq(AppEvent, name="e_optreq"): v: int | None
class EDef(AppEvent, name="e_def"): v: int = 0
class EDefNone(AppEvent, name="e_defnone"): v: str | None = None
class EList(AppEvent, name="e_list"): v: list[int]
class EDictS(AppEvent, name="e_dicts"): v: dict[str, int]
class EDictI(AppEvent, name="e_dicti"): v: dict[int, str]
class ENested(AppEvent, name="e_nested"): v: Inner
class ENestedF(AppEvent, name="e_nestedf"): v: InnerF
class ENestedA(AppEvent, name="e_nesteda"): v: InnerA
class ENestedL(AppEvent, name="e_nestedl"): v: list[Inner]
class EBytes(AppEvent, name="e_bytes"): v: bytes
class ETuple(AppEvent, name="e_tuple"): v: tuple[int, int]
class EListF(AppEvent, name="e_listf"): v: list[float]
class ETwo(AppEvent, name="e_two"):
    item_id: str
    quantity: int


EV = AppEvents(EStr, EInt, EFloat, EBool, EOptReq, EDef, EDefNone, EList, EDictS, EDictI,
               ENested, ENestedF, ENestedA, ENestedL, EBytes, ETuple, EListF, ETwo)
NAMES = [e.__voqal_event__ for e in EV]


def norm(v):
    if v is None: return None
    if isinstance(v, bool): return v
    if isinstance(v, int): return "I:%d" % v
    if isinstance(v, float):
        if math.isnan(v): return "F:nan"
        return "F:" + struct.pack(">d", v).hex()
    if isinstance(v, str): return "S:" + v
    if isinstance(v, bytes): return "B:" + v.hex()
    if isinstance(v, (list, tuple)): return [norm(x) for x in v]
    if isinstance(v, dict): return {("K:%s" % k if not isinstance(k, int) else "K:I:%d" % k): norm(x) for k, x in v.items()}
    if isinstance(v, BaseModel): return {k: norm(x) for k, x in dict(v).items()}
    raise TypeError(type(v))


def jstr(s):
    if s == "\\ud800":
        return '"\\ud800"'
    return json.dumps(s)  # ensure_ascii: the body stays ASCII


out = []


def add(typ, body):
    try:
        d = json.loads(body)
    except ValueError:
        return
    ev = EV.parse(RTVIMessage(type=RTVIType(typ), data=d))
    out.append({"type": typ, "data": body, "py": None if ev is None else {"name": ev.__voqal_event__, "fields": norm(ev)}})


# Fixed cases: one per rule that once differed between the SDKs.
FIXED = [
    # Nested models: a plain one ignores extra keys, an AppEvent or Action forbids them.
    '{"event":"e_nested","payload":{"v":{"x":1,"zz":2}}}',
    '{"event":"e_nested","payload":{"v":{"x":"0","01":[true]}}}',
    '{"event":"e_nested","payload":{"v":{"zz":2}}}',
    '{"event":"e_nestedl","payload":{"v":[{"x":1,"zz":2},{"x":2}]}}',
    '{"event":"e_nestedf","payload":{"v":{"x":1,"zz":2}}}',
    '{"event":"e_nestedf","payload":{"v":{"x":1}}}',
    '{"event":"e_nesteda","payload":{"v":{"x":1,"zz":2}}}',
    '{"event":"e_nesteda","payload":{"v":{"x":1}}}',
    '{"event":"e_nested","payload":{"v":{"x":1},"zz":2}}',
    # Non-finite numbers, as pyjson writes them, and float literals beyond float64.
    '{"event":"e_float","payload":{"v":NaN}}',
    '{"event":"e_float","payload":{"v":Infinity}}',
    '{"event":"e_float","payload":{"v":-Infinity}}',
    '{"event":"e_float","payload":{"v":1e400}}',
    '{"event":"e_float","payload":{"v":-1e400}}',
    '{"event":"e_listf","payload":{"v":[2.5,1e400,-Infinity,NaN]}}',
    '{"event":"e_int","payload":{"v":NaN}}',
    '{"event":"e_int","payload":{"v":Infinity}}',
    '{"event":"e_bool","payload":{"v":NaN}}',
    '{"event":"e_str","payload":{"v":"x"},"other":NaN}',
    '{"event":"e_two","payload":{"item_id":"a","quantity":1,"zz":Infinity}}',
    # bytes refuses a list.
    '{"event":"e_bytes","payload":{"v":[]}}',
    '{"event":"e_bytes","payload":{"v":[1,2]}}',
    '{"event":"e_bytes","payload":{"v":"hi"}}',
    '{"event":"e_bytes","payload":{"v":"\\ud800"}}',
    # float from a string: whitespace and underscores do not mix.
    '{"event":"e_float","payload":{"v":" 1_0"}}',
    '{"event":"e_float","payload":{"v":"1_0 "}}',
    '{"event":"e_float","payload":{"v":"\\t1_0"}}',
    '{"event":"e_float","payload":{"v":"1_0\\u0085"}}',
    '{"event":"e_float","payload":{"v":"\\u30001_0"}}',
    '{"event":"e_float","payload":{"v":"1_0"}}',
    '{"event":"e_float","payload":{"v":" 10 "}}',
    '{"event":"e_float","payload":{"v":"in_f"}}',
    '{"event":"e_float","payload":{"v":"+_1"}}',
    '{"event":"e_float","payload":{"v":"1_.5"}}',
    '{"event":"e_int","payload":{"v":" 1_0"}}',
    # int from a string: pydantic-core skips zeros and underscores after a leading 0.
    '{"event":"e_int","payload":{"v":"00__9"}}',
    '{"event":"e_int","payload":{"v":"-0__9_1"}}',
    '{"event":"e_int","payload":{"v":"0__0.00"}}',
    '{"event":"e_int","payload":{"v":"0__"}}',
    '{"event":"e_int","payload":{"v":"0_9__1"}}',
    '{"event":"e_int","payload":{"v":"1__9"}}',
    # dict[int, ...]: keys that read as one keep the later value.
    '{"event":"e_dicti","payload":{"v":{" 1":"+2","1.0":"z"}}}',
    '{"event":"e_dicti","payload":{"v":{"1":"a","01":"b","1":"c"}}}',
    '{"event":"e_dicti","payload":{"v":{"01":"b","1":"a"}}}',
    '{"event":"e_dicti","payload":{"v":{"1":"a","+1":"b"," 1 ":"c","1_0":"d","10":"e"}}}',
]
for body in FIXED:
    add("ui-event", body)

# Random cases (the review's gen_ev.py).
SCAL = ["0", "1", "-1", "2", "-0", "007", "9223372036854775807", "9223372036854775808", "-9223372036854775808", "-9223372036854775809",
        "18446744073709551616", "100000000000000000000000000000", "2.0", "2.5", "-0.0", "0.0", "1.0", "1e2", "1E2", "1e16", "1e308", "1e400", "-1e400",
        "9.3e18", "9.223372036854775807e18", "9.2233720368547748e18", "-9.223372036854775808e18", "1e-400", "5e-324", "3.4028235e38", "NaN", "Infinity", "-Infinity",
        "true", "false", "null", "123456789012345678901234567890.0"]
STRS = [" 2 ", "+2", "-2", "2_000", "2__0", "_2", "2_", "2.00", "2.", "2.0e0", ".5", "5.", ".", "1e2", "1E+2", "0x10", "0o7", "0b1", "two", "007", "-0", "+0", "00",
        "٣", "２", " 2 ", "\x1c2", "　2", " 2", "\t2\n", "−" "2", "inf", "-INF", "Infinity", "-infinity", "+inf", "nan", "+nan", "-NaN", "NAN", "infinit",
        "1_000.5", "1._5", "1_e5", "1e_5", "1_000_000", "1_.0", "2.0_0", "2.000_0", "1e5_0", "+-2", "++2", " ", "", "true", "TRUE", "True", " true", "true ", "yes", "Y", "YES", "off", "OFF", "ON", "on ",
        "0", "1", "2", "0.0", "1.0", "00", "f", "F", "t", "n", "no", "No", "nO", "y", "ı", "ON\u0000", "1e400", "-1e400", "1e-400", "1.7976931348623157e309", "9223372036854775807", "9223372036854775808",
        "9223372036854775807.0", "-9223372036854775808", "é", "abc", "a'b", "\\u0000", "\U0001F600", "\\ud800", " 1_0", "1_0\t", "\u00851_0"]


def val(d=0):
    r = random.random()
    if r < 0.4: return random.choice(SCAL)
    if r < 0.75: return jstr(random.choice(STRS))
    if d > 1: return random.choice(SCAL)
    if r < 0.87: return "[" + ",".join(val(d + 1) for _ in range(random.randint(0, 3))) + "]"
    keys = ["x", "y", "X", "1", "01", " 1", "-1", "a", "1.0", "1_0", "+1", "١", "true"]
    return "{" + ",".join(jstr(random.choice(keys)) + ":" + val(d + 1) for _ in range(random.randint(0, 3))) + "}"


def payload():
    if random.random() < 0.03: return random.choice(["null", "[]", "1", '"x"', "true"])
    keys = ["v"] * 6 + ["V", "w", "item_id", "quantity", " v", "v "]
    n = random.choice([0, 1, 1, 1, 1, 2, 2])
    return "{" + ",".join(jstr(random.choice(keys)) + ":" + val() for _ in range(n)) + "}"


random.seed(1)
for _ in range(2000):
    name = random.choice(NAMES) if random.random() < 0.95 else random.choice(["E_INT", "nope", "e_int "])
    nm = jstr(name) if random.random() < 0.97 else random.choice(["1", "null"])
    pl = payload()
    t = random.random()
    if t < 0.75:
        add("ui-event", '{"event":%s,"payload":%s}' % (nm, pl) if random.random() < 0.95 else '{"event":%s}' % nm)
    elif t < 0.9:
        add("client-message", '{"t":%s,"d":%s}' % (nm, pl))
    else:
        add(random.choice(["ui-event", "client-message"]), random.choice([
            '{"event":%s,"payload":%s,"event":"zz"}' % (nm, pl), '{"event":"zz","event":%s,"payload":%s}' % (nm, pl), '[1]', 'null',
            '{"payload":%s,"payload":{},"event":%s}' % (pl, nm), '{"t":%s,"d":%s,"d":%s}' % (nm, pl, payload())]))

# Random strings for the number and bool rules (the review's gen_ev2.py).
ATOMS = ["0", "1", "2", "9", "00", "_", "__", ".", "e", "E", "+", "-", "inf", "nan", "infinity", "x", "f", "t", "rue", "alse", "y", "es", "n", "o", " ", "\t",
         "　", "\x1c", "\x85", "١", "１", "0x", "p", "d", "1_0", "e+", "e-", "on", "ff"]
LITS = ["1e", "e5", "1.e5", ".e5", "1e+", "+.5", "-.5e-3", "1__0", "1_0.0_1", "0x1p3", "1.5E+0_0", "infinity ", "  nan", "+infinity", "-inF", "infinityx", "1d", "1f", "1.0f",
        "1" * 30 + ".0", "0." + "0" * 50 + "1", "4.9e-325", "2.4703282292062328e-324", "1.7976931348623158e308", "1.7976931348623159e308",
        "+_1", "0_0", "-0_0.0", "1.0_0", "-", "+", "", ".0", "0.", "000", "-000", "+0.0", "0e0", "1.", "nan(1)", "snan", "NaN ", "-nan", " -inf", "Inf ", " Inf"]
random.seed(2)
for _ in range(400):
    s = random.choice(LITS) if random.random() < 0.3 else "".join(random.choice(ATOMS) for _ in range(random.randint(1, 4)))
    for name in ["e_int", "e_float", "e_bool"]:
        add("ui-event", '{"event":"%s","payload":{"v":%s}}' % (name, json.dumps(s)))
    if random.random() < 0.3:
        num = random.choice(["0", "1", "-0", "2", "1.0", "0.0", "-0.0", "1e0", "0e5", "1.5", "-1", "1E0", "10e-1", "0.1e1", "100e-2", "1.0000000000000002", "0.9999999999999999", "NaN", "-Infinity"])
        for name in ["e_int", "e_float", "e_bool"]:
            add("ui-event", '{"event":"%s","payload":{"v":%s}}' % (name, num))

sys.stdout.write("[\n" + ",\n".join(json.dumps(row, separators=(",", ":")) for row in out) + "\n]\n")
