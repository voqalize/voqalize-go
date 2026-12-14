"""Fixture rev2: enums of both kinds, time.

No timedelta: Go's time.Duration is integer nanoseconds (a documented
difference, tested on its own)."""

from __future__ import annotations

from datetime import datetime
from enum import Enum, IntEnum

from voqalize.sdk import Action, AppEvent


class Color(str, Enum):
    """Colour to paint."""

    RED = "red"
    BACK = "back\\slash"
    QUOTE = "it's"
    UNI = "café"


class Priority(IntEnum):
    NEG = -1
    LOW = 0
    HIGH = 5


class Ratio(float, Enum):
    HALF = 0.5
    ONE = 1.0


class Mode(str, Enum):
    """Only an event reaches this."""

    A = "a"
    B = "b"


class SetTheme(Action):
    color: Color
    colors: list[Color]
    maybe: Color | None
    prio: Priority
    by_prio: dict[str, Priority]
    ratio: Ratio
    when: datetime
    plain: str


class ModeChanged(AppEvent):
    mode: Mode
    modes: list[Mode]
    prio: Priority | None = None
    when: datetime | None = None
