"""Python's OpenAIBrain request bodies, the reference for openai/parity_test.go.

Runs Python's OpenAIBrain (the pinned voqalize-agent-sdk, `make parity-python`)
on a real AsyncOpenAI client whose transport is scripted (httpx.MockTransport:
no network), one scenario per request-shaping test of test_openai_brain.py
plus a few more, and writes for every request:

- body: the HTTP request body Python's openai package sent;
- contents/request: what the brain handed _model_stream (each turn's role and
  part dicts, the declared tool names and the tool choice), so the Go test can
  build the same request from the same context without the voice core;
- events: the scripted stream that answered it.

Regenerate (from the repo root):

    parity/.venv/bin/python openai/testdata/python_requests.py > openai/testdata/python_requests.json
"""

from __future__ import annotations

import asyncio
import copy
import json
import sys
from typing import Any, Literal

import httpx
from openai import AsyncOpenAI
from pydantic import BaseModel

from voqalize.sdk import Finalize, UserMessage
from voqalize.sdk.openai import OpenAIBrain
from voqalize.sdk.voice import ToolChoice, needs_result_now

# ─── The stream, scripted as the API sends it ────────────────────────────────


def say(text: str) -> dict[str, Any]:
    return {
        "type": "response.output_text.delta",
        "item_id": "msg_1",
        "output_index": 0,
        "content_index": 0,
        "delta": text,
        "logprobs": [],
        "sequence_number": 1,
    }


def phased(index: int, phase: str, *pieces: str) -> list[dict[str, Any]]:
    """One message of a response, as the API sends it, under its phase."""
    item = {"type": "message", "id": f"msg_{index}", "role": "assistant", "phase": phase}
    added = {"type": "response.output_item.added", "output_index": index, "sequence_number": 0}
    return [
        {**added, "item": {**item, "status": "in_progress", "content": []}},
        *({**say(text), "item_id": item["id"], "output_index": index} for text in pieces),
    ]


def refuse(text: str) -> dict[str, Any]:
    return {
        "type": "response.refusal.delta",
        "item_id": "msg_1",
        "output_index": 0,
        "content_index": 0,
        "delta": text,
        "sequence_number": 1,
    }


def call(name: str, arguments: str = "{}", call_id: str = "c1") -> dict[str, Any]:
    return {
        "type": "response.output_item.done",
        "output_index": 0,
        "sequence_number": 2,
        "item": {
            "type": "function_call",
            "id": "fc_1",
            "call_id": call_id,
            "name": name,
            "arguments": arguments,
            "status": "completed",
        },
    }


def thought(rid: str = "rs_1") -> dict[str, Any]:
    return {
        "type": "response.output_item.done",
        "output_index": 0,
        "sequence_number": 0,
        "item": {
            "type": "reasoning",
            "status": "completed",
            "encrypted_content": "opaque",
            "summary": [{"type": "summary_text", "text": "Thinking.", "annotations": None}],
            "id": rid,
            "content": None,
            "extra": {"kept": None},
        },
    }


def done(
    input: int = 100, cached: int = 0, write: int = 0, output: int = 10, reasoning: int = 0
) -> dict[str, Any]:
    return {
        "type": "response.completed",
        "sequence_number": 9,
        "response": {
            "id": "resp_1",
            "object": "response",
            "status": "completed",
            "output": [],
            "usage": {
                "input_tokens": input,
                "input_tokens_details": {"cached_tokens": cached, "cache_write_tokens": write},
                "output_tokens": output,
                "output_tokens_details": {"reasoning_tokens": reasoning},
                "total_tokens": input + output,
            },
        },
    }


# ─── The brain (test_openai_brain.py's _Guide, plus one tool for the encoding) ─


class Section(BaseModel):
    """Which section to open."""

    section: Literal["pricing", "security"]


class Guide(OpenAIBrain):
    def __init__(self, client: Any, **kwargs: Any) -> None:
        super().__init__(client=client, system_instruction="be brief", model="gpt-x", **kwargs)

    @property
    def tools(self) -> list[Any]:
        return [self.open_section, self.where, self.label]

    async def open_section(self, args: Section) -> str:
        """Open a section."""
        return "ok"

    @needs_result_now
    async def where(self) -> str:
        """Where they are."""
        return "on pricing"

    async def label(self) -> str:
        """A label to read."""
        return 'Café <b> & "q"   ☕ \\u2028'


