package conformance

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// fakeContexts returns scenario contexts that dial the world's fake brain.
func fakeContexts(w *world, b *fakeBrain) func() *ScenarioContext {
	return func() *ScenarioContext {
		sc := NewScenarioContext("ws://fake", nil)
		sc.dial = b.dial
		sc.codec = worldCodec{w}
		sc.clk = w.clk
		return sc
	}
}

// TestCatalogAgainstFakeReferenceBrain runs the real catalog (with the probe)
// against fakeBrain, the reference brain played at the wire: every scenario
// but the auth one (which needs token minting) passes.
func TestCatalogAgainstFakeReferenceBrain(t *testing.T) {
	w := newWorld(t)
	b := newFakeBrain(w)
	var report *Report
	w.run(func() {
		report = mustRunSuite(t, context.Background(), "ws://fake", SuiteOptions{NoAuth: true},
			suiteHooks{newContext: fakeContexts(w, b)})
	})
	if len(report.Results) != len(Catalog) {
		t.Fatalf("%d results", len(report.Results))
	}
	for _, r := range report.Results {
		if r.Name == "reject_bad_token" {
			if !r.Skipped || r.SkipReason != authOffReason {
				t.Errorf("reject_bad_token: %+v", r)
			}
			continue
		}
		if !r.Passed {
			t.Errorf("%s failed: %s", r.Name, r.Error)
		}
	}
	summary := report.Summary()
	if !strings.HasSuffix(summary, "  16 passed, 0 failed, 1 skipped — CONFORMANT on what ran (16 of 17 scenarios; see the skips above)") {
		t.Fatalf("summary:\n%s", summary)
	}
}

// plainBrain answers every turn in its own words: the probe says no.
func plainBrain(w *world) func(string, string, string) payloadConn {
	return func(_, _, _ string) payloadConn {
		var seq uint64
		return w.newConn("", func(c *fakeConn, f wire.Frame) {
			var turn uint64
			switch f := f.(type) {
			case *wire.SessionStartFrame:
				turn = 1
			case *wire.UserMessageFrame:
				turn = f.TurnID
			default:
				return
			}
			seq++
			c.push(&wire.SpeechStartFrame{SpeechID: seq, TurnID: turn}, &wire.SpeechChunkFrame{SpeechID: seq, Text: "Hi! How can I help?"}, &wire.SpeechEndFrame{SpeechID: seq})
		})
	}
}

func TestCatalogAgainstPlainBrain(t *testing.T) {
	w := newWorld(t)
	newCtx := func() *ScenarioContext {
		sc := NewScenarioContext("ws://fake", nil)
		sc.dial, sc.codec, sc.clk = plainBrain(w), worldCodec{w}, w.clk
		return sc
	}
	var report *Report
	w.run(func() {
		report = mustRunSuite(t, context.Background(), "ws://fake", SuiteOptions{NoAuth: true}, suiteHooks{newContext: newCtx})
	})
	want := "  [PASS] greeting                     (N ms)\n" +
		"  [PASS] single_turn                  (N ms)\n" +
		"  [PASS] multi_turn                   (N ms)\n" +
		"  [SKIP] two_units_one_turn\n" +
		"  [SKIP] barge_in\n" +
		"  [SKIP] brain_error_isolated\n" +
		"  [SKIP] brain_error_after_speech_keeps_heard\n" +
		"  [SKIP] reject_bad_token\n" +
		"  [SKIP] heard_truth_conversation\n" +
		"  [SKIP] heard_truth_barge_in\n" +
		"  [SKIP] heard_truth_multi_interruption\n" +
		"  [SKIP] heard_truth_barge_in_before_audio\n" +
		"  [SKIP] speech_cancel\n" +
		"  [SKIP] action_dispatch\n" +
		"  [SKIP] app_message_delivery\n" +
		"  [SKIP] user_idle\n" +
		"  [SKIP] app_message_never_speaks\n" +
		"\n" +
		"  13 skipped: " + noGrammarReason + "\n" +
		"  1 skipped: " + authOffReason + "\n" +
		"\n" +
		"  3 passed, 0 failed, 14 skipped — CONFORMANT on what ran (3 of 17 scenarios; see the skips above)"
	if got := maskDurations(report.Summary()); got != want {
		t.Fatalf("summary:\n%s\nwant:\n%s", got, want)
	}
}

