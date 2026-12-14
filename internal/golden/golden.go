// Package golden holds the parity bench's layer-2 test, TestGoldenResults
// (golden_test.go): it runs the Go codec over every case in
// parity/golden/frames.json and, when PARITY_WRITE_RESULTS=1, writes what Go
// did to parity/golden/go-results.json (parity/CONTRACT.md, "Go golden
// results"). It records and never judges: the report compares.
//
// What it needs from the codec, beyond wire.WireSerializer:
//   - building a frame from a case's "fields" (constructor args as JSON),
//     applying Python's constructor defaults that are not Go zero values
//     (wire_version 3, UserIdleFrame.level 1, ResponseFrame.accepted true,
//     ErrorFrame.code "internal", RTVIFrame.type "server-message",
//     SessionStartFrame.init {}), and turning "init"/"data" into wire.JSON
//     with pyjson.Marshal of the ordered value (so key order and exact numbers
//     survive);
//   - rendering a decoded frame in the expect convention: every field, enum
//     fields as their plain value, capabilities a sorted list, init/data with
//     their key order (pyjson.Parse), counts with keys sorted by code point,
//     nil pointers as null, durations as integer milliseconds, non-finite
//     floats as {"nonfinite": ...}, and the decoded STTConfig with both
//     language and languages.
package golden
