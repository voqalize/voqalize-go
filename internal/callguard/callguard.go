// Package callguard is the SDK's leaked-call guard: how a reply that is a
// function call written out as text is told from speech (Python's private
// voqalize.sdk.voice helpers _CALL_KEYS, _looks_like_call and _SPOKEN_CALL).
//
// Phase 3 uses it to refuse a verb that names a call (stage.Move.Validate)
// and to check that no cue trips the guard (stage.CheckSpec); phase 4's
// VoiceCore holds speech back with the same functions, so the two can never
// disagree.
package callguard

// CallKeys are the words that name a function call in a JSON-ish opening
// ({"name": …): Python's _CALL_KEYS. A cue's verb is never one of them.
var CallKeys = map[string]bool{
	"name":       true,
	"function":   true,
	"tool":       true,
	"call":       true,
	"args":       true,
	"arguments":  true,
	"action":     true,
	"parameters": true,
}

// LooksLikeCall is Python's _looks_like_call: whether a unit that opens with
// text is a function call written as text. decided false means the opening
// is still a prefix of one and the next piece decides (Python's None); call
// is then false. Owner: GN.
func LooksLikeCall(text string) (call, decided bool) {
	panic("voqalize: not implemented")
}

// SpokenCall reports whether text holds a marker of a function call written
// as text after speech has started (Python's _SPOKEN_CALL.search(text) is not
// None): a code fence, a call tag, certain_tool_call, default_api: or
// default_api., or a JSON opening whose first key is one of CallKeys, in any
// case. Owner: GN.
func SpokenCall(text string) bool {
	panic("voqalize: not implemented")
}
