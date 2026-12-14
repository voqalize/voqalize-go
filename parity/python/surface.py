"""Write parity/surface/python.json: the public surface of the pinned Python SDK.

Reads the *installed* voqalize-agent-sdk (the version in parity/PIN) by runtime
introspection and writes one item per public module, class, member, function,
constant, enum value, CLI command and CLI flag, in the schema of
parity/CONTRACT.md ("Surface JSON"). The output is deterministic: no memory
addresses, no hash-ordered sets, items sorted by id.

    parity/.venv/bin/python parity/python/surface.py            # writes the file
    parity/.venv/bin/python parity/python/surface.py --check    # exit 1 if stale

What counts as public is the contract's "What Python counts as public":
`__all__`, plus documented names (DOCUMENTED), plus everything reachable from a
listed item (the fixed-point walk in `reachable`), plus protocol dunders and
VoiceCore's provider-layer hooks.
"""

from __future__ import annotations

import os

# Hermetic: the SDK reads VOQAL_*/VOQALIZE_* variables at import time (e.g.
# gemini.DEFAULT_MODEL from VOQAL_GEMINI_MODEL). Clear them before anything
# imports the SDK, so the output is the release's own defaults on any machine.
for _var in [v for v in os.environ if v.startswith("VOQAL")]:
    del os.environ[_var]

import argparse
import ast
import collections.abc
import functools
import dataclasses
import hashlib
import enum
import importlib
import importlib.metadata
import inspect
import json
import pkgutil
import re
import sys
import textwrap
import types
import typing
from collections.abc import Mapping
from pathlib import Path, PurePath
from typing import Any

HERE = Path(__file__).resolve().parent
PARITY = HERE.parent
OUT = PARITY / "surface" / "python.json"
PIN = (PARITY / "PIN").read_text().strip()
DIST, _, PINNED_VERSION = PIN.partition("==")

ROOTS = ("voqalize.sdk", "voqalize.conformance")

# The modules the contract names; the walk must find every one of them.
REQUIRED_MODULES = (
    "voqalize.sdk",
    "voqalize.sdk.wire",
    "voqalize.sdk.stage",
    "voqalize.sdk.voice",
    "voqalize.sdk.gemini",
    "voqalize.sdk.openai",
    "voqalize.sdk.litellm",
    "voqalize.sdk.gemini_interactions",
    "voqalize.sdk.actions",
    "voqalize.sdk.app_events",
    "voqalize.sdk.events",
    "voqalize.sdk.session",
    "voqalize.sdk.brain",
    "voqalize.conformance",
)

# The two command lines: (id root, module whose main() builds the parser).
CLIS = (
    ("voqalize", "voqalize.sdk.cli"),
    ("python -m voqalize.conformance", "voqalize.conformance.__main__"),
)

ADDRESS = re.compile(r" at 0x[0-9a-fA-F]+")
QUOTED = re.compile(r"('(?:[^'\\]|\\.)*'|\"(?:[^\"\\]|\\.)*\")")
QUALIFIED = re.compile(r"\b(?:[A-Za-z_]\w*\.)+([A-Za-z_]\w*)")


def fail(msg: str) -> typing.NoReturn:
    print(f"surface.py: {msg}", file=sys.stderr)
    raise SystemExit(1)


# ─── Text normalization ───────────────────────────────────────────────────────


def strip_qualifiers(text: str) -> str:
    """`typing.Optional[voqalize.sdk.wire.frames.Config]` -> `Optional[Config]`,
    leaving quoted string literals alone, so annotations read the same whether
    the module used `from __future__ import annotations` or not."""
    parts = QUOTED.split(text)
    for i in range(0, len(parts), 2):
        parts[i] = QUALIFIED.sub(r"\1", parts[i])
        parts[i] = re.sub(r"\bNoneType\b", "None", parts[i])
    return "".join(parts)


# Every annotation object rendered, after resolution: the reachability walk
# (see `reachable`) reads SDK classes and type aliases out of these.
SEEN_ANNOTATIONS: list[Any] = []


def namespace_of(obj: Any) -> tuple[dict[str, Any], dict[str, Any]]:
    """(globals, locals) to resolve `obj`'s string annotations in: its module,
    plus the PEP 695 type parameters of it and its owning class."""
    fn = inspect.unwrap(obj) if callable(obj) else obj
    module = sys.modules.get(getattr(fn, "__module__", None) or "")
    globalns = dict(getattr(fn, "__globals__", None) or (vars(module) if module else {}))
    localns: dict[str, Any] = {}
    owner = getattr(fn, "__qualname__", "").rpartition(".")[0]
    if module is not None and owner:
        holder: Any = module
        for part in owner.split("."):
            holder = getattr(holder, part, None)
        if isinstance(holder, type):
            localns.update({p.__name__: p for p in getattr(holder, "__type_params__", ())})
            localns.setdefault(holder.__name__, holder)
    localns.update({p.__name__: p for p in getattr(fn, "__type_params__", ()) or ()})
    if isinstance(fn, type):
        localns.setdefault(fn.__name__, fn)
    return globalns, localns


def resolve(ann: Any, ns: tuple[dict[str, Any], dict[str, Any]] | None) -> Any:
    """`ann` with string and ForwardRef parts evaluated in `ns`, at any depth
    (`Callable[['Emitter'], X]` included). Unresolvable parts stay as written."""
    if ns is None:
        return ann
    globalns, localns = ns
    if isinstance(ann, str):
        ann = typing.ForwardRef(ann)
    try:
        return typing._eval_type(ann, globalns, localns)  # noqa: SLF001
    except Exception:
        return ann


def literal_text(value: Any) -> str:
    """A constraint's value: strings as JSON strings, everything else as Python."""
    if isinstance(value, str):
        return json.dumps(value, ensure_ascii=False)
    if isinstance(value, float | int) and not isinstance(value, bool):
        return repr(value)
    return py_repr(value)


def constraints_text(metadata: Any) -> str:
    """Field constraints (`Field(pattern=..., ge=1)`, `annotated_types.Ge`) as
    `[ge=1, pattern="^x$"]`, sorted by name; "" when there are none."""
    found: dict[str, str] = {}
    for meta in metadata or ():
        if dataclasses.is_dataclass(meta) and type(meta).__module__ == "annotated_types":
            for f in dataclasses.fields(meta):
                found[f.name] = literal_text(getattr(meta, f.name))
        elif type(meta).__name__ == "_PydanticGeneralMetadata":
            for k, v in vars(meta).items():
                found[k] = literal_text(v)
        elif hasattr(meta, "metadata") and type(meta).__name__ == "FieldInfo":
            inner = constraints_text(meta.metadata)
            if inner:
                found["field"] = inner
        else:
            found[type(meta).__name__] = strip_qualifiers(ADDRESS.sub("", repr(meta)))
    if not found:
        return ""
    return "[" + ", ".join(f"{k}={found[k]}" for k in sorted(found)) + "]"


