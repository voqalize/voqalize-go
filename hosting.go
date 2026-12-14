package voqalize

import (
	"context"
	"net/http"
)

// The rest of hosting (the host seam, the WebSocket Channel) is in host.go.

// Channel is a connected bidirectional binary message channel: one wire
// Envelope per message. Any WebSocket connection fits behind a few lines.
// Recv returns an error when the socket closes; the session treats that as
// end of connection.
type Channel interface {
	Send(ctx context.Context, data []byte) error
	Recv(ctx context.Context) ([]byte, error)
}

// RunOptions configures RunSession.
type RunOptions struct {
	// SessionID is the session_id query parameter Voqalize dialled the brain
	// URL with.
	SessionID string
	// Token is the Authorization header value (a bare JWT or "Bearer <jwt>").
	Token string
	// ExpectAgent is the agent this brain serves, or several: a token signed
	// for any other agent is rejected like a forged one. Set it: without it a
	// brain at a public URL also answers an agent in someone else's
	// organization that was pointed at that URL (a warning is logged once per
	// process).
	ExpectAgent []string
	// PublicKeys are the PEM public keys a token is verified against; nil
	// means the embedded Voqalize keys (PublicKeys()). An empty non-nil list
	// is an error unless AllowUnverified.
	PublicKeys []string
	// AllowUnverified checks nothing, ExpectAgent included: local development
	// only. The Identity is then empty.
	AllowUnverified bool
	// InboundQueueSize bounds the inbound bulk lane; 0 means 256.
	InboundQueueSize int
}

// RunSession runs one voice session over an already-connected channel and
// returns when the session ends or the channel fails. It never closes ch: the
// caller owns the socket.
//
// It first verifies opts.Token (RS256, iss "pygato", aud BrainAudience, sub ==
// SessionID, then ExpectAgent) and returns an error wrapping
// ErrSessionRejected if it fails: close the socket with 4000. Then it calls
// newBrain with the verified Identity (an error from it is returned, and the
// session is not run) and runs the brain until End, Cancel, the socket closing
// or ctx ending. A session that ended normally returns nil.
//
// Teardown cancels every hook's ctx and waits for each to return, then runs
// OnSessionEnd; RunSession returns after that. A hook that ignores its ctx
// keeps RunSession from returning (see [Brain]).
//
// An End or Cancel from Voqalize ends the session there: RunSession returns
// once that teardown is done, cancelling the Recv in flight rather than
// waiting for the socket's next message, and the caller closes the socket.
// Python's run_session tears down at the same point but returns only when the
// socket next delivers a message or closes. Nothing Voqalize sends after its
// End reaches the brain in either.
func RunSession(ctx context.Context, ch Channel, newBrain BrainFactory, opts RunOptions) error {
	return defaultHost.run(ctx, ch, newBrain, opts)
}

// HandlerOptions configures Handler; the fields mean what they mean on
// RunOptions.
type HandlerOptions struct {
	ExpectAgent      []string
	PublicKeys       []string
	AllowUnverified  bool
	InboundQueueSize int
}

// Handler returns an http.Handler that accepts Voqalize's WebSocket on your own
// net/http server (the SDK starts no server): it reads ?session_id= and the
// Authorization header, verifies the token as RunSession does, and runs one
// session per connection. A request without session_id is closed with 1008, a
// rejected token with 4000; a session that ends is closed with 1000.
//
// It accepts a connection from any Origin, as Python's server does: the
// token is the authentication (so with AllowUnverified, anyone who can reach
// the URL gets a session). As with RunSession, a connection is closed only
// after every hook has returned and OnSessionEnd has run; a hook that ignores
// its ctx holds its connection open (see [Brain]).
func Handler(newBrain BrainFactory, opts HandlerOptions) http.Handler {
	return &wsHandler{h: defaultHost, newBrain: newBrain, opts: opts}
}
