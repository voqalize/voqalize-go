"""Fixture rev1: deep nesting, generics, embedding, nullable mixes."""

from __future__ import annotations

from pydantic import Field

from voqalize.sdk import Action, AppEvent

from .parts import Box, Branch, Leaf, Stamp


class PlaceOrder(Stamp, Action):
    """Place it."""

    branch: Branch
    boxed: Box[Leaf]
    boxed_str: Box[str]
    maybe_strs: list[str | None] | None
    twice: int | None = Field(description="Line one.\nLine two.")
    weight: float


class HTTPRequestSent(Action):
    url: str


class Get2FACode(Action):
    pass


class TreeChanged(AppEvent):
    branch: Branch
    leaf: Leaf | None = None
    labels: list[str] = []
    counts: dict[str, int] = {}
    extra_note: str = ""
