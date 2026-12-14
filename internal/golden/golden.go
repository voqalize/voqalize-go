// Package golden holds the parity bench's layer-2 test, TestGoldenResults
// (golden_test.go): it runs the Go codec over every case in
// parity/golden/frames.json and, when PARITY_WRITE_RESULTS=1, writes what Go
// did to parity/golden/go-results.json (parity/CONTRACT.md, "Go golden
// results"). It records and never judges: the report compares.
//
// What it needs from the codec, beyond wire.WireSerializer:
//   - building a frame from a case's "fields" (constructor args as JSON),
//     applying Python's constructor defaults that are not Go zero values
//     (wire_version 3, UserIdleFrame.level 1, ResponseFrame.accepted true,
//     ErrorFrame.code "internal", RTVIFrame.type "server-message",
//     SessionStartFrame.init {}), and turning "init"/"data" into wire.JSON
//     with pyjson.Marshal of the ordered value (so key order and exact numbers
//     survive);
//   - rendering a decoded frame in the expect convention: every field, enum
//     fields as their plain value, capabilities a sorted list, init/data with
//     their key order (pyjson.Parse), counts with keys sorted by code point,
//     nil pointers as null, durations as integer milliseconds, non-finite
//     floats as {"nonfinite": ...}, and the decoded STTConfig with both
//     language and languages.
package golden

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// goldenCase is one frames.json case, as far as the test reads it.
type goldenCase struct {
	Name       string
	Frame      string
	Hex        string
	DecodeOnly bool
	Fields     any  // the constructor args, an ordered pyjson tree
	Lenient    bool // frames.json has expect_lenient or expect_lenient_error
}

func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "parity", "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("golden: no directory upward holds parity/go.mod")
		}
		dir = parent
	}
}

