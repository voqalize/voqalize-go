package calltrace

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
)

// ReadFile reads a raw JSONL trace and returns its events grouped by
// connection, each connection's events in Seq order. Numbers keep their
// exact text (json.Number).
func ReadFile(path string) (map[int][]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Read(f)
}

// Read is ReadFile on a reader.
func Read(r io.Reader) (map[int][]Event, error) {
	conns := map[int][]Event{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 256<<20)
	line := 0
	for sc.Scan() {
		line++
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.UseNumber()
		var e Event
		if err := dec.Decode(&e); err != nil {
			return nil, fmt.Errorf("trace line %d: %w", line, err)
		}
		conns[e.Conn] = append(conns[e.Conn], e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	for _, evs := range conns {
		slices.SortStableFunc(evs, func(a, b Event) int { return a.Seq - b.Seq })
	}
	return conns, nil
}

// Normalized is one connection with everything that legitimately varies
// between runs removed (parity/CONTRACT.md, "Layer 4", normalization rules):
// each direction's events as one line each, in the order they arrived.
// Brain is brain → driver (frames, the brain's close or a refused upgrade);
// Driver is driver → brain (the dial, frames, the driver's close).
type Normalized struct {
	Driver []string `json:"driver"`
	Brain  []string `json:"brain"`
}

// Keys numbers the signing keys a run's tokens name (their kid), in the order
// they first appear in the run, so the bench's key and a scenario's
// deliberately wrong key keep apart while their random values go.
type Keys map[string]int

func (k Keys) name(kid string) string {
	n, ok := k[kid]
	if !ok {
		n = len(k) + 1
		k[kid] = n
	}
	return "<key " + strconv.Itoa(n) + ">"
}

// Normalize applies the normalization rules to one connection's events
// (in Seq order). keys is shared by every connection of one run.
func Normalize(evs []Event, keys Keys) Normalized {
	var n Normalized
	session := ""
	for _, e := range evs {
		if e.Kind == KindOpen {
			session = e.Query["session_id"]
			break
		}
	}
	// Speech ids are relative to the session's first SpeechStart: the first
	// unit is 1, and gaps and reuse stay visible.
	base, haveBase := int64(0), false
	for _, e := range evs {
		if e.Kind == KindFrame && e.Dir == BrainToDriver && e.Frame == "SpeechStart" {
			if id, ok := asInt(e.Fields["speech_id"]); ok {
				base, haveBase = id, true
				break
			}
		}
	}
	speech := func(v any) any {
		id, ok := asInt(v)
		if !ok || !haveBase {
			return v
		}
		return id - base + 1
	}

	for _, e := range evs {
		var line string
		switch e.Kind {
		case KindOpen:
			q := maps.Clone(e.Query)
			if _, ok := q["session_id"]; ok {
				q["session_id"] = "<session>"
			}
			line = KindOpen + " " + compact(map[string]any{"path": e.Path, "query": q, "auth": normAuth(e.Auth, session, keys)})
		case KindRejected:
			line = fmt.Sprintf("%s %d", KindRejected, e.Status)
		case KindClose:
			code := -1
			if e.Code != nil {
				code = *e.Code
			}
			line = KindClose + " " + compact(map[string]any{"code": code, "reason": e.Reason})
		case KindDrop:
			line = KindDrop
		case KindText:
			line = KindText + " " + compact(e.Text)
		case KindFrame:
			f := maps.Clone(e.Fields)
			switch e.Frame {
			case "SessionStart":
				if f["session_id"] == session && session != "" {
					f["session_id"] = "<session>"
				}
			case "SpeechStart", "SpeechChunk", "SpeechEnd", "SpeechCancel", "Finalize":
				f["speech_id"] = speech(f["speech_id"])
			case "TurnStep":
				delete(f, "start_ms")
				delete(f, "duration_ms")
				if _, ok := f["first_output_ms"]; ok {
					f["first_output_ms"] = "<present>"
				}
			}
			line = e.Frame
			if f != nil {
				line += " " + compact(f)
			}
			if e.Error != "" {
				// protobuf-go words its errors "proto: " or "proto:\u00a0",
				// chosen per binary on purpose (internal/detrand).
				line += " error=" + compact(strings.ReplaceAll(e.Error, "proto:\u00a0", "proto: "))
			}
			if e.Hex != "" {
				line += " hex=" + e.Hex
			}
		default:
			line = e.Kind
		}
		if e.Dir == BrainToDriver {
			n.Brain = append(n.Brain, line)
		} else {
			n.Driver = append(n.Driver, line)
		}
	}
	return n
}

func normAuth(a *Auth, session string, keys Keys) any {
	if a == nil {
		return nil
	}
	out := map[string]any{"scheme": a.Scheme}
	if a.Error != "" {
		out["error"] = a.Error
	}
	if a.Header != nil {
		h := maps.Clone(a.Header)
		if kid, ok := h["kid"].(string); ok {
			h["kid"] = keys.name(kid)
		}
		out["header"] = h
	}
	if a.Claims != nil {
		c := maps.Clone(a.Claims)
		if c["sub"] == session && session != "" {
			c["sub"] = "<session>"
		}
		iat, ok1 := asInt(c["iat"])
		exp, ok2 := asInt(c["exp"])
		if ok1 && ok2 {
			delete(c, "iat")
			delete(c, "exp")
			c["exp-iat"] = exp - iat
		}
		out["claims"] = c
	}
	return out
}

func asInt(v any) (int64, bool) {
	switch v := v.(type) {
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	case float64:
		return int64(v), v == float64(int64(v))
	case int64:
		return v, true
	case uint64:
		return int64(v), true
	case uint32:
		return int64(v), true
	case int:
		return int64(v), true
	}
	return 0, false
}

// compact is v as JSON, map keys sorted, without HTML escaping.
func compact(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(bytes.TrimRight(b.Bytes(), "\n"))
}

// Diff compares two event lines lists: "" when equal, else where they first
// differ.
func Diff(aName string, a []string, bName string, b []string) string {
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y string
		if i < len(a) {
			x = a[i]
		} else {
			x = "(nothing)"
		}
		if i < len(b) {
			y = b[i]
		} else {
			y = "(nothing)"
		}
		if x != y {
			return fmt.Sprintf("event %d of %d/%d differs:\n  %s: %s\n  %s: %s", i+1, len(a), len(b), aName, x, bName, y)
		}
	}
	return ""
}
