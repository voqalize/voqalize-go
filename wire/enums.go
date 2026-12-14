package wire

// WireVersion is the wire version this build speaks. Voqalize stamps it on
// the session's first frame ([SessionStartFrame.WireVersion]), and a brain
// that speaks a different one refuses the session.
const WireVersion = 3

// ErrorCode says what kind of error an [ErrorFrame] or a rejected
// [ResponseFrame] reports.
//
// [ErrorCodeUnsupportedVoice], [ErrorCodeUnsupportedLanguage],
// [ErrorCodeUnsupportedModel] and [ErrorCodeInvalidRequest] are the caller's
// mistakes: something the brain asked for that cannot be served, and that
// asking differently fixes. [ErrorCodeUnsupportedField] means the request
// carried a field this Voqalize does not read: the SDK is newer than the
// runtime, and nothing applied. [ErrorCodeInternal] is Voqalize's own fault.
// [ErrorCodeUnknown] is never sent: it is what a code this build does not know
// reads as, so a code added after this SDK shipped is not mistaken for any of
// the others.
type ErrorCode string

// The error codes, with the same values as the Python SDK's ErrorCode.
const (
	ErrorCodeProtocol            ErrorCode = "protocol"
	ErrorCodeWireVersion         ErrorCode = "wire_version"
	ErrorCodeRejected            ErrorCode = "rejected"
	ErrorCodeOverload            ErrorCode = "overload"
	ErrorCodeInternal            ErrorCode = "internal"
	ErrorCodeUnsupportedVoice    ErrorCode = "unsupported_voice"
	ErrorCodeUnsupportedLanguage ErrorCode = "unsupported_language"
	ErrorCodeInvalidRequest      ErrorCode = "invalid_request"
	ErrorCodeUnsupportedModel    ErrorCode = "unsupported_model"
	ErrorCodeUnsupportedField    ErrorCode = "unsupported_field"
	ErrorCodeUnknown             ErrorCode = "unknown"
)

// RTVIType is an RTVI message type that crosses the wire, by its RTVI name.
//
// A type absent here does not cross in either direction. bot-* and llm-* are
// the runtime's own assertions about the media and the model, and a brain must
// not be able to forge them.
type RTVIType string

// The RTVI types. The first five go from the brain to the app; the other five
// come from the app to the brain.
const (
	RTVITypeServerMessage  RTVIType = "server-message"
	RTVITypeServerResponse RTVIType = "server-response"
	RTVITypeErrorResponse  RTVIType = "error-response"
	RTVITypeUICommand      RTVIType = "ui-command"
	RTVITypeUIJobGroup     RTVIType = "ui-job-group"

	RTVITypeClientMessage    RTVIType = "client-message"
	RTVITypeSendText         RTVIType = "send-text"
	RTVITypeUIEvent          RTVIType = "ui-event"
	RTVITypeUISnapshot       RTVIType = "ui-snapshot"
	RTVITypeUICancelJobGroup RTVIType = "ui-cancel-job-group"
)

// Capability is something Voqalize does beyond the wire version's baseline,
// advertised on [SessionStartFrame].
//
// Deprecated in Python, and frozen: no capability is added. Every Voqalize
// advertises the ones below, which released SDKs check before sending. A newer
// field is found out by sending it: Voqalize refuses a request carrying a
// field it does not read with [ErrorCodeUnsupportedField].
type Capability string

// The capabilities, with the same values as the Python SDK's Capability.
const (
	// CapabilitySpeechCancel: Voqalize honours [SpeechCancelFrame].
	CapabilitySpeechCancel Capability = "speech_cancel"
	// CapabilityStringConfig: Voqalize reads a voice or language given as a
	// string (a voice id such as "aurivox-1/ananya", a BCP-47 tag such as
	// "en-IN") rather than only the deprecated catalogs.
	CapabilityStringConfig Capability = "string_config"
	// CapabilityTurnSteps: Voqalize records [TurnStepFrame].
	CapabilityTurnSteps Capability = "turn_steps"
	// CapabilityRedial: Voqalize honours [RedialConfig].
	CapabilityRedial Capability = "redial"
	// CapabilityLate: Voqalize honours [LateConfig].
	CapabilityLate Capability = "late"
)
