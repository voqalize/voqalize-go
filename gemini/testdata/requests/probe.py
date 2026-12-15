"""Records the HTTP request bodies Python's GeminiBrain sends, for Go's
TestRequestParity (gemini/request_parity_test.go) to compare against.

Run from the repository root after `make parity-python`:

    parity/.venv/bin/python gemini/testdata/requests/probe.py

It drives voqalize.sdk.gemini.GeminiBrain's own provider layer
(_turn_request, _answer_now_request, _retry_note_turn, _model_stream) on a
real google-genai client whose transport is replaced by a recorder, so what is
recorded is the JSON body google-genai would POST to
models/<model>:streamGenerateContent. Each scenario here has a twin in the
Go test, built from the same values.
"""

from __future__ import annotations

import asyncio
import json
import pathlib
from typing import Any, Literal

from google import genai
from google.genai import types
from pydantic import BaseModel, Field

from voqalize.sdk.actions import Action
from voqalize.sdk.gemini import GeminiBrain, needs_result_now
from voqalize.sdk.voice import ToolChoice


# Go's mapping (voice.NewTool): a named type with JSONSchemaEnum is a
# Literal, a struct is a BaseModel unless it is an Action.


class Section(Action):
    """Which part of the screen to show."""

    name: Literal["glucose", "meals"] = Field(description="Section to show.")


class Row(BaseModel):
    name: str


class Pick(BaseModel):
    """A plain model: extra keys allowed, a nested model, an optional Literal."""

    which: Literal["glucose", "meals"] | None = None
    rows: list[Row] = []
    order: list[Literal["glucose", "meals"]]


class Query(Action):
    q: str
    n: int = 0
    tags: list[str] = []
    note: str | None = None


class Probe(GeminiBrain):
    def __init__(self, client: Any, *, with_tools: bool = True, **kw: Any) -> None:
        super().__init__(client=client, system_instruction="be brief", model="gemini-3.5-flash", **kw)
        self.with_tools = with_tools

    @property
    def tools(self) -> list[Any]:
        if not self.with_tools:
            return []
        return [self.show, self.ping, self.lookup, self.search, self.pick]

    async def show(self, args: Section) -> str:
        """Put a section of the screen in front of the caller."""
        return "shown"

    async def ping(self) -> str:
        """Say hello to nothing in particular."""
        return "pong"

    @needs_result_now
    async def lookup(self) -> int:
        """Read a number the model needs to answer."""
        return 42

    async def search(self, args: Query) -> dict[str, int]:
        """Search the catalogue.

        Indented second paragraph, as a docstring has it.
        """
        return {}


    async def pick(self, args: Pick) -> Literal["glucose", "meals"]:
        """Pick one."""
        return "meals"


class Shapes(Probe):
    """Every result type a tool may declare, and a tool with no docstring."""

    @property
    def tools(self) -> list[Any]:
        return [self.bare, self.rows, self.one, self.maybe, self.flag, self.ratio, self.loose, self.anything]

    async def bare(self, args: Query) -> None:
        return None

    async def rows(self, args: Query) -> list[Section]:
        """Rows."""
        return []

    async def one(self, args: Query) -> Section:
        """One."""
        return Section(name="meals")

    async def maybe(self, args: Query) -> int | None:
        """Maybe."""
        return None

    async def flag(self, args: Query) -> bool:
        """Flag."""
        return True

    async def ratio(self, args: Query) -> float:
        """Ratio."""
        return 0.5

    async def loose(self, args: Query) -> dict[str, Any]:
        """Loose."""
        return {}

    async def anything(self, args: Query) -> Any:
        """Anything."""
        return None


def client() -> tuple[genai.Client, list[dict[str, Any]]]:
    c = genai.Client(api_key="not-used-no-call-is-made")
    sent: list[dict[str, Any]] = []
    api = c.aio._api_client  # pyright: ignore[reportPrivateUsage]

    async def recorder(method: str, path: str, request_dict: dict[str, object], http_options: Any = None) -> Any:
        req = api._build_request(method, path, request_dict, http_options)  # pyright: ignore[reportPrivateUsage]
        sent.append({"path": path, "body": json.loads(json.dumps(req.data))})

        async def empty() -> Any:
            if False:
                yield None

        return empty()

    api.async_request_streamed = recorder  # type: ignore[method-assign]
    return c, sent


