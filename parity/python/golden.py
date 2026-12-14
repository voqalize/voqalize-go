"""Write parity/golden/frames.json: the pinned Python SDK's bytes for every case.

Each case names a frame class of ``voqalize.sdk.wire``, the constructor
arguments as JSON (``fields``), and the hex of what ``WireSerializer.serialize``
writes for it. Every case is also read back with the SDK's own deserializer and
must come back equal and re-encode to the same bytes; a case that does not is a
hard failure, not a skipped one. What strict ``deserialize`` returns is written
as ``decoded`` (every field, enums as plain values), and ``decoded`` must
itself re-encode to ``hex``.

    parity/.venv/bin/python parity/python/golden.py            # writes the file
    parity/.venv/bin/python parity/python/golden.py --check    # exit 1 if stale

The case list starts from gato's
``gato/internal/brain/wire/testdata/sdk_agreement.py`` (every name there is
kept, built the 0.18 way) and adds: every frame type the serializer encodes,
every ``RTVIType``, every ``ErrorCode``, every ``Capability``, every
``Language`` on ``tts``, each ``Config`` section alone and all of them
together, and edge values (empty, None, unicode, integer limits, JSON the two
languages' encoders write differently). Then decode-only cases (``decode_*``):
hand-built bytes a newer Voqalize may send, with what the SDK's strict and
lenient deserializers return (parity/CONTRACT.md, "Decode-only cases"),
including the Requests an older brain may send (``from_brain``).

How ``fields`` reads (README.md has the same):
- Keys are constructor keyword arguments; a key left out takes the default.
- ``ErrorCode``, ``RTVIType`` and ``Capability`` fields hold the enum's value.
- ``config`` is an object of sections (``tts``, ``stt``, ``idle``, ``ack``,
  ``redial``, ``late``); a missing or null section is ``None``.
- In the ``Voice | str`` and ``Language | str`` config fields a JSON string is
  passed as a string, and ``{"enum": "Language", "value": "hi"}`` is the enum
  member. The difference reaches the bytes: a ``Language`` member on ``tts``
  is written to the enum field, a string to ``language_tag``.
- ``init`` and RTVI ``data`` are passed as decoded, key order as written here;
  the SDK writes them with ``json.dumps`` defaults (", " and ": " separators,
  ASCII-only escapes, insertion order), and that text is inside the bytes.
"""

from __future__ import annotations

import os

# Hermetic: clear VOQAL_*/VOQALIZE_* before the SDK is imported (it reads some
# at import time), so the output is the release's own behaviour on any machine.
for _var in [v for v in os.environ if v.startswith("VOQAL")]:
    del os.environ[_var]

import argparse  # noqa: E402
import asyncio  # noqa: E402
import dataclasses  # noqa: E402
import enum as _enum  # noqa: E402
import importlib.metadata  # noqa: E402
import json  # noqa: E402
import math  # noqa: E402
import sys  # noqa: E402
from pathlib import Path  # noqa: E402
from typing import Any  # noqa: E402

from google.protobuf import json_format  # noqa: E402
from loguru import logger  # noqa: E402

from voqalize.sdk.wire import (  # noqa: E402
    AckConfig,
    Capability,
    Config,
    ErrorCode,
    IdleConfig,
    Language,
    LateConfig,
    RedialConfig,
    RTVIType,
    SttConfig,
    TtsConfig,
    Voice,
    WireSerializer,
)
from voqalize.sdk.wire import _frames_pb2 as pb  # noqa: E402
from voqalize.sdk.wire import frames as wire_frames  # noqa: E402
from voqalize.sdk.wire.frames import RTVI_TO_APP, WIRE_FRAME_CLASSES  # noqa: E402

# The lenient decoder logs each body it skips; the cases record that it skips.
logger.disable("voqalize")

HERE = Path(__file__).resolve().parent
PARITY = HERE.parent
OUT = PARITY / "golden" / "frames.json"
PIN = (PARITY / "PIN").read_text().strip()
DIST, _, PINNED_VERSION = PIN.partition("==")

TO = "to_brain"
FROM = "from_brain"

U64_MAX = 2**64 - 1
U32_MAX = 2**32 - 1

SECTIONS: dict[str, type] = {
    "tts": TtsConfig,
    "stt": SttConfig,
    "idle": IdleConfig,
    "ack": AckConfig,
    "redial": RedialConfig,
    "late": LateConfig,
}
ENUMS: dict[str, type] = {"Voice": Voice, "Language": Language}


def enum(name: str, value: str) -> dict[str, str]:
    return {"enum": name, "value": value}


GAURI = enum("Voice", Voice.AURIVOX_GAURI.value)
HI = enum("Language", Language.HI.value)


# ─── The cases ────────────────────────────────────────────────────────────────


def case(case_name: str, direction: str, frame: str, /, **fields: Any) -> dict[str, Any]:
    return {"name": case_name, "direction": direction, "frame": frame, "fields": fields}


def configure(name: str, request_id: int, **config: Any) -> dict[str, Any]:
    return case(name, FROM, "ConfigureFrame", request_id=request_id, config=config)


