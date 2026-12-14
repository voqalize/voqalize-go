package conformance

import (
	"context"
	"time"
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
}

// NewScenarioContext returns a context for brainURL with the defaults above.
func NewScenarioContext(brainURL string, privateKeyPEM []byte) *ScenarioContext {
	panic("voqalize: not implemented")
}

// NewSessionID returns a fresh session id, "conf-" and 12 hex digits.
func (c *ScenarioContext) NewSessionID() string {
	panic("voqalize: not implemented")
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
	panic("voqalize: not implemented")
}

// Close closes every driver Connect opened.
func (c *ScenarioContext) Close() error {
	panic("voqalize: not implemented")
}
