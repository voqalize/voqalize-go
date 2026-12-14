"""The nested shapes the actions and events reach for, from a second module."""

from __future__ import annotations

from enum import Enum, IntEnum

from pydantic import BaseModel, Field


class Urgency(str, Enum):
    """How loudly to show it."""

    LOW = "low"
    HIGH = "high"
    QUOTED = "it's"


class Level(IntEnum):
    ONE = 1
    TWO = 2


class Row(BaseModel):
    """One line of the table."""

    label: str = Field(description="What the row is called.")
    amount: float
    count: int = 0


class Node(BaseModel):
    """A tree, so a shape can reach itself."""

    name: str
    children: list[Node] = []


class Filter(BaseModel):
    """What the person narrowed the list to (only an event reaches this)."""

    query: str
    limit: int = 10
    tags: list[str] | None = None


class Point(BaseModel):
    x: float
    y: float = 0