def gato_cases() -> list[dict[str, Any]]:
    """sdk_agreement.py's cases, unchanged but for the 0.18 spellings it picks
    at run time (Voice.AURIVOX_GAURI; stt languages as a list)."""
    return [
        case("session_start", TO, "SessionStartFrame", session_id="s-1", turn_id=1, init={"a": 1, "b": "नमस्ते"}),
        case("session_start_empty_init", TO, "SessionStartFrame", session_id="s-2", turn_id=1),
        case("session_start_capabilities", TO, "SessionStartFrame", session_id="s-3", turn_id=1,
             capabilities=["speech_cancel"]),
        case("user_message", TO, "UserMessageFrame", turn_id=2, text="hello, world"),
        case("user_idle", TO, "UserIdleFrame", turn_id=3, level=2, idle_ms=30000),
        case("interruption", TO, "InterruptionFrame", through_turn=5),
        case("finalize", TO, "FinalizeFrame", speech_id=7, heard_text="Once upon a time, नमस्ते"),
        case("finalize_empty", TO, "FinalizeFrame", speech_id=8, heard_text=""),
        case("response_ok", TO, "ResponseFrame", request_id=9, accepted=True),
        case("response_rejected", TO, "ResponseFrame", request_id=10, accepted=False, detail="no"),
        case("speech_start", FROM, "SpeechStartFrame", speech_id=11, turn_id=4),
        case("speech_chunk", FROM, "SpeechChunkFrame", speech_id=11, text="Hi."),
        case("speech_end", FROM, "SpeechEndFrame", speech_id=11),
        case("speech_cancel", FROM, "SpeechCancelFrame", speech_id=11),
        configure("configure_all", 12,
                  tts={"voice": GAURI, "language": HI},
                  stt={"languages": ["hi"], "patience": 0},
                  idle={"timeout_ms": 0}),
        configure("configure_idle_only", 13, idle={"timeout_ms": 1500}),
        configure("configure_none", 14),
        case("rtvi_server_message", FROM, "RTVIFrame", type="server-message", data={"x": [1, 2]}, id="m1", turn_id=4),
        case("rtvi_client_message", TO, "RTVIFrame", type="client-message", data={"t": "ping", "d": {}}),
        case("rtvi_null_data", FROM, "RTVIFrame", type="ui-command", data=None),
        case("end", TO, "EndFrame"),
        case("cancel", TO, "CancelFrame", reason="bye"),
        case("cancel_none", TO, "CancelFrame"),
        case("error", TO, "ErrorFrame", code="protocol", message="bad", fatal=False),
        case("error_fatal", TO, "ErrorFrame", code="internal", message="gone", fatal=True),
        case("session_start_string_config", TO, "SessionStartFrame", session_id="s-4", turn_id=1,
             capabilities=["speech_cancel", "string_config"]),
        configure("configure_strings", 15,
                  tts={"voice": "gemini/kore", "language": "en-IN"},
                  stt={"language": "en-IN"}),
        case("response_rejected_code", TO, "ResponseFrame", request_id=16, accepted=False, detail="no",
             code="unsupported_language"),
        case("error_unsupported_voice", TO, "ErrorFrame", code="unsupported_voice", message="who", fatal=False),
        case("error_invalid_request", TO, "ErrorFrame", code="invalid_request", message="both", fatal=False),
        case("session_start_turn_steps", TO, "SessionStartFrame", session_id="s-5", turn_id=1,
             capabilities=["speech_cancel", "string_config", "turn_steps"]),
        case("turn_step_model", FROM, "TurnStepFrame", turn_id=4, kind="model", name="gemini-3.5-flash",
             provider="google", start_ms=12, duration_ms=900, first_output_ms=410,
             counts={"input_tokens": 5120, "cached_input_tokens": 4096, "cache_write_tokens": 128,
                     "output_tokens": 64, "reasoning_tokens": 300}),
        case("turn_step_tool", FROM, "TurnStepFrame", turn_id=5, kind="tool", name="open_section",
             start_ms=610, duration_ms=40),
        case("turn_step_zero", FROM, "TurnStepFrame", turn_id=6, kind="database", name="orders",
             first_output_ms=0, counts={"rows": 0}),
    ]


