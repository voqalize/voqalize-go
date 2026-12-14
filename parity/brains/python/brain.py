"""Host a brain for the parity bench's layer 4 (parity/CONTRACT.md).

    python -I parity/brains/python/brain.py {reference|plain} <public-key.pem>

``reference`` is the Python kit's ConformanceBrain; ``plain`` is PlainBrain
below, a brain implementing only on_user_message. Serves it on an ephemeral
localhost port (verifying tokens against the given public key), prints the
URL as one line, and runs until stdin closes. parity/brains/go is the same in
Go.
"""

from __future__ import annotations

import asyncio
import sys
from collections.abc import AsyncGenerator
from pathlib import Path

from voqalize.conformance import ConformanceBrain, brain_server
from voqalize.sdk import Brain, Session, Speech, SpeechChunk, SpeechEnd, SpeechStart, UserMessage

PLAIN_REPLY = "Happy to help with that."


class PlainBrain(Brain):
    """A minimal brain: it answers every turn in its own words and nothing else
    (no greeting, no other hook)."""

    async def on_user_message(
        self, session: Session, msg: UserMessage
    ) -> AsyncGenerator[Speech, None]:
        yield SpeechStart()
        yield SpeechChunk(PLAIN_REPLY)
        yield SpeechEnd()


BRAINS = {"reference": ConformanceBrain, "plain": PlainBrain}


async def main() -> None:
    if len(sys.argv) != 3 or sys.argv[1] not in BRAINS:
        sys.exit("usage: brain.py {reference|plain} <public-key.pem>")
    public_pem = Path(sys.argv[2]).read_text()
    async with brain_server(BRAINS[sys.argv[1]], public_keys=public_pem) as server:
        print(server.url, flush=True)
        await asyncio.get_running_loop().run_in_executor(None, sys.stdin.read)


if __name__ == "__main__":
    asyncio.run(main())
