// Package sessionhook tells package voice which socket a *voqalize.Session is:
// each hook call may get a Session of its own, and a redialed call has the same
// session id on every socket, so no exported method does. The root package sets
// them in its init.
package sessionhook

var (
	// Socket returns a comparable value that every Session of one socket
	// shares and no other has. session is a *voqalize.Session; nil when it is
	// nil or a zero Session, which is on no socket.
	Socket func(session any) any
	// SpeakerSocket returns the Socket a voqalize.Speaker speaks on; nil for one
	// the SDK did not make, such as a brain's wrapper.
	SpeakerSocket func(speaker any) any
	// LastSpeech returns the id of the newest speech unit opened on a Socket, 0
	// before the first.
	LastSpeech func(socket any) int64
)