def extra_cases() -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    add = out.append

    # Session start: every capability, alone and together; wire versions; init JSON.
    for cap in Capability:
        add(case(f"session_start_capability_{cap.name.lower()}", TO, "SessionStartFrame",
                 session_id="s-cap", turn_id=1, capabilities=[cap.value]))
    add(case("session_start_capabilities_all", TO, "SessionStartFrame", session_id="s-6", turn_id=1,
             capabilities=sorted(c.value for c in Capability)))
    add(case("session_start_defaults", TO, "SessionStartFrame"))
    add(case("session_start_wire_version_old", TO, "SessionStartFrame", session_id="s-7", turn_id=1,
             wire_version=2))
    add(case("session_start_wire_version_zero", TO, "SessionStartFrame", session_id="s-8", turn_id=1,
             wire_version=0))
    add(case("session_start_max_turn", TO, "SessionStartFrame", session_id="s-9", turn_id=U64_MAX,
             wire_version=U32_MAX))
    add(case("session_start_init_key_order", TO, "SessionStartFrame", session_id="s-10", turn_id=1,
             init={"zeta": 1, "alpha": 2, "mid": {"b": 1, "a": 2}}))
    add(case("session_start_init_nested", TO, "SessionStartFrame", session_id="s-11", turn_id=1,
             init={"user": {"name": "Saanvi", "tags": ["a", "b"], "vip": True, "note": None},
                   "empty_obj": {}, "empty_list": [], "empty_str": ""}))
    add(case("session_start_init_numbers", TO, "SessionStartFrame", session_id="s-12", turn_id=1,
             init={"int": 42, "neg": -7, "float": 1.5, "tenth": 0.1, "big_float": 1e16,
                   "tiny": 1e-7, "neg_zero": -0.0, "beyond_2_53": 9007199254740993, "zero": 0}))
    add(case("session_start_init_unicode", TO, "SessionStartFrame", session_id="s-13", turn_id=1,
             init={"hindi": "नमस्ते", "emoji": "😀👍🏽", "cjk": "你好", "rtl": "مرحبا",
                   "combining": "é", "escapes": "quote\" back\\ nl\n tab\t", "html": "<a href='x'>&</a>",
                   "slash": "a/b", "control": "\u0001\u001f", "नाम": "key not ascii"}))
    add(case("session_start_unicode_id", TO, "SessionStartFrame", session_id="सत्र-😀", turn_id=1))

    # User turns.
    add(case("user_message_language", TO, "UserMessageFrame", turn_id=2, text="नमस्ते", language="hi-IN"))
    add(case("user_message_empty", TO, "UserMessageFrame"))
    add(case("user_message_unicode", TO, "UserMessageFrame", turn_id=3,
             text="😀 你好 مرحبا é \"quoted\" \\ \n new line"))
    add(case("user_message_max_turn", TO, "UserMessageFrame", turn_id=U64_MAX, text="last"))
    add(case("user_idle_defaults", TO, "UserIdleFrame"))
    add(case("user_idle_max", TO, "UserIdleFrame", turn_id=U64_MAX, level=U32_MAX, idle_ms=U32_MAX))
    add(case("interruption_zero", TO, "InterruptionFrame"))
    add(case("interruption_max", TO, "InterruptionFrame", through_turn=U64_MAX))
    add(case("finalize_unicode", TO, "FinalizeFrame", speech_id=9, heard_text="😀 你好"))
    add(case("finalize_max", TO, "FinalizeFrame", speech_id=U64_MAX, heard_text="x"))

    # Speech units.
    add(case("speech_start_defaults", FROM, "SpeechStartFrame"))
    add(case("speech_start_max", FROM, "SpeechStartFrame", speech_id=U64_MAX, turn_id=U64_MAX))
    add(case("speech_chunk_empty", FROM, "SpeechChunkFrame", speech_id=12, text=""))
    add(case("speech_chunk_unicode", FROM, "SpeechChunkFrame", speech_id=12,
             text="नमस्ते! 😀 How can I help?"))
    add(case("speech_end_zero", FROM, "SpeechEndFrame"))
    add(case("speech_cancel_max", FROM, "SpeechCancelFrame", speech_id=U64_MAX))

    # Turn steps.
    add(case("turn_step_defaults", FROM, "TurnStepFrame"))
    add(case("turn_step_max", FROM, "TurnStepFrame", turn_id=U64_MAX, kind="model", name="m",
             provider="p", start_ms=U32_MAX, duration_ms=U32_MAX, first_output_ms=U32_MAX,
             counts={"z_last": U64_MAX, "a_first": 1, "मात्रा": 2}))

    # Configure: each section alone.
    configure_alone = [
        ("configure_tts_only_voice_enum", {"tts": {"voice": GAURI}}),
        ("configure_tts_only_voice_string", {"tts": {"voice": "aurivox-1/ananya"}}),
        ("configure_tts_only_empty", {"tts": {}}),
        ("configure_stt_only_patience", {"stt": {"patience": 7}}),
        ("configure_stt_only_model", {"stt": {"model": "audira-multi"}}),
        ("configure_stt_only_empty", {"stt": {}}),
        ("configure_idle_only_zero", {"idle": {"timeout_ms": 0}}),
        ("configure_idle_only_empty", {"idle": {}}),
        ("configure_ack_only_on", {"ack": {"enabled": True}}),
        ("configure_ack_only_off", {"ack": {"enabled": False}}),
        ("configure_ack_only_empty", {"ack": {}}),
        ("configure_redial_only_on", {"redial": {"enabled": True}}),
        ("configure_redial_only_off", {"redial": {"enabled": False}}),
        ("configure_redial_only_empty", {"redial": {}}),
        ("configure_late_only_all", {"late": {"enabled": True, "after_ms": 20000, "text": "One moment, please."}}),
        ("configure_late_only_off", {"late": {"enabled": False}}),
        ("configure_late_only_default_text", {"late": {"text": ""}}),
        ("configure_late_only_unicode_text", {"late": {"text": "एक पल रुकिए 😀"}}),
        ("configure_late_only_empty", {"late": {}}),
    ]
    for i, (name, config) in enumerate(configure_alone):
        add(configure(name, 100 + i, **config))

    # Configure: sections together.
    add(configure("configure_every_section", 200,
                  tts={"voice": GAURI, "language": HI},
                  stt={"languages": ["hi", "en"], "model": "audira-multi", "patience": 10},
                  idle={"timeout_ms": 30000},
                  ack={"enabled": False},
                  redial={"enabled": True},
                  late={"enabled": True, "after_ms": 5000, "text": "Still working on it."}))
    add(configure("configure_every_section_empty", 201,
                  tts={}, stt={}, idle={}, ack={}, redial={}, late={}))
    add(configure("configure_every_section_strings", 202,
                  tts={"voice": "gemini/kore", "language": "ta"},
                  stt={"languages": ["ta", "en"], "model": "audira-1-multi"},
                  idle={"timeout_ms": 1}, ack={"enabled": True}, redial={"enabled": False},
                  late={"after_ms": 120000}))
    # Configure: the language legs, every spelling.
    add(configure("configure_language_enum_both_legs", 210,
                  tts={"language": HI}, stt={"languages": [HI]}))
    add(configure("configure_language_tag_tts_enum_stt", 211,
                  tts={"language": "as"}, stt={"languages": [enum("Language", "as")]}))
    add(configure("configure_language_deprecated_stt_language", 212,
                  tts={"language": "ta"}, stt={"language": "ta"}))
    add(configure("configure_language_deprecated_and_list", 213,
                  tts={"language": "hi"}, stt={"language": "hi", "languages": ["hi", "en"], "model": "audira-multi"}))
    add(configure("configure_language_every_enum", 214,
                  tts={"language": HI}, stt={"languages": [enum("Language", lang.value) for lang in Language],
                                             "model": "audira-multi"}))
    add(configure("configure_language_unicode_tag", 215,
                  tts={"language": "x-नया"}, stt={"languages": ["x-नया"]}))
    # Every Language member on tts, so every tts.language number is on the wire.
    for lang in Language:
        member = enum("Language", lang.value)
        add(configure(f"configure_tts_language_{lang.name.lower()}", 216,
                      tts={"language": member}, stt={"languages": [member]}))
    add(configure("configure_max_request_id", U64_MAX, idle={"timeout_ms": U32_MAX}))
    for voice in Voice:
        add(configure(f"configure_voice_{voice.name.lower()}", 300, tts={"voice": enum("Voice", voice.value)}))

    # Responses: accepted, and rejected with every code a response carries back.
    add(case("response_defaults", TO, "ResponseFrame"))
    add(case("response_ok_max", TO, "ResponseFrame", request_id=U64_MAX, accepted=True))
    add(case("response_rejected_unicode", TO, "ResponseFrame", request_id=17, accepted=False,
             detail="आवाज़ उपलब्ध नहीं 😀"))
    for code in ErrorCode:
        if code is ErrorCode.UNKNOWN:
            continue  # written as UNSPECIFIED, which reads back as code=None: not a round trip
        add(case(f"response_rejected_code_{code.name.lower()}", TO, "ResponseFrame",
                 request_id=18, accepted=False, detail=f"{code.value}", code=code.value))

    # RTVI: every type, in the direction the SDK lets it travel, and payload shapes.
    for t in RTVIType:
        direction = FROM if t in RTVI_TO_APP else TO
        add(case(f"rtvi_type_{t.name.lower()}", direction, "RTVIFrame", type=t.value,
                 data={"type": t.value, "n": 1}))
    for name, data in [
        ("number", 42),
        ("float", 2.5),
        ("string", "hello"),
        ("empty_string", ""),
        ("bool", False),
        ("list", [1, "two", None, {"k": []}]),
        ("empty_object", {}),
        ("unicode", {"text": "नमस्ते 😀", "ключ": "значение"}),
        ("key_order", {"b": 1, "a": {"d": 2, "c": 3}}),
    ]:
        add(case(f"rtvi_data_{name}", FROM, "RTVIFrame", type="server-message", data=data))
    add(case("rtvi_id_and_turn", FROM, "RTVIFrame", type="server-response", data={"ok": True}, id="req-7",
             turn_id=9))
    add(case("rtvi_id_empty_turn_zero", FROM, "RTVIFrame", type="server-response", data=None, id="", turn_id=0))
    add(case("rtvi_turn_max", FROM, "RTVIFrame", type="ui-command", data=None, turn_id=U64_MAX))
    add(case("rtvi_defaults", FROM, "RTVIFrame"))

    # Lifecycle and errors.
    add(case("end_from_brain", FROM, "EndFrame"))
    add(case("cancel_unicode", TO, "CancelFrame", reason="अलविदा 😀"))
    for code in ErrorCode:
        add(case(f"error_code_{code.name.lower()}", TO, "ErrorFrame", code=code.value,
                 message=f"{code.value} happened", fatal=False))
    add(case("error_defaults", TO, "ErrorFrame"))
    add(case("error_from_brain_wire_version", FROM, "ErrorFrame", code="wire_version",
             message="wire version mismatch: Voqalize speaks 2, this SDK speaks 3", fatal=True))
    add(case("error_from_brain_overload", FROM, "ErrorFrame", code="overload", message="bulk lane full",
             fatal=False))
    add(case("error_from_brain_internal", FROM, "ErrorFrame", code="internal",
             message="on_user_message failed: boom", fatal=True))
    add(case("error_unicode_message", TO, "ErrorFrame", code="rejected", message="नहीं 😀", fatal=False))
    return out


