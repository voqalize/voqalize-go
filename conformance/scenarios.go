package conformance

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/voqalize/voqalize-go/internal/clock"
)

// Scenario is one named wire exercise. It passes when Run returns nil; a
// returned error (a *ConformanceError, or any other) fails it, with the error's
// text as the reason.
type Scenario struct {
	Name        string
	Description string
	// Run drives fresh sessions through sc and checks the MUSTs. sc is closed
	// after Run returns.
	Run func(ctx context.Context, sc *ScenarioContext) error
	// RequiresReference marks a scenario that needs the reference command
	// grammar; the suite skips it for a brain that does not speak it.
	RequiresReference bool
	// Tags group scenarios: "auth" scenarios are skipped without token
	// verification (--no-auth).
	Tags []string
}

// ScenarioContext mints conformance drivers against one brain under test. A
// fresh context is used per scenario, so Close tears down exactly that
// scenario's sessions. The fields are set by NewScenarioContext; change them
// before the first Connect.
type ScenarioContext struct {
	BrainURL string
	// PrivateKeyPEM signs the token a "valid" connection presents; nil sends
	// no Authorization header (a brain running AllowUnverified).
	PrivateKeyPEM []byte
	// AgentID is the agent the tokens name ("agent_conformance").
	AgentID string
	// DefaultTimeout is each driver's DefaultTimeout (5 s).
	DefaultTimeout time.Duration

	// Test seams: how a connection is made, the codec and the clock.
	dial  func(brainURL, sessionID, token string) payloadConn
	codec frameCodec
	clk   clock.Clock

	drivers []*VoqalizeDriver
}

// NewScenarioContext returns a context for brainURL with the defaults above.
func NewScenarioContext(brainURL string, privateKeyPEM []byte) *ScenarioContext {
	return &ScenarioContext{
		BrainURL:       brainURL,
		PrivateKeyPEM:  privateKeyPEM,
		AgentID:        "agent_conformance",
		DefaultTimeout: defaultTimeout,
	}
}

// NewSessionID returns a fresh session id, "conf-" and 12 hex digits.
func (c *ScenarioContext) NewSessionID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "conf-" + hex.EncodeToString(b[:])
}

// ConnectOptions configures ScenarioContext.Connect; zero values are the
// defaults.
type ConnectOptions struct {
	// Auth is "valid" (the default when empty: a well-formed token signed with
	// SignWith or the context's key), "none" (no Authorization header), or any
	// other text, sent verbatim as the bearer token.
	Auth string
	// SessionID is the session id to use; empty mints one.
	SessionID string
	// SignWith signs a "valid" token with this key instead of the context's.
	SignWith []byte
}

// Connect opens (dials) a driver against the brain; Close closes it.
func (c *ScenarioContext) Connect(ctx context.Context, opts ConnectOptions) (*VoqalizeDriver, error) {
	sid := opts.SessionID
	if sid == "" {
		sid = c.NewSessionID()
	}
	clk := c.clk
	if clk == nil {
		clk = clock.Real
	}
	var token string
	switch opts.Auth {
	case "", "valid":
		key := opts.SignWith
		if key == nil {
			key = c.PrivateKeyPEM
		}
		if key != nil {
			t, err := mint(key, sid, c.AgentID, 60*time.Second, clk)
			if err != nil {
				return nil, err
			}
			token = t
		}
	case "none":
	default:
		token = opts.Auth
	}
	var conn payloadConn
	if c.dial != nil {
		conn = c.dial(c.BrainURL, sid, token)
	} else {
		conn = NewDirectConnection(c.BrainURL, sid, token)
	}
	codec := c.codec
	if codec == nil {
		codec = wireCodec{}
	}
	d := newDriver(conn, codec, clk, sid)
	d.DefaultTimeout = c.DefaultTimeout
	if d.DefaultTimeout == 0 {
		d.DefaultTimeout = defaultTimeout
	}
	if err := d.Open(ctx); err != nil {
		return nil, err
	}
	c.drivers = append(c.drivers, d)
	return d, nil
}

// Close closes every driver Connect opened. It returns the first driver's
// error: a driver whose reader died reports why (Python's aclose re-raises
// it, which ends the run). Every driver is closed either way.
func (c *ScenarioContext) Close() error {
	var first error
	for _, d := range c.drivers {
		if err := d.Close(); err != nil && first == nil {
			first = err
		}
	}
	c.drivers = nil
	return first
}
