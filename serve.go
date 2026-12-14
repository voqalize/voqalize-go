package voqalize

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/runner"
	"github.com/voqalize/voqalize-go/internal/transport"
	"github.com/voqalize/voqalize-go/wire"
)

// ServeOptions configures Serve.
type ServeOptions struct {
	// APIKey is the agent's secret key (sk_...), sent as "Authorization:
	// Bearer <APIKey>". Set exactly one of APIKey and AuthorizationProvider.
	APIKey string
	// AuthorizationProvider, instead of APIKey, returns the whole
	// Authorization header value ("Bearer <jwt>") for each connect attempt,
	// so a short-lived token is minted fresh on every reconnect.
	AuthorizationProvider func() string
	// Version is this brain's version, sent as the X-Agent-Version header.
	// Required.
	Version string
	// CortexURL is Cortex's /agent endpoint (wss://.../agent). Required.
	CortexURL string
	// InboundQueueSize bounds each session's bulk lanes; 0 means 256.
	InboundQueueSize int
}

// Serve hosts the brains newBrain builds over the Cortex relay, for a process
// that cannot accept an inbound WebSocket (serverless, a laptop, egress-only
// networks). It dials CortexURL once and runs every session of the agent over
// that one connection, each with a fresh brain from newBrain, until the
// connection closes permanently or ctx ends. When your application owns a
// WebSocket route, use [Handler] or [RunSession] there instead; the same
// brain runs unchanged on either.
//
// Serve blocks. It returns:
//   - a *wire.AuthRejected when Cortex refuses the API key (HTTP 401/403),
//     at the first connect or a later one; a *wire.PermanentClose when it
//     closes with 4000. Neither is retried.
//   - the error of newBrain (or a nil Brain), which stops Serve and every
//     session on the connection, as Python's serve raises the factory's
//     exception;
//   - the error that stopped the connection's reader (a text or short
//     message from Cortex);
//   - ctx's error once ctx ends, after every session was torn down.
//
// Any other drop reconnects with backoff. On reconnect every session the old
// connection carried is torn down (Cortex has ended them) and stays down: a
// session is never resumed. Only sessions that start afterwards get brains.
//
// The relay leg carries no per-session token, so nothing is verified here
// and the Identity newBrain gets is empty (Session.AgentID() is ""); Cortex
// authenticates the API key instead.
//
// Per session, as with RunSession: each session id gets its own lanes,
// consumer and brain, and a slow session cannot stall the others (inbound
// frames are queued per session; outbound frames are written round-robin, one
// frame per session in turn).
func Serve(ctx context.Context, newBrain BrainFactory, opts ServeOptions) error {
	if (opts.APIKey == "") == (opts.AuthorizationProvider == nil) {
		return errors.New("voqalize.Serve: set exactly one of ServeOptions.APIKey and ServeOptions.AuthorizationProvider")
	}
	if opts.Version == "" {
		return errors.New("voqalize.Serve: ServeOptions.Version is required")
	}
	if opts.CortexURL == "" {
		return errors.New("voqalize.Serve: ServeOptions.CortexURL is required")
	}
	a := &cortexAgent{
		opts:       opts,
		clock:      clock.Real,
		bulkMax:    opts.InboundQueueSize,
		newSession: brainSessions(newBrain, clock.Real),
	}
	return a.run(ctx)
}

// brainSessions builds each session's brain (with an empty Identity: the
// relay leg carries no token) and hosts it in the brain adapter.
func brainSessions(newBrain BrainFactory, clk clock.Clock) func(context.Context) (runner.Factory, error) {
	return func(ctx context.Context) (runner.Factory, error) {
		brain, err := newBrain(ctx, Identity{})
		if err != nil {
			return nil, err
		}
		if brain == nil {
			return nil, errors.New("voqalize: the BrainFactory returned a nil Brain")
		}
		return func(em runner.Emitter) runner.Adapter {
			return newBrainAdapter(brain, em, clk, "")
		}, nil
	}
}

// cortexAgent is Python's CortexAgent: one MultiplexedWire to Cortex's
// /agent, one runner per session id, one fair writer.
type cortexAgent struct {
	opts    ServeOptions
	clock   clock.Clock
	rand    func() float64 // nil: math/rand
	bulkMax int
	// newSession builds the adapter factory of a new session (the brain,
	// when Serve calls it); an error stops the agent.
	newSession func(ctx context.Context) (runner.Factory, error)
	// beforeRun, when set (tests only), runs on a session's goroutine before
	// its runner's Run, with the session's ctx.
	beforeRun func(sid [16]byte, sctx context.Context)

	conn *transport.Conn
	ser  wire.WireSerializer

	mu       sync.Mutex
	sessions map[[16]byte]*cortexSession
	ready    []*cortexSession // sessions with outbound frames, round-robin
	readyCh  chan struct{}    // cap 1: ready went non-empty
	wg       sync.WaitGroup   // session goroutines
}

