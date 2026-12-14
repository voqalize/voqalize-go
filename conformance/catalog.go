package conformance

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// Catalog is every scenario, in the order the suite runs them: the same names,
// descriptions, tags and requires-reference flags as the Python kit's CATALOG.
// Selecting a subset (and saying what was left out) is RunSuite's job; there
// is deliberately no filtered copy.
var Catalog = []Scenario{
	{
		Name:              "greeting",
		Description:       "Brain greets on session start (turn 1).",
		Run:               scnGreeting,
		RequiresReference: false,
		Tags:              nil,
	},
	{
		Name:              "single_turn",
		Description:       "One user turn: spoken, completed, one closed bracket.",
		Run:               scnSingleTurn,
		RequiresReference: false,
		Tags:              nil,
	},
	{
		Name:              "multi_turn",
		Description:       "Two turns with monotone turn ids, no proactive speech.",
		Run:               scnMultiTurn,
		RequiresReference: false,
		Tags:              nil,
	},
	{
		Name:              "two_units_one_turn",
		Description:       "One turn, two speech units with monotone speech ids.",
		Run:               scnTwoUnitsOneTurn,
		RequiresReference: true,
		Tags:              nil,
	},
	{
		Name:              "barge_in",
		Description:       "Barge-in watermark: cut the tail, answer nothing back.",
		Run:               scnBargeIn,
		RequiresReference: true,
		Tags:              nil,
	},
	{
		Name:              "brain_error_isolated",
		Description:       "A raising brain costs one turn; the next turn answers normally.",
		Run:               scnBrainErrorIsolated,
		RequiresReference: true,
		Tags:              []string{"fault"},
	},
	{
		Name:              "brain_error_after_speech_keeps_heard",
		Description:       "Speak-then-raise: the bracket closes and heard text is committed.",
		Run:               scnBrainErrorAfterSpeechKeepsHeard,
		RequiresReference: true,
		Tags:              []string{"fault"},
	},
	{
		Name:              "reject_bad_token",
		Description:       "Wrong-key token is rejected with close code 4000.",
		Run:               scnRejectBadToken,
		RequiresReference: false,
		Tags:              []string{"auth"},
	},
	{
		Name:              "heard_truth_conversation",
		Description:       "Committed conversation is HEARD text, in order.",
		Run:               scnHeardTruthConversation,
		RequiresReference: true,
		Tags:              nil,
	},
	{
		Name:              "heard_truth_barge_in",
		Description:       "Barged-in assistant message is the partial heard text, not the tail.",
		Run:               scnHeardTruthBargeIn,
		RequiresReference: true,
		Tags:              nil,
	},
	{
		Name:              "heard_truth_multi_interruption",
		Description:       "Story → interrupt → interrupt → finish: history interleaves partial heard turns in order (the classic implementation trap).",
		Run:               scnHeardTruthMultiInterruption,
		RequiresReference: true,
		Tags:              []string{"interruption"},
	},
	{
		Name:              "heard_truth_barge_in_before_audio",
		Description:       "Barge-in before any audio: no assistant message committed, user turn kept.",
		Run:               scnHeardTruthBargeInBeforeAudio,
		RequiresReference: true,
		Tags:              []string{"interruption"},
	},
	{
		Name:              "speech_cancel",
		Description:       "The brain cancels its own unit mid-play, reads its Finalize, and speaks again on the same turn.",
		Run:               scnSpeechCancel,
		RequiresReference: true,
		Tags:              []string{"interruption"},
	},
	{
		Name:              "action_dispatch",
		Description:       "UI action fired by the brain arrives as a ui-command with a nested payload.",
		Run:               scnActionDispatch,
		RequiresReference: true,
		Tags:              nil,
	},
	{
		Name:              "app_message_delivery",
		Description:       "A non-responding app message reaches on_rtvi.",
		Run:               scnAppMessageDelivery,
		RequiresReference: true,
		Tags:              nil,
	},
	{
		Name:              "user_idle",
		Description:       "Idle trigger opens a turn; on_user_idle re-engages, no phantom user turn recorded.",
		Run:               scnUserIdle,
		RequiresReference: true,
		Tags:              []string{"initiation"},
	},
	{
		Name:              "app_message_never_speaks",
		Description:       "An app message is delivered but never takes the floor.",
		Run:               scnAppMessageNeverSpeaks,
		RequiresReference: true,
		Tags:              []string{"initiation"},
	},
}

