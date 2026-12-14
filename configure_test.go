package voqalize

// Session.Configure: one request out, exactly one answer back. Ported from
// the Python SDK's tests/direct/test_configure.py (accepted, refused,
// unanswered; the ids; the ordering before the greeting; the capability
// checks) and the configure half of tests/direct/test_stt_model.py, driven
// through the harness's fake Voqalize and fake clock rather than a socket.

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

func reqStr(s string) *string { return &s }
func reqBool(b bool) *bool    { return &b }

// tamil is TuningBrain's request: both legs in Tamil.
func tamil() wire.Config {
	return wire.Config{STT: &wire.STTConfig{Languages: []string{"ta"}}, TTS: &wire.TTSConfig{Language: reqStr("ta")}}
}

// outcome says what a Configure call came back with, as the Python test
// brains do.
func outcome(err error) string {
	var rej *RequestRejected
	var uns *UnsupportedError
	switch {
	case err == nil:
		return "accepted"
	case errors.As(err, &rej):
		return "rejected " + rej.Op + ": " + rej.Detail
	case errors.As(err, &uns):
		return "unsupported " + string(uns.Capability)
	case isTimeout(err):
		return "unanswered: " + err.Error()
	}
	return "error: " + err.Error()
}

// tuningBrain retunes from inside the turn, and says what came back. The
// demanding case: the hook runs on the frame the consumer is delivering, so
// an answer queued behind it would never arrive.
func tuningBrain(cfg wire.Config) *fnBrain {
	return &fnBrain{
		greet: func(context.Context, *Session) (string, error) { return "hello", nil },
		onMessage: func(ctx context.Context, s *Session, _ UserMessage, out Speaker) error {
			return say(out, outcome(s.Configure(ctx, cfg)))
		},
	}
}

// twiceBrain configures once before the greeting, and once more in the turn.
func twiceBrain() *fnBrain {
	b := tuningBrain(tamil())
	b.onStart = func(ctx context.Context, s *Session) error {
		var off time.Duration
		return s.Configure(ctx, wire.Config{TTS: &wire.TTSConfig{Voice: reqStr("aurivox-1/gaurav")}, Idle: &wire.IdleConfig{Timeout: &off}})
	}
	return b
}

// spokenIn waits for turn to close a unit and returns what it said.
func spokenIn(v *voq, turn uint64) string {
	v.t.Helper()
	v.until("the turn's speech", func() bool {
		for _, id := range v.turnUnits[turn] {
			if v.units[id].ended {
				return true
			}
		}
		return false
	})
	var b strings.Builder
	for _, u := range v.turnUnitsOf(turn) {
		b.WriteString(u.text())
	}
	return b.String()
}

func requests(v *voq) []*wire.ConfigureFrame {
	var out []*wire.ConfigureFrame
	for _, f := range v.frames() {
		if r, ok := f.(*wire.ConfigureFrame); ok {
			out = append(out, r)
		}
	}
	return out
}

func configsOf(rs []*wire.ConfigureFrame) []wire.Config {
	out := make([]wire.Config, len(rs))
	for i, r := range rs {
		out[i] = r.Config
	}
	return out
}

func firstIndex[T wire.Frame](fs []wire.Frame) int {
	for i, f := range fs {
		if _, ok := f.(T); ok {
			return i
		}
	}
	return -1
}

func reject(detail string, code *wire.ErrorCode) func(*wire.ConfigureFrame) *wire.ResponseFrame {
	return func(f *wire.ConfigureFrame) *wire.ResponseFrame {
		return &wire.ResponseFrame{RequestID: f.RequestID, Accepted: false, Detail: detail, Code: code}
	}
}

func withoutCap(v *voq, c wire.Capability) {
	v.caps = slices.DeleteFunc(v.caps, func(x wire.Capability) bool { return x == c })
}

func TestConfigureAcceptedReturnsAndTheTurnCompletes(t *testing.T) {
	v := newVoq(t)
	v.open(tuningBrain(tamil()))
	if got := spokenIn(v, v.says("switch to tamil")); got != "accepted" {
		t.Fatalf("said %q", got)
	}
	if got := configsOf(requests(v)); !reflect.DeepEqual(got, []wire.Config{tamil()}) {
		t.Fatalf("requests = %+v", got)
	}
}

func TestConfigureRefusalNamesWhatVoqalizeSaid(t *testing.T) {
	v := newVoq(t)
	v.answer = reject("no recognizer for language 'ta'", nil)
	v.open(tuningBrain(tamil()))
	// Voqalize's own reason reaches the brain verbatim, and the turn finishes.
	if got := spokenIn(v, v.says("switch to tamil")); got != "rejected configure: no recognizer for language 'ta'" {
		t.Fatalf("said %q", got)
	}
}

