package voqalize

// Ports of the Python SDK's tests/direct/test_run_session_handoff.py:
// RunSession's token gate, ExpectAgent and the identity the factory and the
// Session get, over the in-memory harness (the token check is a fake that
// reads the token's payload, so no keys are needed; the real VerifyToken is
// builder A's, tested there).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// token builds an unsigned JWT whose payload is exactly payloadJSON, so a
// test controls the claim's JSON text (5 vs 5.0).
func token(payloadJSON string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return "Bearer " + enc([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc([]byte(payloadJSON)) + ".sig"
}

func agentToken(agentID string) string {
	b, _ := json.Marshal(agentID)
	return token(`{"iss": "pygato", "aud": "brain", "sub": "s", "agent_id": ` + string(b) + `}`)
}

// fakeVerify accepts any token whose payload parses and whose sub is the
// session id, returning the claims as VerifyToken does (numbers as float64),
// and rejects "forged".
type fakeVerify struct {
	mu    sync.Mutex
	calls int
	keys  []string
}

func (f *fakeVerify) verify(tok, sid string, keys []string) (map[string]any, error) {
	f.mu.Lock()
	f.calls++
	f.keys = keys
	f.mu.Unlock()
	if tok == "" || strings.Contains(tok, "forged") {
		return nil, fmt.Errorf("%w: unauthorized session %s", ErrSessionRejected, sid)
	}
	parts := strings.Split(strings.TrimPrefix(tok, "Bearer "), ".")
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSessionRejected, err)
	}
	if claims["sub"] != sid {
		return nil, fmt.Errorf("%w: sub", ErrSessionRejected)
	}
	return claims, nil
}

// identityBrain greets with the agent its session was signed for.
func identityBrain(got chan<- Identity) BrainFactory {
	return func(_ context.Context, id Identity) (Brain, error) {
		if got != nil {
			got <- id
		}
		return &fnBrain{greet: func(_ context.Context, s *Session) (string, error) {
			return "for " + s.AgentID(), nil
		}}, nil
	}
}

// greeting runs one session to its greeting and returns the text.
func greeting(t *testing.T, opts RunOptions) string {
	t.Helper()
	v := newVoq(t)
	fv := &fakeVerify{}
	v.serveWith(v.host(fv.verify), identityBrain(nil), opts)
	v.start()
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	return v.spoken()
}

func TestRunSessionGreetingAndEchoUnverified(t *testing.T) {
	v := newVoq(t)
	v.serve(echo("hi there"), RunOptions{SessionID: "s", AllowUnverified: true})
	v.start()
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	v.says("ping")
	v.until("the echo", func() bool { return count[*wire.SpeechEndFrame](v.log) == 2 })
	if v.spoken() != "hi thereecho: ping" {
		t.Fatalf("spoken %q", v.spoken())
	}
}

func TestRunSessionRejectsABadTokenBeforeRunning(t *testing.T) {
	v := newVoq(t)
	built := false
	fv := &fakeVerify{}
	err := v.host(fv.verify).run(context.Background(), channel{v}, func(context.Context, Identity) (Brain, error) {
		built = true
		return plainBrain{}, nil
	}, RunOptions{SessionID: "s", Token: "Bearer forged", PublicKeys: []string{"PEM"}})
	if !errors.Is(err, ErrSessionRejected) {
		t.Fatalf("RunSession = %v, want ErrSessionRejected", err)
	}
	if built {
		t.Fatal("the factory ran for a rejected session")
	}
}

func TestRunSessionWithNoTokenIsRejected(t *testing.T) {
	v := newVoq(t)
	fv := &fakeVerify{}
	err := v.host(fv.verify).run(context.Background(), channel{v}, identityBrain(nil), RunOptions{SessionID: "s"})
	if !errors.Is(err, ErrSessionRejected) {
		t.Fatalf("RunSession = %v", err)
	}
}

