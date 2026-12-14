package conformance

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

// The probe: a brain that speaks the reference grammar answers "say <text>"
// by speaking exactly <text>.
const probeWord = "conformance-probe"

// The skip reasons, word for word as Python's.
const (
	noGrammarReason = "needs the reference command grammar — this brain answered the probe with " +
		"its own words, which is what any real brain does"
	grammarOffReason = "needs the reference command grammar (--no-reference)"
	authOffReason    = "needs token verification (--no-auth)"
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
	return r.Failed() == 0
}

// Passed returns how many scenarios ran and passed.
func (r *Report) Passed() int {
	n := 0
	for _, res := range r.Results {
		if res.Passed && !res.Skipped {
			n++
		}
	}
	return n
}

// Failed returns how many scenarios ran and failed.
func (r *Report) Failed() int {
	n := 0
	for _, res := range r.Results {
		if !res.Passed && !res.Skipped {
			n++
		}
	}
	return n
}

// Skipped returns how many scenarios were skipped.
func (r *Report) Skipped() int {
	n := 0
	for _, res := range r.Results {
		if res.Skipped {
			n++
		}
	}
	return n
}

// Summary returns the verdict text, byte-for-byte as the Python kit prints it:
// one "[PASS]/[FAIL]/[SKIP] name (N ms)" row per scenario, the skip reasons as
// a footer, then "P passed, F failed[, S skipped] — CONFORMANT" (or
// "NON-CONFORMANT", or "CONFORMANT on what ran (...)").
func (r *Report) Summary() string {
	var lines []string
	for _, res := range r.Results {
		mark := "FAIL"
		switch {
		case res.Skipped:
			mark = "SKIP"
		case res.Passed:
			mark = "PASS"
		}
		suffix := ""
		if !res.Skipped {
			suffix = " (" + formatMS(res.Duration) + " ms)"
		}
		lines = append(lines, pyRStrip(fmt.Sprintf("  [%s] %-28s%s", mark, res.Name, suffix)))
		if !res.Skipped && !res.Passed && res.Error != "" {
			lines = append(lines, "         → "+res.Error)
		}
	}

	// Skip reasons are shared by whole tiers, so they go in a footer, in the
	// order first seen.
	var reasons []string
	counts := map[string]int{}
	for _, res := range r.Results {
		if res.Skipped && res.SkipReason != "" {
			if counts[res.SkipReason] == 0 {
				reasons = append(reasons, res.SkipReason)
			}
			counts[res.SkipReason]++
		}
	}
	if len(reasons) > 0 {
		lines = append(lines, "")
		for _, reason := range reasons {
			lines = append(lines, fmt.Sprintf("  %d skipped: %s", counts[reason], reason))
		}
	}

	lines = append(lines, "")
	tally := fmt.Sprintf("%d passed, %d failed", r.Passed(), r.Failed())
	if r.Skipped() > 0 {
		tally += fmt.Sprintf(", %d skipped", r.Skipped())
	}
	switch {
	case !r.OK():
		lines = append(lines, "  "+tally+" — NON-CONFORMANT")
	case r.Skipped() > 0:
		// Never a bare CONFORMANT over a partial catalog.
		lines = append(lines, fmt.Sprintf("  %s — CONFORMANT on what ran (%d of %d scenarios; see the skips above)",
			tally, r.Passed(), len(r.Results)))
	default:
		lines = append(lines, "  "+tally+" — CONFORMANT")
	}
	return strings.Join(lines, "\n")
}

// formatMS is Python's f"{duration_s * 1000:.0f}": the duration in seconds
// as a float, times 1000, rounded half to even.
func formatMS(d time.Duration) string {
	return fmt.Sprintf("%.0f", d.Seconds()*1000)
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
	return runSuite(ctx, brainURL, opts, suiteHooks{}, nil)
}

// suiteHooks are RunSuite's test seams.
type suiteHooks struct {
	catalog    []Scenario                  // nil: Catalog
	newContext func() *ScenarioContext     // nil: NewScenarioContext with opts
	probe      func(*ScenarioContext) bool // nil: speaksReferenceGrammar
}

func runSuite(ctx context.Context, brainURL string, opts SuiteOptions, hooks suiteHooks, each func(Scenario, func() ScenarioResult) ScenarioResult) *Report {
	timeout := opts.DefaultTimeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	agentID := opts.AgentID
	if agentID == "" {
		agentID = "agent_conformance"
	}
	newCtx := hooks.newContext
	if newCtx == nil {
		newCtx = func() *ScenarioContext {
			sc := NewScenarioContext(brainURL, opts.PrivateKeyPEM)
			sc.AgentID = agentID
			sc.DefaultTimeout = timeout
			return sc
		}
	}
	catalog := hooks.catalog
	if catalog == nil {
		catalog = Catalog
	}
	probe := hooks.probe
	if probe == nil {
		probe = func(sc *ScenarioContext) bool { return speaksReferenceGrammar(ctx, sc, timeout) }
	}
	if each == nil {
		each = func(_ Scenario, run func() ScenarioResult) ScenarioResult { return run() }
	}

	var selected []Scenario
	for _, s := range catalog {
		if opts.Only == nil || slices.Contains(opts.Only, s.Name) {
			selected = append(selected, s)
		}
	}
	referenceReason := grammarOffReason
	var includeReference bool
	if opts.IncludeReference != nil {
		includeReference = *opts.IncludeReference
	} else if slices.ContainsFunc(selected, func(s Scenario) bool { return s.RequiresReference }) {
		sc := newCtx()
		includeReference = probe(sc)
		_ = sc.Close()
		if !includeReference {
			referenceReason = noGrammarReason
		}
	}

	report := &Report{}
	for _, s := range selected {
		var res ScenarioResult
		switch {
		case s.RequiresReference && !includeReference:
			res = each(s, func() ScenarioResult { return skipped(s, referenceReason) })
		case slices.Contains(s.Tags, "auth") && opts.NoAuth:
			res = each(s, func() ScenarioResult { return skipped(s, authOffReason) })
		default:
			res = each(s, func() ScenarioResult { return runScenario(ctx, s, newCtx()) })
		}
		report.Results = append(report.Results, res)
	}
	return report
}

