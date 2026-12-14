package calltrace

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func token(t *testing.T, header, claims map[string]any) string {
	t.Helper()
	enc := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return "Bearer " + enc(header) + "." + enc(claims) + ".sig"
}

func num(s string) json.Number { return json.Number(s) }

// session is one connection's raw events, as the relay records them, for a
// session id, a key id, a token time and a speech id base: what varies
// between runs.
func session(t *testing.T, sid, kid string, iat int64, base int) []Event {
	sp := func(n int) json.Number { return num(itoa(base + n)) }
	return []Event{
		{Seq: 1, TMs: 0.1, Kind: KindOpen, Dir: DriverToBrain, Path: "/", Query: map[string]string{"session_id": sid},
			Auth: ParseAuth(token(t, map[string]any{"alg": "RS256", "kid": kid},
				map[string]any{"sub": sid, "iat": iat, "exp": iat + 60, "aud": "brain"}))},
		{Seq: 2, TMs: 1, Kind: KindFrame, Dir: DriverToBrain, Frame: "SessionStart", Fields: map[string]any{"session_id": sid, "turn_id": num("1")}},
		{Seq: 3, TMs: 2, Kind: KindFrame, Dir: BrainToDriver, Frame: "SpeechStart", Fields: map[string]any{"speech_id": sp(0), "turn_id": num("1")}},
		{Seq: 4, TMs: 3, Kind: KindFrame, Dir: BrainToDriver, Frame: "TurnStep", Fields: map[string]any{"turn_id": num("1"), "start_ms": num("5"), "duration_ms": num(itoa(base)), "first_output_ms": num("9")}},
		{Seq: 5, TMs: 4, Kind: KindFrame, Dir: DriverToBrain, Frame: "Finalize", Fields: map[string]any{"speech_id": sp(0), "heard_text": "hi"}},
		{Seq: 6, TMs: 5, Kind: KindClose, Dir: DriverToBrain, Code: new(1000)},
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// Two runs that differ only in what the rules drop normalize the same.
func TestNormalizeDropsWhatVaries(t *testing.T) {
	a := Normalize(session(t, "conf-aaaaaaaaaaaa", "k1", 1000, 1), Keys{})
	b := Normalize(session(t, "conf-bbbbbbbbbbbb", "k2", 2000, 7), Keys{})
	if d := Diff("a", a.Driver, "b", b.Driver); d != "" {
		t.Errorf("driver: %s", d)
	}
	if d := Diff("a", a.Brain, "b", b.Brain); d != "" {
		t.Errorf("brain: %s", d)
	}
	want := []string{
		`open {"auth":{"claims":{"aud":"brain","exp-iat":60,"sub":"<session>"},"header":{"alg":"RS256","kid":"<key 1>"},"scheme":"bearer"},"path":"/","query":{"session_id":"<session>"}}`,
		`SessionStart {"session_id":"<session>","turn_id":1}`,
		`Finalize {"heard_text":"hi","speech_id":1}`,
		`close {"code":1000,"reason":""}`,
	}
	if d := Diff("got", a.Driver, "want", want); d != "" {
		t.Error(d)
	}
	if d := Diff("got", a.Brain, "want", []string{`SpeechStart {"speech_id":1,"turn_id":1}`, `TurnStep {"first_output_ms":"<present>","turn_id":1}`}); d != "" {
		t.Error(d)
	}
}

// What the rules keep shows: a text, a turn id, a speech id gap, a second key.
func TestNormalizeKeepsWhatMatters(t *testing.T) {
	base := session(t, "conf-a", "k1", 1000, 1)
	for name, edit := range map[string]func([]Event){
		"text":      func(e []Event) { e[4].Fields["heard_text"] = "hi!" },
		"turn id":   func(e []Event) { e[2].Fields["turn_id"] = num("2") },
		"speech id": func(e []Event) { e[4].Fields["speech_id"] = num("3") },
		"close":     func(e []Event) { e[5].Code = new(4000) },
		"claim":     func(e []Event) { e[0].Auth.Claims["aud"] = "voice" },
		"ttl":       func(e []Event) { e[0].Auth.Claims["exp"] = int64(1030) },
	} {
		ev := session(t, "conf-a", "k1", 1000, 1)
		edit(ev)
		a, b := Normalize(base, Keys{}), Normalize(ev, Keys{})
		if Diff("a", a.Driver, "b", b.Driver) == "" && Diff("a", a.Brain, "b", b.Brain) == "" {
			t.Errorf("%s: a change normalized away", name)
		}
	}
	keys := Keys{}
	Normalize(session(t, "s1", "k1", 0, 1), keys)
	other := Normalize(session(t, "s2", "k2", 0, 1), keys)
	if !strings.Contains(other.Driver[0], `"kid":"<key 2>"`) {
		t.Errorf("a second key in one run is not numbered apart: %s", other.Driver[0])
	}
}
