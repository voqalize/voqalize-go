"""Fixture tags: defaults and limits, in shapes actions, events and both reach."""

from __future__ import annotations

from pydantic import BaseModel, Field, computed_field

from voqalize.sdk import Action, AppEvent


class Line(BaseModel):
    """A line of the basket. Both directions reach it."""

    sku: str
    quantity: int = Field(1, ge=1, le=20, description="How many.")


class Seen(BaseModel):
    """Only a field no page fills reaches this from an event."""

    at: int


class Price(BaseModel):
    """Only actions reach this."""

    net: float

    @computed_field
    @property
    def gross(self) -> float:
        return self.net * 1.18


class Edit(BaseModel):
    """Only events reach this."""

    line: Line
    why: str = "changed"
    tags: list[str] = Field(default_factory=list, max_length=3)

    @computed_field
    @property
    def seen(self) -> Seen:
        return Seen(at=1)


class AddItem(Action):
    """Put an item in the basket."""

    sku: str = Field(min_length=1, description="The item's code.")
    quantity: int = Field(1, ge=1, le=20, description="How many.")
    note: str | None = Field(default=None, description="What they asked for.")
    total: float = 0
    price: Price

    @computed_field
    @property
    def lines(self) -> int:
        return 1


class BasketShown(Action):
    lines: list[Line] = Field(default_factory=list)


class BasketEdited(AppEvent):
    edits: list[Edit] = Field(min_length=1, description="What they changed.")
    page: str = "basket"

    @computed_field
    @property
    def count(self) -> int:
        return len(self.edits)
