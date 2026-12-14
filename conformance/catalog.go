package conformance

import "context"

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

func scnGreeting(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnSingleTurn(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnMultiTurn(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnTwoUnitsOneTurn(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnBargeIn(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnBrainErrorIsolated(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnBrainErrorAfterSpeechKeepsHeard(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnRejectBadToken(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnHeardTruthConversation(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnHeardTruthBargeIn(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnHeardTruthMultiInterruption(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnHeardTruthBargeInBeforeAudio(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnSpeechCancel(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnActionDispatch(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnAppMessageDelivery(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnUserIdle(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}

func scnAppMessageNeverSpeaks(ctx context.Context, sc *ScenarioContext) error {
	panic("voqalize: not implemented")
}