func TestConfigureUnansweredTimesOutAndTheSessionLives(t *testing.T) {
	v := newVoq(t)
	v.answer = func(*wire.ConfigureFrame) *wire.ResponseFrame { return nil } // withheld
	v.open(tuningBrain(tamil()))
	turn := v.says("switch to tamil")
	v.until("the request", func() bool { return has[*wire.ConfigureFrame](v.log) })
	v.awaitTimer()
	v.clk.Advance(RequestTimeout)
	// The state is genuinely unknown, and the message says so.
	want := "unanswered: configure: Voqalize did not answer within 10s, so whether it applied is unknown"
	if got := spokenIn(v, turn); got != want {
		t.Fatalf("said %q, want %q", got, want)
	}
}

func TestConfigureTimeoutWrapsDeadlineExceeded(t *testing.T) {
	c, rec, clk := newCore()
	errc := make(chan error, 1)
	go func() {
		errc <- c.configure(context.Background(), wire.Config{Ack: &wire.AckConfig{Enabled: reqBool(false)}})
	}()
	waitPending(clk, 1)
	clk.Advance(RequestTimeout)
	err := <-errc
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	// Nobody waits any more: a late answer is only logged.
	c.settleRequest(&wire.ResponseFrame{RequestID: 1, Accepted: true})
	if len(rec.frames) != 1 {
		t.Fatalf("frames = %v", frameNames(rec.frames))
	}
}

func TestConfigureEveryRequestCarriesItsOwnID(t *testing.T) {
	v := newVoq(t)
	v.open(twiceBrain())
	spokenIn(v, v.says("switch to tamil"))
	var ids []uint64
	for _, r := range requests(v) {
		ids = append(ids, r.RequestID)
	}
	if !slices.Equal(ids, []uint64{1, 2}) {
		t.Fatalf("request ids = %v", ids)
	}
}

func TestConfigureAtSessionStartLandsBeforeTheGreeting(t *testing.T) {
	v := newVoq(t)
	v.open(twiceBrain())
	spokenIn(v, 1)
	log := v.frames()
	greeting, configured := firstIndex[*wire.SpeechChunkFrame](log), firstIndex[*wire.ConfigureFrame](log)
	if greeting < 0 || configured < 0 || configured > greeting {
		t.Fatalf("configure at %d, greeting at %d: %s", configured, greeting, frameNames(log))
	}
}

func TestConfigureRefusalAtSessionStartFailsTheSession(t *testing.T) {
	v := newVoq(t)
	v.answer = reject("no voice 'omnivoice/gaurav'", nil)
	v.open(twiceBrain())
	v.until("the End", func() bool { return has[*wire.EndFrame](v.log) })
	log := v.frames()
	if has[*wire.SpeechChunkFrame](log) {
		t.Fatalf("it greeted: %s", frameNames(log))
	}
	var errs []string
	for _, f := range log {
		if e, ok := f.(*wire.ErrorFrame); ok {
			errs = append(errs, e.Message)
			if !e.Fatal {
				t.Fatalf("not fatal: %+v", e)
			}
		}
	}
	if !slices.Equal(errs, []string{"on_session_start failed: configure rejected: no voice 'omnivoice/gaurav'"}) {
		t.Fatalf("errors = %q", errs)
	}
}

func TestConfigureSectionsTravelAsOneRequest(t *testing.T) {
	v := newVoq(t)
	v.open(twiceBrain())
	spokenIn(v, v.says("switch to tamil"))
	var off time.Duration
	want := []wire.Config{
		{TTS: &wire.TTSConfig{Voice: reqStr("aurivox-1/gaurav")}, Idle: &wire.IdleConfig{Timeout: &off}},
		tamil(),
	}
	if got := configsOf(requests(v)); !reflect.DeepEqual(got, want) {
		t.Fatalf("requests = %+v", got)
	}
}

// stringConfig is StringBrain's request: a voice and a language by string.
func stringConfig() wire.Config {
	return wire.Config{STT: &wire.STTConfig{Language: reqStr("ta")}, TTS: &wire.TTSConfig{Voice: reqStr("omnivoice/gauri"), Language: reqStr("ta")}}
}