func TestRunSessionDefaultsToTheEmbeddedKeys(t *testing.T) {
	v := newVoq(t)
	fv := &fakeVerify{}
	_ = v.host(fv.verify).run(context.Background(), channel{v}, identityBrain(nil), RunOptions{SessionID: "s", Token: "forged"})
	if fv.calls != 1 || len(fv.keys) != 1 || fv.keys[0] != PublicKeys()[0] {
		t.Fatalf("verified against %v, want the embedded keys", fv.keys)
	}
}

func TestRunSessionNeedsSomeKeys(t *testing.T) {
	for _, keys := range [][]string{{}, {"", "  ", "\n"}} {
		v := newVoq(t)
		fv := &fakeVerify{}
		err := v.host(fv.verify).run(context.Background(), channel{v}, identityBrain(nil),
			RunOptions{SessionID: "s", Token: agentToken("a"), PublicKeys: keys})
		if err == nil || errors.Is(err, ErrSessionRejected) || !strings.Contains(err.Error(), "no verification keys") {
			t.Fatalf("keys %q: RunSession = %v, want the no-keys error", keys, err)
		}
		if fv.calls != 0 {
			t.Fatal("verified with no keys")
		}
	}
	// Blank keys are dropped, the rest kept.
	v := newVoq(t)
	fv := &fakeVerify{}
	_ = v.host(fv.verify).run(context.Background(), channel{v}, identityBrain(nil),
		RunOptions{SessionID: "s", Token: "forged", PublicKeys: []string{" ", "PEM-A", ""}})
	if len(fv.keys) != 1 || fv.keys[0] != "PEM-A" {
		t.Fatalf("keys passed on = %q", fv.keys)
	}
	// AllowUnverified needs none.
	if got := greeting(t, RunOptions{SessionID: "s", PublicKeys: []string{}, AllowUnverified: true}); got != "for " {
		t.Fatalf("greeting %q", got)
	}
}

func TestExpectAgentRefusesATokenForAnotherAgent(t *testing.T) {
	v := newVoq(t)
	fv := &fakeVerify{}
	err := v.host(fv.verify).run(context.Background(), channel{v}, identityBrain(nil), RunOptions{
		SessionID: "s", Token: agentToken("agent-stranger"), PublicKeys: []string{"PEM"},
		ExpectAgent: []string{"agent-mine"},
	})
	if !errors.Is(err, ErrSessionRejected) || !strings.Contains(err.Error(), "session s is for another agent") {
		t.Fatalf("RunSession = %v", err)
	}
}

func TestExpectAgentAcceptsItsOwnAgentAndSaysWho(t *testing.T) {
	got := make(chan Identity, 1)
	v := newVoq(t)
	fv := &fakeVerify{}
	v.serveWith(v.host(fv.verify), identityBrain(got), RunOptions{
		SessionID: "s", Token: agentToken("agent-mine"), PublicKeys: []string{"PEM"},
		ExpectAgent: []string{"agent-mine"},
	})
	if id := <-got; id.AgentID != "agent-mine" {
		t.Fatalf("the factory got %+v", id)
	}
	v.start()
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	if v.spoken() != "for agent-mine" {
		t.Fatalf("greeting %q", v.spoken())
	}
}

func TestExpectAgentTakesAList(t *testing.T) {
	got := greeting(t, RunOptions{SessionID: "s", Token: agentToken("agent-b"), PublicKeys: []string{"PEM"},
		ExpectAgent: []string{"agent-a", "agent-b"}})
	if got != "for agent-b" {
		t.Fatalf("greeting %q", got)
	}
}

func TestAnEmptyExpectAgentIsAMistakeNotAcceptAll(t *testing.T) {
	for _, expect := range [][]string{{}, {"agent-a", ""}} {
		v := newVoq(t)
		err := v.host(nil).run(context.Background(), channel{v}, identityBrain(nil),
			RunOptions{SessionID: "s", AllowUnverified: true, ExpectAgent: expect})
		if err == nil || errors.Is(err, ErrSessionRejected) || !strings.Contains(err.Error(), "expect_agent") {
			t.Fatalf("ExpectAgent %q: RunSession = %v", expect, err)
		}
	}
}

