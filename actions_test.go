package voqalize

// Ports of the Python SDK's tests/unit/test_actions.py: the wire name an
// action takes from its type, and its payload (which needs builder W's
// wire.NewJSON, so those cases skip until it exists).

import (
	"context"
	"testing"

	"github.com/voqalize/voqalize-go/wire"
)

type OpenItinerary struct {
	Name string `json:"name"`
}
type SetTripStructure struct {
	Families []string `json:"families"`
}
type OpenURL struct {
	Href string `json:"href"`
}
type Explicit struct {
	X int `json:"x"`
}

func (Explicit) ActionName() string { return "totally_different" }

type pointerNamed struct{}

func (*pointerNamed) ActionName() string { return "by_pointer" }

func TestTheWireNameIsDerivedFromTheTypeName(t *testing.T) {
	for _, c := range []struct {
		a    Action
		want string
	}{
		{OpenItinerary{}, "open_itinerary"},
		{&OpenItinerary{}, "open_itinerary"},
		{SetTripStructure{}, "set_trip_structure"},
		{OpenURL{}, "open_url"}, // an all-caps run is one word
		{Explicit{}, "totally_different"},
		{&Explicit{}, "totally_different"},
		{pointerNamed{}, "by_pointer"},
		{refresh{}, "refresh"},
	} {
		if got := actionName(c.a); got != c.want {
			t.Errorf("%T: %q, want %q", c.a, got, c.want)
		}
	}
}

func TestSnakeCaseMatchesPython(t *testing.T) {
	// re.sub("([a-z0-9])([A-Z])", r"\1_\2", re.sub("(.)([A-Z][a-z]+)", r"\1_\2", name)).lower()
	for in, want := range map[string]string{
		"OpenItinerary":   "open_itinerary",
		"OpenURL":         "open_url",
		"HTTPServerError": "http_server_error",
		"getHTTP2Thing":   "get_http2_thing",
		"A":               "a",
		"already_snake":   "already_snake",
		"ABCDef":          "abc_def",
		"ShowTable":       "show_table",
		"Version2Update":  "version2_update",
	} {
		if got := snakeCase(in); got != want {
			t.Errorf("snakeCase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestActionPayloadRefusesWhatIsNotAStruct(t *testing.T) {
	var nilPtr *OpenItinerary
	for _, a := range []Action{nil, 3, "x", map[string]int{}, []int{}, nilPtr} {
		if _, err := ActionPayload(a); err == nil {
			t.Errorf("ActionPayload(%#v) accepted a non-struct", a)
		}
	}
}

func TestDispatchRefusesANonStructBeforeSending(t *testing.T) {
	got := make(chan error, 1)
	v := newVoq(t)
	errc := v.open(&fnBrain{onStart: func(_ context.Context, s *Session) error {
		got <- s.Dispatch(42)
		return nil
	}})
	if err := <-got; err == nil {
		t.Fatal("Dispatch(42) succeeded")
	}
	v.send(&wire.EndFrame{})
	<-errc
	if n := count[*wire.RTVIFrame](v.frames()); n != 0 {
		t.Fatal("something was sent")
	}
}

type Leg struct {
	Label string `json:"label"`
	From  string `json:"from"`
	To    string `json:"to"`
}
type SearchFlights struct {
	LegID string `json:"leg_id"`
	Legs  []Leg  `json:"legs"`
	From  string `json:"from"`
}
type Rich struct {
	When  string  `json:"when"`
	Board string  `json:"board"`
	Note  *string `json:"note"`
}
type Envelope struct {
	Command string `json:"command"`
	Payload string `json:"payload"`
	Type    string `json:"type"`
}

func TestActionPayloadIsTheDeclaredFields(t *testing.T) {
	jsonReady(t)
	for _, c := range []struct {
		a    Action
		want string
	}{
		{OpenItinerary{Name: "Poddar Vietnam"}, `{"name": "Poddar Vietnam"}`},
		{&OpenItinerary{Name: "x"}, `{"name": "x"}`},
		{SearchFlights{LegID: "blr-out", Legs: []Leg{{Label: "BLR → SGN", From: "BLR", To: "SGN"}}, From: "top"},
			`{"leg_id": "blr-out", "legs": [{"label": "BLR \u2192 SGN", "from": "BLR", "to": "SGN"}], "from": "top"}`}, // ensure_ascii
		// Nil fields are sent as null, not dropped.
		{Rich{When: "2026-08-12", Board: "breakfast"}, `{"when": "2026-08-12", "board": "breakfast", "note": null}`},
		// No field can shadow the envelope: the payload is nested.
		{Envelope{"c", "p", "t"}, `{"command": "c", "payload": "p", "type": "t"}`},
	} {
		got, err := ActionPayload(c.a)
		if err != nil || string(got) != c.want {
			t.Errorf("%T: %s, %v; want %s", c.a, got, err, c.want)
		}
	}
}

func TestDispatchSendsAUICommandEnvelope(t *testing.T) {
	jsonReady(t)
	v := newVoq(t)
	v.open(&fnBrain{onMessage: func(_ context.Context, s *Session, _ UserMessage, _ Speaker) error {
		return s.Dispatch(Envelope{"c", "p", "t"})
	}})
	turn := v.says("go")
	v.until("the ui-command", func() bool { return has[*wire.RTVIFrame](v.log) })
	f := v.frames()[0].(*wire.RTVIFrame)
	want := `{"command": "envelope", "payload": {"command": "c", "payload": "p", "type": "t"}}`
	if f.Type != wire.RTVITypeUICommand || string(f.Data) != want || f.TurnID == nil || *f.TurnID != turn {
		t.Fatalf("sent %s %s turn=%v", f.Type, f.Data, f.TurnID)
	}
}
