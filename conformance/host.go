package conformance

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"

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

	handler http.Handler
	host    string
	port    int

	mu      sync.Mutex
	srv     *http.Server
	cancel  context.CancelFunc
	bound   int
	started bool
	served  chan struct{}
}

// NewBrainServer returns a server that is not listening yet; call Start. It
// fails when neither PublicKeys nor AllowUnverified is set.
func NewBrainServer(newBrain voqalize.BrainFactory, opts BrainServerOptions) (*BrainServer, error) {
	if len(opts.PublicKeys) == 0 && !opts.AllowUnverified {
		return nil, errors.New("brain_server: pass public_keys= (see generate_keypair) or allow_unverified=True")
	}
	host := opts.Host
	if host == "" {
		host = "127.0.0.1"
	}
	keys := opts.PublicKeys
	if keys == nil {
		// Never the embedded production keys: unverified, or no keys at all.
		keys = []string{}
	}
	return &BrainServer{
		handler: voqalize.Handler(newBrain, voqalize.HandlerOptions{
			ExpectAgent:     opts.ExpectAgent,
			PublicKeys:      keys,
			AllowUnverified: opts.AllowUnverified,
		}),
		host: host,
		port: opts.Port,
	}, nil
}

// StartBrainServer returns a started server (Python's brain_server context
// manager): call Close when done.
func StartBrainServer(ctx context.Context, newBrain voqalize.BrainFactory, opts BrainServerOptions) (*BrainServer, error) {
	s, err := NewBrainServer(newBrain, opts)
	if err != nil {
		return nil, err
	}
	if _, err := s.Start(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Start binds the port and begins accepting; it returns the bound port.
func (s *BrainServer) Start(ctx context.Context) (int, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", net.JoinHostPort(s.host, strconv.Itoa(s.port)))
	if err != nil {
		return 0, err
	}
	// Sessions run on request contexts derived from base, so Close ends the
	// sessions on hijacked (WebSocket) connections too, as Python's server
	// close does.
	base, cancel := context.WithCancel(context.Background())
	srv := &http.Server{
		Handler:     s.handler,
		BaseContext: func(net.Listener) context.Context { return base },
	}
	served := make(chan struct{})
	s.mu.Lock()
	s.srv, s.cancel, s.served = srv, cancel, served
	s.bound = ln.Addr().(*net.TCPAddr).Port
	s.started = true
	bound := s.bound
	s.mu.Unlock()
	go func() {
		defer close(served)
		_ = srv.Serve(ln)
	}()
	return bound, nil
}

// Port returns the bound port. It panics before Start.
func (s *BrainServer) Port() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		panic("brain_server: not started")
	}
	return s.bound
}

// URL returns the URL a driver dials ("ws://host:port"); the driver adds
// ?session_id=.
func (s *BrainServer) URL() string {
	return fmt.Sprintf("ws://%s", net.JoinHostPort(s.host, strconv.Itoa(s.Port())))
}

// Close stops the server and closes its connections.
func (s *BrainServer) Close() error {
	s.mu.Lock()
	srv, cancel, served := s.srv, s.cancel, s.served
	s.srv = nil
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	cancel()
	err := srv.Close()
	<-served
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}
