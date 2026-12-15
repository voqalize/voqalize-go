// Package stage is Stage's brain half: an agent that shows and does things on
// a screen while it talks (Python's voqalize.sdk.stage).
//
// The model writes moves into its reply — {show: Rooms} — and the page makes
// each one when the voice reaches its words; moves that change what a person
// owns are tools, behind a confirmation. Every move has a class ([MoveClass])
// that decides how it behaves, every move is ringed on screen before it acts,
// and every move answers with one [StageResult].
//
// A brain owns one [Stage] (the director) per session. It wraps each speaking
// hook's Speaker with [Stage.Cued], so cues are taken out of the speech and
// sent to the page as [StageCue] actions as the voice reaches them; it sends
// tool moves with [Stage.Send]; it parses what the page sends with
// [StagePageEvents] and folds it with [Stage.Handle]; and it reports a move
// the page never answered with [Stage.Expire] (or [Stage.Watch]).
//
// The moves come from a Stage Spec ([StageSpec], [LoadSpec]): one JSON
// document the brain and the page both read, so a move's id, class and
// arguments have one author. `voqalize stage gen` writes a spec out as Go
// types, the page's TypeScript and the prompt's cue lines; `voqalize stage
// check` lints one; `voqalize stage schema` prints its JSON Schema.
//
// # Go and Python
//
// The package is the Go port of the Python SDK's voqalize.sdk.stage (all its
// public names, in one package: Python's submodules cues, director, labels,
// moves, policy, promises, spec, state, wire, check and gen are one package
// here). Python is the reference for behaviour: the same reply text, page
// answers and clock give the same speech, actions, landing lines, drops,
// refusals and notes. Where Go cannot say what Python says, these rules apply:
//
//   - Durations are [time.Duration] and instants [time.Time]; a unit suffix
//     (_s, _ms) is dropped from the name. On the wire a duration still
//     travels as Python's whole milliseconds: the fields carry the struct tag
//     unit:"ms", which the SDK's JSON reader and writer honour.
//   - Python's "X | None" is a pointer on the Stage messages (the wire
//     types, [StageResult], [StageEvent]), and the zero value elsewhere when
//     the zero value can never be a real value ("" for a call_ref, a move id,
//     a verb or a line; nil for a map or a result).
//   - A function or method returning "X | None" returns (X, bool), or the
//     zero value where it can never be a real value (documented on each).
//   - Python's KeyError is (zero, false), or [ErrNoKit] / [ErrUnknownMove];
//     a ValueError raised while building something is an error return.
//   - A Python default that is not Go's zero value is documented on its
//     field: decoding a spec fills it in, and a zero value in a spec built in
//     Go reads as that default.
//   - Positions and lengths in text (a cue's Before, the at text's length,
//     MaxCue, MaxArg, AtChars) count Unicode code points, as Python's len
//     does, never bytes.
//   - Literal types with a fixed set of values are string types with a
//     constant per value; decoding a page's message refuses any other value,
//     as pydantic does.
package stage
