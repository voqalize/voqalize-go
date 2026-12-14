"""Shared helpers for the brainjwt Python parity scripts.

Runs inside the parity venv (make parity-python), which pins the Python SDK
(voqalize-agent-sdk), PyJWT and cryptography. Time is frozen so a case's
verdict does not depend on when it runs: PyJWT reads the clock through
`jwt.api_jwt.datetime`, the conformance minter through
`voqalize.conformance.wire_voqalize.datetime`; both are replaced with a class
whose now() returns FrozenClock.now.
"""

from __future__ import annotations

import base64
import datetime as _dt
import json

import jwt.api_jwt
import voqalize.conformance.wire_voqalize as wire_voqalize
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric import padding


class FrozenClock(_dt.datetime):
    now_ts: float = 0.0

    @classmethod
    def now(cls, tz=None):  # type: ignore[override]
        return _dt.datetime.fromtimestamp(cls.now_ts, tz=tz)


jwt.api_jwt.datetime = FrozenClock  # type: ignore[attr-defined]
wire_voqalize.datetime = FrozenClock  # type: ignore[attr-defined]

from voqalize.sdk.session import key_id, verify_token  # noqa: E402

__all__ = ["FrozenClock", "b64", "craft", "key_id", "verify_at", "mint_at"]


def b64(b: bytes) -> str:
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()


def craft(header, payload, key, hash_alg=hashes.SHA256) -> str:
    """Sign arbitrary header and payload (dicts, or raw JSON bytes) RS-style."""
    h = header if isinstance(header, bytes) else json.dumps(header, separators=(",", ":")).encode()
    p = payload if isinstance(payload, bytes) else json.dumps(payload, separators=(",", ":")).encode()
    signing = f"{b64(h)}.{b64(p)}"
    sig = key.sign(signing.encode(), padding.PKCS1v15(), hash_alg())
    return f"{signing}.{b64(sig)}"


def verify_at(now: float, token: str, session_id: str, keys: list[str]):
    """The SDK's verify_token at a frozen instant: claims, or None."""
    FrozenClock.now_ts = now
    return verify_token(token, session_id, public_keys=keys, allow_unverified=False)


def mint_at(now: float, private_pem: bytes, session_id: str, agent_id: str, account: str, ttl: int) -> str:
    """The conformance kit's _mint at a frozen instant."""
    FrozenClock.now_ts = now
    # jwt.encode tells a datetime claim by isinstance(v, api_jwt.datetime), so
    # the real class must be back while it runs.
    jwt.api_jwt.datetime = _dt.datetime  # type: ignore[attr-defined]
    try:
        return wire_voqalize._mint(
            private_key_pem=private_pem,
            session_id=session_id,
            agent_id=agent_id,
            ttl_seconds=ttl,
            account=account,
        )
    finally:
        jwt.api_jwt.datetime = FrozenClock  # type: ignore[attr-defined]
