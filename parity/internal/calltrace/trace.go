// Package calltrace is the parity bench's call trace (layer 4): what the relay
// (parity/cmd/relay) records for every WebSocket message between a
// conformance driver and a brain, the normalization that removes what
// legitimately varies between runs, and the comparison of two normalized
// traces. Formats and every normalization rule are in parity/CONTRACT.md,
// "Layer 4".
package calltrace

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/voqalize/voqalize-go/wire"
)

// Directions.
const (
	DriverToBrain = "d2b" // the conformance driver (Voqalize's side) to the brain
	BrainToDriver = "b2d"
)

// Event kinds.
const (
	KindOpen     = "open"     // the driver dialled; the relay dialled the brain
	KindRejected = "rejected" // the brain refused the WebSocket upgrade (HTTP status)
	KindFrame    = "frame"    // one binary message, decoded with the SDK's wire codec
	KindText     = "text"     // one text message (no frame on the wire is text)
	KindClose    = "close"    // a close frame arrived from one side
	KindDrop     = "drop"     // one side's connection ended without a close frame
)

// Event is one line of a raw trace (JSONL). Conn numbers connections in the
// order the relay accepted them, from 1; Seq numbers a connection's events in
// the order the relay recorded them, from 1.
type Event struct {
	Conn int     `json:"conn"`
	Seq  int     `json:"seq"`
	TMs  float64 `json:"t_ms"` // since the connection opened
	Kind string  `json:"kind"`
	Dir  string  `json:"dir,omitempty"`

	// open
	Path  string            `json:"path,omitempty"`
	Query map[string]string `json:"query,omitempty"`
	Auth  *Auth             `json:"auth,omitempty"`

	// rejected
	Status int `json:"status,omitempty"`

	// frame
	Frame  string         `json:"frame,omitempty"` // wire frame type, e.g. "SpeechChunk"; "(unknown)" or "(undecodable)"
	Fields map[string]any `json:"fields,omitempty"`
	Error  string         `json:"error,omitempty"` // the codec's error for "(undecodable)"
	Hex    string         `json:"hex,omitempty"`   // the bytes, for "(unknown)" and "(undecodable)"

	// text
	Text string `json:"text,omitempty"`

	// close
	Code   *int   `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
	Note   string `json:"note,omitempty"` // what the relay did differently when forwarding
}

// Auth is the Authorization header the driver sent: absent, or a bearer
// token's decoded (unverified) JOSE header and claims.
type Auth struct {
	Scheme string         `json:"scheme"` // "none", "bearer", or "other"
	Header map[string]any `json:"header,omitempty"`
	Claims map[string]any `json:"claims,omitempty"`
	Error  string         `json:"error,omitempty"` // the token did not decode as a JWT
}

// ParseAuth decodes an Authorization header value ("" = absent).
func ParseAuth(h string) *Auth {
	if h == "" {
		return &Auth{Scheme: "none"}
	}
	tok, ok := strings.CutPrefix(h, "Bearer ")
	if !ok {
		return &Auth{Scheme: "other"}
	}
	a := &Auth{Scheme: "bearer"}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		a.Error = "not a JWT (want 3 dot-separated parts)"
		return a
	}
	for i, dst := range []*map[string]any{&a.Header, &a.Claims} {
		raw, err := base64.RawURLEncoding.DecodeString(parts[i])
		if err == nil {
			err = json.Unmarshal(raw, dst)
		}
		if err != nil {
			a.Error = err.Error()
			return a
		}
	}
	return a
}

// Decode decodes one binary message with the SDK's codec, forward-compatibly
// as the SDKs' read loops do: name is the frame type ("(unknown)" for a body
// this build does not know, "(undecodable)" for bytes that do not parse).
func Decode(b []byte) (name string, fields map[string]any, errText string) {
	f, err := wire.WireSerializer{}.DeserializeMessage(b)
	if err != nil {
		return "(undecodable)", nil, err.Error()
	}
	if f == nil {
		return "(unknown)", nil, ""
	}
	name, fields = FrameFields(f)
	return name, fields, ""
}

// FrameFields is a frame as its type name and fields, named as in
// frames.proto. Durations are milliseconds; JSON values (init, RTVI data)
// are their text, exactly as decoded.
func FrameFields(f wire.Frame) (string, map[string]any) {
	ms := func(d interface{ Milliseconds() int64 }) int64 { return d.Milliseconds() }
	switch f := f.(type) {
	case *wire.SessionStartFrame:
		caps := make([]string, len(f.Capabilities))
		for i, c := range f.Capabilities {
			caps[i] = string(c)
		}
		return "SessionStart", map[string]any{
			"session_id": f.SessionID, "turn_id": f.TurnID, "init": jsonText(f.Init),
			"wire_version": f.WireVersion, "capabilities": caps,
		}
	case *wire.UserMessageFrame:
		return "UserMessage", map[string]any{"turn_id": f.TurnID, "text": f.Text, "language": f.Language}
	case *wire.UserIdleFrame:
		return "UserIdle", map[string]any{"turn_id": f.TurnID, "level": f.Level, "idle_ms": ms(f.Idle)}
	case *wire.InterruptionFrame:
		return "Interruption", map[string]any{"through_turn": f.ThroughTurn}
	case *wire.FinalizeFrame:
		return "Finalize", map[string]any{"speech_id": f.SpeechID, "heard_text": f.HeardText}
	case *wire.SpeechStartFrame:
		return "SpeechStart", map[string]any{"speech_id": f.SpeechID, "turn_id": f.TurnID}
	case *wire.SpeechChunkFrame:
		return "SpeechChunk", map[string]any{"speech_id": f.SpeechID, "text": f.Text}
	case *wire.SpeechEndFrame:
		return "SpeechEnd", map[string]any{"speech_id": f.SpeechID}
	case *wire.SpeechCancelFrame:
		return "SpeechCancel", map[string]any{"speech_id": f.SpeechID}
	case *wire.TurnStepFrame:
		m := map[string]any{
			"turn_id": f.TurnID, "kind": f.Kind, "name": f.Name, "provider": f.Provider,
			"start_ms": ms(f.Start), "duration_ms": ms(f.Duration), "counts": f.Counts,
		}
		if f.FirstOutput != nil {
			m["first_output_ms"] = ms(*f.FirstOutput)
		}
		return "TurnStep", m
	case *wire.ConfigureFrame:
		cfg, _ := json.Marshal(f.Config)
		return "Configure", map[string]any{"request_id": f.RequestID, "config": json.RawMessage(cfg)}
	case *wire.ResponseFrame:
		m := map[string]any{"request_id": f.RequestID, "accepted": f.Accepted, "detail": f.Detail}
		if f.Code != nil {
			m["code"] = string(*f.Code)
		}
		return "Response", m
	case *wire.RTVIFrame:
		m := map[string]any{"type": string(f.Type), "data": jsonText(f.Data)}
		if f.ID != nil {
			m["id"] = *f.ID
		}
		if f.TurnID != nil {
			m["turn_id"] = *f.TurnID
		}
		return "RTVI", m
	case *wire.EndFrame:
		return "End", map[string]any{}
	case *wire.CancelFrame:
		m := map[string]any{}
		if f.Reason != nil {
			m["reason"] = *f.Reason
		}
		return "Cancel", m
	case *wire.ErrorFrame:
		return "Error", map[string]any{"code": string(f.Code), "message": f.Message, "fatal": f.Fatal}
	}
	return "(unknown)", nil
}

// jsonText is a JSON value's exact text (Python's json.dumps form, key order
// kept), "null" for nil.
func jsonText(j wire.JSON) string {
	return j.String()
}
