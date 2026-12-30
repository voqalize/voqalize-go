# gemini/

Python counterpart: `voqalize.sdk.gemini` (`GeminiBrain`). Built on `google.golang.org/genai`, version
pinned in `go.mod` to match the Python extra's `google-genai`. `GeminiBrain` forwards every brain hook to a
`voice.VoiceCore` that drives the unexported provider in `provider.go`.

- **No network.** Tests and the bench feed a scripted stream through the one-method `gemini.Models` interface; `client.Models` satisfies it.
- **`declare.go`:** builds tool declarations as Python does through google-genai's `from_callable`:
  - the argument schema sits under one parameter, `args` unless `Tool.Param` names it (`voice.FlatParams`: the fields are the parameters);
  - `$defs` are lifted to the top;
  - Literal-style enums are written inline;
  - a plain model has no `additionalProperties`; Actions keep it.
- **Error texts** the model reads are google-genai's wrappers, copied byte for byte ("Failed to invoke function … because of error …", "Failed to parse parameter args …"). A refusal is detected with `errors.As(*voice.ArgumentsError)`, never by matching text.
- **Differences from Python that genai's Go client causes, all accepted and documented:**
  - It decodes call arguments into a map of floats, so keys are sorted and `1.0` reads as `1`; `Run` turns whole floats back into integers for display.
  - It re-encodes requests, so integers above 2^53 are rounded.
  - It cannot tell a zero usage count from an absent one, so a zero count is read as not reported.
- **A signature Go cannot say:** a model parameter with a default of its own is declared required. (A model with no fields is a type that embeds `voice.EmptyModel`.)
- **Request parity:** `TestRequestParity` compares HTTP bodies against `testdata/requests/python.json`, written by `probe.py` with Python's real google-genai client. Key case and empty values are normalized, as the test documents.
- **Concurrency:** `TestAFinalizeWhileARequestStreams` guards the locking contract in `voice/AGENTS.md`.