def needs_render(ann: Any, depth: int = 0) -> bool:
    """Whether `repr(ann)` would be wrong or unreadable: it holds a ForwardRef
    (`ForwardRef('dict[str, Reaction]')`), pydantic metadata (`Annotated[str,
    _PydanticGeneralMetadata(...)]`) or a Callable whose arguments were
    resolved (repr loses the argument list's brackets)."""
    if depth > 30:
        return False
    if isinstance(ann, typing.ForwardRef | str):
        return True
    origin = typing.get_origin(ann)
    if origin is typing.Annotated or origin is collections.abc.Callable:
        return True
    if origin is typing.Literal:
        return False
    args = typing.get_args(ann)
    return any(needs_render(a, depth + 1) for a in args if not isinstance(a, list)) or any(
        needs_render(x, depth + 1) for a in args if isinstance(a, list) for x in a
    )


def render_type(ann: Any) -> str:
    """A resolved annotation as text, written out by hand where repr fails."""
    if not needs_render(ann):
        if ann is None or ann is type(None):
            return "None"
        if isinstance(ann, type) and not isinstance(ann, types.GenericAlias):
            return "Path" if issubclass(ann, PurePath) else ann.__qualname__
        return repr(ann)
    if isinstance(ann, typing.ForwardRef):
        return ann.__forward_arg__
    if isinstance(ann, str):
        return ann
    origin = typing.get_origin(ann)
    args = typing.get_args(ann)
    if origin is typing.Annotated:
        base, *meta = args
        cons = constraints_text(meta)
        return render_type(base) + (f" {cons}" if cons else "")
    if origin is collections.abc.Callable:
        params, ret = args
        head = "..." if params is Ellipsis else "[" + ", ".join(render_type(a) for a in params) + "]"
        return f"Callable[{head}, {render_type(ret)}]"
    if origin is types.UnionType:
        return " | ".join(render_type(a) for a in args)
    if origin is typing.Union:
        if len(args) == 2 and type(None) in args:
            return f"Optional[{render_type(next(a for a in args if a is not type(None)))}]"
        return f"Union[{', '.join(render_type(a) for a in args)}]"
    name = repr(ann).partition("[")[0]
    return f"{name}[{', '.join('()' if a == () else render_type(a) for a in args)}]"


def dequote_source(text: str) -> str:
    """Annotation source text with quoted forward refs unquoted:
    `Callable[['RawCue'], 'RawCue | None']` -> `Callable[[RawCue], RawCue | None]`."""
    try:
        tree = ast.parse(text, mode="eval")
    except SyntaxError:
        return text

    class Unquote(ast.NodeTransformer):
        def visit_Constant(self, node: ast.Constant) -> Any:
            if isinstance(node.value, str):
                try:
                    return self.visit(ast.parse(node.value, mode="eval").body)
                except SyntaxError:
                    return node
            return node

    # Literal['a', 'b'] keeps its strings: they are values, not names.
    class Walk(Unquote):
        def visit_Subscript(self, node: ast.Subscript) -> Any:
            if ast.unparse(node.value).rpartition(".")[2] == "Literal":
                return node
            return self.generic_visit(node)

    return ast.unparse(Walk().visit(tree))


def annotation_text(ann: Any, ns: tuple[dict[str, Any], dict[str, Any]] | None = None) -> str:
    """An annotation as text. Source strings (PEP 563 modules) keep the names
    the author wrote, with quoted forward refs unquoted; runtime objects are
    resolved in `ns` and rendered. Either way the resolved object is recorded
    for the reachability walk."""
    if ann is inspect.Parameter.empty or ann is inspect.Signature.empty:
        return ""
    resolved = resolve(ann, ns)
    SEEN_ANNOTATIONS.append(resolved)
    if isinstance(ann, str):
        text = dequote_source(ann)
    else:
        text = render_type(resolved)
    return strip_qualifiers(ADDRESS.sub("", text))


_NOT_DATA = object()


def is_jsonable(value: Any) -> bool:
    if value is None or isinstance(value, bool | int | float | str):
        return not (isinstance(value, float) and value != value)
    if isinstance(value, list | tuple | set | frozenset):
        return all(is_jsonable(v) for v in value)
    if isinstance(value, dict):
        return all(isinstance(k, str) and is_jsonable(v) for k, v in value.items())
    return False


def json_value(value: Any) -> Any:
    """A JSON-ready copy: enum members as their values, sets sorted."""
    if isinstance(value, enum.Enum):
        return json_value(value.value)
    if isinstance(value, set | frozenset):
        return sorted((json_value(v) for v in value), key=lambda v: json.dumps(v, sort_keys=True))
    if isinstance(value, list | tuple):
        return [json_value(v) for v in value]
    if isinstance(value, Mapping):
        out = {}
        for k, v in value.items():
            k = k.value if isinstance(k, enum.Enum) else k
            if not isinstance(k, str):
                return _NOT_DATA
            out[k] = json_value(v)
        return out
    return value


def value_text(value: Any) -> str | None:
    """A constant's literal value: JSON text when it is plain data, else its
    Python rendering when that is all literals. None when it is neither, or
    when it names a place on this machine (a path into the venv)."""
    if isinstance(value, PurePath):
        return None
    plain = json_value(value)
    if is_jsonable(plain):
        text = json.dumps(plain, ensure_ascii=False, sort_keys=True)
    else:
        text = py_repr(value)
        if "<" in text:
            return None
    if sys.prefix in text or str(Path.home()) in text:
        return None
    return text


def py_repr(value: Any) -> str:
    """A Python-literal rendering for defaults, stable across runs."""
    if isinstance(value, enum.Enum):
        return f"{type(value).__name__}.{value.name}"
    if isinstance(value, frozenset | set):
        inner = ", ".join(sorted(py_repr(v) for v in value))
        name = type(value).__name__
        return f"{name}()" if not value else (f"{name}({{{inner}}})" if name == "frozenset" else f"{{{inner}}}")
    if isinstance(value, tuple):
        inner = ", ".join(py_repr(v) for v in value)
        return f"({inner},)" if len(value) == 1 else f"({inner})"
    if isinstance(value, list):
        return "[" + ", ".join(py_repr(v) for v in value) + "]"
    if isinstance(value, Mapping):
        return "{" + ", ".join(f"{py_repr(k)}: {py_repr(v)}" for k, v in value.items()) + "}"
    if is_pydantic_model(type(value)):
        # Only the fields the SDK set: a third-party model's other fields are
        # that library's defaults and change with its version.
        inner = ", ".join(
            f"{k}={py_repr(getattr(value, k))}" for k in type(value).model_fields if k in value.model_fields_set
        )
        return f"{type(value).__qualname__}({inner})"
    if dataclasses.is_dataclass(value) and not isinstance(value, type):
        inner = ", ".join(f"{f.name}={py_repr(getattr(value, f.name))}" for f in dataclasses.fields(value) if f.repr)
        return f"{type(value).__qualname__}({inner})"
    if isinstance(value, type):
        return value.__qualname__
    if callable(value) and hasattr(value, "__qualname__"):
        return f"<{type(value).__name__} {value.__qualname__}>"
    return strip_qualifiers(ADDRESS.sub("", repr(value)))


def default_text(default: Any) -> str:
    if default is dataclasses.MISSING or default is inspect.Parameter.empty:
        return ""
    return py_repr(default)


