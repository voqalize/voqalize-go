# wire/

Python counterpart: `voqalize.sdk.wire` (`frames.py`, `serializer.py`, `transport.py`).

- **`serializer.go`:** `WireSerializer`.
  - `Serialize`, `Deserialize` (strict) and `DeserializeMessage` (lenient) must give Python's exact bytes and decoded values.
  - Layer 2 of the bench checks every golden case in `parity/golden/frames.json`.
  - The test that writes Go's raw results is `internal/golden` (`TestGoldenResults`); the report, not the test, judges.
- **`json.go`:** `wire.JSON` holds `SessionStart.Init` and `RTVI.Data` as text in Python `json.dumps` form: key order kept, `", "`/`": "` separators, ASCII-escaped, exact numbers. The rules live in `internal/pyjson`. Never round-trip these through `encoding/json`, which sorts keys and loses precision.
- **`frames.go`, `enums.go`:** a frame is a sealed `wire.Frame`. `ErrorCode` and `RTVIType` live here, not in the root package, to avoid an import cycle. Ids on the wire are `uint64`. Python's `X | None` becomes a pointer.
- **`config.go`, `config_validate.go`:**
  - Section fields are pointers, so unset is different from zero.
  - `Validate` returns `*ConfigError` with Python's `__post_init__` messages, word for word.
  - There is no `Voice` or `Language` enum: voices and languages are strings. The decoder still reads the deprecated enum fields.
  - The 27 golden cases that encode a `Language` enum are exempt on encode only.
- **`transport.go`:** `Wire`, `MultiplexedWire`, `WireConfig`, `PermanentClose`, `AuthRejected`. The connection logic itself is in `internal/transport`.
  - A zero `WireConfig` field means Python's default; a negative value means zero.
  - Keepalive pings every 20 s, with a 20 s timeout.
  - Cancelling a `Send`'s ctx mid-write closes the socket.

Protobuf errors carry a randomly chosen separator (`proto:` followed by a space or a no-break space). Anything committed that contains their text must use a stable form, as `internal/golden` does.
