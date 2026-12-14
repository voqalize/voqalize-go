package conformance

// The conformance MUSTs: named, reusable assertions over a driven session,
// ported from voqalize.conformance.checks. Each returns a *ConformanceError
// whose message names the wire rule it enforces, with the same text as
// Python's (values formatted as Python's repr/str). They make no I/O and hold
// no state: they read the driver's observation model and Turn results.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// ConformanceError says a MUST of the wire was violated by the brain under
// test. A scenario fails with one; the report shows it as
// "ConformanceError: <message>", as Python's does.
type ConformanceError struct {
	msg string
}

func (e *ConformanceError) Error() string { return e.msg }

// require returns a *ConformanceError with msg unless cond holds.
func require(cond bool, msg string) error {
	if cond {
		return nil
	}
	return &ConformanceError{msg: msg}
}

// ─── bracket integrity ───────────────────────────────────────────────────────

// checkBracketsClosed: every opened speech unit closed exactly once.
func checkBracketsClosed(turn *Turn) error {
	for _, unit := range turn.Units {
		if err := require(unit.Ended, fmt.Sprintf("turn %d unit %d: "+
			"bracket opened (SpeechStart) but never closed "+
			"(SpeechEnd) — one-bracket-per-unit violated", turn.TurnID, unit.SpeechID)); err != nil {
			return err
		}
	}
	return nil
}

// checkSpeechIDsMonotonic: speech ids within a turn are strictly increasing
// and unique, the first at least start (Python's default start=1).
func checkSpeechIDsMonotonic(turn *Turn, start uint64) error {
	ids := make([]uint64, len(turn.Units))
	for i, u := range turn.Units {
		ids[i] = u.SpeechID
	}
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	unique := slices.Compact(slices.Clone(sorted))
	if err := require(slices.Equal(ids, sorted) && len(unique) == len(ids),
		fmt.Sprintf("turn %d: speech ids %s are not strictly increasing / unique", turn.TurnID, pyRepr(ids))); err != nil {
		return err
	}
	if len(ids) > 0 {
		return require(ids[0] >= start, fmt.Sprintf("turn %d: first speech id %d < %d", turn.TurnID, ids[0], start))
	}
	return nil
}

// checkBoundToTurn: the brain's speech named the turn the driver opened.
func checkBoundToTurn(turns map[uint64]TurnObs, turn *Turn) error {
	_, ok := turns[turn.TurnID]
	return require(ok, fmt.Sprintf("no speech observed bound to turn %d", turn.TurnID))
}

// ─── completion / greeting ───────────────────────────────────────────────────

// checkCompleted: a clean turn answered and closed every bracket it opened.
func checkCompleted(turn *Turn) error {
	return require(turn.Completed, fmt.Sprintf("turn %d: the brain opened no bracket, or left "+
		"one open — a clean turn answers and closes what it opened", turn.TurnID))
}

// checkSpoke: some unit of the turn carried text.
func checkSpoke(turn *Turn) error {
	spoke := false
	for _, u := range turn.Units {
		if u.Spoke() {
			spoke = true
			break
		}
	}
	return require(spoke, fmt.Sprintf("turn %d: brain produced no LLM text", turn.TurnID))
}

// checkGreeting: SessionStart is turn 1 and the opening line answers it: it
// spoke, its brackets closed, and it bound to turn 1.
func checkGreeting(turn *Turn) error {
	if err := require(turn != nil, "brain did not greet on session start"); err != nil {
		return err
	}
	if err := require(turn.TurnID == GreetingTurn,
		fmt.Sprintf("greeting bound to turn %d, must be %d", turn.TurnID, GreetingTurn)); err != nil {
		return err
	}
	if err := checkSpoke(turn); err != nil {
		return err
	}
	return checkBracketsClosed(turn)
}

// ─── barge-in / the watermark ────────────────────────────────────────────────

