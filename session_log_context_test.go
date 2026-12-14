package voqalize

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// idLine is one SDK log line and the call identity its ctx carried.
type idLine struct {
	msg, sessionID, agentID string
}

// identityCapture is a slog.Handler that keeps every line with the identity
// WithSession put on the ctx it was logged with: the identity only, not a
// session_id attribute passed beside it, so a line logged without the
// session's ctx shows up as untagged.
type identityCapture struct {
	mu      sync.Mutex
	lines   []idLine
	changed chan struct{}
}

func newIdentityCapture(t *testing.T) *identityCapture {
	t.Helper()
	h := &identityCapture{changed: make(chan struct{})}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return h
}

func (h *identityCapture) Enabled(context.Context, slog.Level) bool { return true }
func (h *identityCapture) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *identityCapture) WithGroup(string) slog.Handler            { return h }

func (h *identityCapture) Handle(ctx context.Context, r slog.Record) error {
	f, _ := sessionOf(ctx)
	h.mu.Lock()
	h.lines = append(h.lines, idLine{msg: r.Message, sessionID: f.sessionID, agentID: f.agentID})
	close(h.changed)
	h.changed = make(chan struct{})
	h.mu.Unlock()
	return nil
}

func (h *identityCapture) snapshot() []idLine {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.lines)
}

// waitFor waits until a line containing each of msgs has been logged.
func (h *identityCapture) waitFor(t *testing.T, msgs ...string) {
	t.Helper()
	deadline := time.NewTimer(failsafe)
	defer deadline.Stop()
	for {
		h.mu.Lock()
		missing := ""
		for _, m := range msgs {
			if !slices.ContainsFunc(h.lines, func(l idLine) bool { return strings.Contains(l.msg, m) }) {
				missing = m
				break
			}
		}
		changed := h.changed
		h.mu.Unlock()
		if missing == "" {
			return
		}
		select {
		case <-changed:
		case <-deadline.C:
			t.Fatalf("timed out waiting for a line %q; got %+v", missing, h.snapshot())
		}
	}
}

// assertAllTagged fails for any line not tagged with the session's identity.
func (h *identityCapture) assertAllTagged(t *testing.T, sessionID, agentID string) {
	t.Helper()
	lines := h.snapshot()
	if len(lines) == 0 {
		t.Fatal("no lines logged")
	}
	for _, l := range lines {
		if l.sessionID != sessionID || l.agentID != agentID {
			t.Errorf("line %q logged with session_id=%q agent_id=%q, want %q/%q",
				l.msg, l.sessionID, l.agentID, sessionID, agentID)
		}
	}
}

func (v *voq) serveForAgent(brain Brain, agentID string) <-chan error {
	fv := &fakeVerify{}
	return v.serveWith(v.host(fv.verify), func(context.Context, Identity) (Brain, error) { return brain, nil },
		RunOptions{SessionID: "s", Token: agentToken(agentID), PublicKeys: []string{"PEM"}, ExpectAgent: []string{agentID}})
}

// Python runs a whole session inside session_context(session_id,
// agent_id=...), so every SDK line of the session carries both ids. Every
// SDK line here must carry them through its ctx: the greeting, a turn whose
// hook panics, a turn that breaks the bracket rules, a failing OnFinalize,
// OnRTVI and OnError, an answer nobody waits for, the brain ending the call,
// and teardown with a failing OnSessionEnd.
func TestEverySDKLineInsideASessionCarriesItsIdentity(t *testing.T) {
	logs := newIdentityCapture(t)
	v := newVoq(t)
	failed := errors.New("hook failed")
	errc := v.serveForAgent(&fnBrain{
		greet: func(context.Context, *Session) (string, error) { return "hello", nil },
		onMessage: func(_ context.Context, s *Session, m UserMessage, out Speaker) error {
			switch m.Text {
			case "panic":
				panic("boom")
			case "bracket":
				return out.Chunk("no unit open")
			case "bye":
				s.End("done")
			}
			return nil
		},
		onFinalize: func(context.Context, *Session, Finalize) error { return failed },
		onRTVI:     func(context.Context, *Session, RTVIMessage) error { return failed },
		onError:    func(context.Context, *Session, Error) error { return failed },
		onEnd:      func(context.Context, *Session) error { return failed },
	}, "agent-9")
	v.start()
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	v.finalizeEnded()
	logs.waitFor(t, "OnFinalize failed")

	v.says("panic")
	logs.waitFor(t, "brain hook panicked", "turn failed")
	v.says("bracket")
	logs.waitFor(t, "turn broke the speech bracket rules")
	v.send(&wire.RTVIFrame{Type: "client-message", Data: wire.JSON(`{"t":"x"}`)})
	logs.waitFor(t, "OnRTVI failed")
	v.send(&wire.ErrorFrame{Code: wire.ErrorCodeInternal, Message: "upstream hiccup"})
	logs.waitFor(t, "OnError failed")
	v.send(&wire.ResponseFrame{RequestID: 999, Accepted: true})
	logs.waitFor(t, "nobody waiting")
	v.says("bye")
	v.until("End", func() bool { return has[*wire.EndFrame](v.log) })
	v.send(&wire.EndFrame{})
	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("RunSession = %v", err)
		}
	case <-time.After(failsafe):
		t.Fatal("the session did not end")
	}
	logs.waitFor(t, "session ending", "OnSessionEnd failed")
	logs.assertAllTagged(t, "s", "agent-9")
}

// A session that fails to open logs inside the session too: the panic in
// Greet, the abort, and the end.
func TestTheAbortOfASessionCarriesItsIdentity(t *testing.T) {
	logs := newIdentityCapture(t)
	v := newVoq(t)
	v.serveForAgent(&fnBrain{greet: func(context.Context, *Session) (string, error) { panic("boom") }}, "agent-9")
	v.start()
	v.until("End", func() bool { return has[*wire.EndFrame](v.log) })
	logs.waitFor(t, "brain hook panicked", "hook failed; ending the session", "session ending")
	logs.assertAllTagged(t, "s", "agent-9")
}

// So does the refusal of a session on another wire version.
func TestTheWireVersionRefusalCarriesItsIdentity(t *testing.T) {
	logs := newIdentityCapture(t)
	v := newVoq(t)
	v.serveForAgent(&fnBrain{}, "agent-9")
	v.send(&wire.SessionStartFrame{SessionID: "s", TurnID: 1, WireVersion: wire.WireVersion + 1})
	v.until("End", func() bool { return has[*wire.EndFrame](v.log) })
	logs.waitFor(t, "wire version mismatch", "session ending")
	logs.assertAllTagged(t, "s", "agent-9")
}