func TestConfigureStringsReachAVoqalizeThatReadsThem(t *testing.T) {
	v := newVoq(t)
	v.open(tuningBrain(stringConfig()))
	if got := spokenIn(v, v.says("switch to tamil")); got != "accepted" {
		t.Fatalf("said %q", got)
	}
	if got := configsOf(requests(v)); !reflect.DeepEqual(got, []wire.Config{stringConfig()}) {
		t.Fatalf("requests = %+v", got)
	}
}

func TestConfigureStringsAreRefusedHereWithoutStringConfig(t *testing.T) {
	for name, cfg := range map[string]wire.Config{
		"voice and language": stringConfig(),
		// stt goes out only as languages, a list of tags: always strings.
		"stt languages": tamil(),
		"voice alone":   {TTS: &wire.TTSConfig{Voice: reqStr("aurivox-1/emily")}},
	} {
		t.Run(name, func(t *testing.T) {
			v := newVoq(t)
			withoutCap(v, wire.CapabilityStringConfig)
			v.open(tuningBrain(cfg))
			if got := spokenIn(v, v.says("switch to tamil")); got != "unsupported string_config" {
				t.Fatalf("said %q", got)
			}
			if rs := requests(v); len(rs) != 0 {
				t.Fatalf("nothing may reach the wire: %+v", rs)
			}
		})
	}
}

// capBrain configures in OnSessionStart and reports what came back, with the
// Can* method that goes with it, as RedialBrain and LateBrain do.
func capBrain(cfg wire.Config, can func(*Session) bool, label string) *fnBrain {
	var said string
	return &fnBrain{
		onStart: func(ctx context.Context, s *Session) error {
			err := s.Configure(ctx, cfg)
			said = outcome(err)
			if !strings.HasPrefix(said, "accepted") && !strings.HasPrefix(said, "unsupported") {
				return err
			}
			said += " " + label + "=" + map[bool]string{true: "True", false: "False"}[can(s)]
			return nil
		},
		onMessage: func(_ context.Context, _ *Session, _ UserMessage, out Speaker) error {
			return say(out, said)
		},
	}
}

func TestConfigureRedialAndLateNeedTheirCapabilities(t *testing.T) {
	canRedial := (*Session).CanRedial
	canLate := (*Session).CanLate
	late := wire.Config{Late: &wire.LateConfig{After: new(30 * time.Second), Text: reqStr("Give me a moment to think about that.")}}
	cases := []struct {
		name    string
		cfg     wire.Config
		can     func(*Session) bool
		label   string
		without wire.Capability
		want    string
		sent    bool
	}{
		{"redial reaches a Voqalize that honours it", wire.Config{Redial: &wire.RedialConfig{Enabled: reqBool(true)}},
			canRedial, "can_redial", "", "accepted can_redial=True", true},
		// An older Voqalize would skip the section and answer accepted.
		{"redial is refused without the capability", wire.Config{Redial: &wire.RedialConfig{Enabled: reqBool(true)}},
			canRedial, "can_redial", wire.CapabilityRedial, "unsupported redial can_redial=False", false},
		// Off is what an older Voqalize does anyway.
		{"turning redial off needs no capability", wire.Config{Redial: &wire.RedialConfig{Enabled: reqBool(false)}},
			canRedial, "can_redial", wire.CapabilityRedial, "accepted can_redial=False", true},
		{"the late line reaches a Voqalize that honours it", late,
			canLate, "can_late", "", "accepted can_late=True", true},
		// Off is not what an older Voqalize does: even off needs it.
		{"turning the late line off is refused without the capability", wire.Config{Late: &wire.LateConfig{Enabled: reqBool(false)}},
			canLate, "can_late", wire.CapabilityLate, "unsupported late can_late=False", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := newVoq(t)
			if c.without != "" {
				withoutCap(v, c.without)
			}
			v.open(capBrain(c.cfg, c.can, c.label))
			if got := spokenIn(v, v.says("hello")); got != c.want {
				t.Fatalf("said %q, want %q", got, c.want)
			}
			rs := configsOf(requests(v))
			if c.sent && !reflect.DeepEqual(rs, []wire.Config{c.cfg}) {
				t.Fatalf("requests = %+v", rs)
			}
			if !c.sent && len(rs) != 0 {
				t.Fatalf("nothing may reach the wire: %+v", rs)
			}
		})
	}
}

