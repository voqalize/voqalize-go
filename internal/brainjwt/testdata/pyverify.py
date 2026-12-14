"""Answer the Go differential test (TestPythonAgreesWithGo) with the Python SDK.

Reads a JSON list of operations on stdin and writes a JSON list of answers:

    {"op": "verify", "token", "session_id", "keys", "now"} -> {"claims": {...} | null}
    {"op": "mint", "private_pem", "session_id", "agent_id",
     "organization_id", "ttl_seconds", "now"}               -> {"token": "..."}
    {"op": "key_id", "pem"}                                  -> {"kid": "..."}

Run by the Go test only when PARITY_PYTHON names the parity venv's
interpreter (parity/.venv/bin/python after make parity-python).
"""

from __future__ import annotations

import json
import logging
import pathlib
import sys
import warnings

sys.path.insert(0, str(pathlib.Path(__file__).parent))
warnings.simplefilter("ignore")
logging.disable(logging.CRITICAL)

from pyjwt_common import key_id, mint_at, verify_at  # noqa: E402

try:  # the SDK logs through loguru; keep stderr quiet
    from loguru import logger

    logger.remove()
except ImportError:
    pass


def answer(op: dict) -> dict:
    if op["op"] == "verify":
        claims = verify_at(op["now"], op["token"], op["session_id"], op["keys"])
        return {"claims": claims}
    if op["op"] == "mint":
        return {
            "token": mint_at(
                op["now"],
                op["private_pem"].encode(),
                op["session_id"],
                op["agent_id"],
                op["organization_id"],
                op["ttl_seconds"],
            )
        }
    if op["op"] == "key_id":
        return {"kid": key_id(op["pem"])}
    raise ValueError(f"unknown op {op['op']!r}")


json.dump([answer(op) for op in json.load(sys.stdin)], sys.stdout, ensure_ascii=True, allow_nan=False)