// The scenarios, ported from voqalize.conformance.scenarios. Messages are
// Python's f-strings with Python's repr/str of the values, so a failure reads
// the same from either kit.

// ─── wire-level scenarios (work against any brain) ───────────────────────────

func scnGreeting(ctx context.Context, sc *ScenarioContext) error {
	driver, err := sc.Connect(ctx, ConnectOptions{})
	if err != nil {
		return err
	}
	greeting, err := driver.StartSession(ctx, StartOptions{})
	if err != nil {
		return err
	}
	return checkGreeting(greeting)
}

func scnSingleTurn(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	turn, err := driver.UserSays(ctx, "hello there", TurnOptions{})
	if err != nil {
		return err
	}
	return first(
		func() error { return checkSpoke(turn) },
		func() error { return checkCompleted(turn) },
		func() error { return checkBracketsClosed(turn) },
		func() error { return checkSpeechIDsMonotonic(turn, 1) },
		func() error { return checkBoundToTurn(driver.Turns(), turn) },
	)
}

func scnMultiTurn(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	firstTurn, err := driver.UserSays(ctx, "first question", TurnOptions{})
	if err != nil {
		return err
	}
	second, err := driver.UserSays(ctx, "second question", TurnOptions{})
	if err != nil {
		return err
	}
	for _, turn := range []*Turn{firstTurn, second} {
		if err := first(
			func() error { return checkCompleted(turn) },
			func() error { return checkBracketsClosed(turn) },
		); err != nil {
			return err
		}
	}
	// Turn ids are session-monotonic and distinct across turns.
	if err := require(second.TurnID > firstTurn.TurnID, fmt.Sprintf("second turn %d not greater than first "+
		"%d — turn ids must be session-monotonic", second.TurnID, firstTurn.TurnID)); err != nil {
		return err
	}
	return checkNoUnsolicitedTurns(driver.Turns(), firstTurn.TurnID, second.TurnID)
}

func scnTwoUnitsOneTurn(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	turn, err := driver.UserSays(ctx, GrammarTwo, TurnOptions{})
	if err != nil {
		return err
	}
	if err := first(
		func() error { return checkCompleted(turn) },
		func() error { return checkBracketsClosed(turn) },
		func() error { return checkSpeechIDsMonotonic(turn, 1) },
		func() error {
			return require(len(turn.Units) == 2,
				fmt.Sprintf("expected 2 units for a two-unit turn, saw %d", len(turn.Units)))
		},
	); err != nil {
		return err
	}
	texts := make([]string, len(turn.Units))
	for i, u := range turn.Units {
		texts[i] = u.Text()
	}
	want := []string{GrammarTwoFirst, GrammarTwoSecond}
	return require(slices.Equal(texts, want),
		fmt.Sprintf("two-unit texts %s != %s", pyRepr(texts), pyRepr(want)))
}

func scnBargeIn(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	turn, err := driver.BargeIn(ctx, GrammarCountSlowly, BargeInOptions{})
	if err != nil {
		return err
	}
	if err := checkWatermarkNotEchoed(driver.Log()); err != nil {
		return err
	}
	return checkNoSpeechAfterBargeIn(driver.Turns(), turn, GrammarBargeSentinel)
}

func scnBrainErrorIsolated(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	faulted, err := driver.UserSays(ctx, GrammarRaise, TurnOptions{Timeout: 3 * time.Second})
	if err != nil {
		return err
	}
	if err := checkBracketsClosed(faulted); err != nil {
		return err
	}
	recovered, err := driver.UserSays(ctx, "are you still there", TurnOptions{})
	if err != nil {
		return err
	}
	return first(
		func() error { return checkSpoke(recovered) },
		func() error { return checkCompleted(recovered) },
		func() error { return checkBracketsClosed(recovered) },
		func() error { return checkNoUnsolicitedTurns(driver.Turns(), faulted.TurnID, recovered.TurnID) },
	)
}

