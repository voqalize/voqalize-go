package voqalize

import (
	"errors"

	"github.com/voqalize/voqalize-go/wire"
)

// ErrSessionRejected is returned (wrapped) by RunSession, and VerifyToken,
// when the connection's token fails verification or names an agent the brain
// does not serve. The caller should close the socket with code 4000, which
// Voqalize reads as a permanent, non-retriable rejection (Handler does).
// Match it with errors.Is.
var ErrSessionRejected = errors.New("voqalize: session rejected")

// ErrUnsupported matches every *UnsupportedError with errors.Is.
var ErrUnsupported = errors.New("voqalize: not supported by this Voqalize")

// WireError says a brain broke one of its obligations:
//
//  1. Balanced brackets. Every Speaker.Start is followed by End, or cancelled
//     with Session.CancelSpeech; a Chunk outside a unit is a wire error.
//  2. You don't block. A hook that stalls holds the floor open and the user
//     hears nothing.
//  3. You don't speak outside a speaking hook.
//  4. Greet is fast. It runs before the user has heard anything.
//
// Almost always the first: an unbalanced bracket.
type WireError struct {
	msg string
}

func (e *WireError) Error() string { return e.msg }

// RequestRejected says Voqalize refused a request (a configure call) and
// applied none of it: a request is accepted or rejected whole, so the previous
// setting is still in force.
type RequestRejected struct {
	// Op is the request that was refused ("configure").
	Op string
	// Detail is Voqalize's own reason, written to be shown.
	Detail string
	// Code is the same reason by kind, for a brain to act on without reading
	// Detail: wire.ErrorCodeUnsupportedVoice or UnsupportedLanguage when the
	// voice or language is why, wire.ErrorCodeInvalidRequest for anything
	// else. Nil from a Voqalize that does not say, and wire.ErrorCodeUnknown
	// for a kind this SDK does not know yet.
	Code *wire.ErrorCode
}

// Error returns "<op> rejected: <detail>", as Python's message reads.
func (e *RequestRejected) Error() string {
	return e.Op + " rejected: " + e.Detail
}

// UnsupportedError says the Voqalize serving this session does not honour the
// call made (Python's Unsupported). It is returned before anything is sent:
// check first with the matching Session.Can* method. errors.Is(err,
// ErrUnsupported) matches it.
type UnsupportedError struct {
	// Op is the call that was refused ("cancel_speech", "configure").
	Op string
	// Capability is what the session did not advertise.
	Capability wire.Capability
}

// Error says what was refused and which capability was missing, as Python's
// message reads.
func (e *UnsupportedError) Error() string {
	return e.Op + ": the Voqalize serving this session does not support it (it did not advertise '" +
		string(e.Capability) + "'). Check the matching session.can_* property before calling."
}

// Is reports whether target is ErrUnsupported.
func (e *UnsupportedError) Is(target error) bool { return target == ErrUnsupported }