# ─── Decode-only cases: what a newer Voqalize may send ───────────────────────
#
# Bytes built by hand with the pb2 module (plus raw unknown fields), never by
# the SDK's encoder: there is no frame that encodes to them. Each records what
# strict `deserialize` and lenient `deserialize_message` return (or raise), as
# the SDK computes it; nothing in `expect*` is written by hand.


def varint(n: int) -> bytes:
    out = bytearray()
    while True:
        b = n & 0x7F
        n >>= 7
        out.append(b | (0x80 if n else 0))
        if not n:
            return bytes(out)


def raw_field(number: int, payload: bytes | int) -> bytes:
    """One protobuf field: length-delimited for bytes, varint for an int."""
    if isinstance(payload, int):
        return varint(number << 3 | 0) + varint(payload)
    return varint(number << 3 | 2) + varint(len(payload)) + payload


def envelope(**body: Any) -> pb.Envelope:
    """`envelope(rtvi={"type": 1, "data": "{}"})` -> an Envelope with that body set."""
    env = pb.Envelope()
    for name, fields in body.items():
        sub = getattr(env, name)
        sub.SetInParent()
        for k, v in fields.items():
            if isinstance(v, list):
                getattr(sub, k).extend(v)
            else:
                setattr(sub, k, v)
    return env