// cortexSession is one session's runner on the multiplexed connection.
type cortexSession struct {
	sid    [16]byte
	r      *runner.Runner
	cancel context.CancelFunc
	// logCtx carries the session's identity (WithSession), for the lines
	// logged about it outside its runner: they carry session_id as the
	// runner's own do, as Python's session_context tags them.
	logCtx context.Context
	// queued: in agent.ready; torn: torn down by a reconnect or shutdown, so
	// its remaining outbound frames are dropped (a session that ended by
	// itself still has them written). Both guarded by the agent's mu.
	queued bool
	torn   bool
}

func (a *cortexAgent) transportConfig() transport.Config {
	headers := map[string]string{"X-Agent-Version": a.opts.Version}
	var provider func() map[string]string
	if a.opts.APIKey != "" {
		headers["Authorization"] = "Bearer " + a.opts.APIKey
	} else {
		p := a.opts.AuthorizationProvider
		provider = func() map[string]string { return map[string]string{"Authorization": p()} }
	}
	return transport.Config{
		URL:               a.opts.CortexURL,
		InitialBackoff:    transport.DefaultInitialBackoff,
		MaxBackoff:        transport.DefaultMaxBackoff,
		BackoffMultiplier: transport.DefaultBackoffMultiplier,
		BackoffJitter:     transport.DefaultBackoffJitter,
		ConnectTimeout:    transport.DefaultConnectTimeout,
		Headers:           headers,
		HeadersProvider:   provider,
		OnReconnect:       a.onReconnect,
		// The reader always keeps a Recv going, so a drop is acted on only
		// once every message the old connection delivered has been read:
		// a SessionStart it carried opens before onReconnect tears it down,
		// never after (the writer hitting the drop just waits).
		RecvDriven: true,
		Errors: transport.Errors{
			Permanent: func(code int, reason string) error { return &wire.PermanentClose{Code: code, Reason: reason} },
			Auth:      func(status int) error { return &wire.AuthRejected{Code: status, Status: status} },
			Closed:    wire.ErrWireClosed,
		},
		Clock: a.clock,
		Rand:  a.rand,
	}
}

// run connects, dispatches, and returns when the connection closes for good
// or ctx ends (Python's CortexAgent.run).
func (a *cortexAgent) run(ctx context.Context) error {
	a.sessions = map[[16]byte]*cortexSession{}
	a.readyCh = make(chan struct{}, 1)
	a.conn = transport.New(a.transportConfig())
	if err := a.conn.Start(ctx); err != nil {
		_ = a.conn.Close()
		return err
	}

	rctx, stop := context.WithCancel(ctx)
	defer stop()
	readerErr := make(chan error, 1)
	go func() { readerErr <- a.read(rctx) }()
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		a.write(rctx)
	}()

	var err error
	select {
	case err = <-readerErr:
	case <-ctx.Done():
		stop()
		<-readerErr
	}
	if err == nil {
		err = ctx.Err()
	}
	stop()
	<-writerDone
	a.teardownAll()
	_ = a.conn.Close()
	a.wg.Wait()
	return err
}

// read is the reader loop: demux, decode, route to the session's runner,
// starting one on SessionStart. It returns nil when ctx ends, the terminal
// error of the connection, or the error that stopped it.
func (a *cortexAgent) read(ctx context.Context) error {
	for {
		msg, err := a.conn.Recv(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var pc *wire.PermanentClose
			if errors.As(err, &pc) || errors.Is(err, wire.ErrWireClosed) {
				return err
			}
			slog.Error("cortex: wire.recv failed; stopping", "err", err)
			return err
		}
		if len(msg) < 16 {
			err := fmt.Errorf("multiplexed wire received short message (%d bytes); need at least 16", len(msg))
			slog.Error("cortex: wire.recv failed; stopping", "err", err)
			return err
		}
		var sid [16]byte
		copy(sid[:], msg[:16])
		f, err := a.ser.DeserializeMessage(msg[16:])
		if err != nil {
			slog.Error("cortex: malformed payload, skipping", "session_id", sidString(sid), "err", err)
			continue
		}
		if f == nil {
			continue // a body this build does not know
		}

		a.mu.Lock()
		s := a.sessions[sid]
		a.mu.Unlock()
		if s == nil {
			if _, ok := f.(*wire.SessionStartFrame); !ok {
				slog.Warn(fmt.Sprintf("cortex: dropping %s for unknown session %s", frameName(f), sidString(sid)))
				continue
			}
			s, err = a.open(ctx, sid)
			if err != nil {
				return err
			}
		}
		s.r.Enqueue(f)
	}
}

