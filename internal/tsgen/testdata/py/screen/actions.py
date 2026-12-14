"""A brain-shaped module the generator is pointed at (parity fixture)."""

from __future__ import annotations

from typing import Any

from pydantic import Field

from voqalize.sdk import Action, AppEvent

from .shapes import Filter, Level, Node, Point, Row, Urgency

NOT_AN_ACTION = 3


class ShowTable(Action):
    """Put the table up."""

    rows: list[Row]
    title: str = ""
    caption: str | None = None
    urgency: Urgency = Urgency.LOW
    level: Level = Level.ONE
    meta: dict[str, str] = {}
    extra: dict[str, Any] = {}
    anything: Any = None
    tag: str = Field(default="", alias="data-tag")
    scores: list[int | None] = []
    by_id: dict[str, Row] = {}
    tree: Node | None = None
    flag: bool = False
    raw: bytes = b""
    pin: Point = Field(default_factory=Point, description="Where it sits.")


class Dismiss(Action, name="close_it"):
    """Take it down again.

    Answered by ``table_closed``; see :meth:`Desk.on_rtvi` for what that does.
    A comment end */ stays inside."""


class OpenURL(Action):
    url: str
    new_tab: bool = True


class RowPicked(AppEvent):
    """The person picked a row."""

    row: Row
    index: int
    note: str | None = None
    quantity: int = 1


class FilterChanged(AppEvent, name="filter_set"):
    filter: Filter
    at: Point | None = None


class Ping(AppEvent):
    pass