def body_number(name: str) -> int:
    return pb.Envelope.DESCRIPTOR.fields_by_name[name].number


UNKNOWN = 999  # a field or enum number no release has used


def decode_only_specs() -> list[tuple[str, str, str, pb.Envelope | None, bytes]]:
    """(name, direction, frame, envelope as built or None, bytes). `frame` names
    the frame class the bytes are about; "Envelope" when they carry no known
    body. `direction` is the way such a frame travels: a Request (Configure) is
    what a brain sends, read by whatever decodes it (an older SDK's spelling)."""
    out: list[tuple[str, str, str, pb.Envelope | None, bytes]] = []

    def add(name: str, frame: str, env: pb.Envelope | None, extra: bytes = b"", data: bytes | None = None,
            direction: str = TO) -> None:
        if data is None:
            assert env is not None
            data = env.SerializeToString(deterministic=True) + extra
        out.append((f"decode_{name}", direction, frame, env, data))

    # Bodies and fields this build does not know.
    add("empty_envelope", "Envelope", pb.Envelope(), data=b"")
    add("unknown_body", "Envelope", None, data=raw_field(UNKNOWN, b"\x08\x01"))
    add("unknown_body_varint", "Envelope", None, data=raw_field(UNKNOWN, 7))
    user = pb.UserMessage(turn_id=2, text="hi").SerializeToString(deterministic=True)
    add("unknown_field_in_body", "UserMessageFrame", None,
        data=raw_field(body_number("user_message"), user + raw_field(UNKNOWN, b"new") + raw_field(UNKNOWN + 1, 5)))
    add("unknown_field_beside_body", "UserMessageFrame", envelope(user_message={"turn_id": 2, "text": "hi"}),
        extra=raw_field(UNKNOWN, b"x"))
    add("invalid_utf8_text", "UserMessageFrame", None,
        data=raw_field(body_number("user_message"), raw_field(2, b"\xff\xfe")))
    add("truncated", "Envelope", None, data=raw_field(body_number("user_message"), user)[:-1])

    # Enum numbers this build does not know, and the zero values.
    add("capability_unspecified", "SessionStartFrame",
        envelope(session_start={"session_id": "s", "turn_id": 1, "capabilities": [pb.CAPABILITY_UNSPECIFIED]}))
    add("capability_unknown", "SessionStartFrame",
        envelope(session_start={"session_id": "s", "turn_id": 1,
                                "capabilities": [UNKNOWN, pb.CAPABILITY_SPEECH_CANCEL]}))
    add("error_code_unknown_number", "ErrorFrame",
        envelope(error={"code": UNKNOWN, "message": "new kind", "fatal": True}))
    add("error_code_unspecified", "ErrorFrame",
        envelope(error={"code": pb.ERROR_CODE_UNSPECIFIED, "message": "no kind"}))
    add("response_code_unknown_number", "ResponseFrame",
        envelope(response={"request_id": 3, "status": pb.STATUS_REJECTED, "detail": "no", "code": UNKNOWN}))
    add("response_status_unspecified", "ResponseFrame",
        envelope(response={"request_id": 4, "status": pb.STATUS_UNSPECIFIED}))
    add("response_status_unknown", "ResponseFrame",
        envelope(response={"request_id": 5, "status": UNKNOWN}))
    add("rtvi_type_unspecified", "RTVIFrame",
        envelope(rtvi={"type": pb.RTVI_TYPE_UNSPECIFIED, "data": "{}"}))
    add("rtvi_type_unknown", "RTVIFrame", envelope(rtvi={"type": UNKNOWN, "data": "{}"}))

    # JSON text the SDK reads with json.loads.
    add("session_start_init_empty_string", "SessionStartFrame",
        envelope(session_start={"session_id": "s", "turn_id": 1, "init": ""}))
    add("rtvi_data_empty_string", "RTVIFrame",
        envelope(rtvi={"type": pb.RTVI_TYPE_CLIENT_MESSAGE, "data": ""}))
    add("session_start_init_nonfinite", "SessionStartFrame",
        envelope(session_start={"session_id": "s", "turn_id": 1,
                                "init": '{"nan": NaN, "inf": Infinity, "ninf": -Infinity}'}))
    add("rtvi_data_nonfinite", "RTVIFrame",
        envelope(rtvi={"type": pb.RTVI_TYPE_CLIENT_MESSAGE, "data": '{"x": NaN, "y": [Infinity, -Infinity]}'}))
    add("rtvi_data_bare_nan", "RTVIFrame", envelope(rtvi={"type": pb.RTVI_TYPE_CLIENT_MESSAGE, "data": "NaN"}))
    add("session_start_init_combining_key", "SessionStartFrame",
        envelope(session_start={"session_id": "s", "turn_id": 1,
                                "init": '{"e\u0301": "decomposed", "\u00e9": "precomposed"}'}))
    add("session_start_init_duplicate_key", "SessionStartFrame",
        envelope(session_start={"session_id": "s", "turn_id": 1, "init": '{"a": 1, "a": 2}'}))
    add("session_start_init_not_object", "SessionStartFrame",
        envelope(session_start={"session_id": "s", "turn_id": 1, "init": "[1, 2]"}))
    add("session_start_init_invalid_json", "SessionStartFrame",
        envelope(session_start={"session_id": "s", "turn_id": 1, "init": '{"a": '}))

    # RTVI with an id and no turn_id.
    add("rtvi_id_without_turn", "RTVIFrame",
        envelope(rtvi={"type": pb.RTVI_TYPE_CLIENT_MESSAGE, "data": '{"t": "ping"}', "id": "req-1"}))

    # Requests (what a brain sends): no op, and the deprecated catalog spellings
    # an older SDK writes, including numbers this build does not know.
    def request(request_id: int, **config: dict[str, Any]) -> pb.Envelope:
        env = pb.Envelope()
        env.request.request_id = request_id
        env.request.configure.SetInParent()
        for section, fields in config.items():
            sub = getattr(env.request.configure, section)
            sub.SetInParent()
            for k, v in fields.items():
                if isinstance(v, list):
                    getattr(sub, k).extend(v)
                else:
                    setattr(sub, k, v)
        return env

    no_op = pb.Envelope()
    no_op.request.request_id = 7
    add("request_no_op", "Envelope", no_op, direction=FROM)
    add("configure_tts_voice_deprecated_enum", "ConfigureFrame",
        request(400, tts={"voice": pb.VOICE_OMNIVOICE_GAURI}), direction=FROM)
    add("configure_tts_voice_unknown_number", "ConfigureFrame",
        request(401, tts={"voice": UNKNOWN}), direction=FROM)
    add("configure_tts_language_unknown_number", "ConfigureFrame",
        request(402, tts={"language": UNKNOWN}), direction=FROM)
    add("configure_stt_language_unknown_number", "ConfigureFrame",
        request(403, stt={"language": UNKNOWN}), direction=FROM)
    add("configure_stt_language_tag_deprecated", "ConfigureFrame",
        request(404, stt={"language_tag": "ta"}), direction=FROM)
    add("configure_stt_language_tag_deprecated_with_tts", "ConfigureFrame",
        request(405, tts={"language_tag": "ta"}, stt={"language_tag": "ta"}), direction=FROM)
    add("configure_stt_language_deprecated_enum_with_tts", "ConfigureFrame",
        request(406, tts={"language": pb.LANGUAGE_HI}, stt={"language": pb.LANGUAGE_HI}), direction=FROM)
    return out


