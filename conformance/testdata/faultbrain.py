# Reproduction brain for conformance/fault_test.go (TestFaultBrainParityPython),
# kept as the reviewer wrote it; run under PARITY_PYTHON (the pinned SDK).

"""Raw-wire scriptable brain for differential testing of the conformance kits.

Default behaviour: the reference grammar, done correctly (all 17 scenarios pass).
FAULT=<name> switches on exactly one deviation.

usage: python faultbrain.py PORT PUBKEY_PEM_PATH|- FAULT
"""

from __future__ import annotations

import asyncio
import sys
from urllib.parse import parse_qsl, urlsplit

from websockets.asyncio.server import serve

from voqalize.sdk.session import normalize_keys, verify_token
from voqalize.sdk.wire import (
    FinalizeFrame,
    InterruptionFrame,
    RTVIFrame,
    RTVIType,
    SessionStartFrame,
    SpeechCancelFrame,
    SpeechChunkFrame,
    SpeechEndFrame,
    SpeechStartFrame,
    UserIdleFrame,
    UserMessageFrame,
    ConfigureFrame,
    ErrorFrame,
    ErrorCode,
)
from voqalize.sdk.wire.frames import Config
from voqalize.sdk.wire.serializer import WireSerializer

PORT = int(sys.argv[1])
KEYS = None if sys.argv[2] == "-" else normalize_keys(open(sys.argv[2]).read())
FAULT = sys.argv[3] if len(sys.argv) > 3 else "none"

GREETING = "hello"
SENT = "NEVER_HEARD_AFTER_BARGE_IN"
DUMP = "__voqal.conformance.dump"
STATE = "__voqal.conformance.state"


class Sess:
    def __init__(self, ws):
        self.ws = ws
        self.ser = WireSerializer()
        self.sid = 0
        self.messages = []
        self.app_messages = []
        self.cancelled = []
        self.fin_wait: dict[int, asyncio.Future] = {}
        self.tasks: dict[int, asyncio.Task] = {}
        self.open_unit: dict[int, int] = {}  # turn -> open speech id
        self.generated: dict[int, str] = {}
        self.unit_turn: dict[int, int] = {}
        self.closed_units: set[int] = set()
        self.dumps = 0
        self.last_sid = 0
        self.cut_turns: set[int] = set()

    async def send(self, f):
        await self.ws.send(await self.ser.serialize(f))

    # speech helpers
    async def start(self, turn):
        self.sid += 1
        s = self.sid
        if FAULT == "speech_id_reuse" and turn > 1 and s > 2:
            s = 2  # reuse an id
        self.unit_turn[s] = turn
        self.generated[s] = ""
        self.open_unit[turn] = s
        self.last_sid = s
        bound = turn
        if FAULT == "greet_wrong_turn" and turn == 1:
            bound = 0
        await self.send(SpeechStartFrame(speech_id=s, turn_id=bound))
        return s

    async def chunk(self, s, text):
        if s in self.closed_units and FAULT != "respond_after_cancel":
            return
        self.generated[s] = self.generated.get(s, "") + text
        await self.send(SpeechChunkFrame(speech_id=s, text=text))

    async def end(self, s, turn):
        if s in self.closed_units and FAULT != "respond_after_cancel":
            return
        if FAULT == "never_end" and turn > 1:
            return
        self.open_unit.pop(turn, None)
        await self.send(SpeechEndFrame(speech_id=s))

    async def say(self, turn, text):
        s = await self.start(turn)
        await self.chunk(s, text)
        await self.end(s, turn)
        return s

    async def handle_user(self, turn, text):
        try:
            await self._handle_user(turn, text)
        except asyncio.CancelledError:
            s = self.open_unit.pop(turn, None)
            if s is not None:
                await self.send(SpeechEndFrame(speech_id=s))
            raise
        finally:
            if FAULT == "unsolicited_turn":
                await asyncio.sleep(0.02)
                await self.say(turn + 50, "unprompted")

    async def _handle_user(self, turn, text):
        if FAULT == "slow_reply":
            await asyncio.sleep(float(__import__("os").environ.get("REPLY_DELAY", "4.8")))
        if FAULT == "close_after_greeting":
            await self.ws.close(code=1011, reason="boom")
            return
        if text.startswith("say "):
            await self.say(turn, text[4:])
        elif text == "two":
            await self.say(turn, "first")
            await self.say(turn, "second")
        elif text == "count slowly":
            s = await self.start(turn)
            for w in ("one. ", "two. ", "three. "):
                await self.chunk(s, w)
                await asyncio.sleep(0.05)
            await asyncio.sleep(0.45)
            await self.chunk(s, SENT)
            await self.end(s, turn)
        elif text.startswith("tell me "):
            s = await self.start(turn)
            await self.chunk(s, f"Once upon a time, the story of {text[8:]}. ")
            await asyncio.sleep(0.5)
            await self.chunk(s, f"unfolds to its conclusion. {SENT}")
            await self.end(s, turn)
        elif text.startswith("cancel after "):
            s = await self.start(turn)
            await self.chunk(s, "Here is a hint: ")
            await self.chunk(s, f"{text[13:]}. ")
            fut = asyncio.get_running_loop().create_future()
            self.fin_wait[s] = fut
            self.closed_units.add(s)
            await self.send(SpeechCancelFrame(speech_id=s))
            heard = await fut
            self.cancelled.append({"speech_id": s, "heard": heard, "generated": self.generated[s]})
            if FAULT == "respond_after_cancel":
                await self.chunk(s, SENT)
                await self.send(SpeechEndFrame(speech_id=s))
            self.open_unit.pop(turn, None)
            await self.say(turn, "Let me put that differently.")
        elif text.startswith("wait then "):
            s = await self.start(turn)
            await asyncio.sleep(0.5)
            await self.chunk(s, f"delayed {text[10:]}")
            await self.end(s, turn)
        elif text == "raise":
            return
        elif text.startswith("speak then raise "):
            await self.say(turn, text[17:])
        elif text.startswith("do "):
            await self.say(turn, "on it")
            name = "openPanel" if FAULT == "wrong_action" else "open_panel"
            payload = {"foo": "baz"} if FAULT == "wrong_payload" else {"foo": "bar"}
            await self.send(RTVIFrame(type=RTVIType.UI_COMMAND, data={"command": name, "payload": payload}))
            if FAULT == "bad_frame_after_action":
                from voqalize.sdk.wire import _frames_pb2 as pb
                env = pb.Envelope()
                env.rtvi.type = pb.RTVI_TYPE_UI_COMMAND
                env.rtvi.data = "{"
                await self.ws.send(env.SerializeToString())
        else:
            await self.say(turn, f"you said {text}")

    async def on_finalize(self, f: FinalizeFrame):
        fut = self.fin_wait.pop(f.speech_id, None)
        if fut is not None and not fut.done():
            fut.set_result(f.heard_text)
        text = f.heard_text
        if FAULT == "heard_generated":
            text = self.generated.get(f.speech_id, text)
        if FAULT == "commit_empty":
            self.messages.append({"role": "assistant", "content": text})
            return
        if text:
            self.messages.append({"role": "assistant", "content": text})

    async def on_rtvi(self, f: RTVIFrame):
        if f.type is not RTVIType.CLIENT_MESSAGE or not isinstance(f.data, dict):
            return
        name, payload = f.data.get("t"), f.data.get("d") or {}
        if name == DUMP:
            self.dumps += 1
            if FAULT == "answer_first_dump_only" and self.dumps > 1:
                return
            if FAULT == "chunk_on_dump" and self.last_sid:
                await self.send(SpeechChunkFrame(speech_id=self.last_sid, text=" (late)"))
            state = {"messages": list(self.messages), "app_messages": list(self.app_messages),
                     "cancelled": list(self.cancelled)}
            if FAULT == "unicode_history":
                state["messages"] = [dict(m, content=m["content"] + " café 'q' \"d\" \x07 \U0001f600  ") for m in self.messages]
            if FAULT == "extra_keys":
                state["messages"] = [dict(m, t=1.5e-7, n=10**20, f=float("inf")) for m in self.messages]
            await self.send(RTVIFrame(type=RTVIType.UI_COMMAND, data={"command": STATE, "payload": state}))
            return
        self.app_messages.append({"name": name, "data": payload})
        if FAULT == "speak_on_app_message":
            self.messages.append({"role": "assistant", "content": "I saw that"})
            await self.say(1, "I saw that")