class Session:
    can_report_steps = False


# ─── A scenario ──────────────────────────────────────────────────────────────


async def run(name: str, options: dict[str, Any], steps: list[Any], script: list[list[dict[str, Any]]]) -> dict[str, Any]:
    pending = [list(s) for s in script]
    bodies: list[Any] = []

    def handler(request: httpx.Request) -> httpx.Response:
        bodies.append(json.loads(request.content))
        events = pending.pop(0)
        text = "".join(f"event: {e['type']}\ndata: {json.dumps(e)}\n\n" for e in events)
        return httpx.Response(200, headers={"content-type": "text/event-stream"}, content=text.encode())

    client = AsyncOpenAI(
        api_key="sk-test",
        base_url="http://openai.test/v1",
        max_retries=0,
        http_client=httpx.AsyncClient(transport=httpx.MockTransport(handler)),
    )
    brain = Guide(client, **options)
    seen: list[dict[str, Any]] = []
    original = brain._model_stream  # pyright: ignore[reportPrivateUsage]

    def model_stream(contents: Any, request: Any) -> Any:
        read: list[dict[str, Any]] = []
        seen.append(
            {
                "contents": [{"role": t.role, "parts": copy.deepcopy(t.parts)} for t in contents],
                "request": {
                    "tools": [t.name for t in request.tools],
                    "choice": {"mode": request.choice.mode, "name": request.choice.name or ""},
                },
                "read": read,
            }
        )

        async def recorded() -> Any:
            async for chunk in original(contents, request):
                read.extend({"kind": p.kind, "text": p.text} for p in chunk.parts)
                yield chunk

        return recorded()

    brain._model_stream = model_stream  # type: ignore[method-assign]
    session: Any = Session()
    errors: list[str] = []
    for step in steps:
        try:
            match step:
                case {"user": text}:
                    _ = [e async for e in brain.on_user_message(session, UserMessage(text))]
                case {"respond_with": choice}:
                    tools = ToolChoice.NONE if choice == "none" else ToolChoice.only(choice)
                    _ = [e async for e in brain.respond_with(session, tools=tools)]
                case {"finalize": [sid, heard, said]}:
                    await brain.on_finalize(session, Finalize(sid, heard, said))
                case _:
                    raise ValueError(step)
        except Exception as exc:  # noqa: BLE001 - recorded, as the Go test expects it
            errors.append(f"{type(exc).__name__}: {exc}")
    assert not pending, f"{name}: {len(pending)} scripted responses left"
    assert len(bodies) == len(seen)
    return {
        "name": name,
        "options": options,
        "steps": steps,
        "errors": errors,
        "requests": [
            {**s, "events": ev, "body": b} for s, ev, b in zip(seen, script, bodies, strict=True)
        ],
    }


