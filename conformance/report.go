package conformance

import (
	"context"
	"testing"
	"time"
)

// ScenarioResult is the outcome of one scenario.
type ScenarioResult struct {
	Name        string
	Description string
	Passed      bool
	Duration    time.Duration
	// Error is the failure reason, "<ErrorClass>: <message>" as Python
	// writes it ("ConformanceError: ..."); "" when it passed or was skipped.
	Error string
	// Traceback is the failure's detail (Go: the error chain and the stack of
	// a panic); "" when none.
	Traceback string
	// Skipped marks a scenario that never ran because it could not apply:
	// neither a pass nor a failure, and recorded rather than dropped.
	Skipped bool
	// SkipReason says why; "" when not skipped.
	SkipReason string
}

// Report is a suite run's results, in catalog order.
type Report struct {
	Results []ScenarioResult
}

// OK reports whether no scenario failed. Skips do not make a run
// non-conformant, but they bound what it proved, which Summary says.
func (r *Report) OK() bool {
	panic("voqalize: not implemented")
}

// Passed returns how many scenarios ran and passed.
func (r *Report) Passed() int {
	panic("voqalize: not implemented")
}

// Failed returns how many scenarios ran and failed.
func (r *Report) Failed() int {
	panic("voqalize: not implemented")
}

// Skipped returns how many scenarios were skipped.
func (r *Report) Skipped() int {
	panic("voqalize: not implemented")
}

// Summary returns the verdict text, byte-for-byte as the Python kit prints it:
// one "[PASS]/[FAIL]/[SKIP] name (N ms)" row per scenario, the skip reasons as
// a footer, then "P passed, F failed[, S skipped] — CONFORMANT" (or
// "NON-CONFORMANT", or "CONFORMANT on what ran (...)").
func (r *Report) Summary() string {
	panic("voqalize: not implemented")
}

// SuiteOptions configures RunSuite; zero values are the defaults.
type SuiteOptions struct {
	// PrivateKeyPEM signs the token the driver presents; nil sends no
	// Authorization header (a brain running AllowUnverified).
	PrivateKeyPEM []byte
	// IncludeReference decides the deep tier: nil (the default) probes the
	// brain for the reference grammar and skips that tier if it does not
	// speak it; true forces it on (--reference), false off (--no-reference).
	IncludeReference *bool
	// NoAuth skips the "auth" scenarios (--no-auth): an unverified brain
	// cannot reject a bad token.
	NoAuth bool
	// Only restricts the run to the named scenarios (--only).
	Only []string
	// DefaultTimeout is each wait's timeout (--timeout; 5 s).
	DefaultTimeout time.Duration
	// AgentID is the agent the tokens name ("agent_conformance").
	AgentID string
}

// RunSuite runs the catalog against the brain at brainURL and returns the
// report. Each scenario runs against its own ScenarioContext. A scenario that
// cannot apply is skipped with its reason; a failing scenario never stops the
// run. Only ctx ending stops it early (the remaining scenarios then fail).
func RunSuite(ctx context.Context, brainURL string, opts SuiteOptions) *Report {
	panic("voqalize: not implemented")
}

// Run runs the suite from a Go test: one subtest per scenario (t.Run with the
// scenario's name), failed with the scenario's reason or skipped with its skip
// reason, and returns the report.
//
//	func TestConformance(t *testing.T) {
//		srv, _ := conformance.StartBrainServer(ctx, newBrain, conformance.BrainServerOptions{PublicKeys: ...})
//		defer srv.Close()
//		conformance.Run(t, srv.URL(), conformance.SuiteOptions{PrivateKeyPEM: ...})
//	}
func Run(t *testing.T, brainURL string, opts SuiteOptions) *Report {
	panic("voqalize: not implemented")
}