// maskDurations replaces each "(<n> ms)" with "(N ms)".
func maskDurations(s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if i := strings.LastIndex(line, " ("); i >= 0 && strings.HasSuffix(line, " ms)") {
			line = line[:i] + " (N ms)"
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func TestRunSuiteSelection(t *testing.T) {
	var ran []string
	scn := func(name string, ref bool, tags []string, err error) Scenario {
		return Scenario{Name: name, RequiresReference: ref, Tags: tags, Run: func(ctx context.Context, sc *ScenarioContext) error {
			ran = append(ran, name)
			return err
		}}
	}
	catalog := []Scenario{
		scn("wire", false, nil, nil),
		scn("deep", true, nil, nil),
		scn("auth", false, []string{"auth"}, nil),
		scn("broken", false, nil, &ConformanceError{msg: "boom"}),
		{Name: "panics", Run: func(context.Context, *ScenarioContext) error { var m map[string]int; m["x"] = 1; return nil }},
	}
	probes := 0
	hooks := func(answer bool) suiteHooks {
		return suiteHooks{
			catalog:    catalog,
			newContext: func() *ScenarioContext { return NewScenarioContext("ws://x", nil) },
			probe:      func(*ScenarioContext) bool { probes++; return answer },
		}
	}
	yes, no := true, false

	report := mustRunSuite(t, bg, "ws://x", SuiteOptions{}, hooks(false))
	if probes != 1 || strings.Join(ran, ",") != "wire,auth,broken" {
		t.Fatalf("probes %d ran %v", probes, ran)
	}
	if r := report.Results[1]; !r.Skipped || r.SkipReason != noGrammarReason {
		t.Fatalf("deep = %+v", r)
	}
	if r := report.Results[3]; r.Passed || r.Error != "ConformanceError: boom" || r.Traceback == "" {
		t.Fatalf("broken = %+v", r)
	}
	if r := report.Results[4]; r.Passed || !strings.HasPrefix(r.Error, "AttributeError: assignment to entry in nil map") ||
		!strings.Contains(r.Traceback, "goroutine") {
		t.Fatalf("panics = %+v", r)
	}

	ran, probes = nil, 0
	report = mustRunSuite(t, bg, "ws://x", SuiteOptions{IncludeReference: &no, NoAuth: true, Only: []string{"deep", "auth", "wire"}}, hooks(true))
	if probes != 0 || strings.Join(ran, ",") != "wire" || len(report.Results) != 3 {
		t.Fatalf("probes %d ran %v results %d", probes, ran, len(report.Results))
	}
	if report.Results[1].SkipReason != grammarOffReason || report.Results[2].SkipReason != authOffReason {
		t.Fatalf("reasons %+v", report.Results)
	}

	ran, probes = nil, 0
	mustRunSuite(t, bg, "ws://x", SuiteOptions{IncludeReference: &yes, Only: []string{"deep"}}, hooks(false))
	if probes != 0 || strings.Join(ran, ",") != "deep" {
		t.Fatalf("probes %d ran %v", probes, ran)
	}

	// Nothing selected needs the grammar: no probe.
	ran, probes = nil, 0
	mustRunSuite(t, bg, "ws://x", SuiteOptions{Only: []string{"wire"}}, hooks(false))
	if probes != 0 {
		t.Fatalf("probed for %v", ran)
	}
	// An empty Only selects nothing (Python's only=[]).
	if r := mustRunSuite(t, bg, "ws://x", SuiteOptions{Only: []string{}}, hooks(false)); len(r.Results) != 0 {
		t.Fatalf("results %d", len(r.Results))
	}
}

func TestErrorText(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&ConformanceError{msg: "m"}, "ConformanceError: m"},
		{&pyError{"TimeoutError", "brain did not echo x"}, "TimeoutError: brain did not echo x"},
		{context.DeadlineExceeded, "TimeoutError: context deadline exceeded"},
		{context.Canceled, "CancelledError: context canceled"},
		{errors.New("plain"), "errorString: plain"},
		{&ReferenceBrainFault{msg: "deliberate fault before any speech"}, "ReferenceBrainFault: deliberate fault before any speech"},
	}
	for _, c := range cases {
		if got := errorText(c.err); got != c.want {
			t.Errorf("errorText(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

func TestScenarioContextConnectAuth(t *testing.T) {
	w := newWorld(t)
	var tokens []string
	sc := NewScenarioContext("ws://fake", nil)
	sc.codec, sc.clk = worldCodec{w}, w.clk
	sc.dial = func(_, sid, token string) payloadConn {
		if !strings.HasPrefix(sid, "conf-") || len(sid) != 17 {
			t.Errorf("session id %q", sid)
		}
		tokens = append(tokens, token)
		return w.newConn(token, nil)
	}
	for _, auth := range []string{"", "valid", "none", "not.a.jwt"} {
		d, err := sc.Connect(bg, ConnectOptions{Auth: auth})
		if err != nil {
			t.Fatal(err)
		}
		if d.DefaultTimeout != 5*time.Second {
			t.Fatalf("timeout %v", d.DefaultTimeout)
		}
	}
	if strings.Join(tokens, "|") != "|||not.a.jwt" {
		t.Fatalf("tokens %q", tokens)
	}
	if err := sc.Close(); err != nil || len(sc.drivers) != 0 {
		t.Fatal(err)
	}
}

// mustRunSuite is runSuite for a run that must not stop.
func mustRunSuite(t *testing.T, ctx context.Context, brainURL string, opts SuiteOptions, hooks suiteHooks) *Report {
	t.Helper()
	report, err := runSuite(ctx, brainURL, opts, hooks, nil)
	if err != nil {
		t.Errorf("the run stopped: %v", err)
		return &Report{}
	}
	return report
}
