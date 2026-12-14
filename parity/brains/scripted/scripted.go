// Package scripted is the scripted test brain of the parity bench's layer 3
// (parity/CONTRACT.md, "Layer 3: frame behavior"), in Go.
//
// A case file's "brain" object says what each hook does; this brain does it and
// logs what it saw, in the format parity/brains/python/scripted.py logs too.
// The two must stay line-for-line equivalent: a change to the actions or to
// the log format is a change to both, and to the contract.
//
// Supported lists the actions this brain can do with the Go SDK of this build;
// the Go runner leaves a case that uses another one pending.
package scripted

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	voqalize "github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/wire"
)

// ShowItem is the one action a case dispatches (Python: scripted.ShowItem).
type ShowItem struct {
	ItemID string  `json:"item_id"`
	Qty    int     `json:"qty"`
	Note   *string `json:"note"`
}

// QuantitySet is an app event with two fields (Python: scripted.QuantitySet).
type QuantitySet struct {
	ItemID   string `json:"item_id"`
	Quantity int    `json:"quantity"`
}

// ItemRemoved is an app event with a pinned wire name (Python:
// scripted.ItemRemoved).
type ItemRemoved struct {
	ItemID string `json:"item_id"`
}

// EventName pins ItemRemoved's wire name.
func (ItemRemoved) EventName() string { return "item_gone" }

// events is AppEvents(QuantitySet, ItemRemoved).
var events = func() *voqalize.AppEvents {
	ev, err := voqalize.NewAppEvents(QuantitySet{}, ItemRemoved{})
	if err != nil {
		panic(err)
	}
	return ev
}()

// eventName is a parsed event's wire name (Python: __voqal_event__).
func eventName(ev voqalize.AppEvent) string {
	switch ev.(type) {
	case QuantitySet:
		return "quantity_set"
	case ItemRemoved:
		return ItemRemoved{}.EventName()
	}
	return fmt.Sprintf("<%T>", ev)
}