def signature_text(fn: Any) -> str:
    """`(self, a: int, *, b: str = 'x') -> None`, built param by param."""
    try:
        sig = inspect.signature(fn)
    except (TypeError, ValueError):
        return ""
    ns = namespace_of(fn)
    out: list[str] = []
    saw_kwonly_marker = False
    params = list(sig.parameters.values())
    for i, p in enumerate(params):
        if p.kind is p.KEYWORD_ONLY and not saw_kwonly_marker:
            out.append("*")
            saw_kwonly_marker = True
        if p.kind is p.VAR_POSITIONAL:
            saw_kwonly_marker = True
        prefix = {p.VAR_POSITIONAL: "*", p.VAR_KEYWORD: "**"}.get(p.kind, "")
        text = prefix + p.name
        ann = annotation_text(p.annotation, ns)
        if ann:
            text += f": {ann}"
        if p.default is not p.empty:
            text += (" = " if ann else "=") + default_text(p.default)
        out.append(text)
        nxt = params[i + 1] if i + 1 < len(params) else None
        if p.kind is p.POSITIONAL_ONLY and (nxt is None or nxt.kind is not p.POSITIONAL_ONLY):
            out.append("/")
    ret = annotation_text(sig.return_annotation, ns)
    return f"({', '.join(out)})" + (f" -> {ret}" if ret else "")


def function_prefix(fn: Any) -> str:
    if inspect.iscoroutinefunction(fn):
        return "async "
    if inspect.isasyncgenfunction(fn):
        return "async_generator "
    if inspect.isgeneratorfunction(fn):
        return "generator "
    return ""


def first_sentence(text: str | None) -> str:
    if not text:
        return ""
    text = " ".join(text.split())
    m = re.search(r"(?<=[.!?])\s", text)
    return text[: m.start()] if m else text


# ─── Classification ───────────────────────────────────────────────────────────


def is_sdk(obj: Any) -> bool:
    return (getattr(obj, "__module__", None) or "").startswith("voqalize.")


def is_pydantic_model(cls: type) -> bool:
    try:
        from pydantic import BaseModel
    except ImportError:  # pragma: no cover
        return False
    return isinstance(cls, type) and issubclass(cls, BaseModel)


def is_protocol(cls: type) -> bool:
    return bool(getattr(cls, "_is_protocol", False))


def is_typing_construct(obj: Any) -> bool:
    if isinstance(obj, typing.TypeVar | typing.ParamSpec | typing.TypeVarTuple | typing.TypeAliasType):
        return True
    if isinstance(obj, types.UnionType | types.GenericAlias):
        return True
    return type(obj).__module__ in ("typing", "typing_extensions") and not isinstance(obj, type)


def class_kind(cls: type) -> str:
    if issubclass(cls, enum.Enum):
        return "enum"
    if issubclass(cls, BaseException):
        return "exception"
    if is_protocol(cls):
        return "interface"
    return "class"


def is_constant_name(name: str) -> bool:
    return name.isupper() or bool(re.fullmatch(r"[A-Z][A-Z0-9_]*", name))


# ─── Item collection ──────────────────────────────────────────────────────────


class Surface:
    def __init__(self) -> None:
        self.items: dict[str, dict[str, Any]] = {}
        self.objects: dict[str, Any] = {}  # id -> the class/function/alias it lists

    def add(self, id: str, kind: str, parent: str | None, signature: str = "", value: str | None = None) -> None:
        if id in self.items:
            fail(f"duplicate id {id!r}")
        item: dict[str, Any] = {"id": id, "kind": kind, "parent": parent, "signature": signature}
        if value is not None:
            item["value"] = value
        self.items[id] = item


def walk_modules() -> list[str]:
    names: set[str] = set()
    for root in ROOTS:
        pkg = importlib.import_module(root)
        names.add(root)
        for info in pkgutil.walk_packages(pkg.__path__, root + "."):
            if any(part.startswith("_") for part in info.name.split(".")):
                continue
            names.add(info.name)
    for name in names:
        importlib.import_module(name)  # extras must be installed: fail loudly otherwise
    missing = [m for m in REQUIRED_MODULES if m not in names]
    if missing:
        fail(f"required modules not found by the walk: {missing}")
    return sorted(names)


def defined_names(module: types.ModuleType) -> list[str]:
    """Top-level names a module binds itself (not by import), from its source."""
    tree = ast.parse(inspect.getsource(module))
    found: list[str] = []

    def targets(node: ast.AST) -> list[str]:
        if isinstance(node, ast.Name):
            return [node.id]
        if isinstance(node, ast.Tuple | ast.List):
            return [n for elt in node.elts for n in targets(elt)]
        return []

    def visit(body: list[ast.stmt]) -> None:
        for node in body:
            if isinstance(node, ast.ClassDef | ast.FunctionDef | ast.AsyncFunctionDef):
                found.append(node.name)
            elif isinstance(node, ast.Assign):
                for t in node.targets:
                    found.extend(targets(t))
            elif isinstance(node, ast.AnnAssign | ast.AugAssign):
                found.extend(targets(node.target))
            elif isinstance(node, ast.TypeAlias):
                found.extend(targets(node.name))
            elif isinstance(node, ast.If):
                visit(node.body)
                visit(node.orelse)
            elif isinstance(node, ast.Try):
                visit(node.body)
                for h in node.handlers:
                    visit(h.body)
                visit(node.orelse)
                visit(node.finalbody)

    visit(tree.body)
    return sorted({n for n in found if not n.startswith("_") and hasattr(module, n)})


def public_names(module: types.ModuleType) -> list[str]:
    exported = getattr(module, "__all__", None)
    if exported is not None:
        missing = [n for n in exported if not hasattr(module, n)]
        if missing:
            fail(f"{module.__name__}.__all__ names missing attributes: {missing}")
        return sorted(set(exported))
    return defined_names(module)


def export_key(name: str, obj: Any) -> tuple[Any, ...]:
    """Two exports are the same API item when they are the same object under
    the same name. (A class bound under a second name is its own item, a
    `type` alias of the first.)"""
    return (name, id(obj))


def path_rank(path: str) -> tuple[int, int, str]:
    return (path.count("."), len(path), path)


# ─── Classes ──────────────────────────────────────────────────────────────────


def sdk_mro(cls: type) -> list[type]:
    """The class and its SDK bases, nearest first. Stdlib, pydantic, typing and
    Enum bases contribute nothing: their members are not this SDK's surface."""
    return [c for c in cls.__mro__ if is_sdk(c)]


