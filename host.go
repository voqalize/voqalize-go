package voqalize

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/coder/websocket"

	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/runner"
)

// Close codes Handler uses.
const (
	closeNormal   websocket.StatusCode = 1000
	closePolicy   websocket.StatusCode = 1008 // no session_id
	closeRejected websocket.StatusCode = 4000 // Voqalize: permanent, non-retriable
)

// wsReadLimit is the largest message Handler reads: Python's websockets
// server default (max_size, 1 MiB).
const wsReadLimit = 1 << 20

// host is what RunSession and Handler run on: the token check, the codec and
// the clock, so in-package tests can swap in fakes and need neither the wire
// codec nor real keys.
type host struct {
	verify func(token, sessionID string, publicKeys []string) (map[string]any, error)
	codec  func(runner.ByteConn) runner.FrameConn
	clock  clock.Clock
	// warnNoExpectAgent logs, once per host (per process for the default),
	// that a session ran without ExpectAgent.
	warnNoExpectAgent func()
}

var defaultHost = &host{
	verify:            VerifyToken,
	codec:             runner.Codec,
	clock:             clock.Real,
	warnNoExpectAgent: onceWarning(),
}

// onceWarning is Python's _warn_no_expect_agent.
func onceWarning() func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			slog.Warn("voqalize: RunOptions.ExpectAgent is not set, so this brain accepts a session " +
				"for any agent, including one in another organization whose brain URL points " +
				"here. Set ExpectAgent to your agent id (it is VOQALIZE_AGENT_ID if you " +
				"followed the docs). A future release will require it.")
		})
	}
}

// run is RunSession: Python's run_session, with the brain factory given the
// verified identity.
func (h *host) run(ctx context.Context, ch Channel, newBrain BrainFactory, opts RunOptions) error {
	if opts.ExpectAgent != nil && (len(opts.ExpectAgent) == 0 || slices.Contains(opts.ExpectAgent, "")) {
		return errors.New("run_session: expect_agent must be an agent id, or a list of them; " +
			"it was empty. Leave it out to accept any agent.")
	}
	var keys []string
	if opts.PublicKeys == nil {
		keys = PublicKeys()
	} else {
		for _, k := range opts.PublicKeys {
			if strings.TrimSpace(k) != "" {
				keys = append(keys, k)
			}
		}
	}
	if !opts.AllowUnverified && len(keys) == 0 {
		return errors.New("run_session: no verification keys (the embedded Voqalize keys are " +
			"empty and PublicKeys was an empty list). Set PublicKeys or AllowUnverified.")
	}

	var id Identity
	if !opts.AllowUnverified {
		claims, err := h.verify(opts.Token, opts.SessionID, keys)
		if err != nil {
			if !errors.Is(err, ErrSessionRejected) {
				err = fmt.Errorf("%w: %w", ErrSessionRejected, err)
			}
			return err
		}
		agentID := agentIDOf(opts.Token, claims)
		if opts.ExpectAgent == nil {
			h.warnNoExpectAgent()
		} else if !slices.Contains(opts.ExpectAgent, agentID) {
			slog.Warn("voqalize: token is for an agent this brain does not serve; rejected",
				"agent_id", agentID, "session_id", opts.SessionID)
			return fmt.Errorf("%w: session %s is for another agent", ErrSessionRejected, opts.SessionID)
		}
		id.AgentID = agentID
	}

	// Tag every line this session logs with the identity the token vouched
	// for (Python's _session_context): every hook's ctx derives from this one.
	ctx = WithSession(ctx, opts.SessionID, id.AgentID)
	brain, err := newBrain(ctx, id)
	if err != nil {
		return err
	}
	if brain == nil {
		return errors.New("voqalize: the BrainFactory returned a nil Brain")
	}
	factory := func(em runner.Emitter) runner.Adapter {
		return newBrainAdapter(brain, em, h.clock, id.AgentID)
	}
	return runner.Serve(ctx, h.codec(ch), factory, runner.Options{BulkMax: opts.InboundQueueSize})
}

// ─── Handler ──────────────────────────────────────────────────────────────────

type wsHandler struct {
	h        *host
	newBrain BrainFactory
	opts     HandlerOptions
}

func (wh *wsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Any Origin is accepted, as Python's websockets server does: the caller
	// is Voqalize's server, not a browser, and what authenticates it is the
	// token checked below, not where it says it came from.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return // Accept has answered the request
	}
	conn.SetReadLimit(wsReadLimit)
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		_ = conn.Close(closePolicy, "expected ?session_id=")
		return
	}
	ch := newWSChannel(conn)
	defer ch.stop()
	err = wh.h.run(r.Context(), ch, wh.newBrain, RunOptions{
		SessionID:        sessionID,
		Token:            r.Header.Get("Authorization"),
		ExpectAgent:      wh.opts.ExpectAgent,
		PublicKeys:       wh.opts.PublicKeys,
		AllowUnverified:  wh.opts.AllowUnverified,
		InboundQueueSize: wh.opts.InboundQueueSize,
	})
	if errors.Is(err, ErrSessionRejected) {
		_ = conn.Close(closeRejected, "unauthorized")
		return
	}
	if err != nil {
		slog.Error("voqalize: session errored", "session_id", sessionID, "err", err)
	}
	_ = conn.Close(closeNormal, "")
}

// wsChannel is a WebSocket connection as a Channel. A text message reads as
// empty (which the session skips). Reads run on a goroutine of their own, so
// a Recv whose ctx ends returns without closing the socket (coder/websocket
// closes a connection whose Read is cancelled), and Handler can still close it
// with its own code.
type wsChannel struct {
	conn    *websocket.Conn
	msgs    chan wsMessage
	done    chan struct{}
	start   sync.Once
	stopped sync.Once
	readErr error // the terminal read error, once Recv has returned it
}

type wsMessage struct {
	data []byte
	err  error
}

func newWSChannel(conn *websocket.Conn) *wsChannel {
	return &wsChannel{conn: conn, msgs: make(chan wsMessage), done: make(chan struct{})}
}

func (c *wsChannel) Send(ctx context.Context, data []byte) error {
	return c.conn.Write(ctx, websocket.MessageBinary, data)
}

func (c *wsChannel) Recv(ctx context.Context) ([]byte, error) {
	if c.readErr != nil {
		return nil, c.readErr
	}
	c.start.Do(func() { go c.readLoop() })
	select {
	case m := <-c.msgs:
		if m.err != nil {
			c.readErr = m.err
		}
		return m.data, m.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.done:
		return nil, net.ErrClosed
	}
}

func (c *wsChannel) readLoop() {
	for {
		typ, data, err := c.conn.Read(context.Background())
		if err == nil && typ == websocket.MessageText {
			data = []byte{}
		}
		select {
		case c.msgs <- wsMessage{data: data, err: err}:
		case <-c.done:
			return
		}
		if err != nil {
			return
		}
	}
}

// stop releases the read goroutine once the session is over.
func (c *wsChannel) stop() {
	c.stopped.Do(func() { close(c.done) })
}
