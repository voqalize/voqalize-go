"""Write parity/surface/python.json: the public surface of the pinned Python SDK.

Reads the *installed* voqalize-agent-sdk (the version in parity/PIN) by runtime
introspection and writes one item per public module, class, member, function,
constant, enum value, CLI command and CLI flag, in the schema of
parity/CONTRACT.md ("Surface JSON"). The output is deterministic: no memory
addresses, no hash-ordered sets, items sorted by id.

    parity/.venv/bin/python parity/python/surface.py            # writes the file
    parity/.venv/bin/python parity/python/surface.py --check    # exit 1 if stale

What counts as public is the contract's "What Python counts as public".
"""

from __future__ import annotations

import argparse
import ast
import functools
import dataclasses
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


def annotation_text(ann: Any) -> str:
    if ann is inspect.Parameter.empty or ann is inspect.Signature.empty:
        return ""
    if isinstance(ann, str):
        text = ann
    elif ann is None or ann is type(None):
        text = "None"
    elif isinstance(ann, type) and not isinstance(ann, types.GenericAlias):
        text = ann.__qualname__
    else:
        text = repr(ann)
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
        ann = annotation_text(p.annotation)
        if ann:
            text += f": {ann}"
        if p.default is not p.empty:
            text += (" = " if ann else "=") + default_text(p.default)
        out.append(text)
        nxt = params[i + 1] if i + 1 < len(params) else None
        if p.kind is p.POSITIONAL_ONLY and (nxt is None or nxt.kind is not p.POSITIONAL_ONLY):
            out.append("/")
    ret = annotation_text(sig.return_annotation)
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
        params = {
            name: annotation_text(p.annotation)
            for name, p in inspect.signature(init).parameters.items()
        }
        for node in ast.walk(ast.parse(src)):
            target, ann = None, ""
            if isinstance(node, ast.AnnAssign):
                target, ann = node.target, ast.unparse(node.annotation)
            elif isinstance(node, ast.Assign) and len(node.targets) == 1:
                target = node.targets[0]
                # `self.x = x` for a parameter x: the parameter's annotation.
                if isinstance(node.value, ast.Name):
                    ann = params.get(node.value.id, "")
            if (
                isinstance(target, ast.Attribute)
                and isinstance(target.value, ast.Name)
                and target.value.id == "self"
                and not target.attr.startswith("_")
            ):
                if ann or target.attr not in found:
                    found[target.attr] = strip_qualifiers(ann)
    return found


def pydantic_machinery() -> set[str]:
    try:
        from pydantic import BaseModel
    except ImportError:  # pragma: no cover
        return set()
    return set(dir(BaseModel))


PYDANTIC_NAMES = pydantic_machinery()

from pydantic_core import PydanticUndefined  # noqa: E402  (pydantic is a core SDK dependency)


def field_signature(type_text: str, default: Any, factory: Any) -> str:
    text = type_text
    if default is not dataclasses.MISSING and default is not inspect.Parameter.empty:
        return f"{text} = {py_repr(default)}"
    if factory is not None and factory is not dataclasses.MISSING:
        try:
            made = py_repr(factory())
        except Exception:
            made = f"{getattr(factory, '__qualname__', '?')}()"
        return f"{text} = {made} (factory)"
    return text


def add_class(surface: Surface, cid: str, cls: type) -> None:
    bases = [b.__qualname__ for b in cls.__bases__ if b is not object]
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
    surface.add(cid, kind, None, signature)  # add_export sets the parent
    seen: set[str] = set()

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
            member(f.name, "field", field_signature(annotation_text(f.type), f.default, f.default_factory))
    elif is_pydantic_model(cls):
        for name, f in cls.model_fields.items():
            if name.startswith("_"):
                continue
            ann = annotation_text(f.annotation)
            alias = f" (alias {f.alias!r})" if f.alias and f.alias != name else ""
            default = dataclasses.MISSING if f.is_required() or f.default is PydanticUndefined else f.default
            member(name, "field", field_signature(ann, default, f.default_factory) + alias)

    # Methods, properties and class-level values, nearest SDK class first.
    for c in sdk_mro(cls):
        for name, raw in sorted(c.__dict__.items()):
            if name.startswith("_") or name in seen:
                continue
            if issubclass(cls, enum.Enum) and name in cls.__members__:
                continue
            if is_pydantic_model(cls) and name in PYDANTIC_NAMES:
                continue
            if isinstance(raw, property | functools.cached_property):
                fget = raw.fget if isinstance(raw, property) else raw.func
                ret = annotation_text(inspect.signature(fget).return_annotation)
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
                ann = annotation_text(hints[name]) if name in hints else type(raw).__qualname__
                if is_constant_name(name):
                    member(name, "constant", ann, vt)
                else:
                    member(name, "attribute", ann, vt)

    # Instance attributes bound in __init__.
    if not dataclasses.is_dataclass(cls) and not is_pydantic_model(cls):
        for name, ann in sorted(init_attributes(cls).items()):
            member(name, "attribute", ann)


# ─── Module-level exports ─────────────────────────────────────────────────────


def add_export(surface: Surface, eid: str, parent: str, name: str, obj: Any, canonical_of: dict[int, str]) -> None:
    if isinstance(obj, type):
        if obj.__name__ != name:
            surface.add(eid, "type", parent, f"= {canonical_of.get(id(obj), obj.__qualname__)}")
            return
        add_class(surface, eid, obj)
        surface.items[eid]["parent"] = parent
        return
    if inspect.isfunction(obj) or inspect.isbuiltin(obj) or (callable(obj) and hasattr(obj, "__wrapped__")):
        fn = obj
        surface.add(eid, "function", parent, function_prefix(inspect.unwrap(fn)) + signature_text(fn))
        return
    if is_typing_construct(obj):
        if isinstance(obj, typing.TypeAliasType):
            text = "type = " + annotation_text(obj.__value__)
        elif isinstance(obj, typing.TypeVar):
            text = "TypeVar"
            if obj.__bound__ is not None:
                text += f"(bound={annotation_text(obj.__bound__)})"
            if obj.__constraints__:
                text += "(" + ", ".join(annotation_text(c) for c in obj.__constraints__) + ")"
        else:
            text = "= " + annotation_text(obj)
        surface.add(eid, "type", parent, text)
        return
    if callable(obj) and not isinstance(obj, type):
        surface.add(eid, "function", parent, signature_text(obj))
        return
    module = sys.modules.get(parent)
    hints = getattr(module, "__annotations__", {}) if module else {}
    ann = annotation_text(hints[name]) if name in hints else type(obj).__qualname__
    surface.add(eid, "constant" if is_constant_name(name) else "attribute", parent, ann, value_text(obj))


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

    for canonical, aliases, name, obj in sorted(ordered, key=lambda e: e[0]):
        parent = canonical.rpartition(".")[0]
        add_export(surface, canonical, parent, name, obj, canonical_of)
        if aliases:
            surface.items[canonical]["aliases"] = aliases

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
    return 0


if __name__ == "__main__":
    sys.exit(main())
