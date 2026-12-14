package wire

import (
	"encoding/hex"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/voqalize/voqalize-go/internal/framespb"
)

// Byte-for-byte agreement with the Python SDK is the parity bench's golden
// test (internal/golden). These tests cover what the golden cases cannot:
// Go-only inputs (nil frames, out-of-range durations, unknown enum strings,
// raw JSON text) and the decode rules on hand-built envelopes.

var ser WireSerializer

func ptr[T any](v T) *T { return &v }

func mustSerialize(t *testing.T, f Frame) []byte {
	t.Helper()
	b, err := ser.Serialize(f)
	if err != nil {
		t.Fatalf("Serialize(%#v): %v", f, err)
	}
	return b
}

func envBytes(t *testing.T, env *framespb.Envelope) []byte {
	t.Helper()
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRoundTripEveryFrame(t *testing.T) {
	code := ErrorCodeUnsupportedVoice
	frames := []Frame{
		&SessionStartFrame{SessionID: "s", TurnID: 1, Init: JSON(`{"b": 1, "a": [1.0, NaN]}`), WireVersion: 3,
			Capabilities: []Capability{CapabilityLate, CapabilitySpeechCancel}},
		&UserMessageFrame{TurnID: 2, Text: "hi", Language: "hi-IN"},
		&UserIdleFrame{TurnID: 3, Level: 1, Idle: 30 * time.Second},
		&InterruptionFrame{ThroughTurn: math.MaxUint64},
		&FinalizeFrame{SpeechID: 4, HeardText: "x"},
		&SpeechStartFrame{SpeechID: 5, TurnID: 6},
		&SpeechChunkFrame{SpeechID: 5, Text: "y"},
		&SpeechEndFrame{SpeechID: 5},
		&SpeechCancelFrame{SpeechID: 5},
		&TurnStepFrame{TurnID: 7, Kind: "model", Start: time.Millisecond, Duration: 2 * time.Millisecond,
			FirstOutput: ptr(time.Duration(0)), Counts: map[string]uint64{"b": 0, "a": 1}},
		&ConfigureFrame{RequestID: 8, Config: Config{
			TTS:    &TTSConfig{Voice: ptr("aurivox-1/ananya"), Language: ptr("hi")},
			STT:    &STTConfig{Language: ptr("hi"), Languages: []string{"hi", "en"}, Model: ptr("audira-multi"), Patience: ptr(10)},
			Idle:   &IdleConfig{Timeout: ptr(time.Duration(0))},
			Ack:    &AckConfig{Enabled: ptr(false)},
			Redial: &RedialConfig{Enabled: ptr(true)},
			Late:   &LateConfig{Enabled: ptr(true), After: ptr(5 * time.Second), Text: ptr("")},
		}},
		&ResponseFrame{RequestID: 9, Accepted: false, Detail: "no", Code: &code},
		&RTVIFrame{Type: RTVITypeUICommand, Data: JSON(`{"x": [1, 2]}`), ID: ptr(""), TurnID: ptr(uint64(0))},
		&EndFrame{},
		&CancelFrame{Reason: ptr("bye")},
		&ErrorFrame{Code: ErrorCodeOverload, Message: "full", Fatal: false},
	}
	for _, f := range frames {
		b := mustSerialize(t, f)
		for _, read := range []func([]byte) (Frame, error){ser.Deserialize, ser.DeserializeMessage} {
			got, err := read(b)
			if err != nil {
				t.Fatalf("%T: decode: %v", f, err)
			}
			want := f
			if s, ok := f.(*SessionStartFrame); ok {
				// Capabilities read back in wire order (sorted by number).
				c := *s
				c.Capabilities = []Capability{CapabilitySpeechCancel, CapabilityLate}
				want = &c
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%T round trip:\n got %#v\nwant %#v", f, got, want)
			}
			if again := mustSerialize(t, got); string(again) != string(b) {
				t.Errorf("%T re-encodes differently", f)
			}
		}
	}
}

func TestSerializeUnsupported(t *testing.T) {
	for _, f := range []Frame{nil, (*UserMessageFrame)(nil), (*ConfigureFrame)(nil)} {
		_, err := ser.Serialize(f)
		var u *UnsupportedFrameError
		if !errors.As(err, &u) {
			t.Errorf("Serialize(%#v) = %v, want *UnsupportedFrameError", f, err)
		}
	}
}

func TestSerializeMalformed(t *testing.T) {
	bad := ErrorCode("nope")
	for name, f := range map[string]Frame{
		"negative idle":        &UserIdleFrame{Idle: -time.Millisecond},
		"idle above uint32 ms": &UserIdleFrame{Idle: (math.MaxUint32 + 1) * time.Millisecond},
		"negative start":       &TurnStepFrame{Start: -1},
		"duration too long":    &TurnStepFrame{Duration: (math.MaxUint32 + 1) * time.Millisecond},
		"first output":         &TurnStepFrame{FirstOutput: ptr(-time.Second)},
		"idle timeout":         &ConfigureFrame{Config: Config{Idle: &IdleConfig{Timeout: ptr(-time.Second)}}},
		"late after":           &ConfigureFrame{Config: Config{Late: &LateConfig{After: ptr(time.Duration(math.MaxInt64))}}},
		"patience negative":    &ConfigureFrame{Config: Config{STT: &STTConfig{Patience: ptr(-1)}}},
		"patience overflow":    &ConfigureFrame{Config: Config{STT: &STTConfig{Patience: ptr(math.MaxUint32 + 1)}}},
		"stt language differs": &ConfigureFrame{Config: Config{STT: &STTConfig{Language: ptr("ta"), Languages: []string{"hi"}}}},
		"error code":           &ErrorFrame{Code: "nope"},
		"error code empty":     &ErrorFrame{},
		"response code":        &ResponseFrame{Code: &bad},
		"rtvi type":            &RTVIFrame{Type: "bot-ready"},
		"rtvi type empty":      &RTVIFrame{},
		"capability":           &SessionStartFrame{Capabilities: []Capability{"stt_model"}},
		"init not JSON":        &SessionStartFrame{Init: JSON(`{"a": `)},
		"init empty text":      &SessionStartFrame{Init: JSON{}},
		"data not JSON":        &RTVIFrame{Type: RTVITypeServerMessage, Data: JSON(`nan`)},
		"data invalid utf8":    &RTVIFrame{Type: RTVITypeServerMessage, Data: JSON("\"\xff\"")},
	} {
		_, err := ser.Serialize(f)
		var m *MalformedFrameError
		if !errors.As(err, &m) {
			t.Errorf("%s: Serialize = %v, want *MalformedFrameError", name, err)
		}
	}
}

func TestSerializeDurationsTruncate(t *testing.T) {
	b := mustSerialize(t, &UserIdleFrame{Idle: 1999 * time.Microsecond})
	f, err := ser.Deserialize(b)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.(*UserIdleFrame).Idle; got != time.Millisecond {
		t.Fatalf("Idle = %v, want 1ms (truncated)", got)
	}
	if _, err := ser.Serialize(&UserIdleFrame{Idle: math.MaxUint32 * time.Millisecond}); err != nil {
		t.Fatalf("the largest duration the wire carries: %v", err)
	}
}

func TestSerializeJSONDefaultsAndCanonicalForm(t *testing.T) {
	cases := []struct {
		f    Frame
		want string // the JSON text on the wire
	}{
		{&SessionStartFrame{}, `{}`},
		{&SessionStartFrame{Init: JSON(` {"b":1,"a":1E2,"b":"é"} `)}, `{"b": "\u00e9", "a": 100.0}`},
		{&SessionStartFrame{Init: JSON(`null`)}, `null`},
		{&RTVIFrame{Type: RTVITypeServerMessage}, `null`},
		{&RTVIFrame{Type: RTVITypeServerMessage, Data: JSON(`[Infinity,-0,-0.0]`)}, `[Infinity, 0, -0.0]`},
	}
	for _, c := range cases {
		b := mustSerialize(t, c.f)
		env := &framespb.Envelope{}
		if err := proto.Unmarshal(b, env); err != nil {
			t.Fatal(err)
		}
		got := env.GetSessionStart().GetInit()
		if env.GetRtvi() != nil {
			got = env.GetRtvi().GetData()
		}
		if got != c.want {
			t.Errorf("%#v: wire JSON %s, want %s", c.f, got, c.want)
		}
	}
}

func TestSerializeCapabilitiesAreASet(t *testing.T) {
	b := mustSerialize(t, &SessionStartFrame{Capabilities: []Capability{CapabilityLate, CapabilityRedial, CapabilityLate, CapabilitySpeechCancel}})
	env := &framespb.Envelope{}
	if err := proto.Unmarshal(b, env); err != nil {
		t.Fatal(err)
	}
	want := []framespb.Capability{framespb.Capability_CAPABILITY_SPEECH_CANCEL, framespb.Capability_CAPABILITY_REDIAL, framespb.Capability_CAPABILITY_LATE}
	if got := env.GetSessionStart().GetCapabilities(); !reflect.DeepEqual(got, want) {
		t.Fatalf("capabilities = %v, want %v", got, want)
	}
}

func TestSerializeSTTLanguageAlone(t *testing.T) {
	b := mustSerialize(t, &ConfigureFrame{Config: Config{TTS: &TTSConfig{Language: ptr("ta")}, STT: &STTConfig{Language: ptr("ta")}}})
	env := &framespb.Envelope{}
	if err := proto.Unmarshal(b, env); err != nil {
		t.Fatal(err)
	}
	stt := env.GetRequest().GetConfigure().GetStt()
	if !reflect.DeepEqual(stt.GetLanguages(), []string{"ta"}) || stt.Language != nil || stt.LanguageTag != nil {
		t.Fatalf("stt on the wire = %v, want languages [ta] only", stt)
	}
	f, err := ser.Deserialize(b)
	if err != nil {
		t.Fatal(err)
	}
	got := f.(*ConfigureFrame).Config.STT
	if got.Language == nil || *got.Language != "ta" || !reflect.DeepEqual(got.Languages, []string{"ta"}) {
		t.Fatalf("decoded STT = %+v, want both spellings filled", got)
	}
}

func TestDecodeJSON(t *testing.T) {
	ss := func(init string) []byte {
		return envBytes(t, &framespb.Envelope{Body: &framespb.Envelope_SessionStart{SessionStart: &framespb.SessionStart{Init: init}}})
	}
	rtvi := func(data string) []byte {
		return envBytes(t, &framespb.Envelope{Body: &framespb.Envelope_Rtvi{Rtvi: &framespb.RTVIFrame{
			Type: framespb.RTVIType_RTVI_TYPE_CLIENT_MESSAGE, Data: data}}})
	}
	for _, c := range []struct {
		in   []byte
		want JSON
	}{
		{ss(""), JSON(`{}`)},
		{ss(`null`), JSON(`null`)},
		{ss(`{"a":1,"a":2, "b" : 1.50}`), JSON(`{"a": 2, "b": 1.5}`)},
		{rtvi(""), nil},
		{rtvi("null"), nil},
		{rtvi(" null "), nil},
		{rtvi(`"x"`), JSON(`"x"`)},
		{rtvi(`NaN`), JSON(`NaN`)},
	} {
		f, err := ser.Deserialize(c.in)
		if err != nil {
			t.Fatal(err)
		}
		var got JSON
		switch f := f.(type) {
		case *SessionStartFrame:
			got = f.Init
		case *RTVIFrame:
			got = f.Data
		}
		if (got == nil) != (c.want == nil) || string(got) != string(c.want) {
			t.Errorf("decoded JSON %q (nil %v), want %q (nil %v)", got, got == nil, c.want, c.want == nil)
		}
	}
	for _, bad := range [][]byte{ss(`{"a": `), ss(`nan`), rtvi(`{`), rtvi(`[1,]`)} {
		for _, read := range []func([]byte) (Frame, error){ser.Deserialize, ser.DeserializeMessage} {
			var m *MalformedFrameError
			if _, err := read(bad); !errors.As(err, &m) || m.Unwrap() == nil {
				t.Errorf("decode %x = %v, want *MalformedFrameError with a cause", bad, err)
			}
		}
	}
}

func TestDecodeStrictAndLenient(t *testing.T) {
	unknownBody := protowire.AppendTag(nil, 999, protowire.BytesType)
	unknownBody = protowire.AppendBytes(unknownBody, []byte{8, 1})
	for name, data := range map[string][]byte{"empty": {}, "unknown body": unknownBody} {
		f, err := ser.Deserialize(data)
		var m *MalformedFrameError
		if f != nil || !errors.As(err, &m) {
			t.Errorf("%s: Deserialize = %v, %v; want *MalformedFrameError", name, f, err)
		}
		f, err = ser.DeserializeMessage(data)
		if f != nil || err != nil {
			t.Errorf("%s: DeserializeMessage = %v, %v; want nil, nil", name, f, err)
		}
	}
	for name, data := range map[string][]byte{
		"truncated":        {0x12, 0x06, 0x08},
		"invalid utf8":     {0x12, 0x04, 0x12, 0x02, 0xff, 0xfe},
		"request no op":    envBytes(t, &framespb.Envelope{Body: &framespb.Envelope_Request{Request: &framespb.Request{RequestId: 7}}}),
		"rtvi unspecified": envBytes(t, &framespb.Envelope{Body: &framespb.Envelope_Rtvi{Rtvi: &framespb.RTVIFrame{Data: "{}"}}}),
	} {
		for _, read := range []func([]byte) (Frame, error){ser.Deserialize, ser.DeserializeMessage} {
			f, err := read(data)
			var m *MalformedFrameError
			if f != nil || !errors.As(err, &m) {
				t.Errorf("%s: decode = %v, %v; want *MalformedFrameError", name, f, err)
			}
		}
	}
}

func TestDecodeEnums(t *testing.T) {
	resp := func(status framespb.Status, code framespb.ErrorCode) *ResponseFrame {
		f, err := ser.Deserialize(envBytes(t, &framespb.Envelope{Body: &framespb.Envelope_Response{Response: &framespb.Response{Status: status, Code: code}}}))
		if err != nil {
			t.Fatal(err)
		}
		return f.(*ResponseFrame)
	}
	if r := resp(framespb.Status_STATUS_ACCEPTED, 0); !r.Accepted || r.Code != nil {
		t.Errorf("accepted, no code: %+v", r)
	}
	if r := resp(99, 999); r.Accepted || r.Code == nil || *r.Code != ErrorCodeUnknown {
		t.Errorf("unknown status and code: %+v", r)
	}
	if r := resp(framespb.Status_STATUS_REJECTED, framespb.ErrorCode_ERROR_CODE_UNSUPPORTED_FIELD); r.Code == nil || *r.Code != ErrorCodeUnsupportedField {
		t.Errorf("known code: %+v", r)
	}
	// ErrorCodeUnknown is sent as UNSPECIFIED, which a Response reads as no code.
	unknown := ErrorCodeUnknown
	f, err := ser.Deserialize(mustSerialize(t, &ResponseFrame{Code: &unknown}))
	if err != nil || f.(*ResponseFrame).Code != nil {
		t.Errorf("ErrorCodeUnknown in a Response: %+v, %v", f, err)
	}
	f, err = ser.Deserialize(mustSerialize(t, &ErrorFrame{Code: ErrorCodeUnknown}))
	if err != nil || f.(*ErrorFrame).Code != ErrorCodeUnknown {
		t.Errorf("ErrorCodeUnknown in an ErrorFrame: %+v, %v", f, err)
	}
	// Unknown and repeated capabilities.
	f, err = ser.Deserialize(envBytes(t, &framespb.Envelope{Body: &framespb.Envelope_SessionStart{SessionStart: &framespb.SessionStart{
		Capabilities: []framespb.Capability{5, 999, 0, 1, 5}}}}))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.(*SessionStartFrame).Capabilities; !reflect.DeepEqual(got, []Capability{CapabilityLate, CapabilitySpeechCancel}) {
		t.Errorf("capabilities = %v", got)
	}
	// An empty cancel reason reads as nil.
	f, err = ser.Deserialize(mustSerialize(t, &CancelFrame{Reason: ptr("")}))
	if err != nil || f.(*CancelFrame).Reason != nil {
		t.Errorf("empty reason: %+v, %v", f, err)
	}
}

func configure(t *testing.T, c *framespb.Config) (Frame, error) {
	t.Helper()
	return ser.Deserialize(envBytes(t, &framespb.Envelope{Body: &framespb.Envelope_Request{Request: &framespb.Request{
		RequestId: 1, Op: &framespb.Request_Configure{Configure: c}}}}))
}

func TestDecodeConfigCatalogsAndChecks(t *testing.T) {
	hi := framespb.Language_LANGUAGE_HI
	gauri := framespb.Voice_VOICE_OMNIVOICE_GAURI
	f, err := configure(t, &framespb.Config{Tts: &framespb.TtsConfig{Voice: &gauri, Language: &hi}, Stt: &framespb.SttConfig{Language: &hi}})
	if err != nil {
		t.Fatal(err)
	}
	c := f.(*ConfigureFrame).Config
	if *c.TTS.Voice != "aurivox-1/gauri" || *c.TTS.Language != "hi" || *c.STT.Language != "hi" || !reflect.DeepEqual(c.STT.Languages, []string{"hi"}) {
		t.Fatalf("catalog decode: %+v %+v", c.TTS, c.STT)
	}
	// Every catalog number maps to its option string.
	if len(languageByNumber) != 23 || languageByNumber[framespb.Language_LANGUAGE_SAT] != "sat" {
		t.Errorf("languageByNumber = %v", languageByNumber)
	}
	if len(voiceByNumber) != 34 || voiceByNumber[framespb.Voice_VOICE_AURIVOX_NIKHIL] != "aurivox-1/nikhil" {
		t.Errorf("voiceByNumber = %v", voiceByNumber)
	}
	// The string field wins over the catalog field.
	f, err = configure(t, &framespb.Config{Tts: &framespb.TtsConfig{Voice: &gauri, VoiceId: ptr("x/y")}})
	if err != nil || *f.(*ConfigureFrame).Config.TTS.Voice != "x/y" {
		t.Fatalf("voice_id first: %+v, %v", f, err)
	}

	zeroLang := framespb.Language(0)
	zeroVoice := framespb.Voice(0)
	unknownLang := framespb.Language(999)
	for name, cfg := range map[string]*framespb.Config{
		"tts language alone":    {Tts: &framespb.TtsConfig{LanguageTag: ptr("hi")}},
		"stt language alone":    {Stt: &framespb.SttConfig{Languages: []string{"hi"}}},
		"stt deprecated alone":  {Stt: &framespb.SttConfig{LanguageTag: ptr("ta")}},
		"unknown language":      {Tts: &framespb.TtsConfig{Language: &unknownLang}, Stt: &framespb.SttConfig{Languages: []string{"hi"}}},
		"unspecified language":  {Tts: &framespb.TtsConfig{Language: &zeroLang}, Stt: &framespb.SttConfig{Languages: []string{"hi"}}},
		"unspecified voice":     {Tts: &framespb.TtsConfig{Voice: &zeroVoice}},
		"blank voice":           {Tts: &framespb.TtsConfig{VoiceId: ptr(" 　")}},
		"blank language":        {Tts: &framespb.TtsConfig{LanguageTag: ptr("")}, Stt: &framespb.SttConfig{Languages: []string{"hi"}}},
		"blank stt language":    {Tts: &framespb.TtsConfig{LanguageTag: ptr("hi")}, Stt: &framespb.SttConfig{Languages: []string{"hi", "\x1c"}}},
		"blank model":           {Stt: &framespb.SttConfig{Model: ptr("\t")}},
		"patience out of range": {Stt: &framespb.SttConfig{Patience: ptr(uint32(11))}},
	} {
		if f, err := configure(t, cfg); err == nil {
			t.Errorf("%s: decoded %+v, want *MalformedFrameError", name, f)
		}
	}
	// Changing only the voice touches no language and is fine; so is an
	// empty request.
	for _, cfg := range []*framespb.Config{{Tts: &framespb.TtsConfig{VoiceId: ptr("a/b")}}, {}} {
		if _, err := configure(t, cfg); err != nil {
			t.Errorf("%v: %v", cfg, err)
		}
	}
}

// TestPyIsSpace checks the Python whitespace rule against the list CPython
// gives (internal/pyjson/testdata/python_table.json, "isspace").
func TestPyIsSpace(t *testing.T) {
	want := map[rune]bool{}
	for _, r := range []rune{0x9, 0xa, 0xb, 0xc, 0xd, 0x1c, 0x1d, 0x1e, 0x1f, 0x20, 0x85, 0xa0, 0x1680,
		0x2000, 0x2001, 0x2002, 0x2003, 0x2004, 0x2005, 0x2006, 0x2007, 0x2008, 0x2009, 0x200a,
		0x2028, 0x2029, 0x202f, 0x205f, 0x3000} {
		want[r] = true
	}
	for r := rune(0); r <= 0x10FFFF; r++ {
		if pyIsSpace(r) != want[r] {
			t.Errorf("pyIsSpace(%U) = %v", r, pyIsSpace(r))
		}
	}
}

func TestErrorTypes(t *testing.T) {
	cause := errors.New("cause")
	m := &MalformedFrameError{msg: "wire: x", err: cause}
	if m.Error() != "wire: x" || !errors.Is(m, cause) {
		t.Fatal("MalformedFrameError")
	}
	if (&UnsupportedFrameError{msg: "u"}).Error() != "u" {
		t.Fatal("UnsupportedFrameError")
	}
	_, err := ser.Deserialize([]byte{0xff})
	if err == nil || !strings.HasPrefix(err.Error(), "wire: ") {
		t.Fatalf("error text %v", err)
	}
}

func TestGoldenHexSample(t *testing.T) {
	// One case from parity/golden/frames.json, so a codec change shows here
	// before the bench runs.
	b := mustSerialize(t, &SessionStartFrame{SessionID: "s-1", TurnID: 1, WireVersion: 3,
		Init: mustJSON(t, map[string]any{"a": 1, "b": "नमस्ते"})})
	const want = "0a400a03732d3110011a357b2261223a20312c202262223a20225c75303932385c75303932655c75303933385c75303934645c75303932345c7530393437227d2003"
	if got := hex.EncodeToString(b); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func mustJSON(t *testing.T, v any) JSON {
	t.Helper()
	j, err := NewJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	return j
}