func TestConfigureRefusalNamesItsCode(t *testing.T) {
	voice := wire.ErrorCodeUnsupportedVoice
	for _, c := range []struct {
		name string
		code *wire.ErrorCode
		want string
	}{
		{"with a code", &voice, "rejected unsupported_voice: no voice 'omnivoice/gauri'"},
		// What a Voqalize that predates Response.code sends.
		{"without a code", nil, "rejected None: no voice 'omnivoice/gauri'"},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := newVoq(t)
			v.answer = reject("no voice 'omnivoice/gauri'", c.code)
			v.open(&fnBrain{onMessage: func(ctx context.Context, s *Session, _ UserMessage, out Speaker) error {
				var rej *RequestRejected
				if err := s.Configure(ctx, stringConfig()); !errors.As(err, &rej) {
					return say(out, outcome(err))
				}
				code := "None"
				if rej.Code != nil {
					code = string(*rej.Code)
				}
				return say(out, "rejected "+code+": "+rej.Detail)
			}})
			if got := spokenIn(v, v.says("switch to tamil")); got != c.want {
				t.Fatalf("said %q", got)
			}
		})
	}
}

// test_stt_model: a multilingual recognizer asked for before the greeting.
func TestConfigureMultilingualModelReachesVoqalize(t *testing.T) {
	multi := wire.Config{STT: &wire.STTConfig{Model: reqStr("audira-multi"), Languages: []string{"hi", "en"}}, TTS: &wire.TTSConfig{Language: reqStr("hi")}}
	v := newVoq(t)
	v.open(&fnBrain{
		onStart: func(ctx context.Context, s *Session) error { return s.Configure(ctx, multi) },
		onMessage: func(_ context.Context, _ *Session, msg UserMessage, out Speaker) error {
			heard := msg.Language
			if heard == "" {
				heard = "-"
			}
			return say(out, "heard="+heard)
		},
	})
	v.mu.Lock()
	v.turnSeq++
	turn := v.turnSeq
	v.mu.Unlock()
	v.send(&wire.UserMessageFrame{TurnID: turn, Text: "haan, balance batao", Language: "hi"})
	if got := spokenIn(v, turn); got != "heard=hi" {
		t.Fatalf("said %q", got)
	}
	if got := configsOf(requests(v)); !reflect.DeepEqual(got, []wire.Config{multi}) {
		t.Fatalf("requests = %+v", got)
	}
}

// Go only: what Python's Config refuses when it is built, Configure refuses
// before the wire, with Validate's error.
func TestConfigureValidatesBeforeTheWire(t *testing.T) {
	c, rec, _ := newCore(allCaps()...)
	err := c.configure(context.Background(), wire.Config{TTS: &wire.TTSConfig{Language: reqStr("hi")}})
	var ce *wire.ConfigError
	if !errors.As(err, &ce) || !strings.HasPrefix(err.Error(), "This configuration sets tts.language but not stt.language.") {
		t.Fatalf("err = %v", err)
	}
	if len(rec.frames) != 0 {
		t.Fatalf("sent %s", frameNames(rec.frames))
	}
}

// Go only: the request goes out as a copy, so a caller changing its config
// afterwards cannot change what the writer serializes.
func TestConfigureSendsACopy(t *testing.T) {
	c, rec, _ := newCore(allCaps()...)
	cfg := tamil()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.configure(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	cfg.STT.Languages[0] = "hi"
	*cfg.TTS.Language = "hi"
	sent := rec.frames[0].(*wire.ConfigureFrame).Config
	if !reflect.DeepEqual(sent, tamil()) {
		t.Fatalf("sent %+v", sent)
	}
}

// A barge-in cutting the turn ends the wait with the turn's context error;
// the session's teardown ends it with an error too.
func TestConfigureWaitEndsWithTheTurnOrTheSession(t *testing.T) {
	t.Run("barge-in", func(t *testing.T) {
		v := newVoq(t)
		v.answer = func(*wire.ConfigureFrame) *wire.ResponseFrame { return nil }
		got := make(chan error, 1)
		v.open(&fnBrain{onMessage: func(ctx context.Context, s *Session, _ UserMessage, _ Speaker) error {
			got <- s.Configure(ctx, tamil())
			return nil
		}})
		turn := v.says("switch to tamil")
		v.until("the request", func() bool { return has[*wire.ConfigureFrame](v.log) })
		v.send(&wire.InterruptionFrame{ThroughTurn: turn})
		if err := <-got; !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("teardown", func(t *testing.T) {
		c, _, clk := newCore(allCaps()...)
		errc := make(chan error, 1)
		go func() { errc <- c.configure(context.Background(), tamil()) }()
		waitPending(clk, 1)
		c.discardPending()
		if err := <-errc; !errors.Is(err, errSessionEnded) {
			t.Fatalf("err = %v", err)
		}
	})
}
