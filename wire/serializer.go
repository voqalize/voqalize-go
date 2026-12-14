package wire

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	"google.golang.org/protobuf/proto"

	"github.com/voqalize/voqalize-go/internal/framespb"
	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// WireSerializer is the binary protobuf serializer for the wire: it transcodes
// between the frame structs and Envelope bytes, byte-for-byte as the Python
// SDK's WireSerializer does. Stateless; the zero value is ready to use and safe
// for concurrent use. (Python's methods are async for call-site symmetry; Go's
// are plain calls.)
type WireSerializer struct{}

// Serialize encodes one frame as Envelope bytes, deterministically (map entries
// in key order), so the same frame is the same bytes from every codec that
// encodes it the same way. A frame type it has no encoder for (a nil Frame) is
// an [*UnsupportedFrameError]; a value the wire cannot carry (a duration out of
// the uint32 millisecond range, an unknown enum value, JSON that Python's
// json.loads refuses) is a [*MalformedFrameError].
func (WireSerializer) Serialize(f Frame) ([]byte, error) {
	if f == nil {
		return nil, &UnsupportedFrameError{msg: "wire: no encoder for a nil Frame"}
	}
	if rv := reflect.ValueOf(f); rv.Kind() == reflect.Pointer && rv.IsNil() {
		return nil, &UnsupportedFrameError{msg: fmt.Sprintf("wire: no encoder for a nil %T", f)}
	}
	env := &framespb.Envelope{}
	var err error
	switch f := f.(type) {
	case *SessionStartFrame:
		err = encSessionStart(f, env)
	case *UserMessageFrame:
		env.Body = &framespb.Envelope_UserMessage{UserMessage: &framespb.UserMessage{
			TurnId: f.TurnID, Text: f.Text, LanguageTag: f.Language,
		}}
	case *UserIdleFrame:
		var idle uint32
		if idle, err = durationMs("UserIdleFrame.Idle", f.Idle); err == nil {
			env.Body = &framespb.Envelope_UserIdle{UserIdle: &framespb.UserIdle{
				TurnId: f.TurnID, Level: f.Level, IdleMs: idle,
			}}
		}
	case *InterruptionFrame:
		env.Body = &framespb.Envelope_Interruption{Interruption: &framespb.Interruption{ThroughTurn: f.ThroughTurn}}
	case *FinalizeFrame:
		env.Body = &framespb.Envelope_Finalize{Finalize: &framespb.Finalize{SpeechId: f.SpeechID, HeardText: f.HeardText}}
	case *SpeechStartFrame:
		env.Body = &framespb.Envelope_SpeechStart{SpeechStart: &framespb.SpeechStart{SpeechId: f.SpeechID, TurnId: f.TurnID}}
	case *SpeechChunkFrame:
		env.Body = &framespb.Envelope_SpeechChunk{SpeechChunk: &framespb.SpeechChunk{SpeechId: f.SpeechID, Text: f.Text}}
	case *SpeechEndFrame:
		env.Body = &framespb.Envelope_SpeechEnd{SpeechEnd: &framespb.SpeechEnd{SpeechId: f.SpeechID}}
	case *SpeechCancelFrame:
		env.Body = &framespb.Envelope_SpeechCancel{SpeechCancel: &framespb.SpeechCancel{SpeechId: f.SpeechID}}
	case *TurnStepFrame:
		err = encTurnStep(f, env)
	case *ConfigureFrame:
		err = encConfigure(f, env)
	case *ResponseFrame:
		err = encResponse(f, env)
	case *RTVIFrame:
		err = encRTVI(f, env)
	case *EndFrame:
		env.Body = &framespb.Envelope_End{End: &framespb.End{}}
	case *CancelFrame:
		m := &framespb.Cancel{}
		if f.Reason != nil {
			m.Reason = *f.Reason
		}
		env.Body = &framespb.Envelope_Cancel{Cancel: m}
	case *ErrorFrame:
		var code framespb.ErrorCode
		if code, err = codeToPB("ErrorFrame.Code", f.Code); err == nil {
			env.Body = &framespb.Envelope_Error{Error: &framespb.Error{Code: code, Message: f.Message, Fatal: f.Fatal}}
		}
	default:
		return nil, &UnsupportedFrameError{msg: fmt.Sprintf("wire: no encoder for frame type %T", f)}
	}
	if err != nil {
		return nil, err
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(env)
	if err != nil {
		return nil, &MalformedFrameError{msg: "wire: envelope encode failed: " + err.Error(), err: err}
	}
	return b, nil
}

// Deserialize decodes Envelope bytes strictly: anything it cannot decode,
// including an envelope with no body or a body this build does not know, is a
// [*MalformedFrameError]. It never returns a nil Frame with a nil error.
func (WireSerializer) Deserialize(data []byte) (Frame, error) {
	return decode(data, true)
}

// DeserializeMessage decodes Envelope bytes the forward-compatible way the
// read loops use: corrupt bytes are still a [*MalformedFrameError], but an
// envelope whose body this build does not know is skipped (logged), returning
// a nil Frame and a nil error, since a newer peer may send a frame added after
// this SDK shipped.
func (WireSerializer) DeserializeMessage(data []byte) (Frame, error) {
	return decode(data, false)
}

// UnsupportedFrameError says Serialize was called with a frame type it has no
// encoder for.
type UnsupportedFrameError struct {
	msg string
}

func (e *UnsupportedFrameError) Error() string { return e.msg }

// MalformedFrameError says bytes do not parse into a known frame, or a frame
// holds a value the wire cannot carry. Unwrap returns the underlying cause,
// when there is one.
type MalformedFrameError struct {
	msg string
	err error
}

func (e *MalformedFrameError) Error() string { return e.msg }

// Unwrap returns the error that caused this one, or nil.
func (e *MalformedFrameError) Unwrap() error { return e.err }

func malformed(format string, args ...any) *MalformedFrameError {
	return &MalformedFrameError{msg: "wire: " + fmt.Sprintf(format, args...)}
}

// ─── Enum tables ─────────────────────────────────────────────────────────────

var codeToPBTable = map[ErrorCode]framespb.ErrorCode{
	ErrorCodeProtocol:            framespb.ErrorCode_ERROR_CODE_PROTOCOL,
	ErrorCodeWireVersion:         framespb.ErrorCode_ERROR_CODE_WIRE_VERSION,
	ErrorCodeRejected:            framespb.ErrorCode_ERROR_CODE_REJECTED,
	ErrorCodeOverload:            framespb.ErrorCode_ERROR_CODE_OVERLOAD,
	ErrorCodeInternal:            framespb.ErrorCode_ERROR_CODE_INTERNAL,
	ErrorCodeUnsupportedVoice:    framespb.ErrorCode_ERROR_CODE_UNSUPPORTED_VOICE,
	ErrorCodeUnsupportedLanguage: framespb.ErrorCode_ERROR_CODE_UNSUPPORTED_LANGUAGE,
	ErrorCodeInvalidRequest:      framespb.ErrorCode_ERROR_CODE_INVALID_REQUEST,
	ErrorCodeUnsupportedModel:    framespb.ErrorCode_ERROR_CODE_UNSUPPORTED_MODEL,
	ErrorCodeUnsupportedField:    framespb.ErrorCode_ERROR_CODE_UNSUPPORTED_FIELD,
	// Never a code of its own on the wire: it is how a code this build does
	// not know reads, so sending it says only that the kind was not recorded.
	ErrorCodeUnknown: framespb.ErrorCode_ERROR_CODE_UNSPECIFIED,
}

var codeFromPBTable = func() map[framespb.ErrorCode]ErrorCode {
	m := map[framespb.ErrorCode]ErrorCode{}
	for k, v := range codeToPBTable {
		if k != ErrorCodeUnknown {
			m[v] = k
		}
	}
	return m
}()

func codeToPB(where string, c ErrorCode) (framespb.ErrorCode, error) {
	n, ok := codeToPBTable[c]
	if !ok {
		return 0, malformed("%s %q is not an ErrorCode", where, string(c))
	}
	return n, nil
}

// codeFromPB reads a code a newer Voqalize added as ErrorCodeUnknown, never as
// internal: guessing "our fault" for a code that may be the caller's
// mislabels it.
func codeFromPB(n framespb.ErrorCode) ErrorCode {
	if c, ok := codeFromPBTable[n]; ok {
		return c
	}
	return ErrorCodeUnknown
}

var rtviToPBTable = map[RTVIType]framespb.RTVIType{
	RTVITypeServerMessage:    framespb.RTVIType_RTVI_TYPE_SERVER_MESSAGE,
	RTVITypeServerResponse:   framespb.RTVIType_RTVI_TYPE_SERVER_RESPONSE,
	RTVITypeErrorResponse:    framespb.RTVIType_RTVI_TYPE_ERROR_RESPONSE,
	RTVITypeUICommand:        framespb.RTVIType_RTVI_TYPE_UI_COMMAND,
	RTVITypeUIJobGroup:       framespb.RTVIType_RTVI_TYPE_UI_JOB_GROUP,
	RTVITypeClientMessage:    framespb.RTVIType_RTVI_TYPE_CLIENT_MESSAGE,
	RTVITypeSendText:         framespb.RTVIType_RTVI_TYPE_SEND_TEXT,
	RTVITypeUIEvent:          framespb.RTVIType_RTVI_TYPE_UI_EVENT,
	RTVITypeUISnapshot:       framespb.RTVIType_RTVI_TYPE_UI_SNAPSHOT,
	RTVITypeUICancelJobGroup: framespb.RTVIType_RTVI_TYPE_UI_CANCEL_JOB_GROUP,
}

var rtviFromPBTable = invert(rtviToPBTable)

var capabilityToPBTable = map[Capability]framespb.Capability{
	CapabilitySpeechCancel: framespb.Capability_CAPABILITY_SPEECH_CANCEL,
	CapabilityStringConfig: framespb.Capability_CAPABILITY_STRING_CONFIG,
	CapabilityTurnSteps:    framespb.Capability_CAPABILITY_TURN_STEPS,
	CapabilityRedial:       framespb.Capability_CAPABILITY_REDIAL,
	CapabilityLate:         framespb.Capability_CAPABILITY_LATE,
}

var capabilityFromPBTable = invert(capabilityToPBTable)

func invert[K, V comparable](m map[K]V) map[V]K {
	out := make(map[V]K, len(m))
	for k, v := range m {
		out[v] = k
	}
	return out
}

// Both deprecated catalogs are read out of the descriptor (the iso_code and
// voice_id options), as Python reads them, rather than written down again.
var (
	languageByNumber = func() map[framespb.Language]string {
		m := map[framespb.Language]string{}
		values := framespb.Language(0).Descriptor().Values()
		for i := range values.Len() {
			v := values.Get(i)
			if v.Number() == 0 {
				continue
			}
			m[framespb.Language(v.Number())] = proto.GetExtension(v.Options(), framespb.E_IsoCode).(string)
		}
		return m
	}()
	// The enum names every voice twice under one number (VOICE_OMNIVOICE_<NAME>,
	// deprecated, then VOICE_AURIVOX_<NAME>); a number decodes to its Aurivox id.
	voiceByNumber = func() map[framespb.Voice]string {
		m := map[framespb.Voice]string{}
		values := framespb.Voice(0).Descriptor().Values()
		for i := range values.Len() {
			v := values.Get(i)
			if !strings.HasPrefix(string(v.Name()), "VOICE_AURIVOX_") {
				continue
			}
			m[framespb.Voice(v.Number())] = proto.GetExtension(v.Options(), framespb.E_VoiceId).(string)
		}
		return m
	}()
)

// ─── Encoders ────────────────────────────────────────────────────────────────

func durationMs(where string, d time.Duration) (uint32, error) {
	if d < 0 {
		return 0, malformed("%s is %v: the wire carries no negative duration", where, d)
	}
	ms := d / time.Millisecond
	if ms > math.MaxUint32 {
		return 0, malformed("%s is %v: above the wire's limit of %d ms", where, d, uint32(math.MaxUint32))
	}
	return uint32(ms), nil
}

func optDurationMs(where string, d *time.Duration) (*uint32, error) {
	if d == nil {
		return nil, nil
	}
	ms, err := durationMs(where, *d)
	if err != nil {
		return nil, err
	}
	return &ms, nil
}

func canonicalJSON(where string, j JSON) (string, error) {
	c, err := pyjson.Canonical(j)
	if err != nil {
		return "", &MalformedFrameError{msg: fmt.Sprintf("wire: %s is not JSON Python reads: %v", where, err), err: err}
	}
	return string(c), nil
}

func encSessionStart(f *SessionStartFrame, env *framespb.Envelope) error {
	init := "{}"
	if f.Init != nil {
		var err error
		if init, err = canonicalJSON("SessionStartFrame.Init", f.Init); err != nil {
			return err
		}
	}
	// A set on the wire: each capability once, sorted by number.
	var caps []framespb.Capability
	for _, c := range f.Capabilities {
		n, ok := capabilityToPBTable[c]
		if !ok {
			return malformed("SessionStartFrame.Capabilities holds %q, which is not a Capability", string(c))
		}
		if !slices.Contains(caps, n) {
			caps = append(caps, n)
		}
	}
	slices.Sort(caps)
	env.Body = &framespb.Envelope_SessionStart{SessionStart: &framespb.SessionStart{
		TurnId: f.TurnID, SessionId: f.SessionID, Init: init, WireVersion: f.WireVersion, Capabilities: caps,
	}}
	return nil
}

func encTurnStep(f *TurnStepFrame, env *framespb.Envelope) error {
	start, err := durationMs("TurnStepFrame.Start", f.Start)
	if err != nil {
		return err
	}
	dur, err := durationMs("TurnStepFrame.Duration", f.Duration)
	if err != nil {
		return err
	}
	first, err := optDurationMs("TurnStepFrame.FirstOutput", f.FirstOutput)
	if err != nil {
		return err
	}
	m := &framespb.TurnStep{
		TurnId: f.TurnID, Kind: f.Kind, Name: f.Name, Provider: f.Provider,
		StartMs: start, DurationMs: dur, FirstOutputMs: first,
	}
	// A count that was not reported stays out of the map, so a reader can
	// tell "not reported" from zero.
	if len(f.Counts) > 0 {
		m.Counts = make(map[string]uint64, len(f.Counts))
		for k, v := range f.Counts {
			m.Counts[k] = v
		}
	}
	env.Body = &framespb.Envelope_TurnStep{TurnStep: m}
	return nil
}

// The op arm is set explicitly, so a request carrying no delta at all still
// names the op it is.
func encConfigure(f *ConfigureFrame, env *framespb.Envelope) error {
	m := &framespb.Config{}
	c := f.Config
	if c.TTS != nil {
		// Strings only: a voice goes out as its id, a language as its tag.
		m.Tts = &framespb.TtsConfig{VoiceId: c.TTS.Voice, LanguageTag: c.TTS.Language}
	}
	if c.STT != nil {
		s := &framespb.SttConfig{Model: c.STT.Model}
		// Only Languages goes out: the single-language fields are deprecated.
		switch {
		case len(c.STT.Languages) > 0:
			if c.STT.Language != nil && *c.STT.Language != c.STT.Languages[0] {
				return malformed("STTConfig.Language is %q but STTConfig.Languages starts with %q: "+
					"Language is the deprecated spelling of the primary language, the first of Languages",
					*c.STT.Language, c.STT.Languages[0])
			}
			s.Languages = slices.Clone(c.STT.Languages)
		case c.STT.Language != nil:
			s.Languages = []string{*c.STT.Language}
		}
		if c.STT.Patience != nil {
			p := *c.STT.Patience
			if p < 0 || int64(p) > math.MaxUint32 {
				return malformed("STTConfig.Patience is %d, which the wire cannot carry", p)
			}
			u := uint32(p)
			s.Patience = &u
		}
		m.Stt = s
	}
	if c.Idle != nil {
		t, err := optDurationMs("IdleConfig.Timeout", c.Idle.Timeout)
		if err != nil {
			return err
		}
		m.Idle = &framespb.IdleConfig{TimeoutMs: t}
	}
	if c.Ack != nil {
		m.Ack = &framespb.AckConfig{Enabled: c.Ack.Enabled}
	}
	if c.Redial != nil {
		m.Redial = &framespb.RedialConfig{Enabled: c.Redial.Enabled}
	}
	if c.Late != nil {
		after, err := optDurationMs("LateConfig.After", c.Late.After)
		if err != nil {
			return err
		}
		m.Late = &framespb.LateConfig{Enabled: c.Late.Enabled, AfterMs: after, Text: c.Late.Text}
	}
	env.Body = &framespb.Envelope_Request{Request: &framespb.Request{
		RequestId: f.RequestID,
		Op:        &framespb.Request_Configure{Configure: m},
	}}
	return nil
}

func encResponse(f *ResponseFrame, env *framespb.Envelope) error {
	m := &framespb.Response{RequestId: f.RequestID, Detail: f.Detail, Status: framespb.Status_STATUS_REJECTED}
	if f.Accepted {
		m.Status = framespb.Status_STATUS_ACCEPTED
	}
	if f.Code != nil {
		code, err := codeToPB("ResponseFrame.Code", *f.Code)
		if err != nil {
			return err
		}
		m.Code = code
	}
	env.Body = &framespb.Envelope_Response{Response: m}
	return nil
}

func encRTVI(f *RTVIFrame, env *framespb.Envelope) error {
	t, ok := rtviToPBTable[f.Type]
	if !ok {
		return malformed("RTVIFrame.Type %q is not an RTVIType", string(f.Type))
	}
	data := "null"
	if f.Data != nil {
		var err error
		if data, err = canonicalJSON("RTVIFrame.Data", f.Data); err != nil {
			return err
		}
	}
	env.Body = &framespb.Envelope_Rtvi{Rtvi: &framespb.RTVIFrame{Type: t, Data: data, Id: f.ID, TurnId: f.TurnID}}
	return nil
}

// ─── Decoders ────────────────────────────────────────────────────────────────

func decode(data []byte, strict bool) (Frame, error) {
	env := &framespb.Envelope{}
	if err := proto.Unmarshal(data, env); err != nil {
		return nil, &MalformedFrameError{msg: "wire: envelope parse failed: " + err.Error(), err: err}
	}
	if env.Body == nil {
		// Either a truly empty envelope or a body a newer peer added after
		// this build shipped: protobuf parks the unknown field aside and
		// reports no body.
		if strict {
			return nil, malformed("envelope has no body set")
		}
		slog.Warn("wire: envelope with no known body (newer peer?); skipping")
		return nil, nil
	}
	f, err := decodeBody(env)
	if err != nil {
		var mf *MalformedFrameError
		if errors.As(err, &mf) {
			return nil, err
		}
		return nil, &MalformedFrameError{msg: "wire: decoding failed: " + err.Error(), err: err}
	}
	return f, nil
}

func decodeBody(env *framespb.Envelope) (Frame, error) {
	switch b := env.Body.(type) {
	case *framespb.Envelope_SessionStart:
		return decSessionStart(b.SessionStart)
	case *framespb.Envelope_UserMessage:
		m := b.UserMessage
		return &UserMessageFrame{TurnID: m.GetTurnId(), Text: m.GetText(), Language: m.GetLanguageTag()}, nil
	case *framespb.Envelope_UserIdle:
		m := b.UserIdle
		return &UserIdleFrame{TurnID: m.GetTurnId(), Level: m.GetLevel(), Idle: ms(m.GetIdleMs())}, nil
	case *framespb.Envelope_Interruption:
		return &InterruptionFrame{ThroughTurn: b.Interruption.GetThroughTurn()}, nil
	case *framespb.Envelope_Finalize:
		m := b.Finalize
		return &FinalizeFrame{SpeechID: m.GetSpeechId(), HeardText: m.GetHeardText()}, nil
	case *framespb.Envelope_SpeechStart:
		m := b.SpeechStart
		return &SpeechStartFrame{SpeechID: m.GetSpeechId(), TurnID: m.GetTurnId()}, nil
	case *framespb.Envelope_SpeechChunk:
		m := b.SpeechChunk
		return &SpeechChunkFrame{SpeechID: m.GetSpeechId(), Text: m.GetText()}, nil
	case *framespb.Envelope_SpeechEnd:
		return &SpeechEndFrame{SpeechID: b.SpeechEnd.GetSpeechId()}, nil
	case *framespb.Envelope_SpeechCancel:
		return &SpeechCancelFrame{SpeechID: b.SpeechCancel.GetSpeechId()}, nil
	case *framespb.Envelope_TurnStep:
		return decTurnStep(b.TurnStep), nil
	case *framespb.Envelope_Request:
		return decRequest(b.Request)
	case *framespb.Envelope_Response:
		m := b.Response
		f := &ResponseFrame{
			RequestID: m.GetRequestId(),
			Accepted:  m.GetStatus() == framespb.Status_STATUS_ACCEPTED,
			Detail:    m.GetDetail(),
		}
		if m.GetCode() != framespb.ErrorCode_ERROR_CODE_UNSPECIFIED {
			c := codeFromPB(m.GetCode())
			f.Code = &c
		}
		return f, nil
	case *framespb.Envelope_Rtvi:
		return decRTVI(b.Rtvi)
	case *framespb.Envelope_End:
		return &EndFrame{}, nil
	case *framespb.Envelope_Cancel:
		f := &CancelFrame{}
		if r := b.Cancel.GetReason(); r != "" {
			f.Reason = &r
		}
		return f, nil
	case *framespb.Envelope_Error:
		m := b.Error
		return &ErrorFrame{Code: codeFromPB(m.GetCode()), Message: m.GetMessage(), Fatal: m.GetFatal()}, nil
	}
	return nil, malformed("envelope body %T has no decoder", env.Body)
}

func ms(n uint32) time.Duration { return time.Duration(n) * time.Millisecond }

func optMs(n *uint32) *time.Duration {
	if n == nil {
		return nil
	}
	d := ms(*n)
	return &d
}

func decSessionStart(m *framespb.SessionStart) (Frame, error) {
	init := JSON("{}")
	if s := m.GetInit(); s != "" {
		c, err := pyjson.Canonical([]byte(s))
		if err != nil {
			return nil, &MalformedFrameError{msg: "wire: decoder for 'session_start' failed: init: " + err.Error(), err: err}
		}
		init = JSON(c)
	}
	// A capability a newer Voqalize added is one this build cannot use, so it
	// is dropped rather than refused. A set: each once, in wire order.
	var caps []Capability
	for _, n := range m.GetCapabilities() {
		if c, ok := capabilityFromPBTable[n]; ok && !slices.Contains(caps, c) {
			caps = append(caps, c)
		}
	}
	return &SessionStartFrame{
		SessionID:    m.GetSessionId(),
		TurnID:       m.GetTurnId(),
		Init:         init,
		WireVersion:  m.GetWireVersion(),
		Capabilities: caps,
	}, nil
}

func decTurnStep(m *framespb.TurnStep) *TurnStepFrame {
	f := &TurnStepFrame{
		TurnID:      m.GetTurnId(),
		Kind:        m.GetKind(),
		Name:        m.GetName(),
		Provider:    m.GetProvider(),
		Start:       ms(m.GetStartMs()),
		Duration:    ms(m.GetDurationMs()),
		FirstOutput: optMs(m.FirstOutputMs),
	}
	if len(m.GetCounts()) > 0 {
		f.Counts = make(map[string]uint64, len(m.GetCounts()))
		for k, v := range m.GetCounts() {
			f.Counts[k] = v
		}
	}
	return f
}

func decRTVI(m *framespb.RTVIFrame) (Frame, error) {
	t, ok := rtviFromPBTable[m.GetType()]
	if !ok {
		return nil, malformed("RTVI type %d is not one this build carries", int32(m.GetType()))
	}
	f := &RTVIFrame{Type: t, ID: m.Id, TurnID: m.TurnId}
	if s := m.GetData(); s != "" {
		c, err := pyjson.Canonical([]byte(s))
		if err != nil {
			return nil, &MalformedFrameError{msg: "wire: decoder for 'rtvi' failed: data: " + err.Error(), err: err}
		}
		// JSON null is Python's None, which Go spells nil.
		if string(c) != "null" {
			f.Data = JSON(c)
		}
	}
	return f, nil
}

func decRequest(req *framespb.Request) (Frame, error) {
	op, ok := req.Op.(*framespb.Request_Configure)
	if !ok {
		name := "None"
		if req.Op != nil {
			name = fmt.Sprintf("%T", req.Op)
		}
		return nil, malformed("Request names op %s, which this build has no decoder for", name)
	}
	cfg, err := decConfig(op.Configure)
	if err != nil {
		return nil, err
	}
	return &ConfigureFrame{RequestID: req.GetRequestId(), Config: cfg}, nil
}

// decConfig reads a Config as Python's _dec_configure does, including the
// checks Python's config constructors make (ConfigError there, a
// MalformedFrameError here).
func decConfig(m *framespb.Config) (Config, error) {
	var c Config
	if t := m.Tts; t != nil {
		tts := &TTSConfig{}
		switch {
		case t.VoiceId != nil:
			v := *t.VoiceId
			tts.Voice = &v
		case t.Voice != nil:
			v, ok := voiceByNumber[*t.Voice]
			if !ok {
				return c, malformed("tts.voice %d is not in the voice catalog", int32(*t.Voice))
			}
			tts.Voice = &v
		}
		lang, err := decLanguage(t.LanguageTag, t.Language, "tts")
		if err != nil {
			return c, err
		}
		tts.Language = lang
		if err := checkNamed("tts.voice", tts.Voice); err != nil {
			return c, err
		}
		if err := checkNamed("tts.language", tts.Language); err != nil {
			return c, err
		}
		c.TTS = tts
	}
	if s := m.Stt; s != nil {
		// A brain on an older SDK names one language in a deprecated field.
		single, err := decLanguage(s.LanguageTag, s.Language, "stt")
		if err != nil {
			return c, err
		}
		stt := &STTConfig{Model: s.Model}
		switch {
		case len(s.Languages) > 0:
			stt.Languages = slices.Clone(s.Languages)
		case single != nil:
			stt.Languages = []string{*single}
		}
		// Both spellings filled, as Python's SttConfig fills them.
		if len(stt.Languages) > 0 {
			l := stt.Languages[0]
			stt.Language = &l
		}
		if s.Patience != nil {
			p := int(*s.Patience)
			stt.Patience = &p
		}
		if err := checkNamed("stt.language", stt.Language); err != nil {
			return c, err
		}
		for _, l := range stt.Languages {
			if err := checkNamed("stt.languages", &l); err != nil {
				return c, err
			}
		}
		if err := checkNamed("stt.model", stt.Model); err != nil {
			return c, err
		}
		if stt.Patience != nil && (*stt.Patience < patienceMin || *stt.Patience > patienceMax) {
			return c, malformed("stt.patience is %d, outside the range %d to %d", *stt.Patience, patienceMin, patienceMax)
		}
		c.STT = stt
	}
	if i := m.Idle; i != nil {
		c.Idle = &IdleConfig{Timeout: optMs(i.TimeoutMs)}
	}
	if a := m.Ack; a != nil {
		c.Ack = &AckConfig{Enabled: a.Enabled}
	}
	if r := m.Redial; r != nil {
		c.Redial = &RedialConfig{Enabled: r.Enabled}
	}
	if l := m.Late; l != nil {
		c.Late = &LateConfig{Enabled: l.Enabled, After: optMs(l.AfterMs), Text: l.Text}
	}
	// A language named on one leg and not the other is refused.
	spoken := c.TTS != nil && c.TTS.Language != nil
	heard := c.STT != nil && c.STT.Language != nil
	if spoken != heard {
		named, missing := "stt", "tts"
		if spoken {
			named, missing = "tts", "stt"
		}
		return c, malformed("this configuration sets %s.language but not %s.language", named, missing)
	}
	return c, nil
}

// The bounds of STTConfig.Patience, as Python's PATIENCE_MIN/PATIENCE_MAX.
const (
	patienceMin = 0
	patienceMax = 10
)

func decLanguage(tag *string, num *framespb.Language, leg string) (*string, error) {
	if tag != nil {
		t := *tag
		return &t, nil
	}
	if num != nil {
		l, ok := languageByNumber[*num]
		if !ok {
			return nil, malformed("%s.language %d is not in the language catalog", leg, int32(*num))
		}
		return &l, nil
	}
	return nil, nil
}

// checkNamed refuses a name that is present but blank, as Python's
// _check_named does (str.strip() whitespace).
func checkNamed(where string, v *string) error {
	if v != nil && strings.TrimFunc(*v, pyIsSpace) == "" {
		return malformed("%s is an empty string", where)
	}
	return nil
}

// pyIsSpace is Python's str.isspace for one code point: Unicode White_Space
// plus the information separators U+001C to U+001F.
func pyIsSpace(r rune) bool {
	return unicode.IsSpace(r) || (r >= 0x1C && r <= 0x1F)
}
