// Package sessionhook tells package voice which socket a *voqalize.Session is:
// each hook call may get a Session of its own, and a redialed call has the same
// session id on every socket, so no exported method does. The root package sets
// both in its init.
package sessionhook

var (
	// Socket returns a comparable value that every Session of one socket
	// shares and no other has. session is a non-nil *voqalize.Session.
	Socket func(session any) any
	// LastSpeech returns the id of the newest speech unit opened on session's
	// socket, 0 before the first.
	LastSpeech func(session any) int64
)