def init_attributes(cls: type) -> dict[str, str]:
    """Public `self.x = ...` bindings in the __init__ of the class and its SDK
    bases, with their annotation text when the binding has one."""
    found: dict[str, str] = {}
    for c in reversed(sdk_mro(cls)):
        init = c.__dict__.get("__init__")
        if init is None or not inspect.isfunction(init) or not is_sdk(init):
            continue
        try:
            src = textwrap.dedent(inspect.getsource(init))
        except (OSError, TypeError):
            continue
        ns = namespace_of(init)
        params = {
            name: annotation_text(p.annotation, ns)
            for name, p in inspect.signature(init).parameters.items()
        }
        for node in ast.walk(ast.parse(src)):
            target, ann = None, ""
            if isinstance(node, ast.AnnAssign):
                target = node.target
            elif isinstance(node, ast.Assign) and len(node.targets) == 1:
                target = node.targets[0]
            if (
                isinstance(target, ast.Attribute)
                and isinstance(target.value, ast.Name)
                and target.value.id == "self"
                and not target.attr.startswith("_")
            ):
                if isinstance(node, ast.AnnAssign):
                    ann = annotation_text(ast.unparse(node.annotation), ns)
                elif isinstance(node.value, ast.Name):
                    # `self.x = x` for a parameter x: the parameter's annotation.
                    ann = params.get(node.value.id, "")
                if ann or target.attr not in found:
                    found[target.attr] = ann
    return found


def pydantic_machinery() -> set[str]:
    try:
        from pydantic import BaseModel
    except ImportError:  # pragma: no cover
        return set()
    return set(dir(BaseModel))


PYDANTIC_NAMES = pydantic_machinery()

from pydantic_core import PydanticUndefined  # noqa: E402  (pydantic is a core SDK dependency)


def field_signature(type_text: str, default: Any, factory: Any, constraints: str = "") -> str:
    text = type_text + (f" {constraints}" if constraints else "")
    if default is not dataclasses.MISSING and default is not inspect.Parameter.empty:
        return f"{text} = {py_repr(default)}"
    if factory is not None and factory is not dataclasses.MISSING:
        try:
            made = py_repr(factory())
        except Exception:
            made = f"{getattr(factory, '__qualname__', '?')}()"
        return f"{text} = {made} (factory)"
    return text


# model_config keys that change what a model accepts or how it behaves, in the
# order they are written into a class's `value`.
MODEL_CONFIG_KEYS = (
    "extra",
    "frozen",
    "populate_by_name",
    "strict",
    "validate_assignment",
    "use_enum_values",
    "arbitrary_types_allowed",
)

# Class-level wire names: the dunder each base sets on every subclass (from the
# class name, or the `name=` class keyword). sdk/actions.py:76-85,
# sdk/app_events.py:128-131, sdk/stage/wire.py.
WIRE_NAME_ATTRS = (("__voqal_action__", "action"), ("__voqal_event__", "event"))

# Container and operator protocols: listed as members where an SDK class defines
# them (they are API: `move in moves`, `len(events)`, `usage + other`).
PROTOCOL_DUNDERS = frozenset({
    "__getitem__", "__setitem__", "__delitem__", "__contains__", "__iter__",
    "__reversed__", "__len__", "__bool__", "__next__", "__aiter__", "__anext__",
    "__add__", "__radd__", "__iadd__", "__sub__", "__rsub__", "__mul__", "__rmul__",
    "__or__", "__ror__", "__and__", "__rand__", "__call__",
    "__enter__", "__exit__", "__aenter__", "__aexit__",
})

# Text conversions an SDK class writes itself (`str(err)` is API: a message
# format). Listed only when written in SDK source, not when dataclass or
# pydantic generated them.
TEXT_DUNDERS = frozenset({"__str__", "__repr__"})


def written_in_sdk(fn: Any) -> bool:
    """A function the SDK's own source defines (not one dataclasses or
    pydantic generated with the class's module as its globals)."""
    if not (inspect.isfunction(fn) and is_sdk(fn)):
        return False
    # dataclasses wraps the __repr__ it generates in a wrapper of its own
    # (reprlib.recursive_repr), so the code object, not __module__, says where
    # a function was written.
    root = Path(importlib.import_module("voqalize").__path__[0]).resolve()
    return Path(fn.__code__.co_filename).resolve().is_relative_to(root)

# Provider-layer hooks: `_`-prefixed methods a provider layer implements, which
# the owner made Go API (exported methods of a provider interface). They are
# the methods a base class defines after a marker comment. sdk/voice.py:620-636
# ("The layer implements the methods under *The provider layer* below") and
# sdk/voice.py:1213-1290.
PROVIDER_LAYERS = {
    ("voqalize.sdk.voice", "VoiceCore"): "# ─── The provider layer",
}


@functools.cache
def provider_hooks(module: str, name: str) -> tuple[str, ...]:
    cls = getattr(importlib.import_module(module), name)
    marker = PROVIDER_LAYERS[(module, name)]
    lines, first = inspect.getsourcelines(cls)
    at = next((first + i for i, line in enumerate(lines) if line.strip().startswith(marker)), None)
    if at is None:
        fail(f"{module}.{name}: provider-layer marker {marker!r} not found")
    tree = ast.parse(textwrap.dedent("".join(lines)))
    body = tree.body[0].body  # type: ignore[attr-defined]
    hooks = [
        n.name for n in body
        if isinstance(n, ast.FunctionDef | ast.AsyncFunctionDef) and n.lineno + first - 1 > at
    ]
    if not hooks:
        fail(f"{module}.{name}: no provider hooks after the marker")
    return tuple(hooks)


@functools.cache
def provider_helpers(module: str, name: str) -> tuple[tuple[str, ...], tuple[str, ...]]:
    """What provider layers use of the layer base beyond its hooks: (the
    `_`-prefixed methods of the base its subclasses call on `self`, the
    `_`-prefixed names they import from the base's module). A provider layer is
    an SDK module defining a subclass of the base (sdk/gemini.py,
    sdk/_portable.py: `self._invoke_tool(...)`, `from .voice import _RETRY_TEXT`)."""
    base = getattr(importlib.import_module(module), name)
    hooks = set(provider_hooks(module, name))
    methods: set[str] = set()
    names: set[str] = set()
    for mod_name in sorted(m for m in sys.modules if m.startswith("voqalize.") and m != module):
        mod = sys.modules[mod_name]
        layers = [
            c for c in vars(mod).values()
            if isinstance(c, type) and c is not base and issubclass(c, base) and c.__module__ == mod_name
        ]
        if not layers:
            continue
        tree = ast.parse(inspect.getsource(mod))
        package = mod_name.rpartition(".")[0] if not hasattr(mod, "__path__") else mod_name
        for node in ast.walk(tree):
            if isinstance(node, ast.ImportFrom):
                source = node.module or ""
                if node.level:
                    source = ".".join(package.split(".")[: len(package.split(".")) - node.level + 1] + ([source] if source else []))
                if source == module:
                    names.update(a.name for a in node.names if a.name.startswith("_") and not a.name.startswith("__"))
        for cls in layers:
            for node in ast.walk(ast.parse(textwrap.dedent(inspect.getsource(cls)))):
                if (
                    isinstance(node, ast.Attribute)
                    and isinstance(node.value, ast.Name)
                    and node.value.id == "self"
                    and node.attr.startswith("_")
                    and not node.attr.startswith("__")
                    and node.attr not in hooks
                ):
                    owner = next((c for c in cls.__mro__ if node.attr in c.__dict__), None)
                    if owner is base:
                        methods.add(node.attr)
    return tuple(sorted(methods)), tuple(sorted(names))


