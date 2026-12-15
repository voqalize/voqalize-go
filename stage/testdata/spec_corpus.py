"""Writes spec_corpus.json: Stage Spec texts and what the pinned Python SDK
makes of each (load_spec over the text): its canonical form and sha256, or
the errors pydantic reports (loc, type, msg).

Run with the parity venv's Python (-I), from anywhere:
    parity/.venv/bin/python -I stage/testdata/spec_corpus.py > stage/testdata/spec_corpus.json
The Go test TestSpecCorpus reads it; TestSpecCorpusIsCurrent re-runs this
script when PARITY_PYTHON is set.
"""

import json
import sys
from typing import Any

from pydantic import ValidationError

from voqalize.sdk.stage import load_spec

BASE: dict[str, Any] = {"stage": 1, "id": "shop"}
SHOW = {
    "id": "core.show",
    "verb": "show",
    "class": "look",
    "args": [{"name": "target", "doc": 'A heading, as the page writes it: "Rooms".'}],
    "say": "{show: Heading} scrolls to it.",
}
FILTER = {
    "id": "shop.filter",
    "class": "reversible",
    "args": [
        {"name": "category_path"},
        {"name": "color", "type": "array", "optional": True},
        {"name": "sort", "enum": ["price_asc", "price_desc"], "optional": True},
        {"name": "qty", "type": "integer", "default": 1},
    ],
    "claims": ["filtering the * listing"],
    "objects": ["filter", "filtro"],
    "doc": "Filter a listing.",
    "notes": ["Dev call 1: why it is so."],
}
SPEC = {
    "$schema": "stage.schema.json",
    **BASE,
    "languages": ["en", "es"],
    "moves": [SHOW, FILTER, {"id": "shop.checkout", "class": "confirmed"}],
}
PRICES = {
    "name": "magento.prices",
    "major": 1,
    "side": "page",
    "class": "look",
    "args": [{"name": "paths", "type": "array"}],
    "output": [{"name": "path"}, {"name": "price", "type": "number"}],
    "egress": ["https://www.cannonhome.cl"],
    "deadline_ms": 3000,
}
CART = {"id": "cart", "fields": [{"name": "count", "type": "integer"}, {"name": "secret", "private": True}, {"name": "items", "type": "array", "fields": [{"name": "path"}]}]}


def spec(**more: Any) -> dict[str, Any]:
    return {**BASE, **more}


def move(**more: Any) -> dict[str, Any]:
    return spec(moves=[{"id": "a.b", "class": "look", **more}])


def arg(**more: Any) -> dict[str, Any]:
    return move(args=[{"name": "x", **more}])


def window(v: Any) -> dict[str, Any]:
    return spec(slices=[{"id": "c", "fields": [{"name": "a"}], "window": v}])


def field(**more: Any) -> dict[str, Any]:
    return spec(slices=[{"id": "c", "fields": [{"name": "a", **more}]}])


def event(**more: Any) -> dict[str, Any]:
    return spec(slices=[CART], events=[{"id": "cart.changed", "slice": "cart", **more}])


def plugin(**more: Any) -> dict[str, Any]:
    return spec(plugins=[{**PRICES, **more}])