func skipped(s Scenario, reason string) ScenarioResult {
	return ScenarioResult{Name: s.Name, Description: s.Description, Skipped: true, SkipReason: reason}
}

// runScenario runs one scenario against its own context. As in Python, a
// failure's duration is taken before the context is closed, a pass's after.
func runScenario(ctx context.Context, s Scenario, sc *ScenarioContext) ScenarioResult {
	start := time.Now()
	err, stack := callScenario(ctx, s, sc)
	if err != nil {
		res := ScenarioResult{
			Name:        s.Name,
			Description: s.Description,
			Duration:    time.Since(start),
			Error:       errorText(err),
			Traceback:   traceback(err, stack),
		}
		_ = sc.Close()
		return res
	}
	_ = sc.Close()
	return ScenarioResult{Name: s.Name, Description: s.Description, Passed: true, Duration: time.Since(start)}
}

// callScenario runs s.Run, turning a panic into an error (Python's runner
// catches every exception).
func callScenario(ctx context.Context, s Scenario, sc *ScenarioContext) (err error, stack []byte) {
	defer func() {
		if p := recover(); p != nil {
			err, stack = panicError(p), debug.Stack()
		}
	}()
	return s.Run(ctx, sc), nil
}

// panicError is a recovered panic as an error named like the Python
// exception that plays its part.
func panicError(p any) error {
	if e, ok := p.(error); ok {
		msg := e.Error()
		switch {
		case strings.Contains(msg, "index out of range"):
			return &pyError{"IndexError", msg}
		case strings.Contains(msg, "nil pointer") || strings.Contains(msg, "nil map"):
			return &pyError{"AttributeError", msg}
		}
		return &pyError{"RuntimeError", msg}
	}
	return &pyError{"RuntimeError", fmt.Sprint(p)}
}

// errorText is Python's f"{type(exc).__name__}: {exc}" for a Go error: the
// kit's own error types carry the Python class they stand for.
func errorText(err error) string {
	return errorClass(err) + ": " + err.Error()
}

func errorClass(err error) string {
	var ce *ConformanceError
	var pe *pyError
	switch {
	case errors.As(err, &ce):
		return "ConformanceError"
	case errors.As(err, &pe) && pe == err:
		return pe.Class
	case errors.Is(err, context.DeadlineExceeded):
		return "TimeoutError"
	case errors.Is(err, context.Canceled):
		return "CancelledError"
	case errors.As(err, &pe):
		return pe.Class
	}
	t := reflect.TypeOf(err)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Name() != "" {
		return t.Name()
	}
	return "Exception"
}

// traceback is the failure's detail: the error chain, and a panic's stack.
func traceback(err error, stack []byte) string {
	var b strings.Builder
	for e := err; e != nil; e = errors.Unwrap(e) {
		fmt.Fprintf(&b, "%T: %v\n", e, e)
	}
	if stack != nil {
		b.WriteString("\n")
		b.Write(stack)
	}
	return b.String()
}

// speaksReferenceGrammar is the probe: one session, greet, then say the probe
// word. The reference brain speaks it back verbatim; any other brain answers
// in its own words, or not at all. Any failure reads as "no": the probe never
// turns a connection problem into a verdict.
func speaksReferenceGrammar(ctx context.Context, sc *ScenarioContext, timeout time.Duration) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	driver, err := sc.Connect(ctx, ConnectOptions{})
	if err != nil {
		return false
	}
	if _, err := driver.StartSession(ctx, StartOptions{}); err != nil {
		return false
	}
	turn, err := driver.UserSays(ctx, GrammarSayPrefix+probeWord, TurnOptions{Timeout: timeout})
	if err != nil {
		return false
	}
	return pyStrip(turn.Text()) == probeWord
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
	t.Helper()
	report := runSuite(t.Context(), brainURL, opts, suiteHooks{}, subtests(t))
	t.Log("\n" + report.Summary())
	return report
}

// subtests runs each scenario in its own t.Run.
func subtests(t *testing.T) func(Scenario, func() ScenarioResult) ScenarioResult {
	return func(s Scenario, run func() ScenarioResult) ScenarioResult {
		var res ScenarioResult
		t.Run(s.Name, func(t *testing.T) {
			res = run()
			switch {
			case res.Skipped:
				t.Skip(res.SkipReason)
			case !res.Passed:
				t.Error(res.Error)
			}
		})
		return res
	}
}