func TestWithoutExpectAgentAnyAgentRunsAndIsWarnedOnce(t *testing.T) {
	warned := 0
	h := (&voq{}).hostWarn(&warned)
	for range 2 {
		v := newVoq(t)
		fv := &fakeVerify{}
		hh := *h
		hh.verify = fv.verify
		hh.codec = v.host(nil).codec
		hh.clock = v.clk
		v.serveWith(&hh, identityBrain(nil), RunOptions{SessionID: "s", Token: agentToken("anyone"), PublicKeys: []string{"PEM"}})
		v.start()
		v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
		if v.spoken() != "for anyone" {
			t.Fatalf("greeting %q", v.spoken())
		}
	}
	if warned != 1 {
		t.Fatalf("warned %d times, want once", warned)
	}
}

// hostWarn is a host whose missing-ExpectAgent warning counts into n, once.
func (*voq) hostWarn(n *int) *host {
	var once sync.Once
	return &host{warnNoExpectAgent: func() { once.Do(func() { *n++ }) }}
}

func TestUnverifiedSessionsCarryNoIdentity(t *testing.T) {
	got := make(chan Identity, 1)
	v := newVoq(t)
	v.serveWith(v.host(nil), identityBrain(got), RunOptions{SessionID: "s", AllowUnverified: true,
		ExpectAgent: []string{"ignored"}})
	if id := <-got; id.AgentID != "" {
		t.Fatalf("identity %+v", id)
	}
	v.start()
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	if v.spoken() != "for " {
		t.Fatalf("greeting %q", v.spoken())
	}
}

func TestAFactoryErrorIsReturnedAndNothingRuns(t *testing.T) {
	v := newVoq(t)
	boom := errors.New("no brain for you")
	err := v.host(nil).run(context.Background(), channel{v}, func(context.Context, Identity) (Brain, error) {
		return nil, boom
	}, RunOptions{SessionID: "s", AllowUnverified: true})
	if !errors.Is(err, boom) {
		t.Fatalf("RunSession = %v", err)
	}
	err = v.host(nil).run(context.Background(), channel{v}, func(context.Context, Identity) (Brain, error) {
		return nil, nil
	}, RunOptions{SessionID: "s", AllowUnverified: true})
	if err == nil {
		t.Fatal("a nil Brain must be an error")
	}
}

// ─── agent_id as Python's str() reads it ──────────────────────────────────────

func TestAgentIDIsPythonsStrOfTheClaim(t *testing.T) {
	// Expected values from Python: str(json.loads(text)) (voqalize-agent-sdk
	// 0.18.0's venv, CPython 3.12).
	cases := [][2]string{
		{`5`, "5"},
		{`-0`, "0"},
		{`5.0`, "5.0"},
		{`1E5`, "100000.0"},
		{`1e16`, "1e+16"},
		{`1e15`, "1000000000000000.0"},
		{`1.5e-5`, "1.5e-05"},
		{`0.0001`, "0.0001"},
		{`0.00001`, "1e-05"},
		{`123456789012345678901234`, "123456789012345678901234"},
		{`1e400`, "inf"},
		{`-1e400`, "-inf"},
		{`0.1`, "0.1"},
		{`1e22`, "1e+22"},
		{`12345678901234567.0`, "1.2345678901234568e+16"},
		{`-2.50`, "-2.5"},
		{`true`, "True"},
		{`false`, "False"},
		{`null`, "None"},
		{`"agent-x"`, "agent-x"},
		{`[1, "a'b", null, 2.0]`, `[1, "a'b", None, 2.0]`},
		{`["tab\there", "q\""]`, `['tab\there', 'q"']`},
		{`""`, ""},
	}
	for _, c := range cases {
		tok := token(`{"sub": "s", "agent_id": ` + c[0] + `}`)
		fv := &fakeVerify{}
		claims, err := fv.verify(tok, "s", nil)
		if err != nil {
			claims = map[string]any{} // json.Unmarshal refuses 1e400; the payload is read anyway
		}
		if got := agentIDOf(tok, claims); got != c[1] {
			t.Errorf("agent_id %s: got %q, want %q", c[0], got, c[1])
		}
	}
	// An absent claim is "", and a repeated key keeps its last value.
	if got := agentIDOf(token(`{"sub": "s"}`), nil); got != "" {
		t.Errorf("absent agent_id = %q", got)
	}
	if got := agentIDOf(token(`{"agent_id": "a", "agent_id": 7}`), nil); got != "7" {
		t.Errorf("repeated agent_id = %q", got)
	}
	// Unreadable payload: the claims are the fallback.
	if got := agentIDOf("not-a-jwt", map[string]any{"agent_id": float64(42)}); got != "42" {
		t.Errorf("fallback = %q", got)
	}
}

