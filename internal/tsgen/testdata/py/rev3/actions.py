"""Fixture rev3: actions and events together, shared shapes, imports, quoting."""

from __future__ import annotations

from pydantic import BaseModel, Field

from voqalize.sdk import Action, AppEvent

from .other import Ping, Pos


class Payload(BaseModel):
    """Both directions reach this."""

    a: int
    b: str | None


class EventOnly(BaseModel):
    c: int = 0
    d: Pos
    e: list[str] | None = None


class Show(Action):
    payload: Payload
    data_x: str = Field(alias="data-x")
    two: int = Field(alias="2x")
    dollar: str = Field(alias="$ok")
    under: str = Field(alias="_u")


class Clicked(AppEvent, name="ui.clicked"):
    """Clicked it.

    See :func:`do_it` and :attr:`x.y`."""

    payload: Payload
    extra: EventOnly
    when: str | None = None


class Typed(AppEvent):
    text: str = Field(description="What was typed */ here.")
