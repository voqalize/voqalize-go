package voqalize

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

var ist = time.FixedZone("IST", 5*3600+1800)

// record is a record at a fixed time with no PC.
func record(level slog.Level, msg string, attrs ...any) slog.Record {
	r := slog.NewRecord(time.Date(2026, 12, 14, 10, 11, 12, 123456789, ist), level, msg, 0)
	r.Add(attrs...)
	return r
}

func TestJSONLinePromotesIdentityAndKeepsCustomFields(t *testing.T) {
	// Python's test_json_sink_promotes_identity_and_keeps_custom_fields, byte
	// for byte in the shape Python's json.dumps writes.
	var buf bytes.Buffer
	h := NewLogHandler(&buf, LogOptions{JSON: true}).WithAttrs([]slog.Attr{slog.String("candidate", "c-1")})
	ctx := WithSession(context.Background(), "sid-3", "")
	if err := h.Handle(ctx, record(slog.LevelInfo, "scored")); err != nil {
		t.Fatal(err)
	}
	want := `{"timestamp": "2026-12-14T10:11:12.123456+05:30", "level": "INFO", "message": "scored", ` +
		`"logger": "", "function": "", "line": 0, "service": "brain", "session_id": "sid-3", ` +
		`"fields": {"candidate": "c-1"}}` + "\n"
	if buf.String() != want {
		t.Fatalf("line\n got %s\nwant %s", buf.String(), want)
	}
}

func TestJSONLineOutsideASessionHasServiceOnly(t *testing.T) {
	var buf bytes.Buffer
	h := NewLogHandler(&buf, LogOptions{JSON: true})
	r := slog.NewRecord(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), slog.LevelWarn, "héllo", 0)
	_ = h.Handle(context.Background(), r)
	want := `{"timestamp": "2026-01-02T03:04:05+00:00", "level": "WARNING", "message": "h\u00e9llo", ` +
		`"logger": "", "function": "", "line": 0, "service": "brain"}` + "\n"
	if buf.String() != want {
		t.Fatalf("line\n got %s\nwant %s", buf.String(), want)
	}
}

func TestJSONLineCallerGroupsAndValues(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewLogHandler(&buf, LogOptions{JSON: true}))
	ctx := WithSession(context.Background(), "sid", "agent-9")
	log.With("a", 1).WithGroup("g").With("b", true).InfoContext(ctx, "m",
		"err", errors.New("boom"), "d", 1500*time.Millisecond, slog.Group("h", "x", 2.5), slog.Group("empty"))
	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("%v: %s", err, buf.String())
	}
	if line["logger"] != "github.com/voqalize/voqalize-go" || line["function"] != "TestJSONLineCallerGroupsAndValues" || line["line"].(float64) == 0 {
		t.Fatalf("caller %v %v %v", line["logger"], line["function"], line["line"])
	}
	if line["agent_id"] != "agent-9" || line["session_id"] != "sid" {
		t.Fatalf("identity %v", line)
	}
	got := strings.SplitN(buf.String(), `"fields": `, 2)[1]
	want := `{"a": 1, "g": {"b": true, "err": "boom", "d": "1.5s", "h": {"x": 2.5}}}}` + "\n"
	if got != want {
		t.Fatalf("fields\n got %s\nwant %s", got, want)
	}
}

func TestAnIdentityAttributeIsPromotedAndOverridesTheContext(t *testing.T) {
	// The SDK's own lines carry session_id as an attribute: they are tagged
	// as the brain's are.
	var buf bytes.Buffer
	h := NewLogHandler(&buf, LogOptions{JSON: true})
	ctx := WithSession(context.Background(), "from-ctx", "agent-ctx")
	_ = h.Handle(ctx, record(slog.LevelError, "x", "session_id", "from-attr", "agent_id", ""))
	var line map[string]any
	_ = json.Unmarshal(buf.Bytes(), &line)
	if line["session_id"] != "from-attr" {
		t.Fatalf("session_id %v", line["session_id"])
	}
	if _, ok := line["agent_id"]; ok {
		t.Fatal("an empty agent_id must be left out, not written blank")
	}
	if _, ok := line["fields"]; ok {
		t.Fatal("promoted attributes are not fields")
	}
}

func TestPlainLineRendersALineOutsideAnySession(t *testing.T) {
	var buf bytes.Buffer
	h := NewLogHandler(&buf, LogOptions{})
	_ = h.Handle(context.Background(), record(slog.LevelInfo, "no session here"))
	if want := "10:11:12.123 INFO     - no session here\n"; buf.String() != want {
		t.Fatalf("line %q, want %q", buf.String(), want)
	}
}

func TestPlainLineCarriesTheSessionAndTheOtherAttributes(t *testing.T) {
	var buf bytes.Buffer
	h := NewLogHandler(&buf, LogOptions{}).WithGroup("g")
	ctx := WithSession(context.Background(), "sid-1", "a1")
	_ = h.Handle(ctx, record(slog.LevelWarn, "hi", "k", "two words", "n", 3))
	if want := `10:11:12.123 WARNING  sid-1 hi g.k="two words" g.n=3` + "\n"; buf.String() != want {
		t.Fatalf("line %q, want %q", buf.String(), want)
	}
}

func TestLevelsAreLoguruNamesAndFilter(t *testing.T) {
	for l, want := range map[slog.Level]string{
		slog.LevelDebug - 1: "TRACE", slog.LevelDebug: "DEBUG", slog.LevelInfo: "INFO",
		slog.LevelWarn: "WARNING", slog.LevelError: "ERROR", slog.LevelError + 4: "CRITICAL",
	} {
		if got := levelName(l); got != want {
			t.Errorf("levelName(%v) = %s, want %s", l, got, want)
		}
	}
	h := NewLogHandler(nil, LogOptions{})
	if h.Enabled(context.Background(), slog.LevelDebug) || !h.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("the default level is INFO")
	}
	h = NewLogHandler(nil, LogOptions{Level: slog.LevelDebug})
	if !h.Enabled(context.Background(), slog.LevelDebug) {
		t.Fatal("Level is honoured")
	}
}

func TestHookLinesCarryTheVerifiedIdentity(t *testing.T) {
	// Python's test_brain_lines_carry_the_identity_from_the_verified_token:
	// a brain's own line logged with the hook's ctx is tagged for free, with
	// the identity from the token.
	var buf syncBuffer
	log := slog.New(NewLogHandler(&buf, LogOptions{JSON: true}))
	v := newVoq(t)
	fv := &fakeVerify{}
	v.serveWith(v.host(fv.verify), func(context.Context, Identity) (Brain, error) {
		return &fnBrain{greet: func(ctx context.Context, _ *Session) (string, error) {
			log.InfoContext(ctx, "brain: greeting")
			return "hi there", nil
		}}, nil
	}, RunOptions{SessionID: "s", Token: agentToken("agent-9"), PublicKeys: []string{"PEM"}, ExpectAgent: []string{"agent-9"}})
	v.start()
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	var line map[string]any
	if err := json.Unmarshal([]byte(buf.String()), &line); err != nil {
		t.Fatalf("%v: %q", err, buf.String())
	}
	if line["session_id"] != "s" || line["agent_id"] != "agent-9" || line["service"] != "brain" {
		t.Fatalf("line %v", line)
	}
}