// open builds and starts a session's runner.
func (a *cortexAgent) open(ctx context.Context, sid [16]byte) (*cortexSession, error) {
	// Every hook's ctx (and the factory's) carries the session id, as
	// Python's serve runs the runner inside session_context(<sid>): the relay
	// leg carries no token, so the id is all there is and agent_id is empty.
	// The id is the 16-byte mux key as a hyphenated UUID, as Python logs it.
	ctx = WithSession(ctx, sidString(sid), "")
	factory, err := a.newSession(ctx)
	if err != nil {
		return nil, err
	}
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s := &cortexSession{sid: sid, r: runner.New(factory, runner.Options{BulkMax: a.bulkMax, LogContext: sctx}), cancel: cancel, logCtx: sctx}
	a.mu.Lock()
	a.sessions[sid] = s
	a.mu.Unlock()
	slog.InfoContext(sctx, "cortex: opened session "+sidString(sid))

	a.wg.Add(2)
	go func() {
		defer a.wg.Done()
		if a.beforeRun != nil {
			a.beforeRun(sid, sctx)
		}
		_ = s.r.Run(sctx)
		cancel()
		a.mu.Lock()
		if a.sessions[sid] == s {
			delete(a.sessions, sid)
			slog.InfoContext(sctx, "cortex: closed session "+sidString(sid))
		}
		a.mu.Unlock()
	}()
	go func() { // forwards the runner's "has output" signal to the writer
		defer a.wg.Done()
		for {
			select {
			case <-s.r.Ready():
				a.markReady(s)
			case <-s.r.Done():
				a.markReady(s) // write what its teardown sent
				return
			}
		}
	}()
	return s, nil
}

func (a *cortexAgent) markReady(s *cortexSession) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s.queued || s.torn {
		return
	}
	s.queued = true
	a.ready = append(a.ready, s)
	select {
	case a.readyCh <- struct{}{}:
	default:
	}
}

// write is the one writer: one frame per ready session in turn.
func (a *cortexAgent) write(ctx context.Context) {
	for {
		a.mu.Lock()
		var s *cortexSession
		if len(a.ready) > 0 {
			s = a.ready[0]
			a.ready[0] = nil
			a.ready = a.ready[1:]
			s.queued = false
		}
		torn := s != nil && s.torn
		a.mu.Unlock()
		if s == nil {
			select {
			case <-a.readyCh:
				continue
			case <-ctx.Done():
				return
			}
		}
		if torn {
			continue
		}
		f, ok := s.r.PopOut()
		if !ok {
			continue // drained; the runner signals again when it has more
		}
		payload, err := a.ser.Serialize(f)
		if err == nil {
			msg := make([]byte, 0, 16+len(payload))
			msg = append(append(msg, s.sid[:]...), payload...)
			err = a.conn.Send(ctx, msg)
			if err != nil {
				var pc *wire.PermanentClose
				if ctx.Err() != nil || errors.As(err, &pc) || errors.Is(err, wire.ErrWireClosed) {
					return
				}
				slog.ErrorContext(s.logCtx, "cortex: wire.send failed for session "+sidString(s.sid), "err", err)
			}
		} else {
			slog.ErrorContext(s.logCtx, "cortex: serialize failed for session "+sidString(s.sid), "err", err)
		}
		a.markReady(s) // fair re-queue at the tail; dropped next time if empty
	}
}

// detachAll takes every session out of the map and marks it torn.
func (a *cortexAgent) detachAll() []*cortexSession {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]*cortexSession, 0, len(a.sessions))
	for sid, s := range a.sessions {
		s.torn = true
		out = append(out, s)
		delete(a.sessions, sid)
	}
	return out
}

// teardown cancels sessions and waits until each runner closed its adapter.
func teardown(ss []*cortexSession) {
	for _, s := range ss {
		s.cancel()
	}
	for _, s := range ss {
		<-s.r.Done()
	}
}

func (a *cortexAgent) teardownAll() { teardown(a.detachAll()) }

// onReconnect tears down every session the lost connection carried, each
// once its consumer has dispatched the SessionStart it was opened with. In
// Python the reader creates the session's feeder task and the reconnect's
// connect suspends before on_reconnect, so every feeder has had its first
// step (the SessionStart reaches the adapter) by then; a Go runner goroutine
// may not have been scheduled yet, and cancelling it first would close the
// session with its SessionStart still queued.
func (a *cortexAgent) onReconnect(context.Context) error {
	ss := a.detachAll()
	if len(ss) == 0 {
		return nil
	}
	slog.Info(fmt.Sprintf("cortex: reconnected, tearing down %d sessions", len(ss)))
	for _, s := range ss {
		<-s.r.Started()
	}
	teardown(ss)
	return nil
}

// sidString renders a 16-byte session id as a hyphenated UUID, for logs.
func sidString(b [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// frameName is the Python class name of a frame, for logs.
func frameName(f wire.Frame) string {
	n := fmt.Sprintf("%T", f)
	return n[strings.LastIndexByte(n, '.')+1:]
}