func scnBrainErrorAfterSpeechKeepsHeard(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	said := GrammarSpeakRaisePrefix + "acknowledged"
	turn, err := driver.UserSays(ctx, said, TurnOptions{Timeout: 3 * time.Second})
	if err != nil {
		return err
	}
	if err := first(
		func() error { return checkCompleted(turn) },
		func() error { return checkSpoke(turn) },
		func() error { return checkBracketsClosed(turn) },
	); err != nil {
		return err
	}
	state, err := driver.dumpConversation(ctx, 0)
	if err != nil {
		return err
	}
	return checkConversationHeard(state, []any{
		msg("user", said),
		msg("assistant", "acknowledged"),
	})
}

func scnRejectBadToken(ctx context.Context, sc *ScenarioContext) error {
	wrong, err := GenerateKeypair()
	if err != nil {
		return err
	}
	driver, err := sc.Connect(ctx, ConnectOptions{Auth: "valid", SignWith: wrong.PrivatePEM})
	if err != nil {
		return err
	}
	code := driver.WaitClosed(ctx, 3*time.Second)
	return require(code == 4000, fmt.Sprintf("brain accepted a wrong-key token (close code %s, expected 4000) — "+
		"auth MUST reject a token it can't verify", closeCodeRepr(code)))
}

// closeCodeNames are Python websockets' CloseCode members, by value.
var closeCodeNames = map[int]string{
	1000: "NORMAL_CLOSURE", 1001: "GOING_AWAY", 1002: "PROTOCOL_ERROR", 1003: "UNSUPPORTED_DATA",
	1005: "NO_STATUS_RCVD", 1006: "ABNORMAL_CLOSURE", 1007: "INVALID_DATA", 1008: "POLICY_VIOLATION",
	1009: "MESSAGE_TOO_BIG", 1010: "MANDATORY_EXTENSION", 1011: "INTERNAL_ERROR", 1012: "SERVICE_RESTART",
	1013: "TRY_AGAIN_LATER", 1014: "BAD_GATEWAY", 1015: "TLS_HANDSHAKE",
}

// closeCodeRepr is Python's repr of a received close code: None for none
// (0), the CloseCode member for a code websockets names
// ("<CloseCode.NO_STATUS_RCVD: 1005>"), else the plain number.
func closeCodeRepr(code int) string {
	if code == 0 {
		return "None"
	}
	if name, ok := closeCodeNames[code]; ok {
		return fmt.Sprintf("<CloseCode.%s: %d>", name, code)
	}
	return fmt.Sprint(code)
}

// ─── deep-semantics scenarios (need a cooperating reference brain) ───────────

func scnHeardTruthConversation(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	said := GrammarSayPrefix + "banana"
	if _, err := driver.UserSays(ctx, said, TurnOptions{}); err != nil {
		return err
	}
	state, err := driver.dumpConversation(ctx, 0)
	if err != nil {
		return err
	}
	return checkConversationHeard(state, []any{
		msg("assistant", GrammarGreetingText),
		msg("user", said),
		msg("assistant", "banana"),
	})
}