SCENARIOS: list[tuple[str, dict[str, Any], list[Any], list[list[dict[str, Any]]]]] = [
    # test_the_request_keeps_the_conversation_here
    ("reasoning_low", {"reasoning": "low"}, [{"user": "hello"}], [[say("Hi."), done()]]),
    # test_a_model_parameter_is_declared_flat, test_no_reasoning_setting_sends_none
    ("no_reasoning", {}, [{"user": "hello"}], [[say("Hi."), done()]]),
    # test_options_reach_every_request
    (
        "options",
        {"options": {"prompt_cache_key": "emily", "service_tier": "priority"}},
        [{"user": "hello"}],
        [[say("Hi."), done()]],
    ),
    # test_tool_choice_maps_to_the_api
    (
        "tool_choice",
        {},
        [{"respond_with": "none"}, {"respond_with": "open_section"}],
        [[say("Ok."), done()], [call("open_section", '{"section": "pricing"}'), done()]],
    ),
    # test_speech_goes_out_before_the_call_and_the_result_is_filed (+ the next request)
    (
        "result_filed",
        {},
        [{"user": "hello"}, {"finalize": [1, "Opening it now.", "Opening it now."]}, {"user": "and?"}],
        [
            [say("Opening "), say("it now."), call("open_section", '{"section": "pricing"}'), done()],
            [say("Done."), done()],
        ],
    ),
    # test_the_context_goes_back_in_as_responses_items
    (
        "context_back_in",
        {"reasoning": "medium"},
        [{"user": "hello"}, {"finalize": [1, "Opening it.", "Opening it."]}, {"user": "thanks"}],
        [
            [thought(), say("Opening it."), call("open_section", '{"section": "pricing"}'), done()],
            [say("Sure."), done()],
        ],
    ),
    # test_heard_truth_cuts_the_reply_and_drops_reasoning_left_with_nothing
    (
        "heard_nothing",
        {},
        [{"user": "hello"}, {"finalize": [1, "", "One. Two. Three."]}, {"user": "again"}],
        [[thought(), say("One. "), say("Two. "), say("Three."), done()], [say("Ok."), done()]],
    ),
    # test_heard_truth_keeps_the_heard_prefix
    (
        "heard_prefix",
        {},
        [{"user": "hello"}, {"finalize": [1, "One. Tw", "One. Two. Three."]}, {"user": "again"}],
        [[say("One. "), say("Two. "), say("Three."), done()], [say("Ok."), done()]],
    ),
    # test_a_marked_tool_asks_again_with_its_result
    (
        "marked_tool",
        {},
        [{"user": "where am I"}],
        [[call("where"), done()], [say("You are on pricing."), done()]],
    ),
    # test_bad_arguments_go_back_to_the_model_as_an_error (+ the next request)
    (
        "bad_arguments",
        {},
        [{"user": "open nowhere"}, {"user": "well?"}, {"user": "and?"}, {"user": "so?"}],
        [
            [call("open_section", '{"section": "nowhere"}'), done()],
            [call("open_section", "[1, 2]", "c2"), done()],
            [call("open_section", '{"section": \n "pri', "c3"), done()],
            [say("Sorry."), done()],
        ],
    ),
    # test_a_refusal_is_spoken (+ the next request)
    (
        "refusal",
        {},
        [{"user": "hello"}, {"finalize": [1, "I can't help with that.", "I can't help with that."]}, {"user": "ok"}],
        [[refuse("I can't help with that."), done()], [say("Ok."), done()]],
    ),
    # A result's JSON text: non-ASCII, HTML characters, U+2028.
    (
        "result_encoding",
        {},
        [{"user": "label"}, {"user": "again"}],
        [[call("label", "", "c9"), done()], [say("Ok."), done()]],
    ),
    # Two runs of text around a call, in one model turn.
    (
        "text_runs",
        {},
        [{"user": "go"}, {"finalize": [1, "First.", "First."]}, {"finalize": [2, "Second.", "Second."]}, {"user": "next"}],
        [
            [say("First."), call("open_section", '{"section": "security"}', "c3"), say("Second."), done()],
            [say("Ok."), done()],
        ],
    ),
    # test_what_a_message_was_goes_back_with_it
    (
        "phases",
        {},
        [{"user": "open it"}, {"user": "again"}, {"user": "next"}],
        [
            [*phased(0, "commentary", "Let me ", "look."), call("open_section", '{"section": "pricing"}'), done()],
            [*phased(0, "commentary", "Here."), *phased(1, "final_answer", "Here."), done()],
            [*phased(0, "final_answer", "One."), *phased(1, "final_answer", "Two."), done()],
        ],
    ),
    # test_an_answer_after_a_call_replaces_the_line_ahead_of_it (+ the next request)
    (
        "answer_after_a_call",
        {},
        [{"user": "open it"}, {"user": "next"}],
        [
            [
                thought(),
                *phased(1, "commentary", "It is ten."),
                call("open_section", '{"section": "pricing"}'),
                *phased(3, "final_answer", "It is ten."),
                done(),
            ],
            [say("Ok."), done()],
        ],
    ),
]


async def main() -> None:
    out = [await run(*s) for s in SCENARIOS]
    json.dump(out, sys.stdout, indent=1, ensure_ascii=False)
    sys.stdout.write("\n")


if __name__ == "__main__":
    asyncio.run(main())