def model_config_text(cls: type) -> str:
    cfg = cls.model_config
    parts: list[str] = []
    for key in MODEL_CONFIG_KEYS:
        v = cfg.get(key)
        if v is None or v is False:
            continue
        parts.append(key if v is True else f"{key}={json_value(v)}")
    return "; ".join(parts)


def class_value(cls: type) -> str | None:
    """`action=stage_cue; extra=forbid; populate_by_name`: the wire name an
    Action/AppEvent class serializes as, then its pydantic model_config."""
    parts: list[str] = []
    for attr, label in WIRE_NAME_ATTRS:
        if is_sdk_attr(cls, attr):
            parts.append(f"{label}={getattr(cls, attr)}")
    if is_pydantic_model(cls):
        cfg = model_config_text(cls)
        if cfg:
            parts.append(cfg)
    return "; ".join(parts) or None


def is_sdk_attr(cls: type, attr: str) -> bool:
    return any(attr in c.__dict__ for c in sdk_mro(cls))


def subclass_keywords(cls: type) -> str:
    """The class keywords an SDK base's own __init_subclass__ takes
    (`class X(Action, name="x")`): `subclass(*, name: str | None = None)`."""
    hook = cls.__dict__.get("__init_subclass__")
    if hook is None:
        return ""
    fn = hook.__func__ if isinstance(hook, classmethod) else hook
    if not inspect.isfunction(fn) or not is_sdk(fn):
        return ""
    sig = inspect.signature(fn)
    ns = namespace_of(fn)
    params = [p for p in sig.parameters.values() if p.kind is p.KEYWORD_ONLY or p.kind is p.POSITIONAL_OR_KEYWORD]
    params = [p for p in params if p.name != "cls"]
    if not params:
        return ""
    out = []
    for p in params:
        text = p.name
        ann = annotation_text(p.annotation, ns)
        if ann:
            text += f": {ann}"
        if p.default is not p.empty:
            text += (" = " if ann else "=") + default_text(p.default)
        out.append(text)
    return f"subclass(*, {', '.join(out)})"


def base_text(base: Any) -> str:
    """A base as written: `Brain`, `Generic[M, R]`, `VoiceCore[Content, Part]`."""
    if isinstance(base, type) and not isinstance(base, types.GenericAlias):
        return base.__qualname__
    origin = typing.get_origin(base)
    args = typing.get_args(base)
    if origin is None or not args:
        return strip_qualifiers(ADDRESS.sub("", repr(base)))
    SEEN_ANNOTATIONS.append(base)
    name = origin.__qualname__ if isinstance(origin, type) else repr(origin)
    parts = [
        a.__name__ if isinstance(a, typing.TypeVar | typing.ParamSpec | typing.TypeVarTuple) else render_type(a)
        for a in args
    ]
    return strip_qualifiers(f"{name}[{', '.join(parts)}]")


def add_class(surface: Surface, cid: str, cls: type) -> None:
    if is_pydantic_model(cls):
        cls.model_rebuild()  # resolve forward refs (KitUse.events -> Reaction)
    SEEN_ANNOTATIONS.extend(cls.__bases__)
    SEEN_ANNOTATIONS.extend(cls.__dict__.get("__orig_bases__", ()))
    bases = [base_text(b) for b in cls.__dict__.get("__orig_bases__", cls.__bases__) if b is not object]
    kind = class_kind(cls)
    head = kind if kind in ("enum", "exception", "interface") else "class"
    if dataclasses.is_dataclass(cls):
        params = cls.__dataclass_params__
        head = "dataclass(frozen=True)" if params.frozen else "dataclass"
    elif is_pydantic_model(cls):
        head = "pydantic"
    signature = head + (f"({', '.join(bases)})" if bases else "")
    if kind not in ("enum", "interface"):
        ctor = signature_text(cls).removesuffix(" -> None")
        if ctor:
            signature += " " + ctor
    keywords = subclass_keywords(cls)
    if keywords:
        signature += " " + keywords
    surface.add(cid, kind, None, signature, class_value(cls))  # add_export sets the parent
    surface.objects[cid] = cls
    seen: set[str] = set()
    ns = namespace_of(cls)

    def member(name: str, kind: str, sig: str = "", value: str | None = None) -> None:
        if name in seen:
            return
        seen.add(name)
        surface.add(f"{cid}.{name}", kind, cid, sig, value)

    # Enum members (aliases included, in definition order is irrelevant: sorted later).
    if issubclass(cls, enum.Enum):
        for name, m in cls.__members__.items():
            v = m.value
            member(name, "enum_value", "", value_text(v) or py_repr(v))

    # Fields.
    if dataclasses.is_dataclass(cls):
        for f in dataclasses.fields(cls):
            if f.name.startswith("_"):
                continue
            owner = next((c for c in cls.__mro__ if f.name in c.__dict__.get("__annotations__", {})), cls)
            member(f.name, "field", field_signature(annotation_text(f.type, namespace_of(owner)), f.default, f.default_factory))
    elif is_pydantic_model(cls):
        for name, f in cls.model_fields.items():
            if name.startswith("_"):
                continue
            ann = annotation_text(f.annotation, ns)
            alias = f" (alias {f.alias!r})" if f.alias and f.alias != name else ""
            default = dataclasses.MISSING if f.is_required() or f.default is PydanticUndefined else f.default
            member(name, "field", field_signature(ann, default, f.default_factory, constraints_text(f.metadata)) + alias)

    # Methods, properties and class-level values, nearest SDK class first.
    for c in sdk_mro(cls):
        cns = namespace_of(c)
        for name, raw in sorted(c.__dict__.items()):
            if name in seen:
                continue
            if name.startswith("_"):
                if not (
                    (name in PROTOCOL_DUNDERS and inspect.isfunction(raw) and is_sdk(raw))
                    or (name in TEXT_DUNDERS and written_in_sdk(raw))
                ):
                    continue
            if issubclass(cls, enum.Enum) and name in cls.__members__:
                continue
            if is_pydantic_model(cls) and name in PYDANTIC_NAMES:
                continue
            if isinstance(raw, property | functools.cached_property):
                fget = raw.fget if isinstance(raw, property) else raw.func
                ret = annotation_text(inspect.signature(fget).return_annotation, namespace_of(fget))
                settable = isinstance(raw, property) and raw.fset is not None
                tag = "property" if isinstance(raw, property) else "cached_property"
                member(name, "attribute", f"{tag}{' (settable)' if settable else ''}" + (f" -> {ret}" if ret else ""))
            elif isinstance(raw, classmethod | staticmethod):
                fn = raw.__func__
                tag = "classmethod" if isinstance(raw, classmethod) else "staticmethod"
                member(name, "method", f"{tag} {function_prefix(fn)}{signature_text(fn)}")
            elif inspect.isfunction(raw):
                member(name, "method", function_prefix(raw) + signature_text(raw))
            elif isinstance(raw, type):
                # A nested public class: listed as a member, its own members not walked.
                member(name, class_kind(raw), f"class {raw.__qualname__}")
            elif callable(raw) and not isinstance(raw, type):
                member(name, "method", signature_text(raw))
            else:
                if dataclasses.is_dataclass(cls) and name in {f.name for f in dataclasses.fields(cls)}:
                    continue
                vt = value_text(raw)
                hints = c.__dict__.get("__annotations__", {})
                ann = annotation_text(hints[name], cns) if name in hints else type_name(raw)
                if is_constant_name(name):
                    member(name, "constant", ann, vt)
                else:
                    member(name, "attribute", ann, vt)

    # Provider-layer hooks: all of them on the layer base; on a subclass, the
    # ones it (or an SDK base between it and the layer base) overrides.
    for (mod, base_name), _ in sorted(PROVIDER_LAYERS.items()):
        base = getattr(importlib.import_module(mod), base_name)
        if not (isinstance(cls, type) and issubclass(cls, base)):
            continue
        for hook in provider_hooks(mod, base_name):
            owner = next(c for c in cls.__mro__ if hook in c.__dict__)
            if cls is not base and owner is base:
                continue
            fn = owner.__dict__[hook]
            member(hook, "method", function_prefix(fn) + signature_text(fn))
        # Helpers the layers call on the base: listed on the base only.
        if cls is base:
            for helper in provider_helpers(mod, base_name)[0]:
                fn = base.__dict__[helper]
                if not inspect.isfunction(fn):
                    fail(f"{mod}.{base_name}.{helper}: provider helper is not a method")
                member(helper, "method", function_prefix(fn) + signature_text(fn))

    # Instance attributes bound in __init__.
    if not dataclasses.is_dataclass(cls) and not is_pydantic_model(cls):
        for name, ann in sorted(init_attributes(cls).items()):
            member(name, "attribute", ann)


