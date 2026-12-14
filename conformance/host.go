package conformance

import (
	"context"

	"github.com/voqalize/voqalize-go"
)

// BrainServerOptions configures a BrainServer. Verification has no default:
// set PublicKeys (from GenerateKeypair) or AllowUnverified. There is no
// fallback to the embedded Voqalize keys: a test server that trusts the
// production signer can only reject every token a test mints.
type BrainServerOptions struct {
	// Host to listen on ("127.0.0.1").
	Host string
	// Port to listen on (0: an ephemeral port).
	Port            int
	PublicKeys      []string
	AllowUnverified bool
	// ExpectAgent refuses a token for any other agent, as RunSession does.
	ExpectAgent []string
}

// BrainServer is a localhost WebSocket server running one brain per
// connection, for a test that wants the wire. It speaks the exact leg Voqalize
// dials ({url}?session_id=, a bearer token, one envelope per binary message):
// it serves voqalize.Handler. A missing session_id is closed with 1008, a
// rejected token with 4000.
type BrainServer struct {
	_ struct{}
}

// NewBrainServer returns a server that is not listening yet; call Start. It
// fails when neither PublicKeys nor AllowUnverified is set.
func NewBrainServer(newBrain voqalize.BrainFactory, opts BrainServerOptions) (*BrainServer, error) {
	panic("voqalize: not implemented")
}

// StartBrainServer returns a started server (Python's brain_server context
// manager): call Close when done.
func StartBrainServer(ctx context.Context, newBrain voqalize.BrainFactory, opts BrainServerOptions) (*BrainServer, error) {
	panic("voqalize: not implemented")
}

// Start binds the port and begins accepting; it returns the bound port.
func (s *BrainServer) Start(ctx context.Context) (int, error) {
	panic("voqalize: not implemented")
}

// Port returns the bound port. It panics before Start.
func (s *BrainServer) Port() int {
	panic("voqalize: not implemented")
}

// URL returns the URL a driver dials ("ws://host:port"); the driver adds
// ?session_id=.
func (s *BrainServer) URL() string {
	panic("voqalize: not implemented")
}

// Close stops the server and closes its connections.
func (s *BrainServer) Close() error {
	panic("voqalize: not implemented")
}
