"""Fixture tags: defaults and limits, in shapes actions, events and both reach."""

from __future__ import annotations

from pydantic import BaseModel, Field

from voqalize.sdk import Action, AppEvent


class Line(BaseModel):
    """A line of the basket. Both directions reach it."""

    sku: str
    quantity: int = Field(1, ge=1, le=20, description="How many.")


class Edit(BaseModel):
    """Only events reach this."""

    line: Line
    why: str = "changed"
    tags: list[str] = Field(default_factory=list, max_length=3)


class AddItem(Action):
    """Put an item in the basket."""

    sku: str = Field(min_length=1, description="The item's code.")
    quantity: int = Field(1, ge=1, le=20, description="How many.")
    note: str | None = Field(default=None, description="What they asked for.")
    total: float = 0


class BasketShown(Action):
    lines: list[Line] = Field(default_factory=list)


class BasketEdited(AppEvent):
    edits: list[Edit] = Field(min_length=1, description="What they changed.")
    page: str = "basket"