async def handler(ws):
    q = dict(parse_qsl(urlsplit(ws.request.path).query))
    sid = q.get("session_id")
    auth = ws.request.headers.get("Authorization")
    if KEYS is not None and FAULT != "accept_bad_token" and FAULT not in ("configure_then_close",):
        if verify_token(auth, sid, public_keys=KEYS, allow_unverified=False) is None:
            if FAULT == "close_nostatus":
                ws.protocol.send_close()  # close frame with no status code
                for data in ws.protocol.data_to_send():
                    ws.transport.write(data)
                await asyncio.sleep(0.2)
                ws.transport.close()
                return
            if FAULT == "drop_tcp":
                ws.transport.abort()
                return
            await ws.close(code=4000, reason="unauthorized")
            return
    if FAULT == "configure_then_close" and KEYS is not None:
        if verify_token(auth, sid, public_keys=KEYS, allow_unverified=False) is None:
            ser = WireSerializer()
            await ws.send(await ser.serialize(ConfigureFrame(request_id=1, config=Config())))
            await ws.close(code=4000, reason="unauthorized")
            return
    s = Sess(ws)
    try:
        async for raw in ws:
            if isinstance(raw, str):
                continue
            f = await s.ser.deserialize_message(raw)
            if isinstance(f, SessionStartFrame):
                async def greet():
                    if FAULT == "slow_greeting":
                        await asyncio.sleep(float(__import__("os").environ.get("GREET_DELAY", "2.9")))
                    await s.say(1, GREETING)
                asyncio.create_task(greet())
            elif isinstance(f, UserMessageFrame):
                s.messages.append({"role": "user", "content": f.text})
                s.tasks[f.turn_id] = asyncio.create_task(s.handle_user(f.turn_id, f.text))
            elif isinstance(f, UserIdleFrame):
                async def idle(t=f.turn_id, lvl=f.level):
                    if FAULT == "idle_level_ignored":
                        lvl = 1
                    await s.say(t, f"still there {lvl}")
                asyncio.create_task(idle())
            elif isinstance(f, InterruptionFrame):
                if FAULT == "echo_interruption":
                    await s.send(InterruptionFrame(through_turn=f.through_turn))
                if FAULT == "ignore_barge_in":
                    continue
                for t, task in list(s.tasks.items()):
                    if t <= f.through_turn and not task.done():
                        task.cancel()
            elif isinstance(f, FinalizeFrame):
                await s.on_finalize(f)
            elif isinstance(f, RTVIFrame):
                await s.on_rtvi(f)
    except Exception:
        pass


def process_request(conn, request):
    if FAULT != "http_401":
        return None
    q = dict(parse_qsl(urlsplit(request.path).query))
    if verify_token(request.headers.get("Authorization"), q.get("session_id"), public_keys=KEYS, allow_unverified=False) is None:
        return conn.respond(401, "nope\n")
    return None


async def main():
    async with serve(handler, "127.0.0.1", PORT, process_request=process_request):
        await asyncio.Future()


asyncio.run(main())