func scnHeardTruthBargeIn(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	turn, err := driver.BargeIn(ctx, GrammarCountSlowly, BargeInOptions{})
	if err != nil {
		return err
	}
	if err := checkWatermarkNotEchoed(driver.Log()); err != nil {
		return err
	}
	state, err := driver.dumpConversation(ctx, 0)
	if err != nil {
		return err
	}
	messages, err := pyGet(state, "messages", []any{})
	if err != nil {
		return err
	}
	items, err := pyIter(messages)
	if err != nil {
		return err
	}
	var assistant []any
	for _, m := range items {
		role, err := pyGet(m, "role", nil)
		if err != nil {
			return err
		}
		if pyEqual(role, "assistant") {
			assistant = append(assistant, m)
		}
	}
	ok := len(assistant) > 0
	if ok {
		content, err := pyGet(assistant[len(assistant)-1], "content", "")
		if err != nil {
			return err
		}
		in, err := pyContains(content, GrammarBargeSentinel)
		if err != nil {
			return err
		}
		ok = !in
	}
	lastSlice := []any{}
	if len(assistant) > 0 {
		lastSlice = assistant[len(assistant)-1:]
	}
	if err := require(ok, "barged-in assistant message committed the un-heard tail: "+pyStr(lastSlice)); err != nil {
		return err
	}
	// And the heard prefix the driver finalized is what got recorded.
	// Read now, after the dump, as Python reads its live units.
	heard := ""
	if units := turn.currentUnits(); len(units) > 0 {
		heard = units[len(units)-1].Text()
	}
	last := assistant[len(assistant)-1]
	contentOrEmpty, err := pyGet(last, "content", "")
	if err != nil {
		return err
	}
	content, _ := pyGet(last, "content", nil)
	return require(pyEqual(contentOrEmpty, heard), fmt.Sprintf("committed heard %s != driver-finalized "+
		"heard-truth %s", pyRepr(content), pyRepr(heard)))
}

func scnHeardTruthMultiInterruption(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	// "Tell me the Beanstalk story" → interrupt: "no, Jack and Jill" →
	// interrupt: "no, the Giant Killer" → let it finish.
	a, err := driver.BargeIn(ctx, GrammarStoryPrefix+"beanstalk", BargeInOptions{})
	if err != nil {
		return err
	}
	b, err := driver.BargeIn(ctx, GrammarStoryPrefix+"jack and jill", BargeInOptions{})
	if err != nil {
		return err
	}
	c, err := driver.UserSays(ctx, GrammarStoryPrefix+"giant killer", TurnOptions{})
	if err != nil {
		return err
	}
	// The watermark travels one way: the brain never sends one back.
	if err := checkWatermarkNotEchoed(driver.Log()); err != nil {
		return err
	}
	// The two cut turns committed exactly the deterministic heard opening.
	if err := require(a.Heard != nil && *a.Heard == StoryOpening("beanstalk"),
		fmt.Sprintf("first cut turn heard-truth %s != %s", reprOpt(a.Heard), pyRepr(StoryOpening("beanstalk")))); err != nil {
		return err
	}
	if err := require(b.Heard != nil && *b.Heard == StoryOpening("jack and jill"),
		fmt.Sprintf("second cut turn heard-truth %s != %s", reprOpt(b.Heard), pyRepr(StoryOpening("jack and jill")))); err != nil {
		return err
	}
	for _, turn := range []*Turn{a, b} {
		heard := ""
		if turn.Heard != nil {
			heard = *turn.Heard
		}
		if err := require(!contains(heard, GrammarBargeSentinel),
			"cut turn committed the un-heard tail: "+reprOpt(turn.Heard)); err != nil {
			return err
		}
	}
	// The final, un-interrupted answer WAS fully heard (tail present).
	if err := require(contains(c.Text(), GrammarBargeSentinel),
		"final un-interrupted turn dropped its tail: "+pyRepr(c.Text())); err != nil {
		return err
	}
	// The whole committed history, in order: the exact context the LLM sees.
	state, err := driver.dumpConversation(ctx, 0)
	if err != nil {
		return err
	}
	return checkConversationSequence(state, []any{
		msg("assistant", GrammarGreetingText),
		msg("user", GrammarStoryPrefix+"beanstalk"),
		msg("assistant", optString(a.Heard)),
		msg("user", GrammarStoryPrefix+"jack and jill"),
		msg("assistant", optString(b.Heard)),
		msg("user", GrammarStoryPrefix+"giant killer"),
		// c's text as it is now, after the dump (Python's live units).
		msg("assistant", c.currentText()),
	})
}