def type_name(obj: Any) -> str:
    if isinstance(obj, PurePath):
        return "Path"
    return type(obj).__qualname__


# ─── Module-level exports ─────────────────────────────────────────────────────


def env_default(module: types.ModuleType, name: str) -> tuple[str, Any] | None:
    """`NAME = os.environ.get("VAR", <literal>)` (or os.getenv) at module level:
    (VAR, literal). The value then depends on the machine; the literal does not."""
    try:
        tree = ast.parse(inspect.getsource(module))
    except (OSError, TypeError):
        return None
    for node in tree.body:
        if not (isinstance(node, ast.Assign) and any(isinstance(t, ast.Name) and t.id == name for t in node.targets)):
            continue
        call = node.value
        if (
            isinstance(call, ast.Call)
            and ast.unparse(call.func) in ("os.environ.get", "os.getenv", "environ.get", "getenv")
            and len(call.args) == 2
            and isinstance(call.args[0], ast.Constant)
        ):
            try:
                return call.args[0].value, ast.literal_eval(call.args[1])
            except ValueError:
                return None
    return None


def catalog_value(catalog: Any) -> str:
    """conformance.CATALOG: each scenario's name, tags and whether it needs a
    reference brain, in catalog order."""
    return json.dumps(
        [{"name": s.name, "requires_reference": s.requires_reference, "tags": sorted(s.tags)} for s in catalog],
        ensure_ascii=False,
        sort_keys=True,
    )


def kits_value(kits_dir: Any) -> str:
    """stage.KITS_DIR: the kits shipped there, by id, with their version and the
    sha256 of the kit file's bytes (not the path), so any edit to a kit shows."""
    kits = {}
    for path in sorted(Path(kits_dir).glob("*.json")):
        data = path.read_bytes()
        doc = json.loads(data.decode("utf-8"))
        kits[doc["id"]] = {"sha256": hashlib.sha256(data).hexdigest(), "version": doc["version"]}
    return json.dumps(kits, ensure_ascii=False, sort_keys=True)


# Values the generic rendering cannot give stably, by id.
VALUE_OVERRIDES: dict[str, typing.Callable[[Any], str]] = {
    "voqalize.conformance.CATALOG": catalog_value,
    "voqalize.sdk.stage.KITS_DIR": kits_value,
}


def object_value(eid: str, obj: Any) -> str | None:
    if eid in VALUE_OVERRIDES:
        return VALUE_OVERRIDES[eid](obj)
    from voqalize.sdk.app_events import AppEvents

    if isinstance(obj, AppEvents):
        # The vocabulary: wire name -> event class, as `parse` dispatches, in
        # registration order (the order iteration gives).
        return json.dumps({e.__voqal_event__: e.__qualname__ for e in obj})
    return value_text(obj)


def add_export(surface: Surface, eid: str, parent: str, name: str, obj: Any, canonical_of: dict[int, str]) -> None:
    if isinstance(obj, type):
        if obj.__name__ != name:
            surface.add(eid, "type", parent, f"= {canonical_of.get(id(obj), obj.__qualname__)}")
            SEEN_ANNOTATIONS.append(obj)
            return
        add_class(surface, eid, obj)
        surface.items[eid]["parent"] = parent
        return
    if inspect.isfunction(obj) or inspect.isbuiltin(obj) or (callable(obj) and hasattr(obj, "__wrapped__")):
        fn = obj
        surface.add(eid, "function", parent, function_prefix(inspect.unwrap(fn)) + signature_text(fn))
        surface.objects[eid] = fn
        return
    module = sys.modules.get(parent)
    ns = (vars(module), {}) if module else None
    if is_typing_construct(obj):
        if isinstance(obj, typing.TypeAliasType):
            text = "type = " + annotation_text(obj.__value__, namespace_of(obj))
        elif isinstance(obj, typing.TypeVar):
            text = "TypeVar"
            if obj.__bound__ is not None:
                text += f"(bound={annotation_text(obj.__bound__, ns)})"
            if obj.__constraints__:
                text += "(" + ", ".join(annotation_text(c, ns) for c in obj.__constraints__) + ")"
        else:
            text = "= " + annotation_text(obj, ns)
        surface.add(eid, "type", parent, text)
        surface.objects[eid] = obj
        return
    if callable(obj) and not isinstance(obj, type):
        surface.add(eid, "function", parent, signature_text(obj))
        surface.objects[eid] = obj
        return
    hints = getattr(module, "__annotations__", {}) if module else {}
    ann = annotation_text(hints[name], ns) if name in hints else type_name(obj)
    if is_sdk(type(obj)):
        SEEN_ANNOTATIONS.append(type(obj))
    value = object_value(eid, obj)
    env = env_default(module, name) if module else None
    if env is not None:
        var, literal = env
        ann += f" (env {var})"
        value = value_text(literal)
    surface.add(eid, "constant" if is_constant_name(name) else "attribute", parent, ann, value)


# ─── Documented names outside __all__ ──────────────────────────────────────────

# Module-level names the public docs (voqalize docs/src/content/docs) use in
# code although no __all__ exports them. Each is API by documentation. Found by
# checking every identifier in the docs' code spans and blocks against every SDK
# module's own names; the proto enum constants of the private _frames_pb2 module
# the docs also name are wire values, covered by the golden frames.
DOCUMENTED = {
    # reference/brain.md:264 and :288: "The call waits `REQUEST_TIMEOUT_S`, 10.0 seconds"
    "voqalize.sdk.brain.REQUEST_TIMEOUT_S",
}