def user(text: str) -> types.Content:
    return types.Content(role="user", parts=[types.Part(text=text)])


def history() -> list[types.Content]:
    """A context with every kind of part the brain keeps."""
    return [
        user("hello"),
        types.Content(
            role="model",
            parts=[
                types.Part(text="weighing it up", thought=True, thought_signature=b"sig-1"),
                types.Part(text="Opening it now."),
                types.Part(
                    function_call=types.FunctionCall(
                        id="call-7", name="show", args={"args": {"name": "glucose"}}
                    ),
                    thought_signature=b"sig-2",
                ),
                types.Part(function_call=types.FunctionCall(name="search", args={"args": {"q": "tea", "n": 3.0}})),
            ],
        ),
        types.Content(
            role="user",
            parts=[
                types.Part(
                    function_response=types.FunctionResponse(
                        id="call-7", name="show", response={"result": "shown"}
                    )
                ),
                types.Part(
                    function_response=types.FunctionResponse(
                        name="search", response={"error": "there is no tool named 'search'"}
                    )
                ),
            ],
        ),
        types.Content(role="user", parts=[]),
        user("and the meals?"),
    ]


async def send(brain: Probe, contents: list[types.Content], request: types.GenerateContentConfig) -> None:
    async for _ in brain._model_stream(contents, request):  # pyright: ignore[reportPrivateUsage]
        pass


async def main() -> None:
    out: dict[str, Any] = {}

    async def scenario(name: str, run: Any, *, cls: type[Probe] = Probe, **kw: Any) -> None:
        c, sent = client()
        brain = cls(c, **kw)
        await run(brain)
        assert len(sent) == 1, name
        out[name] = sent[0]

    async def no_tools(b: Probe) -> None:
        await send(b, [user("hello")], b._turn_request(None))  # pyright: ignore[reportPrivateUsage]

    async def auto(b: Probe) -> None:
        await send(b, history(), b._turn_request(ToolChoice.AUTO))  # pyright: ignore[reportPrivateUsage]

    async def none(b: Probe) -> None:
        await send(b, history(), b._turn_request(ToolChoice.NONE))  # pyright: ignore[reportPrivateUsage]

    async def only(b: Probe) -> None:
        await send(b, history(), b._turn_request(ToolChoice.only("show")))  # pyright: ignore[reportPrivateUsage]

    async def answer_now(b: Probe) -> None:
        r = b._answer_now_request(b._turn_request(None))  # pyright: ignore[reportPrivateUsage]
        await send(b, history(), r)

    async def retry(b: Probe) -> None:
        await send(b, [*history(), b._retry_note_turn()], b._turn_request(None))  # pyright: ignore[reportPrivateUsage]

    async def thinking_and_prompt(b: Probe) -> None:
        b.system_instruction = "be very brief"
        await send(b, [user("hello")], b._turn_request(None))  # pyright: ignore[reportPrivateUsage]

    async def none_without_tools(b: Probe) -> None:
        await send(b, [user("hello")], b._turn_request(ToolChoice.NONE))  # pyright: ignore[reportPrivateUsage]

    await scenario("no_tools", no_tools, with_tools=False)
    await scenario("none_without_tools", none_without_tools, with_tools=False)
    await scenario("auto", auto)
    await scenario("none", none)
    await scenario("only", only)
    await scenario("answer_now", answer_now)
    await scenario("retry", retry)
    await scenario(
        "thinking_and_prompt",
        thinking_and_prompt,
        thinking=types.ThinkingConfig(thinking_level=types.ThinkingLevel.LOW),
    )

    await scenario("shapes", no_tools, cls=Shapes)

    path = pathlib.Path(__file__).with_name("python.json")
    path.write_text(json.dumps(out, indent=2, sort_keys=True, ensure_ascii=False) + "\n")
    print(f"wrote {path} ({len(out)} requests)")


asyncio.run(main())
