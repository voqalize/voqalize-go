# voice/

Python counterpart: `voqalize.sdk.voice` (`VoiceCore`) and the tool parts of `_portable.py`. The design is
in `doc/phase4-seams.md`. Its section 7 lists the accepted differences.

- **`turn.go`:** the turn loop, following Python's `_respond_turn` step for step:
  - units open lazily;
  - each call runs after the speech before it has gone out;
  - `NeedsResultNow` hops, up to `MaxToolHops` (0 means 6), and the last hop may not call a tool;
  - one retry for a leaked or malformed call, with `RetryText`;
  - barge-in clean-up;
  - heard-truth reconcile, where finalizes match the oldest unit of their own socket first (`ForgetUnfinalized` names the new socket when a redial keeps the core);
  - turn steps.
- **Locking contract:** the core clones history and calls `Provider.ModelStream` while it holds `c.mu`. A provider must copy everything it needs at that moment and only fetch lazily, because `OnFinalize` rewrites part text concurrently.
- **A call whose unit a finalize already dropped:** the tool runs, nothing is filed, and the turn ends with an error, as in Python. Never send a result for a call that is no longer in the context.
- **`provider.go`:** `Provider[M, R]` has one method per Python provider hook. Turns, parts and calls are pointers, because the core finds them again by identity, as Python uses `is`.
- **`tool.go`, `toolschema.go`:**
  - `NewTool[Args, Result]` declares a tool. Go can't read a function's signature, so the name, description and schema are explicit.
  - The schema comes from the root package's generator (`laxhook.ToolSchema`), as pydantic writes a tool's model.
  - `Tool.Param` names the parameter Gemini sees (`FlatParams`: the fields themselves).
  - Arguments are decoded with the root package's lax reader (`internal/laxhook`).
  - A refusal is a `*ArgumentsError`.
- **Leaked-call detection** is in `internal/callguard`. The renderer used by tests and the bench is in `internal/voicehook`.

Tests use an in-package fake provider. `voicehook.SetClock` puts a fake clock on the core, and a nil
`*voqalize.Session` is accepted (no steps are reported). `testdata/field_tags/` holds
each construct of `Field(...)` as Python declares and reads it, for both providers. The pydantic argument table is in
`testdata/tool_args/` and is regenerated with `gen.py` under `PARITY_PYTHON`.
