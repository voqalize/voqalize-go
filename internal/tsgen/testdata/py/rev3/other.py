from __future__ import annotations

from pydantic import BaseModel

from voqalize.sdk import Action


class Ping(Action):
    """From elsewhere."""

    n: int


class Pos(BaseModel):
    x: int