func scnHeardTruthBargeInBeforeAudio(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	said := GrammarSilentPrefix + "nothing"
	turn, err := driver.BargeIn(ctx, said, BargeInOptions{NoWaitForSpeech: true, SpeakDelay: 150 * time.Millisecond})
	if err != nil {
		return err
	}
	if err := checkWatermarkNotEchoed(driver.Log()); err != nil {
		return err
	}
	if err := require(turn.Heard == nil || *turn.Heard == "",
		"expected empty heard-truth for a pre-audio barge-in, got "+reprOpt(turn.Heard)); err != nil {
		return err
	}
	state, err := driver.dumpConversation(ctx, 0)
	if err != nil {
		return err
	}
	return checkConversationSequence(state, []any{
		msg("assistant", GrammarGreetingText),
		msg("user", said),
	})
}

func scnSpeechCancel(ctx context.Context, sc *ScenarioContext) error {
	driver, err := sc.Connect(ctx, ConnectOptions{})
	if err != nil {
		return err
	}
	driver.HeardOnCancel = func(u SpeechObs) string {
		if len(u.Texts) > 0 {
			return u.Texts[0]
		}
		return ""
	}
	if _, err := driver.StartSession(ctx, StartOptions{}); err != nil {
		return err
	}
	said := GrammarCancelPrefix + "the answer is 42"
	turn, err := driver.UserSays(ctx, said, TurnOptions{})
	if err != nil {
		return err
	}
	if err := first(
		func() error { return checkCompleted(turn) },
		func() error { return checkBracketsClosed(turn) },
		func() error { return checkWatermarkNotEchoed(driver.Log()) },
		func() error {
			return require(len(turn.Units) == 2,
				fmt.Sprintf("expected the cancelled unit and its correction, saw %d units", len(turn.Units)))
		},
	); err != nil {
		return err
	}
	cut, correction := turn.Units[0], turn.Units[1]
	cancels := driver.Cancels()
	cancelIDs := make([]uint64, len(cancels))
	for i, c := range cancels {
		cancelIDs[i] = c.SpeechID
	}
	if err := require(cut.Cancelled && slices.Equal(cancelIDs, []uint64{cut.SpeechID}),
		fmt.Sprintf("expected one SpeechCancel for unit %d, saw %s", cut.SpeechID, pyRepr(cancelIDs))); err != nil {
		return err
	}
	late := false
	for _, r := range driver.Log() {
		var id uint64
		switch f := r.Frame.(type) {
		case *wire.SpeechEndFrame:
			id = f.SpeechID
		case *wire.SpeechChunkFrame:
			id = f.SpeechID
		default:
			continue
		}
		if id == cut.SpeechID && r.At.After(cut.EndedAt) {
			late = true
			break
		}
	}
	if err := require(!late, fmt.Sprintf("unit %d sent frames after its SpeechCancel — a cancel closes the unit", cut.SpeechID)); err != nil {
		return err
	}
	if err := require(correction.Text() == GrammarCancelCorrection,
		fmt.Sprintf("the unit after the cancel said %s, not %s", pyRepr(correction.Text()), pyRepr(GrammarCancelCorrection))); err != nil {
		return err
	}
	state, err := driver.dumpConversation(ctx, 0)
	if err != nil {
		return err
	}
	cancelled, err := pyGet(state, "cancelled", nil)
	if err != nil {
		return err
	}
	want := []any{obj(
		"speech_id", cut.SpeechID,
		"heard", GrammarCancelOpening,
		"generated", GrammarCancelOpening+"the answer is 42. ",
	)}
	if err := require(pyEqual(cancelled, want),
		fmt.Sprintf("cancel_speech returned %s, not the unit's Finalize", pyRepr(cancelled))); err != nil {
		return err
	}
	return checkConversationSequence(state, []any{
		msg("assistant", GrammarGreetingText),
		msg("user", said),
		msg("assistant", GrammarCancelOpening),
		msg("assistant", GrammarCancelCorrection),
	})
}