// Action is one step of a hook's script.
type Action struct {
	Do      string          `json:"do"`
	Text    string          `json:"text,omitempty"`
	Message string          `json:"message,omitempty"`
	Name    string          `json:"name,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"` // cancel_speech: a number or "last"; send_rtvi: a string or null
	Type    string          `json:"type,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	Reason  string          `json:"reason,omitempty"`
	Act     json.RawMessage `json:"action,omitempty"`
	Config  json.RawMessage `json:"config,omitempty"`
	Step    json.RawMessage `json:"step,omitempty"`
	TurnID  json.RawMessage `json:"turn_id,omitempty"`
}

// Script is a case's "brain": hook -> key -> actions, "*" the fallback key.
type Script map[string]map[string][]Action

// Supported reports whether this brain can perform action do with the Go SDK
// of this build.
func Supported(do string) bool {
	switch do {
	case "start", "chunk", "end", "say", "raise", "gate", "await_cut", "cancel_speech",
		"send_rtvi", "dispatch", "end_session", "return",
		"configure", "report_step", "parse_app_event":
		return true
	}
	return false
}

// Known reports whether do is an action of the bench at all (either brain).
func Known(do string) bool {
	return Supported(do)
}

// Log is the brain's log: "[<stream>] <text>" entries in the order they were
// written. Safe for concurrent use.
type Log struct {
	mu      sync.Mutex
	entries []string
}

func (l *Log) add(stream, text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, "["+stream+"] "+text)
}

// Take returns the entries written since the last Take.
func (l *Log) Take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.entries
	l.entries = nil
	if out == nil {
		out = []string{}
	}
	return out
}

// Gates are named one-shot gates a hook waits on and a case step opens.
type Gates struct {
	mu sync.Mutex
	m  map[string]chan struct{}
}

func (g *Gates) get(name string) chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m == nil {
		g.m = map[string]chan struct{}{}
	}
	c, ok := g.m[name]
	if !ok {
		c = make(chan struct{})
		g.m[name] = c
	}
	return c
}

// Open opens a gate (once; opening it again does nothing).
func (g *Gates) Open(name string) {
	c := g.get(name)
	select {
	case <-c:
	default:
		close(c)
	}
}

// Brain is the scripted brain. It implements every optional hook.
type Brain struct {
	script Script
	log    *Log
	gates  *Gates

	mu     sync.Mutex
	lastID int64
}

// New returns a brain running script, logging to log, waiting on gates.
func New(script Script, log *Log, gates *Gates) *Brain {
	return &Brain{script: script, log: log, gates: gates}
}

var (
	_ voqalize.Brain          = (*Brain)(nil)
	_ voqalize.Greeter        = (*Brain)(nil)
	_ voqalize.IdleHandler    = (*Brain)(nil)
	_ voqalize.RTVIHandler    = (*Brain)(nil)
	_ voqalize.Finalizer      = (*Brain)(nil)
	_ voqalize.ErrorHandler   = (*Brain)(nil)
	_ voqalize.SessionStarter = (*Brain)(nil)
	_ voqalize.SessionEnder   = (*Brain)(nil)
)

func (b *Brain) actions(hook, key string) []Action {
	t := b.script[hook]
	if a, ok := t[key]; ok {
		return a
	}
	return t["*"]
}

// ─── Log formatting ───────────────────────────────────────────────────────────

// jtext is v as compact JSON with sorted keys and no HTML escaping (Python:
// json.dumps(..., separators=(",", ":"), sort_keys=True, ensure_ascii=False)).
func jtext(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprintf("<%v>", err)
	}
	return string(bytes.TrimRight(b.Bytes(), "\n"))
}

// jsonText re-encodes JSON text in jtext's form (keys sorted, numbers as
// written).
func jsonText(raw []byte) string {
	if len(raw) == 0 {
		return "null"
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return fmt.Sprintf("<%v>", err)
	}
	return jtext(v)
}

// errorText is "!<Kind>: <message>", the kind as the bench names it.
func errorText(err error) string {
	var unsupported *voqalize.UnsupportedError
	var rejected *voqalize.RequestRejected
	var wireErr *voqalize.WireError
	var configErr *wire.ConfigError
	kind := "error"
	switch {
	case errors.As(err, &unsupported):
		kind = "Unsupported"
	case errors.As(err, &rejected):
		var code any
		if rejected.Code != nil {
			code = string(*rejected.Code)
		}
		kind = "RequestRejected(code=" + jtext(code) + ")"
	case errors.As(err, &wireErr):
		kind = "WireError"
	case errors.As(err, &configErr):
		kind = "ConfigError"
	case errors.Is(err, context.DeadlineExceeded):
		kind = "Timeout"
	}
	return "!" + kind + ": " + err.Error()
}

func finalizeText(f voqalize.Finalize) string {
	return fmt.Sprintf("heard=%s generated=%s interrupted=%s",
		jtext(f.Heard), jtext(f.Generated), jtext(f.Interrupted()))
}

// ─── Actions ──────────────────────────────────────────────────────────────────

// errCut is how a hook stops once its ctx ended (logged as "cut").
func (b *Brain) cut(ctx context.Context, stream string) error {
	b.log.add(stream, "cut")
	return ctx.Err()
}

// do runs one action that is not speech; it returns the greeting for
// "return".
func (b *Brain) do(ctx context.Context, s *voqalize.Session, stream string, a Action, msg *voqalize.RTVIMessage) (string, error) {
	switch a.Do {
	case "raise":
		msg := a.Message
		if msg == "" {
			msg = "boom"
		}
		return "", errors.New(msg)
	case "gate", "await_cut":
		var gate chan struct{}
		if a.Do == "gate" {
			gate = b.gates.get(a.Name)
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return "", b.cut(ctx, stream)
		}
	case "cancel_speech":
		id := b.speechID(a.ID)
		fin, err := s.CancelSpeech(ctx, id)
		if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return "", b.cut(ctx, stream)
		}
		if err != nil {
			b.log.add(stream, fmt.Sprintf("cancel_speech %d %s", id, errorText(err)))
		} else {
			b.log.add(stream, fmt.Sprintf("cancel_speech %d -> %s", id, finalizeText(fin)))
		}
	case "send_rtvi":
		var id *string
		if len(a.ID) > 0 && string(a.ID) != "null" {
			var v string
			if err := json.Unmarshal(a.ID, &v); err != nil {
				return "", fmt.Errorf("scripted: send_rtvi id: %w", err)
			}
			id = &v
		}
		var data any
		if len(a.Data) > 0 {
			data = wire.JSON(a.Data)
		}
		if err := s.SendRTVI(wire.RTVIType(a.Type), data, id); err != nil {
			b.log.add(stream, "send_rtvi "+errorText(err))
		}
	case "dispatch":
		var item ShowItem
		dec := json.NewDecoder(bytes.NewReader(a.Act))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&item); err != nil {
			return "", fmt.Errorf("scripted: dispatch action: %w", err)
		}
		if err := s.Dispatch(item); err != nil {
			b.log.add(stream, "dispatch "+errorText(err))
		}
	case "end_session":
		s.End(a.Reason)
	case "return":
		return a.Text, nil
	case "configure":
		cfg, err := buildConfig(a.Config)
		if err != nil {
			return "", err
		}
		err = s.Configure(ctx, cfg)
		if err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return "", b.cut(ctx, stream)
		}
		if err != nil {
			b.log.add(stream, "configure "+errorText(err))
		} else {
			b.log.add(stream, "configure -> accepted")
		}
	case "report_step":
		step, err := buildStep(a.Step)
		if err != nil {
			return "", err
		}
		var turnID *uint64
		if len(a.TurnID) > 0 && string(a.TurnID) != "null" {
			n, err := strconv.ParseUint(string(a.TurnID), 10, 64)
			if err != nil {
				return "", fmt.Errorf("scripted: report_step turn_id: %w", err)
			}
			turnID = &n
		}
		if err := s.ReportStep(step, turnID); err != nil {
			b.log.add(stream, "report_step "+errorText(err))
		}
	case "parse_app_event":
		var ev voqalize.AppEvent
		ok := false
		if msg != nil {
			ev, ok = events.Parse(ctx, *msg)
		}
		if !ok {
			b.log.add(stream, "app_event none")
		} else {
			fields, err := json.Marshal(ev)
			if err != nil {
				return "", err
			}
			b.log.add(stream, "app_event "+eventName(ev)+" "+jsonText(fields))
		}
	default:
		return "", fmt.Errorf("scripted: the Go brain cannot %q here", a.Do)
	}
	return "", nil
}

func (b *Brain) speechID(raw json.RawMessage) int64 {
	if len(raw) > 0 && string(raw) != `"last"` && string(raw) != "null" {
		if n, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
			return n
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastID
}

// run runs a hook that cannot speak; msg is the RTVI message of OnRTVI.
func (b *Brain) run(ctx context.Context, s *voqalize.Session, stream string, actions []Action, msg *voqalize.RTVIMessage) (string, error) {
	var result string
	for _, a := range actions {
		r, err := b.do(ctx, s, stream, a, msg)
		if err != nil {
			return "", err
		}
		result = r
	}
	return result, nil
}

// speak runs a speaking hook. A Speaker call that fails ends the hook: "cut"
// when the turn was cut, "closed" otherwise (Python: the SDK closed the
// generator over the yield it refused).
func (b *Brain) speak(ctx context.Context, s *voqalize.Session, stream string, actions []Action, out voqalize.Speaker) error {
	fail := func(err error) error {
		if ctx.Err() != nil {
			return b.cut(ctx, stream)
		}
		b.log.add(stream, "closed")
		return err
	}
	start := func() error {
		id, err := out.Start()
		if err != nil {
			return fail(err)
		}
		b.mu.Lock()
		b.lastID = id
		b.mu.Unlock()
		b.log.add(stream, fmt.Sprintf("start -> %d", id))
		return nil
	}
	for _, a := range actions {
		var err error
		switch a.Do {
		case "start":
			err = start()
		case "chunk":
			if e := out.Chunk(a.Text); e != nil {
				err = fail(e)
			}
		case "end":
			if e := out.End(); e != nil {
				err = fail(e)
			}
		case "say":
			if err = start(); err != nil {
				break
			}
			if e := out.Chunk(a.Text); e != nil {
				err = fail(e)
				break
			}
			if e := out.End(); e != nil {
				err = fail(e)
			}
		default:
			_, err = b.do(ctx, s, stream, a, nil)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ─── Hooks ────────────────────────────────────────────────────────────────────

func (b *Brain) OnSessionStart(ctx context.Context, s *voqalize.Session) error {
	caps := []string{}
	for _, c := range s.Capabilities() {
		caps = append(caps, string(c))
	}
	sort.Strings(caps)
	b.log.add("session_start", fmt.Sprintf("called init=%s capabilities=%s", s.Init().String(), jtext(caps)))
	_, err := b.run(ctx, s, "session_start", b.actions("session_start", "*"), nil)
	return err
}

func (b *Brain) Greet(ctx context.Context, s *voqalize.Session) (string, error) {
	b.log.add("greet", "called")
	return b.run(ctx, s, "greet", b.actions("greet", "*"), nil)
}

func (b *Brain) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	stream := "message " + msg.Text
	b.log.add(stream, "called language="+jtext(msg.Language))
	return b.speak(ctx, s, stream, b.actions("message", msg.Text), out)
}

func (b *Brain) OnUserIdle(ctx context.Context, s *voqalize.Session, idle voqalize.UserIdle, out voqalize.Speaker) error {
	stream := fmt.Sprintf("idle %d", idle.Level)
	b.log.add(stream, fmt.Sprintf("called idle_ms=%d", idle.Idle.Milliseconds()))
	return b.speak(ctx, s, stream, b.actions("idle", strconv.Itoa(idle.Level)), out)
}

func (b *Brain) OnRTVI(ctx context.Context, s *voqalize.Session, msg voqalize.RTVIMessage) error {
	key := "-"
	if msg.ID != nil {
		key = *msg.ID
	}
	stream := "rtvi " + key
	b.log.add(stream, fmt.Sprintf("called type=%s data=%s", msg.Type, jsonText(msg.Data)))
	_, err := b.run(ctx, s, stream, b.actions("rtvi", key), &msg)
	return err
}

func (b *Brain) OnFinalize(ctx context.Context, s *voqalize.Session, fin voqalize.Finalize) error {
	stream := fmt.Sprintf("finalize %d", fin.SpeechID)
	b.log.add(stream, "called "+finalizeText(fin))
	_, err := b.run(ctx, s, stream, b.actions("finalize", strconv.FormatInt(fin.SpeechID, 10)), nil)
	return err
}

func (b *Brain) OnError(ctx context.Context, s *voqalize.Session, e voqalize.Error) error {
	stream := "error " + string(e.Code)
	b.log.add(stream, fmt.Sprintf("called fatal=%s message=%s", jtext(e.Fatal), jtext(e.Message)))
	_, err := b.run(ctx, s, stream, b.actions("error", string(e.Code)), nil)
	return err
}

func (b *Brain) OnSessionEnd(ctx context.Context, s *voqalize.Session) error {
	b.log.add("session_end", "called")
	_, err := b.run(ctx, s, "session_end", b.actions("session_end", "*"), nil)
	return err
}

// ─── Config and TurnStep from the case's JSON ─────────────────────────────────

// configJSON is a case's config: Python's constructor fields per section.
type configJSON struct {
	TTS *struct {
		Voice    *string `json:"voice"`
		Language *string `json:"language"`
	} `json:"tts"`
	STT *struct {
		Language  *string  `json:"language"`
		Model     *string  `json:"model"`
		Languages []string `json:"languages"`
		Patience  *int     `json:"patience"`
	} `json:"stt"`
	Idle *struct {
		TimeoutMS *int64 `json:"timeout_ms"`
	} `json:"idle"`
	Ack *struct {
		Enabled *bool `json:"enabled"`
	} `json:"ack"`
	Redial *struct {
		Enabled *bool `json:"enabled"`
	} `json:"redial"`
	Late *struct {
		Enabled *bool   `json:"enabled"`
		AfterMS *int64  `json:"after_ms"`
		Text    *string `json:"text"`
	} `json:"late"`
}

func strictDecode(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func ms(n *int64) *time.Duration {
	if n == nil {
		return nil
	}
	d := time.Duration(*n) * time.Millisecond
	return &d
}

// buildConfig is wire.Config from a case's config (Python: build_config).
func buildConfig(raw json.RawMessage) (wire.Config, error) {
	var c configJSON
	if err := strictDecode(raw, &c); err != nil {
		return wire.Config{}, fmt.Errorf("scripted: configure config: %w", err)
	}
	var cfg wire.Config
	if c.TTS != nil {
		cfg.TTS = &wire.TTSConfig{Voice: c.TTS.Voice, Language: c.TTS.Language}
	}
	if c.STT != nil {
		cfg.STT = &wire.STTConfig{Language: c.STT.Language, Model: c.STT.Model,
			Languages: c.STT.Languages, Patience: c.STT.Patience}
	}
	if c.Idle != nil {
		cfg.Idle = &wire.IdleConfig{Timeout: ms(c.Idle.TimeoutMS)}
	}
	if c.Ack != nil {
		cfg.Ack = &wire.AckConfig{Enabled: c.Ack.Enabled}
	}
	if c.Redial != nil {
		cfg.Redial = &wire.RedialConfig{Enabled: c.Redial.Enabled}
	}
	if c.Late != nil {
		cfg.Late = &wire.LateConfig{Enabled: c.Late.Enabled, After: ms(c.Late.AfterMS), Text: c.Late.Text}
	}
	return cfg, nil
}

// buildStep is a TurnStep from a case's step (Python: TurnStep(**step)).
func buildStep(raw json.RawMessage) (voqalize.TurnStep, error) {
	var j struct {
		Kind          string            `json:"kind"`
		Name          string            `json:"name"`
		DurationMS    int64             `json:"duration_ms"`
		Provider      string            `json:"provider"`
		StartMS       *int64            `json:"start_ms"`
		FirstOutputMS *int64            `json:"first_output_ms"`
		Counts        map[string]uint64 `json:"counts"`
	}
	if err := strictDecode(raw, &j); err != nil {
		return voqalize.TurnStep{}, fmt.Errorf("scripted: report_step step: %w", err)
	}
	return voqalize.TurnStep{
		Kind: j.Kind, Name: j.Name, Duration: time.Duration(j.DurationMS) * time.Millisecond,
		Provider: j.Provider, Start: ms(j.StartMS), FirstOutput: ms(j.FirstOutputMS), Counts: j.Counts,
	}, nil
}