def jsonable(value: Any) -> Any:
    """A decoded frame's value in the `expect`/`decoded` convention: every enum
    member as its plain value (a Voice/Language member too: `"hi"`, never an
    enum tag), sets sorted, tuples as lists, dataclasses as objects of every
    field. A non-finite float, which JSON cannot hold, is
    `{"nonfinite": "NaN" | "Infinity" | "-Infinity"}`."""
    if isinstance(value, _enum.Enum):
        return value.value
    if isinstance(value, float) and not math.isfinite(value):
        return {"nonfinite": "NaN" if math.isnan(value) else ("Infinity" if value > 0 else "-Infinity")}
    if isinstance(value, frozenset | set):
        return sorted(jsonable(v) for v in value)
    if isinstance(value, list | tuple):
        return [jsonable(v) for v in value]
    if isinstance(value, dict):
        return {k: jsonable(v) for k, v in value.items()}
    if dataclasses.is_dataclass(value) and not isinstance(value, type):
        return {f.name: jsonable(getattr(value, f.name)) for f in dataclasses.fields(value)}
    return value


def render_frame(frame: Any) -> dict[str, Any]:
    """A decoded frame as `expect`/`decoded` hold it: `jsonable`, plus
    `TurnStepFrame.counts` (a protobuf map, whose order Python does not fix)
    with its keys sorted by code point."""
    out = jsonable(frame)
    if type(frame).__name__ == "TurnStepFrame":
        out["counts"] = dict(sorted(out["counts"].items()))
    return out