DOCS: list[Any] = [
    SPEC,
    spec(),
    spec(**{"$schema": "elsewhere.json"}),
    spec(**{"$schema": None}),
    spec(**{"$schema": ""}),
    spec(**{"$schema": 5}),
    spec(schema_="x"),
    spec(schema_="x", **{"$schema": "y"}),
    spec(kits=[{"id": "commerce", "major": 1}]),
    spec(kits=[{"id": "watch", "major": 1}]),
    spec(kits=[{"id": "commerce", "major": 1}, {"id": "watch", "major": 1}]),
    spec(kits=[{"id": "commerce", "major": 1, "moves": ["commerce.sort"]}]),
    spec(kits=[{"id": "commerce", "major": 1, "moves": []}]),
    spec(kits=[{"id": "commerce", "major": 1, "moves": []}, {"id": "commerce", "major": 1}]),
    spec(kits=[{"id": "bank", "major": 1}]),
    spec(kits=[{"id": "commerce", "major": 2}]),
    spec(kits=[{"id": "commerce", "major": 1, "moves": ["commerce.teleport", "commerce.fly"]}]),
    spec(kits=[{"id": "commerce", "major": 1, "events": {"nope.x": {"react": "note"}}}]),
    spec(kits=[{"id": "commerce", "major": 1}], moves=[{"id": "commerce.sort", "verb": "sort", "class": "look"}]),
    spec(kits=[{"id": "commerce", "major": 1}], moves=[{"id": "shop.sort", "verb": "sort", "class": "reversible"}]),
    spec(kits=[{"id": "commerce", "major": 1}], moves={}),
    spec(kits=[{"id": "commerce", "major": 1}], moves=""),
    spec(kits=[{"id": "commerce", "major": 1}], moves=None),
    spec(kits=[{"id": "commerce", "major": 1}], slices=5),
    spec(kits=[{"id": "commerce", "major": 1, "cls": 1}]),
    spec(kits=[{"id": "commerce", "major": "1"}]),
    spec(kits=[{"id": "commerce", "major": "x"}]),
    spec(kits=[{"id": "commerce", "major": True}]),
    spec(kits=[]),
    spec(kits=None),
    spec(kits=""),
    spec(kits="commerce"),
    spec(kits={"id": "commerce"}),
    spec(kits=5),
    spec(kits=True),
    spec(kits=0),
    spec(kits=[{"id": "watch", "major": 1, "events": {"view.changed": {"react": "speak", "ask": "Help with {label}"}}}]),
    spec(kits=[{"id": "watch", "major": 1, "events": {"view.changed": {"react": "speak", "ask": "Help with {nope}"}}}]),
    spec(kits=[{"id": "watch", "major": 1, "events": {"view.changed": {"react": "speak"}}}]),
    spec(kits=[{"id": "watch", "major": 1, "events": {"view.changed": {"react": "loud"}}}]),
    spec(kits=[{"id": "watch", "major": 1, "events": {"view.changed": {"react": "silent", "ask": "x"}}}]),
    spec(kits=[{"id": "watch", "major": 1, "events": []}]),
    spec(kits=[{"id": "commerce", "major": 1, "moves": ["commerce.cart_add"]}], moves=[{"id": "commerce.cart_add", "class": "confirmed", "args": [{"name": "path", "doc": "The item's path; it is opened first when it is not in front."}, {"name": "qty", "type": "integer", "default": True}], "claims": ["adding * to your cart", "agrego * al carro", "agregando * al carro"], "objects": ["cart", "carro", "carrito"], "doc": "Add an item to the cart, once the visitor said yes. Never the checkout."}]),
    spec(kits=[{"id": "commerce", "major": 1, "moves": ["commerce.cart_add"]}], moves=[{"id": "commerce.cart_add", "class": "confirmed", "args": [{"name": "path", "doc": "The item's path; it is opened first when it is not in front."}, {"name": "qty", "type": "integer", "default": 1.0}], "claims": ["adding * to your cart", "agrego * al carro", "agregando * al carro"], "objects": ["cart", "carro", "carrito"], "doc": "Add an item to the cart, once the visitor said yes. Never the checkout."}]),
    spec(kits=[{"id": "commerce", "major": 1, "moves": ["commerce.cart_add"]}], moves=[{"id": "commerce.cart_add", "class": "confirmed", "args": [{"name": "path"}, {"name": "qty", "type": "integer", "default": 2}]}]),
    spec(kits=[{"id": "commerce", "major": 1}], moves=[{"id": "commerce.sort", "verb": "Sort", "class": "reversible"}]),
    spec(kits=[{"id": "commerce", "major": 1}], moves=[5, {"id": "x.y", "class": "look"}]),
    # moves
    move(verb="Show"), move(verb="s"), move(verb="show_it"), move(verb="show2"), move(verb="core.show"),
    move(verb="averyveryverylongverb"), move(verb=""), move(verb=None), move(verb=5), move(verb=True),
    move(verb="name"), move(verb="function"), move(verb="arguments"), move(verb="parameters"),
    move(verb="show", args=[{"name": x} for x in "abcde"]),
    move(args=[{"name": x} for x in "abcde"]),
    move(args=[{"name": x} for x in "abcdefghijklm"]),
    move(verb="show", args=[{"name": "a", "type": "array"}]),
    move(args=[{"name": "a"}, {"name": "a"}]),
    move(verb="add", **{"class": "confirmed"}),
    move(**{"class": "commit"}), move(**{"class": "Look"}), move(**{"class": " look"}), move(**{"class": 5}),
    move(surprise=1), move(Id="x"),
    spec(moves=[{"id": "a.b", "cls": "look"}]),
    spec(moves=[{"id": "a.b", "cls": "look", "class": "navigate"}]),
    spec(moves=[{"id": "a.b"}]),
    spec(moves=[{"id": "A.b", "class": "look"}]),
    spec(moves=[{"id": "a..b", "class": "look"}]),
    spec(moves=[{"id": "a.b\n", "class": "look"}]),
    move(claims=["opening the * calendar"]), move(claims=["*"]), move(claims=["opening *"]), move(claims=[""]),
    move(objects=["room"]), move(objects=["..."]), move(objects=[""]),
    move(claims="ab"), move(claims={"ab": 1}), move(claims=None), move(claims=[1]), move(claims=[]),
    spec(moves=[SHOW, SHOW]),
    spec(moves=[SHOW, {**SHOW, "id": "core.show2"}]),
    spec(moves=[SHOW, {"id": "core.show", "class": "look"}]),
    spec(moves=[{**SHOW, "verb": "Show"}, {**SHOW, "id": "x.y", "verb": "name"}], slices=[{"id": "X", "fields": []}]),
    spec(moves=None), spec(moves=5), spec(languages="en"), spec(languages=["en", 5]),
    # args
    arg(optional="true"), arg(optional=1), arg(optional="yes"), arg(optional="TRUE"), arg(optional="off"),
    arg(optional=2), arg(optional=1.0), arg(optional=0.0), arg(optional=1.5), arg(optional=None),
    arg(optional=" true "), arg(optional=""), arg(optional=[]),
    arg(doc=5), arg(doc=None), arg(doc="x"), arg(doc="Tamaño — ñ 日本   \x7f \x01"),
    arg(default=1), arg(default=1.0), arg(default=True), arg(default=False), arg(default=0), arg(default="1"),
    arg(default=[1]), arg(default={}), arg(default=1e400), arg(default=-1e400), arg(default=float("nan")),
    arg(default=-0.0), arg(default=1.5e300), arg(default=1e16), arg(default=1e-7), arg(default=0.1),
    arg(default=123456789.125), arg(default=""),
    arg(default="x", optional=True), arg(default=None, optional=True),
    arg(type="integer", enum=["1"]), arg(enum=[]), arg(enum=None), arg(items=None), arg(items={}),
    arg(type="array", items={"type": "integer"}), arg(items={"type": "integer"}),
    arg(type="array", items={"type": "integer", "x": 1}), arg(type="array", items={"enum": ["a"]}),
    arg(type="array", items={"type": "array"}), arg(type="object"), arg(type="String"),
    arg(name="from"), arg(name="X"), arg(name="a b"), arg(name=""),
    # slices and fields
    window("5"), window(" 5 "), window("5.0"), window("5.00"), window("5."), window(".5"), window("5.5"),
    window("+5"), window("-5"), window("0x5"), window("1_0"), window("1__0"), window("_1"), window("1_"),
    window("５"), window("٥"), window(" 5"), window("　5"), window("\x1c5"), window("5e0"),
    window("5_0.0"), window("05"), window("-0"), window(5.0), window(5.5), window(True), window(False),
    window(None), window(1e300), window(float("nan")), window(float("inf")), window(10**30), window(0),
    window(1), window(100), window(101), window(20), window([]),
    field(type="object"), field(type="object", fields=[]), field(type="object", fields=[{"name": "b"}]),
    field(type="array", fields=[{"name": "b"}]), field(type="string", fields=[{"name": "b"}]),
    field(type="array", fields=[{"name": "b"}], items={"type": "integer"}), field(items={"type": "integer"}),
    field(type="integer", enum=["a"]), field(type="object", fields=[{"name": "b"}, {"name": "b"}]),
    field(type="object", fields=[{"name": "b", "type": "object"}]), field(private="yes"),
    spec(slices=[{"id": "c", "fields": [{"name": "a"}, {"name": "a"}]}]),
    spec(slices=[{"id": "c", "fields": []}]), spec(slices=[{"id": "c"}]),
    spec(slices=[{"id": "c", "fields": [{"name": "a"}]}, {"id": "c", "fields": [{"name": "b"}]}]),
    # events
    event(), event(op="set"), event(op="Merge"), event(op=None), event(note="{by} changed the cart: {count} items"),
    event(note="{by} saw {secret}"), event(note="{by} saw {items}"), event(note="{by} saw {nope}"),
    event(note="{{count}} and {Count}"), event(note="{by{}}"), event(note="{count{nope}}"), event(note="{count{items}}"),
    event(react="speak", ask="{by{count}}"), event(react="speak"), event(react="speak", ask="  "),
    event(react="speak", ask="Offer help with {count}"), event(react="silent", ask="x"), event(ask="x"),
    event(react="loud"), spec(events=[{"id": "e.x", "slice": "nope"}]),
    spec(slices=[CART], events=[{"id": "e.x", "slice": "cart"}, {"id": "e.x", "slice": "cart"}]),
    spec(slices=[{"id": "v", "fields": [{"name": "p", "private": True}]}], events=[{"id": "e.x", "slice": "v", "note": "{p}"}]),
    # plugins
    plugin(), plugin(**{"class": "confirmed"}), plugin(side="brain", egress=[], deadline_ms=20),
    plugin(side="brain", egress=[], **{"class": "reversible"}), plugin(side="brain", deadline_ms=20),
    plugin(deadline_ms=9000), plugin(side="brain", egress=[], deadline_ms=50),
    plugin(egress=["http://www.cannonhome.cl"]), plugin(egress=["https://www.cannonhome.cl/graphql"]),
    plugin(egress=["https://a.b:8080"]), plugin(egress=["https://a.b:٨٠"]), plugin(egress=["https://a.b\n"]),
    plugin(deadline_ms="5"), plugin(deadline_ms=5.0), plugin(deadline_ms=0), plugin(deadline_ms=5000),
    plugin(major="2"), plugin(major=9.2e18), plugin(major=-1.0), plugin(cls="look", **{"class": "look"}),
    plugin(side="cloud"), plugin(pii="no"), plugin(pii=True),
    spec(plugins=[PRICES, PRICES]),
    {k: v for k, v in PRICES.items() if k != "deadline_ms"} | {"stage": 1},
    # the document
    {**BASE, "stage": "1"}, {**BASE, "stage": 1.0}, {**BASE, "stage": True}, {**BASE, "stage": 2},
    {**BASE, "stage": None}, {"id": "shop"}, {"stage": 1}, {**BASE, "id": 5}, {**BASE, "id": "x\n"},
    {**BASE, "id": "Shop"}, [], 5, "x", None,
]

