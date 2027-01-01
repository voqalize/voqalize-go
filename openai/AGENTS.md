# openai/

Python counterpart: `voqalize.sdk.openai` (`OpenAIBrain`, Responses API). Built on
`github.com/openai/openai-go/v4`, version pinned in `go.mod` to match the Python extra's `openai`.
`OpenAIBrain` forwards every brain hook to a `voice.VoiceCore` that drives the unexported provider.

- **No network.** Tests and the bench feed a scripted stream through the one-method `openai.Responses` interface (`&client.Responses` satisfies it). openai-go decodes event types from JSON, so a fake must hand it real SSE JSON through `ssestream.NewStream`.
- **`request.go`:** builds the request Python builds:
  - instructions, `store: false`, no `previous_response_id`;
  - tools flat with `strict: false`, plus `tool_choice`, only when there are tools;
  - when reasoning is set, `reasoning.effort` and `include: ["reasoning.encrypted_content"]`;
  - a reasoning item goes back only if something follows it;
  - an assistant message goes back with the phase it came with, and words of two phases are two messages.
- **`response.go`:** which words of a response are spoken, as Python's `_Response`. `commentary` is held until another message's words replace it or the response ends, and the calls after it wait with it. An answer, or a message with no phase, never waits.
- **`stream.go`:** finished function calls become calls, and reasoning items are kept as Python dumps them. `response.failed` and `error` events produce Python's error text.
- **`run.go`:** argument decoding through `voice`, with Python's error texts (the JSON errors come from `internal/pyjson`, BOM included). Output JSON is written as pydantic writes it (`pyjson` with `PydanticFloats`). Map keys come out sorted, which is an accepted difference.
- **Request parity:** `testdata/python_requests.py` runs Python's OpenAIBrain on a real `AsyncOpenAI` client with a scripted transport and writes `python_requests.json`. Go must produce equal request bodies; key order doesn't matter.
- **Locking:** the layer has its own lock, always taken inside the core's lock. Keep it that way, or it can deadlock.