# ─── Reachability ─────────────────────────────────────────────────────────────
#
# Every SDK class or type alias reachable from a listed signature, field type,
# return type, base class or constant's type is listed, even when no __all__
# exports it (KitUse.events -> spec.Reaction). A fixed-point walk: listing a
# class renders its members, which can reach more.


def sdk_types_in(ann: Any, out: list[Any], depth: int = 0) -> None:
    if depth > 50:
        return
    if isinstance(ann, typing.TypeAliasType):
        if is_sdk(ann):
            out.append(ann)
        return
    if isinstance(ann, type) and not isinstance(ann, types.GenericAlias):
        if is_sdk(ann):
            out.append(ann)
        return
    if isinstance(ann, typing.TypeVar):
        for t in (ann.__bound__, *ann.__constraints__):
            if t is not None:
                sdk_types_in(t, out, depth + 1)
        return
    if isinstance(ann, list | tuple):
        for a in ann:
            sdk_types_in(a, out, depth + 1)
        return
    origin = typing.get_origin(ann)
    if origin is typing.Annotated:
        sdk_types_in(typing.get_args(ann)[0], out, depth + 1)
        return
    if origin is typing.Literal:
        return
    if origin is not None:
        sdk_types_in(origin, out, depth + 1)
        for a in typing.get_args(ann):
            sdk_types_in(a, out, depth + 1)


def annotation_names(obj: Any) -> set[str]:
    """Names written in the annotations of `obj`'s source (strings included),
    so a plain `X = Literal[...]` alias is found even though the runtime
    annotation holds the expansion."""
    try:
        tree = ast.parse(textwrap.dedent(inspect.getsource(obj)))
    except (OSError, TypeError, SyntaxError):
        return set()
    anns: list[ast.AST] = []
    for node in ast.walk(tree):
        if isinstance(node, ast.AnnAssign):
            anns.append(node.annotation)
        elif isinstance(node, ast.arg) and node.annotation is not None:
            anns.append(node.annotation)
        elif isinstance(node, ast.FunctionDef | ast.AsyncFunctionDef) and node.returns is not None:
            anns.append(node.returns)
    names: set[str] = set()

    def visit(node: ast.AST) -> None:
        for sub in ast.walk(node):
            if isinstance(sub, ast.Name):
                names.add(sub.id)
            elif isinstance(sub, ast.Constant) and isinstance(sub.value, str):
                try:
                    visit(ast.parse(sub.value, mode="eval"))
                except SyntaxError:
                    pass

    for a in anns:
        visit(a)
    return names


@functools.cache
def alias_homes() -> dict[tuple[str, int], str]:
    """(name, id(obj)) -> the SDK module that binds it in its own source, for
    every module-level typing construct (`By = Literal[...]`)."""
    homes: dict[tuple[str, int], str] = {}
    for mod_name in sorted(m for m in sys.modules if m.startswith("voqalize.")):
        module = sys.modules[mod_name]
        if module is None or not hasattr(module, "__file__"):
            continue
        try:
            names = defined_names(module) + [n for n in vars(module) if n.startswith("_")]
        except (OSError, TypeError, SyntaxError):
            continue
        for name in names:
            obj = vars(module).get(name)
            if obj is not None and is_typing_construct(obj) and not isinstance(obj, typing.TypeVar):
                homes.setdefault((name, id(obj)), mod_name)
    return homes


def ensure_module(surface: Surface, mod: str, added: list[str], canonical_of: dict[int, str] | None = None) -> None:
    """List a module the walk reached, with the functions its `__all__`
    exports (`_portable.declare`) unless they are listed elsewhere already."""
    if mod in surface.items:
        return
    surface.add(mod, "module", None)
    added.append(mod)
    module = sys.modules[mod]
    listed = {id(o) for o in surface.objects.values()}
    for name in sorted(getattr(module, "__all__", ())):
        obj = getattr(module, name)
        if inspect.isfunction(obj) and id(obj) not in listed:
            add_export(surface, f"{mod}.{name}", mod, name, obj, canonical_of or {})
            added.append(f"{mod}.{name}")


def reachable(surface: Surface, canonical_of: dict[int, str], listed_aliases: set[tuple[str, int]]) -> list[str]:
    """Add every unlisted SDK class/alias reachable from what is listed; return the ids added."""
    added: list[str] = []
    listed_types = {id(o): i for i, o in surface.objects.items() if isinstance(o, type | typing.TypeAliasType)}
    listed_types.update(canonical_of)
    pos = 0
    scanned: set[str] = set()
    while True:
        found: list[Any] = []
        while pos < len(SEEN_ANNOTATIONS):
            sdk_types_in(SEEN_ANNOTATIONS[pos], found)
            pos += 1
        plain: list[tuple[str, str, Any]] = []
        for iid, obj in list(surface.objects.items()):
            if iid in scanned:
                continue
            scanned.add(iid)
            if not (isinstance(obj, type) or inspect.isfunction(obj)):
                continue
            globalns, _ = namespace_of(obj)
            for name in sorted(annotation_names(obj)):
                target = globalns.get(name)
                if target is None or isinstance(target, type) or not is_typing_construct(target):
                    continue
                if isinstance(target, typing.TypeAliasType):
                    found.append(target)
                    continue
                home = alias_homes().get((name, id(target)))
                if home is not None and (name, id(target)) not in listed_aliases:
                    plain.append((home, name, target))
        progress = False
        for obj in found:
            if id(obj) in listed_types:
                continue
            if isinstance(obj, type):
                iid = f"{obj.__module__}.{obj.__qualname__}"
            else:
                iid = f"{obj.__module__}.{obj.__name__}"
            parent = iid.rpartition(".")[0]
            if parent == obj.__module__:
                ensure_module(surface, parent, added, canonical_of)
            elif parent not in surface.items:
                fail(f"reachable {iid}: enclosing {parent} is not listed")
            if iid in surface.items and iid not in surface.objects:
                del surface.items[iid]  # a nested class listed only as a member: list it whole
            listed_types[id(obj)] = iid
            if isinstance(obj, type):
                add_class(surface, iid, obj)
                surface.items[iid]["parent"] = parent
            else:
                surface.add(iid, "type", parent, "type = " + annotation_text(obj.__value__, namespace_of(obj)))
                surface.objects[iid] = obj
            added.append(iid)
            progress = True
        for home, name, target in plain:
            if (name, id(target)) in listed_aliases:
                continue
            listed_aliases.add((name, id(target)))
            iid = f"{home}.{name}"
            ensure_module(surface, home, added, canonical_of)
            surface.add(iid, "type", home, "= " + annotation_text(target, (vars(sys.modules[home]), {})))
            added.append(iid)
            progress = True
        if not progress and pos >= len(SEEN_ANNOTATIONS):
            return added


# ─── CLI ──────────────────────────────────────────────────────────────────────


class _Captured(Exception):
    def __init__(self, parser: argparse.ArgumentParser) -> None:
        self.parser = parser