func TestExpectAgentMatchesANumericAgentIDAsPythonWould(t *testing.T) {
	for _, c := range []struct {
		claim, expect string
		ok            bool
	}{
		{`5`, "5", true},
		{`5.0`, "5.0", true},
		{`5.0`, "5", false},
		{`5`, "5.0", false},
		{`null`, "None", true},
	} {
		v := newVoq(t)
		fv := &fakeVerify{}
		tok := token(`{"sub": "s", "agent_id": ` + c.claim + `}`)
		err := v.host(fv.verify).run(context.Background(), channel{v}, func(_ context.Context, id Identity) (Brain, error) {
			if id.AgentID != c.expect {
				t.Errorf("identity %q", id.AgentID)
			}
			return nil, errors.New("stop here")
		}, RunOptions{SessionID: "s", Token: tok, PublicKeys: []string{"PEM"}, ExpectAgent: []string{c.expect}})
		if rejected := errors.Is(err, ErrSessionRejected); rejected == c.ok {
			t.Errorf("agent_id %s vs ExpectAgent %q: %v", c.claim, c.expect, err)
		}
	}
}

// ─── The real token check (builder A's VerifyToken) ───────────────────────────

func TestRunSessionWithTheRealTokenCheckRejectsGarbage(t *testing.T) {
	defer func() {
		if p := recover(); p != nil {
			t.Skipf("VerifyToken not implemented yet (%v); enabled after merge", p)
		}
	}()
	err := RunSession(context.Background(), channel{newVoq(t)}, identityBrain(nil),
		RunOptions{SessionID: "s", Token: "Bearer not.a.jwt"})
	if !errors.Is(err, ErrSessionRejected) {
		t.Fatalf("RunSession = %v", err)
	}
}

// Python cancels the session's consumer when the socket closes
// (session.py run → engine.py _teardown): user messages still queued behind
// a slow OnFinalize never start a turn.
func TestQueuedMessagesStartNoTurnAfterTheSocketCloses(t *testing.T) {
	v := newVoq(t)
	parked := make(chan struct{})
	var started []string
	var mu sync.Mutex
	b := &fnBrain{
		onFinalize: func(ctx context.Context, s *Session, fin Finalize) error {
			close(parked)
			<-ctx.Done() // the socket closed
			return nil
		},
		onMessage: func(ctx context.Context, s *Session, m UserMessage, out Speaker) error {
			mu.Lock()
			started = append(started, m.Text)
			mu.Unlock()
			return nil
		},
	}
	errc := v.open(b)
	v.send(&wire.FinalizeFrame{SpeechID: 9})
	<-parked
	v.says("a")
	v.says("b")
	v.says("c")
	// Let the reader queue them behind the parked consumer.
	for len(v.in) > 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	v.close1.Do(func() { close(v.closed) })
	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("RunSession = %v", err)
		}
	case <-time.After(failsafe):
		t.Fatal("the session did not end")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(started) != 0 {
		t.Fatalf("turns started after the socket closed: %q", started)
	}
}