async def decode_outcome(read: Any, data: bytes) -> tuple[str, Any]:
    """("expect", fields or None) or ("expect_error", exception class name)."""
    try:
        frame = await read(data)
    except Exception as exc:  # noqa: BLE001 -- the class name is the result
        return "error", type(exc).__name__
    if frame is None:
        return "frame", None
    return "frame", {"frame": type(frame).__name__, "fields": render_frame(frame)}


async def decode_only_cases(ser: WireSerializer) -> list[dict[str, Any]]:
    cases = []
    for name, direction, frame, env, data in decode_only_specs():
        strict = await decode_outcome(ser.deserialize, data)
        lenient = await decode_outcome(ser.deserialize_message, data)
        if await decode_outcome(ser.deserialize, data) != strict:
            raise SystemExit(f"golden.py: decode-only case {name!r} decodes differently twice")
        for kind, got in (strict, lenient):
            if kind == "frame" and got is not None and got["frame"] != frame:
                raise SystemExit(f"golden.py: decode-only case {name!r} decodes to {got['frame']}, not {frame}")
        if env is None:
            # Raw bytes: show what protobuf itself reads from them (unknown
            # fields are not shown); {} when protobuf cannot parse them.
            env = pb.Envelope()
            try:
                env.ParseFromString(data)
            except Exception:  # noqa: BLE001
                env = pb.Envelope()
        built = json_format.MessageToDict(env, preserving_proto_field_name=True)
        out: dict[str, Any] = {"name": name, "direction": direction, "frame": frame, "fields": built,
                               "hex": data.hex(), "decode_only": True}
        kind, got = strict
        if kind == "error":
            out["expect_error"] = got
        else:
            out["expect"] = None if got is None else got["fields"]
        if lenient != strict:
            kind, got = lenient
            if kind == "error":
                out["expect_lenient_error"] = got
            else:
                out["expect_lenient"] = None if got is None else got["fields"]
        cases.append(out)
    return cases


# ─── Building frames from fields ──────────────────────────────────────────────


def named(value: Any) -> Any:
    """A `Voice | str` or `Language | str` value: a tagged object is the member."""
    if isinstance(value, dict):
        if set(value) != {"enum", "value"}:
            raise SystemExit(f"golden.py: bad enum tag {value!r}")
        return ENUMS[value["enum"]](value["value"])
    return value


def build_section(name: str, fields: dict[str, Any]) -> Any:
    kwargs = dict(fields)
    for key in ("voice", "language"):
        if key in kwargs:
            kwargs[key] = named(kwargs[key])
    if "languages" in kwargs:
        kwargs["languages"] = tuple(named(v) for v in kwargs["languages"])
    return SECTIONS[name](**kwargs)


def build(spec: dict[str, Any]) -> Any:
    cls = getattr(wire_frames, spec["frame"])
    kwargs = dict(spec["fields"])
    if "capabilities" in kwargs:
        kwargs["capabilities"] = frozenset(Capability(v) for v in kwargs["capabilities"])
    if "code" in kwargs and kwargs["code"] is not None:
        kwargs["code"] = ErrorCode(kwargs["code"])
    if spec["frame"] == "RTVIFrame" and "type" in kwargs:
        kwargs["type"] = RTVIType(kwargs["type"])
    if "config" in kwargs:
        sections = {k: build_section(k, v) for k, v in kwargs["config"].items() if v is not None}
        kwargs["config"] = Config(**sections)
    return cls(**kwargs)


# ─── Coverage and round trip ──────────────────────────────────────────────────


