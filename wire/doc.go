// Package wire is the Voqalize wire: the frames a brain and Voqalize exchange,
// the configuration a brain may ask for, and the protobuf serializer that turns
// one into the other.
//
// It matches the Python SDK's voqalize.sdk.wire (voqalize-agent-sdk 0.18.0)
// item by item; the parity bench in this repository's parity/ directory
// tracks which items are done.
//
// The wire has two planes. The voice plane (turns, speech units, what the user
// heard, the control leg) is Voqalize's own. The RTVI plane is a tunnel:
// [RTVIFrame] carries one whitelisted pipecat RTVI message verbatim.
//
// Every frame is a pointer to one of the structs below ([*SessionStartFrame],
// [*SpeechChunkFrame], ...); the set is closed, and [WireSerializer] encodes
// and decodes exactly that set. Only protobuf Envelope bytes cross the socket.
//
// How Python's types map here:
//   - Python int ids (turn_id, speech_id, request_id, through_turn) are uint64,
//     the protobuf type, so every value Python can put on the wire fits.
//   - Python "X | None" fields are pointers (*string, *bool, *uint64, ...), so
//     unset differs from zero exactly as None differs from 0 or "".
//   - Durations in milliseconds (idle_ms, after_ms, start_ms, ...) are
//     time.Duration, without the unit suffix; they are sent as whole
//     milliseconds (truncated toward zero), and a value below zero or above the
//     wire's uint32 range is a serialize error.
//   - JSON payloads (SessionStartFrame.Init, RTVIFrame.Data) are [JSON]: the
//     exact text Python's json.dumps writes.
//   - There is no Language or Voice enum: languages are BCP-47 tag strings and
//     voices are voice id strings. The deprecated enum fields are still read.
//   - Python constructor defaults that are not Go zero values (wire_version=3,
//     UserIdleFrame.level=1, ResponseFrame.accepted=True, ErrorFrame.code=
//     INTERNAL, RTVIFrame.type=SERVER_MESSAGE) are not applied by Go: set them.
package wire