// checkWatermarkNotEchoed: the brain answered the watermark with nothing.
func checkWatermarkNotEchoed(log []Recorded) error {
	echoed := false
	for _, r := range log {
		if _, ok := r.Frame.(*wire.InterruptionFrame); ok {
			echoed = true
			break
		}
	}
	return require(!echoed, "brain echoed InterruptionFrame — the watermark is V→B only")
}

// checkNoSpeechAfterBargeIn: no unit of the cut turn emitted the tail.
func checkNoSpeechAfterBargeIn(turns map[uint64]TurnObs, turn *Turn, forbidden string) error {
	io, ok := turns[turn.TurnID]
	if !ok {
		return nil
	}
	for _, unit := range io.Units {
		if err := require(!strings.Contains(unit.Text(), forbidden), fmt.Sprintf("turn %d unit %d: emitted "+
			"post-barge-in text %s — brain kept speaking after cancel", turn.TurnID, unit.SpeechID, pyRepr(forbidden))); err != nil {
			return err
		}
	}
	return nil
}

// ─── no proactive speech ─────────────────────────────────────────────────────

// checkNoUnsolicitedTurns: the brain only bound speech to turns the driver
// opened, plus turn 1.
func checkNoUnsolicitedTurns(turns map[uint64]TurnObs, opened ...uint64) error {
	allowed := map[uint64]bool{GreetingTurn: true}
	for _, id := range opened {
		allowed[id] = true
	}
	var extra []uint64
	for id := range turns {
		if !allowed[id] {
			extra = append(extra, id)
		}
	}
	slices.Sort(extra)
	allowedList := make([]uint64, 0, len(allowed))
	for id := range allowed {
		allowedList = append(allowedList, id)
	}
	slices.Sort(allowedList)
	if extra == nil {
		extra = []uint64{}
	}
	return require(len(extra) == 0, fmt.Sprintf("brain produced output for turns %s that Voqalize never "+
		"opened (opened=%s) — no proactive brain speech allowed", pyRepr(extra), pyRepr(allowedList)))
}

// ─── deep semantics (needs a cooperating reference brain) ────────────────────

// allMessages is the committed conversation from a backchannel dump, as
// {"role", "content"} dicts.
func allMessages(state any) ([]any, error) {
	messages, err := pyGet(state, "messages", nil)
	if err != nil {
		return nil, err
	}
	list, ok := messages.([]any)
	if err := require(ok, "reference brain state has no 'messages' list to inspect"); err != nil {
		return nil, err
	}
	out := make([]any, 0, len(list))
	for _, m := range list {
		role, err := pyGet(m, "role", nil)
		if err != nil {
			return nil, err
		}
		content, err := pyGet(m, "content", nil)
		if err != nil {
			return nil, err
		}
		out = append(out, obj("role", role, "content", content))
	}
	return out, nil
}

// checkConversationSequence: the brain's entire committed conversation equals
// expected, in order.
func checkConversationSequence(state any, expected []any) error {
	got, err := allMessages(state)
	if err != nil {
		return err
	}
	return require(pyEqual(got, expected), "committed conversation does not match heard-truth\n"+
		"  got:      "+pyStr(got)+"\n"+
		"  expected: "+pyStr(expected))
}

// checkConversationHeard: the committed conversation ends with expectedTail
// (exact match on the last N messages).
func checkConversationHeard(state any, expectedTail []any) error {
	messages, err := pyGet(state, "messages", nil)
	if err != nil {
		return err
	}
	list, ok := messages.([]any)
	if err := require(ok, "reference brain state has no 'messages' list to inspect"); err != nil {
		return err
	}
	n := len(expectedTail)
	tail := []any{}
	if n > 0 {
		// Python's messages[-n:]: the whole list when it is shorter.
		tail = list[max(0, len(list)-n):]
	}
	return require(pyEqual(tail, expectedTail), fmt.Sprintf("committed conversation tail %s != expected %s — heard-truth "+
		"not recorded correctly", pyStr(tail), pyStr(expectedTail)))
}

// msg is a {"role": role, "content": content} literal.
func msg(role string, content any) pyjson.Object {
	return obj("role", role, "content", content)
}
