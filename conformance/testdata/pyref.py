"""Host the Python kit's reference brain for the Go kit's end-to-end test.

    python -I conformance/testdata/pyref.py <public-key.pem>

Serves voqalize.conformance.ConformanceBrain on an ephemeral localhost port
(verifying tokens against the given public key), prints the URL as one line,
and runs until stdin closes.
"""

from __future__ import annotations

import asyncio
import sys
from pathlib import Path

from voqalize.conformance import ConformanceBrain, brain_server


async def main() -> None:
    public_pem = Path(sys.argv[1]).read_text()
    async with brain_server(ConformanceBrain, public_keys=public_pem) as server:
        print(server.url, flush=True)
        await asyncio.get_running_loop().run_in_executor(None, sys.stdin.read)


if __name__ == "__main__":
    asyncio.run(main())