func scnActionDispatch(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	turn, err := driver.UserSays(ctx, GrammarDoPrefix+"open_panel", TurnOptions{})
	if err != nil {
		return err
	}
	if err := checkCompleted(turn); err != nil {
		return err
	}
	commands, err := driver.collectUICommands(ctx, 1, 0)
	if err != nil {
		return err
	}
	var fired []any
	for _, c := range commands {
		cmd, _ := c.Get("command")
		if pyEqual(cmd, "open_panel") {
			fired = append(fired, c)
		}
	}
	if err := require(len(fired) == 1,
		fmt.Sprintf("expected exactly one 'open_panel' ui-command, saw %d", len(fired))); err != nil {
		return err
	}
	payload, _ := pyGet(fired[0], "payload", nil)
	return require(pyEqual(payload, obj("foo", "bar")),
		"ui-command payload is not the action's fields: "+pyRepr(payload))
}

func scnAppMessageDelivery(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	if err := driver.SendClientMessage(ctx, "cart_opened", dumpValue(obj("page", "checkout"))); err != nil {
		return err
	}
	state, err := driver.dumpConversation(ctx, 0)
	if err != nil {
		return err
	}
	events, err := pyGet(state, "app_messages", []any{})
	if err != nil {
		return err
	}
	items, err := pyIter(events)
	if err != nil {
		return err
	}
	var matched []any
	for _, e := range items {
		name, err := pyGet(e, "name", nil)
		if err != nil {
			return err
		}
		if pyEqual(name, "cart_opened") {
			matched = append(matched, e)
		}
	}
	ok := len(matched) == 1
	if ok {
		data, err := pyGet(matched[0], "data", nil)
		if err != nil {
			return err
		}
		ok = pyEqual(data, obj("page", "checkout"))
	}
	return require(ok, "client message 'cart_opened' not delivered to the brain: "+pyStr(events))
}

func scnUserIdle(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	turn, err := driver.UserIdle(ctx, IdleOptions{Level: 2, Idle: 30000 * time.Millisecond})
	if err != nil {
		return err
	}
	nudge := GrammarIdleNudge + " 2"
	if err := first(
		func() error { return checkSpoke(turn) },
		func() error { return checkCompleted(turn) },
		func() error { return checkBracketsClosed(turn) },
		func() error {
			return require(turn.Text() == nudge, fmt.Sprintf("idle nudge %s != %s (escalation level not carried?)",
				pyRepr(turn.Text()), pyRepr(nudge)))
		},
	); err != nil {
		return err
	}
	state, err := driver.dumpConversation(ctx, 0)
	if err != nil {
		return err
	}
	return checkConversationSequence(state, []any{
		msg("assistant", GrammarGreetingText),
		msg("assistant", nudge),
	})
}

func scnAppMessageNeverSpeaks(ctx context.Context, sc *ScenarioContext) error {
	driver, err := connectAndStart(ctx, sc)
	if err != nil {
		return err
	}
	before, err := driver.dumpConversation(ctx, 0)
	if err != nil {
		return err
	}
	if err := driver.SendClientMessage(ctx, "form_submitted", dumpValue(obj("field", "email"))); err != nil {
		return err
	}
	after, err := driver.dumpConversation(ctx, 0)
	if err != nil {
		return err
	}
	afterMsgs, err := pyGet(after, "messages", nil)
	if err != nil {
		return err
	}
	beforeMsgs, err := pyGet(before, "messages", nil)
	if err != nil {
		return err
	}
	return require(pyEqual(afterMsgs, beforeMsgs),
		fmt.Sprintf("an app message changed the context: %s → %s", pyStr(beforeMsgs), pyStr(afterMsgs)))
}

// ─── helpers ─────────────────────────────────────────────────────────────────

// connectAndStart is the scenarios' common opening: connect, then
// SessionStart (the greeting, if any, played out and finalized).
func connectAndStart(ctx context.Context, sc *ScenarioContext) (*VoqalizeDriver, error) {
	driver, err := sc.Connect(ctx, ConnectOptions{})
	if err != nil {
		return nil, err
	}
	if _, err := driver.StartSession(ctx, StartOptions{}); err != nil {
		return nil, err
	}
	return driver, nil
}

// first runs checks in order and returns the first failure.
func first(checks ...func() error) error {
	for _, c := range checks {
		if err := c(); err != nil {
			return err
		}
	}
	return nil
}

func contains(s, sub string) bool {
	in, _ := pyContains(s, sub)
	return in
}