TEXTS: list[str] = [
    '{"stage":1,"id":"shop","id":"other"}',
    '{"stage":1,"id":"sh\\ud800op"}',
    '{"stage":1,"id":"shop","languages":["\\udc00"]}',
    '{"stage":1,"id":"shop","languages":["\\ud83d\\ude00"]}',
    '{"stage":1,"id":"shop"} ',
    '{"stage":1,"id":"shop",}',
    '{"stage":1,"id":"shop","languages":["a\\u0000"]}',
    '{"stage":1,"id":"shop","moves":[{"id":"a.b","class":"look","args":[{"name":"x","default":-0}]}]}',
    '{"stage":1,"id":"shop","moves":[{"id":"a.b","class":"look","args":[{"name":"x","default":1E2}]}]}',
    '{"stage":1,"id":"shop","moves":[{"id":"a.b","class":"look","args":[{"name":"x","default":1.50}]}]}',
    '{"stage":1,"id":"shop","moves":[{"id":"a.b","class":"look","args":[{"name":"x","default":-Infinity}]}]}',
    '{"stage":1,"id":"shop","slices":[{"id":"c","fields":[{"name":"a"}],"window":2E1}]}',
    '{"stage":1,"id":"shop","moves":[{"id":"a.b","class":"look","claims":["a"],"claims":[]}]}',
    '{"stage":1,"id":"shop"}{}',
    '',
]


def result(text: str) -> dict[str, Any]:
    try:
        s = load_spec(text) if text.lstrip().startswith("{") else None
    except ValidationError as e:
        return {
            "errors": [
                {"loc": [str(x) for x in err["loc"]], "type": err["type"], "msg": err["msg"]}
                for err in e.errors()
            ]
        }
    except Exception as e:  # noqa: BLE001 - Python refuses with another error
        return {"exception": type(e).__name__}
    if s is None:
        return {"exception": "not a JSON object (Python reads it as a path)"}
    return {"canonical": s.canonical(), "sha256": s.sha256}


cases = [json.dumps(d, ensure_ascii=False, allow_nan=True) for d in DOCS] + TEXTS
out = [{"text": t, "python": result(t)} for t in cases]
sys.stdout.write(json.dumps(out, ensure_ascii=False, indent=1) + "\n")