func loadCases(path string) ([]goldenCase, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Cases []map[string]json.RawMessage `json:"cases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(doc.Cases) == 0 {
		return nil, fmt.Errorf("%s: no cases", path)
	}
	var out []goldenCase
	for i, m := range doc.Cases {
		var c goldenCase
		for key, dst := range map[string]*string{"name": &c.Name, "frame": &c.Frame, "hex": &c.Hex} {
			if err := json.Unmarshal(m[key], dst); err != nil {
				return nil, fmt.Errorf("%s: case %d: %s: %w", path, i, key, err)
			}
		}
		if d, ok := m["decode_only"]; ok {
			if err := json.Unmarshal(d, &c.DecodeOnly); err != nil {
				return nil, fmt.Errorf("%s: case %s: decode_only: %w", path, c.Name, err)
			}
		}
		_, a := m["expect_lenient"]
		_, b := m["expect_lenient_error"]
		c.Lenient = a || b
		// Read the fields the way Python read them: key order and int/float.
		c.Fields, err = pyjson.Parse(m["fields"])
		if err != nil {
			return nil, fmt.Errorf("%s: case %s: fields: %w", path, c.Name, err)
		}
		out = append(out, c)
	}
	return out, nil
}

// exemption is one surface.yaml golden: entry.
type exemption struct{ part, status string }

var goldenLine = regexp.MustCompile(`^  ([A-Za-z0-9_]+): \{part: (encode|decode|both), status: (not_in_go|differs), reason: .*\}\s*$`)

// loadExemptions reads the golden: block of surface.yaml. The block is flow
// mappings, one per line (the only shape the file uses there); a line of any
// other shape inside it is an error rather than a guess.
func loadExemptions(path string) (map[string]exemption, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]exemption{}
	in := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "golden:" {
			in = true
			continue
		}
		if !in {
			continue
		}
		if trimmed := strings.TrimSpace(line); trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if line[0] != ' ' {
			in = false // the next top-level key
			continue
		}
		m := goldenLine.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("%s: cannot read golden entry %q", path, line)
		}
		out[m[1]] = exemption{part: m[2], status: m[3]}
	}
	return out, sc.Err()
}

func notInGo(ex map[string]exemption, name string) (encode, decode bool) {
	e, ok := ex[name]
	if !ok || e.status != "not_in_go" {
		return false, false
	}
	return e.part == "encode" || e.part == "both", e.part == "decode" || e.part == "both"
}

// result runs the codec over one case and records what it did, in the
// go-results.json shape.
func result(c goldenCase, encExempt, decExempt bool) (pyjson.Object, error) {
	var ser wire.WireSerializer
	out := pyjson.Object{{Key: "name", Value: c.Name}}
	if !c.DecodeOnly && !encExempt {
		f, err := build(c.Frame, c.Fields)
		if err != nil {
			return nil, fmt.Errorf("case %s: %w", c.Name, err)
		}
		b, err := ser.Serialize(f)
		if err != nil {
			// Recorded as no hex: the report shows the case as differing.
			fmt.Fprintf(os.Stderr, "golden: case %s: Serialize: %v\n", c.Name, err)
		} else {
			out = append(out, pyjson.Member{Key: "hex", Value: hex.EncodeToString(b)})
		}
	}
	if decExempt {
		return out, nil
	}
	data, err := hex.DecodeString(c.Hex)
	if err != nil {
		return nil, fmt.Errorf("case %s: hex: %w", c.Name, err)
	}
	f, err := ser.Deserialize(data)
	if err != nil {
		out = append(out, pyjson.Member{Key: "error", Value: stableErrorText(err)})
	} else {
		r, err := render(f)
		if err != nil {
			return nil, fmt.Errorf("case %s: %w", c.Name, err)
		}
		out = append(out, pyjson.Member{Key: "decoded", Value: r})
	}
	if c.DecodeOnly && c.Lenient {
		f, err := ser.DeserializeMessage(data)
		switch {
		case err != nil:
			out = append(out, pyjson.Member{Key: "error_lenient", Value: stableErrorText(err)})
		case f == nil:
			out = append(out, pyjson.Member{Key: "decoded_lenient", Value: nil})
		default:
			r, err := render(f)
			if err != nil {
				return nil, fmt.Errorf("case %s: %w", c.Name, err)
			}
			out = append(out, pyjson.Member{Key: "decoded_lenient", Value: r})
		}
	}
	return out, nil
}

// writeResults writes go-results.json: sorted by name, 2-space indent,
// trailing newline.
func writeResults(path string, cases []pyjson.Object) error {
	slices.SortFunc(cases, func(a, b pyjson.Object) int {
		an, _ := a.Get("name")
		bn, _ := b.Get("name")
		return cmpString(an.(string), bn.(string))
	})
	list := make([]any, len(cases))
	for i, c := range cases {
		list[i] = c
	}
	compact, err := pyjson.Dump(pyjson.Object{{Key: "cases", Value: list}})
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, compact, "", "  "); err != nil {
		return err
	}
	buf.WriteByte('\n')
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func cmpString(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// ─── Building a frame from fields ────────────────────────────────────────────

type fields struct {
	o    pyjson.Object
	errs []error
}

func (f *fields) fail(format string, args ...any) {
	f.errs = append(f.errs, fmt.Errorf(format, args...))
}

func (f *fields) get(key string) (any, bool) {
	v, ok := f.o.Get(key)
	return v, ok
}

func (f *fields) u64(key string, def uint64) uint64 {
	v, ok := f.get(key)
	if !ok {
		return def
	}
	return toU64(f, key, v)
}

func toU64(f *fields, key string, v any) uint64 {
	n, ok := v.(pyjson.Number)
	if !ok || !n.IsInt() {
		f.fail("%s: want an integer, got %v", key, v)
		return 0
	}
	u, err := strconv.ParseUint(string(n), 10, 64)
	if err != nil {
		f.fail("%s: %v", key, err)
	}
	return u
}

func (f *fields) u32(key string, def uint32) uint32 {
	u := f.u64(key, uint64(def))
	if u > 1<<32-1 {
		f.fail("%s: %d is above uint32", key, u)
	}
	return uint32(u)
}

func (f *fields) ms(key string) time.Duration {
	return time.Duration(f.u64(key, 0)) * time.Millisecond
}

func (f *fields) optMs(key string) *time.Duration {
	v, ok := f.get(key)
	if !ok || v == nil {
		return nil
	}
	d := time.Duration(toU64(f, key, v)) * time.Millisecond
	return &d
}

func (f *fields) str(key, def string) string {
	v, ok := f.get(key)
	if !ok {
		return def
	}
	s, ok := v.(string)
	if !ok {
		f.fail("%s: want a string, got %v", key, v)
	}
	return s
}

func (f *fields) optStr(key string) *string {
	v, ok := f.get(key)
	if !ok || v == nil {
		return nil
	}
	s := named(f, key, v)
	return &s
}

func (f *fields) boolean(key string, def bool) bool {
	v, ok := f.get(key)
	if !ok {
		return def
	}
	b, ok := v.(bool)
	if !ok {
		f.fail("%s: want a bool, got %v", key, v)
	}
	return b
}

func (f *fields) optBool(key string) *bool {
	v, ok := f.get(key)
	if !ok || v == nil {
		return nil
	}
	b := f.boolean(key, false)
	return &b
}

// named reads a `Voice | str` or `Language | str` value: a string, or the
// {"enum": ..., "value": ...} tag of a catalog member, which Go has only as
// its string value.
func named(f *fields, key string, v any) string {
	switch x := v.(type) {
	case string:
		return x
	case pyjson.Object:
		if val, ok := x.Get("value"); ok && len(x) == 2 {
			if s, ok := val.(string); ok {
				return s
			}
		}
	}
	f.fail("%s: want a string or an enum tag, got %v", key, v)
	return ""
}

func (f *fields) jsonValue(key string) (wire.JSON, bool) {
	v, ok := f.get(key)
	if !ok {
		return nil, false
	}
	b, err := pyjson.Dump(v)
	if err != nil {
		f.fail("%s: %v", key, err)
	}
	return wire.JSON(b), true
}

func (f *fields) section(key string) (*fields, bool) {
	v, ok := f.get(key)
	if !ok || v == nil {
		return nil, false
	}
	o, ok := v.(pyjson.Object)
	if !ok {
		f.fail("%s: want an object, got %v", key, v)
		return nil, false
	}
	return &fields{o: o}, true
}

func build(frame string, tree any) (wire.Frame, error) {
	o, ok := tree.(pyjson.Object)
	if !ok {
		return nil, fmt.Errorf("fields is not an object")
	}
	f := &fields{o: o}
	var out wire.Frame
	switch frame {
	case "SessionStartFrame":
		fr := &wire.SessionStartFrame{
			SessionID:   f.str("session_id", ""),
			TurnID:      f.u64("turn_id", 0),
			WireVersion: f.u32("wire_version", wire.WireVersion),
			Init:        wire.JSON("{}"),
		}
		if j, ok := f.jsonValue("init"); ok {
			fr.Init = j
		}
		if v, ok := f.get("capabilities"); ok {
			list, _ := v.([]any)
			for _, c := range list {
				s, _ := c.(string)
				fr.Capabilities = append(fr.Capabilities, wire.Capability(s))
			}
		}
		out = fr
	case "UserMessageFrame":
		out = &wire.UserMessageFrame{TurnID: f.u64("turn_id", 0), Text: f.str("text", ""), Language: f.str("language", "")}
	case "UserIdleFrame":
		out = &wire.UserIdleFrame{TurnID: f.u64("turn_id", 0), Level: f.u32("level", 1), Idle: f.ms("idle_ms")}
	case "InterruptionFrame":
		out = &wire.InterruptionFrame{ThroughTurn: f.u64("through_turn", 0)}
	case "FinalizeFrame":
		out = &wire.FinalizeFrame{SpeechID: f.u64("speech_id", 0), HeardText: f.str("heard_text", "")}
	case "SpeechStartFrame":
		out = &wire.SpeechStartFrame{SpeechID: f.u64("speech_id", 0), TurnID: f.u64("turn_id", 0)}
	case "SpeechChunkFrame":
		out = &wire.SpeechChunkFrame{SpeechID: f.u64("speech_id", 0), Text: f.str("text", "")}
	case "SpeechEndFrame":
		out = &wire.SpeechEndFrame{SpeechID: f.u64("speech_id", 0)}
	case "SpeechCancelFrame":
		out = &wire.SpeechCancelFrame{SpeechID: f.u64("speech_id", 0)}
	case "TurnStepFrame":
		fr := &wire.TurnStepFrame{
			TurnID:      f.u64("turn_id", 0),
			Kind:        f.str("kind", ""),
			Name:        f.str("name", ""),
			Provider:    f.str("provider", ""),
			Start:       f.ms("start_ms"),
			Duration:    f.ms("duration_ms"),
			FirstOutput: f.optMs("first_output_ms"),
		}
		if counts, ok := f.section("counts"); ok {
			fr.Counts = map[string]uint64{}
			for _, m := range counts.o {
				fr.Counts[m.Key] = toU64(f, "counts."+m.Key, m.Value)
			}
		}
		out = fr
	case "ConfigureFrame":
		fr := &wire.ConfigureFrame{RequestID: f.u64("request_id", 0)}
		if c, ok := f.section("config"); ok {
			fr.Config = buildConfig(c)
			f.errs = append(f.errs, c.errs...)
		}
		out = fr
	case "ResponseFrame":
		fr := &wire.ResponseFrame{RequestID: f.u64("request_id", 0), Accepted: f.boolean("accepted", true), Detail: f.str("detail", "")}
		if s := f.optStr("code"); s != nil {
			code := wire.ErrorCode(*s)
			fr.Code = &code
		}
		out = fr
	case "RTVIFrame":
		fr := &wire.RTVIFrame{
			Type:   wire.RTVIType(f.str("type", string(wire.RTVITypeServerMessage))),
			ID:     f.optStr("id"),
			TurnID: nil,
		}
		if v, ok := f.get("turn_id"); ok && v != nil {
			u := toU64(f, "turn_id", v)
			fr.TurnID = &u
		}
		if j, ok := f.jsonValue("data"); ok && string(j) != "null" {
			fr.Data = j
		}
		out = fr
	case "EndFrame":
		out = &wire.EndFrame{}
	case "CancelFrame":
		out = &wire.CancelFrame{Reason: f.optStr("reason")}
	case "ErrorFrame":
		out = &wire.ErrorFrame{
			Code:    wire.ErrorCode(f.str("code", string(wire.ErrorCodeInternal))),
			Message: f.str("message", ""),
			Fatal:   f.boolean("fatal", false),
		}
	default:
		return nil, fmt.Errorf("no builder for frame %q", frame)
	}
	if err := errors.Join(f.errs...); err != nil {
		return nil, err
	}
	return out, nil
}

func buildConfig(c *fields) wire.Config {
	var cfg wire.Config
	if s, ok := c.section("tts"); ok {
		cfg.TTS = &wire.TTSConfig{Voice: s.optStr("voice"), Language: s.optStr("language")}
		c.errs = append(c.errs, s.errs...)
	}
	if s, ok := c.section("stt"); ok {
		stt := &wire.STTConfig{Language: s.optStr("language"), Model: s.optStr("model")}
		if v, ok := s.get("languages"); ok {
			list, _ := v.([]any)
			for _, l := range list {
				stt.Languages = append(stt.Languages, named(s, "languages", l))
			}
		}
		if v, ok := s.get("patience"); ok && v != nil {
			p := int(toU64(s, "patience", v))
			stt.Patience = &p
		}
		cfg.STT = stt
		c.errs = append(c.errs, s.errs...)
	}
	if s, ok := c.section("idle"); ok {
		cfg.Idle = &wire.IdleConfig{Timeout: s.optMs("timeout_ms")}
		c.errs = append(c.errs, s.errs...)
	}
	if s, ok := c.section("ack"); ok {
		cfg.Ack = &wire.AckConfig{Enabled: s.optBool("enabled")}
		c.errs = append(c.errs, s.errs...)
	}
	if s, ok := c.section("redial"); ok {
		cfg.Redial = &wire.RedialConfig{Enabled: s.optBool("enabled")}
		c.errs = append(c.errs, s.errs...)
	}
	if s, ok := c.section("late"); ok {
		cfg.Late = &wire.LateConfig{Enabled: s.optBool("enabled"), After: s.optMs("after_ms"), Text: s.optStr("text")}
		c.errs = append(c.errs, s.errs...)
	}
	return cfg
}

// ─── Rendering a decoded frame ───────────────────────────────────────────────

func u64(n uint64) pyjson.Number { return pyjson.Number(strconv.FormatUint(n, 10)) }

func msNum(d time.Duration) pyjson.Number {
	return pyjson.Number(strconv.FormatInt(int64(d/time.Millisecond), 10))
}

func optStr(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func optBool(b *bool) any {
	if b == nil {
		return nil
	}
	return *b
}

func optMs(d *time.Duration) any {
	if d == nil {
		return nil
	}
	return msNum(*d)
}

// jsonTree is a decoded JSON payload as the expect convention holds it: the
// value with its key order, non-finite floats as {"nonfinite": ...}.
func jsonTree(j wire.JSON) (any, error) {
	if j == nil {
		return nil, nil
	}
	v, err := pyjson.Parse(j)
	if err != nil {
		return nil, err
	}
	return nonfinite(v), nil
}

func nonfinite(v any) any {
	switch x := v.(type) {
	case pyjson.Number:
		switch x {
		case "NaN", "Infinity", "-Infinity":
			return pyjson.Object{{Key: "nonfinite", Value: string(x)}}
		}
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = nonfinite(e)
		}
		return out
	case pyjson.Object:
		out := make(pyjson.Object, len(x))
		for i, m := range x {
			out[i] = pyjson.Member{Key: m.Key, Value: nonfinite(m.Value)}
		}
		return out
	}
	return v
}

func render(fr wire.Frame) (pyjson.Object, error) {
	switch f := fr.(type) {
	case *wire.SessionStartFrame:
		init, err := jsonTree(f.Init)
		if err != nil {
			return nil, err
		}
		if f.Init == nil {
			init = pyjson.Object{}
		}
		var caps []string
		for _, c := range f.Capabilities {
			if !slices.Contains(caps, string(c)) {
				caps = append(caps, string(c))
			}
		}
		slices.Sort(caps)
		list := make([]any, len(caps))
		for i, c := range caps {
			list[i] = c
		}
		return pyjson.Object{
			{Key: "session_id", Value: f.SessionID},
			{Key: "turn_id", Value: u64(f.TurnID)},
			{Key: "init", Value: init},
			{Key: "wire_version", Value: u64(uint64(f.WireVersion))},
			{Key: "capabilities", Value: list},
		}, nil
	case *wire.UserMessageFrame:
		return pyjson.Object{{Key: "turn_id", Value: u64(f.TurnID)}, {Key: "text", Value: f.Text}, {Key: "language", Value: f.Language}}, nil
	case *wire.UserIdleFrame:
		return pyjson.Object{{Key: "turn_id", Value: u64(f.TurnID)}, {Key: "level", Value: u64(uint64(f.Level))}, {Key: "idle_ms", Value: msNum(f.Idle)}}, nil
	case *wire.InterruptionFrame:
		return pyjson.Object{{Key: "through_turn", Value: u64(f.ThroughTurn)}}, nil
	case *wire.FinalizeFrame:
		return pyjson.Object{{Key: "speech_id", Value: u64(f.SpeechID)}, {Key: "heard_text", Value: f.HeardText}}, nil
	case *wire.SpeechStartFrame:
		return pyjson.Object{{Key: "speech_id", Value: u64(f.SpeechID)}, {Key: "turn_id", Value: u64(f.TurnID)}}, nil
	case *wire.SpeechChunkFrame:
		return pyjson.Object{{Key: "speech_id", Value: u64(f.SpeechID)}, {Key: "text", Value: f.Text}}, nil
	case *wire.SpeechEndFrame:
		return pyjson.Object{{Key: "speech_id", Value: u64(f.SpeechID)}}, nil
	case *wire.SpeechCancelFrame:
		return pyjson.Object{{Key: "speech_id", Value: u64(f.SpeechID)}}, nil
	case *wire.TurnStepFrame:
		keys := make([]string, 0, len(f.Counts))
		for k := range f.Counts {
			keys = append(keys, k)
		}
		slices.Sort(keys) // byte order of UTF-8 is code-point order
		counts := pyjson.Object{}
		for _, k := range keys {
			counts = append(counts, pyjson.Member{Key: k, Value: u64(f.Counts[k])})
		}
		return pyjson.Object{
			{Key: "turn_id", Value: u64(f.TurnID)},
			{Key: "kind", Value: f.Kind},
			{Key: "name", Value: f.Name},
			{Key: "provider", Value: f.Provider},
			{Key: "start_ms", Value: msNum(f.Start)},
			{Key: "duration_ms", Value: msNum(f.Duration)},
			{Key: "first_output_ms", Value: optMs(f.FirstOutput)},
			{Key: "counts", Value: counts},
		}, nil
	case *wire.ConfigureFrame:
		return pyjson.Object{{Key: "request_id", Value: u64(f.RequestID)}, {Key: "config", Value: renderConfig(f.Config)}}, nil
	case *wire.ResponseFrame:
		var code any
		if f.Code != nil {
			code = string(*f.Code)
		}
		return pyjson.Object{
			{Key: "request_id", Value: u64(f.RequestID)},
			{Key: "accepted", Value: f.Accepted},
			{Key: "detail", Value: f.Detail},
			{Key: "code", Value: code},
		}, nil
	case *wire.RTVIFrame:
		data, err := jsonTree(f.Data)
		if err != nil {
			return nil, err
		}
		var turn any
		if f.TurnID != nil {
			turn = u64(*f.TurnID)
		}
		return pyjson.Object{
			{Key: "type", Value: string(f.Type)},
			{Key: "data", Value: data},
			{Key: "id", Value: optStr(f.ID)},
			{Key: "turn_id", Value: turn},
		}, nil
	case *wire.EndFrame:
		return pyjson.Object{}, nil
	case *wire.CancelFrame:
		return pyjson.Object{{Key: "reason", Value: optStr(f.Reason)}}, nil
	case *wire.ErrorFrame:
		return pyjson.Object{{Key: "code", Value: string(f.Code)}, {Key: "message", Value: f.Message}, {Key: "fatal", Value: f.Fatal}}, nil
	}
	return nil, fmt.Errorf("no renderer for %T", fr)
}

func renderConfig(c wire.Config) pyjson.Object {
	var tts, stt, idle, ack, redial, late any
	if c.TTS != nil {
		tts = pyjson.Object{{Key: "voice", Value: optStr(c.TTS.Voice)}, {Key: "language", Value: optStr(c.TTS.Language)}}
	}
	if c.STT != nil {
		langs := make([]any, len(c.STT.Languages))
		for i, l := range c.STT.Languages {
			langs[i] = l
		}
		var patience any
		if c.STT.Patience != nil {
			patience = pyjson.Number(strconv.Itoa(*c.STT.Patience))
		}
		stt = pyjson.Object{
			{Key: "language", Value: optStr(c.STT.Language)},
			{Key: "model", Value: optStr(c.STT.Model)},
			{Key: "languages", Value: langs},
			{Key: "patience", Value: patience},
		}
	}
	if c.Idle != nil {
		idle = pyjson.Object{{Key: "timeout_ms", Value: optMs(c.Idle.Timeout)}}
	}
	if c.Ack != nil {
		ack = pyjson.Object{{Key: "enabled", Value: optBool(c.Ack.Enabled)}}
	}
	if c.Redial != nil {
		redial = pyjson.Object{{Key: "enabled", Value: optBool(c.Redial.Enabled)}}
	}
	if c.Late != nil {
		late = pyjson.Object{
			{Key: "enabled", Value: optBool(c.Late.Enabled)},
			{Key: "after_ms", Value: optMs(c.Late.After)},
			{Key: "text", Value: optStr(c.Late.Text)},
		}
	}
	return pyjson.Object{
		{Key: "tts", Value: tts},
		{Key: "stt", Value: stt},
		{Key: "idle", Value: idle},
		{Key: "ack", Value: ack},
		{Key: "redial", Value: redial},
		{Key: "late", Value: late},
	}
}

// stableErrorText is err's text with protobuf-go's deliberately unstable
// separator made stable. protobuf-go writes "proto:" followed by either a
// space or a no-break space, chosen per binary, so that nobody matches its
// error text; the report only compares whether decoding failed, but the
// committed results file must come out the same on every machine.
func stableErrorText(err error) string {
	return strings.ReplaceAll(err.Error(), "proto:\u00a0", "proto: ")
}