def check_coverage(specs: list[dict[str, Any]], frames: list[Any]) -> None:
    problems: list[str] = []
    names = [s["name"] for s in specs]
    dupes = sorted({n for n in names if names.count(n) > 1})
    if dupes:
        problems.append(f"duplicate case names {dupes}")
    kinds = {type(f) for f in frames}
    missing = [c.__name__ for c in WIRE_FRAME_CLASSES if c not in kinds]
    if missing:
        problems.append(f"frame types with no case: {missing}")
    rtvi = {f.type for f in frames if type(f).__name__ == "RTVIFrame"}
    if missing_rtvi := [t.name for t in RTVIType if t not in rtvi]:
        problems.append(f"RTVITypes with no case: {missing_rtvi}")
    errors = {f.code for f in frames if type(f).__name__ == "ErrorFrame"}
    if missing_codes := [c.name for c in ErrorCode if c not in errors]:
        problems.append(f"ErrorCodes with no ErrorFrame case: {missing_codes}")
    caps = {c for f in frames if type(f).__name__ == "SessionStartFrame" for c in f.capabilities}
    if missing_caps := [c.name for c in Capability if c not in caps]:
        problems.append(f"Capabilities with no case: {missing_caps}")
    configs = [f.config for f in frames if type(f).__name__ == "ConfigureFrame"]
    present = [frozenset(k for k in SECTIONS if getattr(c, k) is not None) for c in configs]
    for section in SECTIONS:
        if frozenset({section}) not in present:
            problems.append(f"no case with Config section {section!r} alone")
    if frozenset(SECTIONS) not in present:
        problems.append("no case with every Config section")
    if frozenset() not in present:
        problems.append("no case with an empty Config")
    tts_langs = {c.tts.language for c in configs if c.tts is not None}
    if missing_langs := [lang.name for lang in Language if lang not in tts_langs]:
        problems.append(f"Languages with no tts case: {missing_langs}")
    voices = {c.tts.voice for c in configs if c.tts is not None}
    if missing_voices := [v.name for v in Voice if v not in voices]:
        problems.append(f"Voices with no case: {missing_voices}")
    for direction in {s["direction"] for s in specs} - {TO, FROM}:
        problems.append(f"bad direction {direction!r}")
    if problems:
        raise SystemExit("golden.py: coverage:\n  " + "\n  ".join(problems))


def tts_language_enum(fields: dict[str, Any]) -> bool:
    """Whether a case's constructor fields put a `Language` member on tts."""
    tts = (fields.get("config") or {}).get("tts") or {}
    return isinstance(tts.get("language"), dict)


async def verify_decoded(ser: WireSerializer, spec: dict[str, Any], decoded: dict[str, Any], data: bytes) -> None:
    """`decoded`, built back into a frame, must re-encode to the case's bytes.

    The one place the SDK does not allow it: `decoded` renders a `Language`
    member on tts as its plain tag, and a plain tag encodes to
    `tts.language_tag`, not the enum field. Such a case must re-encode to the
    same bytes once that one value is made the member again."""
    rebuilt = build({"frame": spec["frame"], "fields": decoded})
    again = await ser.serialize(rebuilt)
    if again == data:
        return
    if tts_language_enum(spec["fields"]):
        fields = json.loads(json.dumps(decoded))
        fields["config"]["tts"]["language"] = enum("Language", fields["config"]["tts"]["language"])
        if await ser.serialize(build({"frame": spec["frame"], "fields": fields})) == data:
            return
    raise SystemExit(
        f"golden.py: case {spec['name']!r}: `decoded` re-encodes differently:\n"
        f"  hex:     {data.hex()}\n  decoded: {again.hex()}"
    )


async def encode_and_verify(ser: WireSerializer, name: str, frame: Any) -> bytes:
    data = await ser.serialize(frame)
    for read in (ser.deserialize, ser.deserialize_message):
        back = await read(data)
        if type(back) is not type(frame) or back != frame:
            raise SystemExit(
                f"golden.py: case {name!r} does not round-trip through {read.__name__}:\n"
                f"  built: {frame!r}\n  read:  {back!r}"
            )
        again = await ser.serialize(back)
        if again != data:
            raise SystemExit(
                f"golden.py: case {name!r} re-encodes differently after {read.__name__}:\n"
                f"  first: {data.hex()}\n  again: {again.hex()}"
            )
    return data


async def generate() -> dict[str, Any]:
    installed = importlib.metadata.version(DIST)
    if installed != PINNED_VERSION:
        raise SystemExit(f"golden.py: installed {DIST} is {installed}, parity/PIN says {PINNED_VERSION}")
    specs = gato_cases() + extra_cases()
    frames = [build(s) for s in specs]
    check_coverage(specs, frames)
    ser = WireSerializer()
    cases = []
    for spec, frame in zip(specs, frames, strict=True):
        data = await encode_and_verify(ser, spec["name"], frame)
        # What strict deserialize returns, in the decode-only `expect` convention.
        decoded = render_frame(await ser.deserialize(data))
        await verify_decoded(ser, spec, decoded, data)
        cases.append({**spec, "hex": data.hex(), "decoded": decoded})
    cases += await decode_only_cases(ser)
    names = [c["name"] for c in cases]
    if dupes := sorted({n for n in names if names.count(n) > 1}):
        raise SystemExit(f"golden.py: duplicate case names {dupes}")
    cases.sort(key=lambda c: c["name"])
    return {"source": f"{DIST} {installed}", "cases": cases}


def render(doc: dict[str, Any]) -> str:
    # No sort_keys: `fields` keeps the key order the bytes were made from.
    return json.dumps(doc, indent=2, ensure_ascii=False) + "\n"


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--check", action="store_true", help="exit 1 if the committed file differs")
    ap.add_argument("-o", "--out", default=str(OUT))
    args = ap.parse_args()
    text = render(asyncio.run(generate()))
    out = Path(args.out)
    if args.check:
        if not out.exists() or out.read_text() != text:
            print(f"{out} is stale; run parity/python/golden.py", file=sys.stderr)
            return 1
        return 0
    out.parent.mkdir(parents=True, exist_ok=True)
    out.write_text(text)
    print(f"wrote {out} ({len(json.loads(text)['cases'])} cases)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
