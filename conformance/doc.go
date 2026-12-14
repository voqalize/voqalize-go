// Package conformance is the conformance kit: a wire-compliant stand-in for
// Voqalize that drives a brain and checks it against the wire's MUSTs, the
// same kit as the Python SDK's voqalize.conformance (same 17 scenarios, same
// command grammar, same probe-and-skip, same verdict text).
//
// [VoqalizeDriver] stands in for Voqalize on the single-session ?session_id=
// direct leg, speaks the protobuf wire, models playout and heard-truth
// finalization the way real Voqalize does, and records everything the brain
// sends back. On top of it sit the named scenarios in [Catalog]. Run the whole
// thing with [RunSuite], from a Go test with [Run], or from the command line
// with `voqalize conformance` (cmd/voqalize).
//
// [ConformanceBrain] is the reference brain: it speaks the command grammar
// (the Grammar* constants) the deep scenarios use and echoes its committed
// state over the dump backchannel ([ConformanceDumpEvent] /
// [ConformanceStateAction]). [StartBrainServer] hosts any brain on a localhost
// WebSocket for a test.
//
// Passing this suite is the bar a brain must clear to be called voice-wire
// compatible. It is transport-narrow on purpose: the direct leg only, because
// from a brain's point of view the Cortex relay is the same per-session leg.
package conformance
