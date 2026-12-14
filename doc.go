// Package voqalize is the Go brain SDK for Voqalize.
//
// A brain is the part of a Voqalize agent that you write: it receives each
// user turn as text over the Voqalize wire and streams back speech and
// screen actions, while Voqalize runs the rest of the call.
//
// Write a [Brain]: only OnUserMessage is required, and every optional hook
// ([Greeter], [IdleHandler], [RTVIHandler], [Finalizer], [ErrorHandler],
// [SessionStarter], [SessionEnder]) is its own one-method interface, found
// with a type check. A brain speaks through the [Speaker] it is handed:
//
//	func (b *Concierge) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
//		out.Start()
//		if err := out.Chunk("You said: " + msg.Text); err != nil {
//			return err
//		}
//		return out.End()
//	}
//
// Everything that is not speech (an action, hanging up, an RTVI message) is a
// method on the [*Session] passed to every hook.
//
// Voqalize owns the floor and hands it to the brain by calling a speaking hook
// (OnUserMessage, OnUserIdle, and the greeting). The turn is over when the hook
// returns; it does not wait for the audio to finish playing. What the user
// actually heard arrives later, per speech unit, at [Finalizer].
//
// Host a brain from your own net/http server with [Handler], or over any
// connected byte channel with [RunSession]; either way a [BrainFactory] builds
// a fresh brain per session, given the verified [Identity] of the call.
//
// The API matches the Python SDK, voqalize-agent-sdk 0.18.0, item by item; the
// parity bench in the parity/ directory of this repository tracks which items
// are done. The Go SDK has its own version numbers.
package voqalize