def capture_parser(module_name: str) -> argparse.ArgumentParser:
    """Run the module's main() up to parse_args and take the parser it built."""
    module = importlib.import_module(module_name)
    original = argparse.ArgumentParser.parse_args

    def grab(self: argparse.ArgumentParser, *a: Any, **k: Any) -> Any:
        raise _Captured(self)

    argparse.ArgumentParser.parse_args = grab  # type: ignore[method-assign]
    try:
        module.main([])
    except _Captured as got:
        return got.parser
    finally:
        argparse.ArgumentParser.parse_args = original  # type: ignore[method-assign]
    fail(f"{module_name}.main() returned without calling parse_args")


def expand_help(action: argparse.Action, prog: str) -> str:
    text = action.help or ""
    if "%" in text:
        params = dict(vars(action), prog=prog)
        try:
            text = text % params
        except (KeyError, TypeError, ValueError):
            pass
    return first_sentence(text)


def flag_signature(action: argparse.Action) -> str:
    parts: list[str] = []
    kind = type(action).__name__.lstrip("_").removesuffix("Action")
    if kind not in ("Store", ""):
        parts.append(f"action={kind.lower()}")
    if action.option_strings:
        parts.append("names=" + ",".join(sorted(action.option_strings, key=lambda s: (len(s), s))))
    if action.metavar is not None:
        parts.append(f"metavar={action.metavar}")
    if action.type is not None:
        parts.append(f"type={getattr(action.type, '__name__', repr(action.type))}")
    if action.nargs is not None:
        parts.append(f"nargs={action.nargs}")
    if action.choices is not None:
        parts.append("choices=" + ",".join(str(c) for c in action.choices))
    if action.required and action.option_strings:
        parts.append("required")
    if action.default is not None and action.default is not argparse.SUPPRESS and not (
        isinstance(action, argparse._StoreTrueAction) and action.default is False
    ):
        parts.append(f"default={action.default!r}")
    return " ".join(parts)


def walk_parser(surface: Surface, parser: argparse.ArgumentParser, cid: str, parent: str | None, help_text: str) -> None:
    surface.add(cid, "cli_command", parent, "", first_sentence(help_text or parser.description))
    for action in parser._actions:
        if isinstance(action, argparse._HelpAction):
            continue
        if isinstance(action, argparse._SubParsersAction):
            helps = {a.dest: a.help for a in action._choices_actions}
            for name, sub in action.choices.items():
                walk_parser(surface, sub, f"{cid} {name}", cid, helps.get(name) or "")
            continue
        if action.option_strings:
            longest = sorted(action.option_strings, key=lambda s: (-len(s), s))[0]
            fid = f"{cid} {longest}"
        else:
            fid = f"{cid} <{action.dest}>"
        surface.add(fid, "cli_flag", cid, flag_signature(action), expand_help(action, parser.prog))


# ─── Main ─────────────────────────────────────────────────────────────────────


REACHED: list[str] = []  # ids the reachability walk added (printed by main)


def build() -> dict[str, Any]:
    installed = importlib.metadata.version(DIST)
    if installed != PINNED_VERSION:
        fail(f"installed {DIST} is {installed}, parity/PIN says {PINNED_VERSION}")

    modules = walk_modules()
    surface = Surface()
    for name in modules:
        surface.add(name, "module", None, "", None)

    # Every (public path, object) pair, grouped into API items.
    groups: dict[tuple[Any, ...], list[tuple[str, str, Any]]] = {}
    module_aliases: dict[str, list[str]] = {}
    for mod_name in modules:
        module = sys.modules[mod_name]
        for name in public_names(module):
            obj = getattr(module, name)
            path = f"{mod_name}.{name}"
            if isinstance(obj, types.ModuleType):
                if obj.__name__ != path:
                    module_aliases.setdefault(obj.__name__, []).append(path)
                continue
            groups.setdefault(export_key(name, obj), []).append((path, name, obj))

    canonical_of: dict[int, str] = {}
    ordered: list[tuple[str, list[str], str, Any]] = []
    for entries in groups.values():
        _, name, obj = entries[0]
        home = getattr(obj, "__module__", None) if isinstance(obj, type) or callable(obj) else None
        # Shortest path wins; between equally deep paths, the defining module.
        paths = sorted(
            {p for p, _, _ in entries},
            key=lambda p: (p.count("."), p.rpartition(".")[0] != home, len(p), p),
        )
        canonical = paths[0]
        ordered.append((canonical, paths[1:], name, obj))
        if isinstance(obj, type) and obj.__name__ == name:
            canonical_of[id(obj)] = canonical

    listed_aliases: set[tuple[str, int]] = set()
    for canonical, aliases, name, obj in sorted(ordered, key=lambda e: e[0]):
        parent = canonical.rpartition(".")[0]
        add_export(surface, canonical, parent, name, obj, canonical_of)
        if aliases:
            surface.items[canonical]["aliases"] = aliases
        if is_typing_construct(obj):
            listed_aliases.add((name, id(obj)))

    for did in sorted(DOCUMENTED):
        mod_name, _, name = did.rpartition(".")
        if did in surface.items:
            fail(f"DOCUMENTED {did} is already listed: drop it from the allowlist")
        if mod_name not in surface.items or not hasattr(sys.modules[mod_name], name):
            fail(f"DOCUMENTED {did}: no such module-level name")
        add_export(surface, did, mod_name, name, getattr(sys.modules[mod_name], name), canonical_of)

    # Module-level names of a provider layer's base module that the layers
    # import (`from .voice import _RETRY_TEXT`), under that module.
    for (mod_name, base_name) in sorted(PROVIDER_LAYERS):
        for name in provider_helpers(mod_name, base_name)[1]:
            hid = f"{mod_name}.{name}"
            if hid in surface.items:
                continue
            add_export(surface, hid, mod_name, name, getattr(sys.modules[mod_name], name), canonical_of)
            if is_typing_construct(getattr(sys.modules[mod_name], name)):
                listed_aliases.add((name, id(getattr(sys.modules[mod_name], name))))

    REACHED.extend(reachable(surface, canonical_of, listed_aliases))

    for mod, aliases in module_aliases.items():
        if mod in surface.items:
            surface.items[mod]["aliases"] = sorted(aliases, key=path_rank)

    for root, module_name in CLIS:
        parser = capture_parser(module_name)
        walk_parser(surface, parser, f"cli:{root}", None, parser.description or "")

    items = [surface.items[k] for k in sorted(surface.items)]
    return {"language": "python", "source": f"{DIST} {installed}", "items": items}


def render(doc: dict[str, Any]) -> str:
    return json.dumps(doc, indent=2, ensure_ascii=False) + "\n"


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--check", action="store_true", help="exit 1 if the committed file differs")
    ap.add_argument("-o", "--out", default=str(OUT))
    args = ap.parse_args()
    text = render(build())
    out = Path(args.out)
    if args.check:
        if not out.exists() or out.read_text() != text:
            print(f"{out} is stale; run parity/python/surface.py", file=sys.stderr)
            return 1
        return 0
    out.parent.mkdir(parents=True, exist_ok=True)
    out.write_text(text)
    print(f"wrote {out} ({len(json.loads(text)['items'])} items)")
    if REACHED:
        print(f"listed by reachability ({len(REACHED)}): " + ", ".join(sorted(REACHED)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
