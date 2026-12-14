package voqalize

// Typed app events: the browser→brain half of the contract. Ported from the
// Python SDK's tests/unit/test_app_events.py: the wire name derived from the
// type, the two wire shapes an event arrives in, and the promise that nothing
// an app sends can fail a call. Plus what Go's encoding/json does not do on
// its own: refuse a key in the wrong case, and a missing required field.

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go/wire"
)

type QuantitySet struct {
	ItemID   string `json:"item_id"`
	Quantity int    `json:"quantity"`
}

type RowRemoved struct {
	ItemID string  `json:"item_id"`
	Reason *string `json:"reason,omitzero"` // Python: reason: str | None = None
}

type OrderConfirmed struct {
	TotalPaise int `json:"totalPaise"`
}

func (OrderConfirmed) EventName() string { return "confirmed" }

func testEvents(t *testing.T) *AppEvents {
	t.Helper()
	ev, err := NewAppEvents(QuantitySet{}, RowRemoved{}, OrderConfirmed{})
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func uiEvent(t *testing.T, event, payload any) RTVIMessage {
	t.Helper()
	data, err := wire.NewJSON(map[string]any{"event": event, "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	return RTVIMessage{Type: wire.RTVITypeUIEvent, Data: data}
}

func clientMessage(t *testing.T, kind string, payload any) RTVIMessage {
	t.Helper()
	data, err := wire.NewJSON(map[string]any{"t": kind, "d": payload})
	if err != nil {
		t.Fatal(err)
	}
	return RTVIMessage{Type: wire.RTVITypeClientMessage, Data: data}
}

func TestAppEventTheTypeNameIsTheWireName(t *testing.T) {
	ev := testEvents(t)
	for name, want := range map[string]AppEvent{
		"quantity_set": QuantitySet{},
		"row_removed":  RowRemoved{},
		"confirmed":    OrderConfirmed{}, // a pinned name survives a rename
	} {
		if i, ok := ev.byName[name]; !ok || ev.events[i].witness != want {
			t.Errorf("%s answers to %v", name, ok)
		}
	}
}

func TestAppEventArrivesTypedFromUIEvent(t *testing.T) {
	got, ok := testEvents(t).Parse(context.Background(), uiEvent(t, "quantity_set", map[string]any{"item_id": "li3", "quantity": 5}))
	if !ok || got != (QuantitySet{ItemID: "li3", Quantity: 5}) {
		t.Fatalf("Parse = %#v, %v", got, ok)
	}
}

func TestAppEventPointerInPointerOut(t *testing.T) {
	ev, err := NewAppEvents(&QuantitySet{})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := ev.Parse(context.Background(), uiEvent(t, "quantity_set", map[string]any{"item_id": "li3", "quantity": 5}))
	if p, isPtr := got.(*QuantitySet); !ok || !isPtr || *p != (QuantitySet{ItemID: "li3", Quantity: 5}) {
		t.Fatalf("Parse = %#v, %v", got, ok)
	}
}

// client-message predates ui-event: a page built on it must not break, but it
// is deprecated, said once per process, not once per tap.
func TestAppEventOlderChannelParsesAndSaysSoOnce(t *testing.T) {
	clientMessageWarned.Store(false)
	t.Cleanup(func() { clientMessageWarned.Store(false) })
	logs := captureLogs(t)
	ev := testEvents(t)
	got, ok := ev.Parse(context.Background(), clientMessage(t, "quantity_set", map[string]any{"item_id": "li3", "quantity": 5}))
	if !ok || got != (QuantitySet{ItemID: "li3", Quantity: 5}) {
		t.Fatalf("Parse = %#v, %v", got, ok)
	}
	if _, ok := ev.Parse(context.Background(), clientMessage(t, "quantity_set", map[string]any{"item_id": "li3", "quantity": 6})); !ok {
		t.Fatal("second parse failed")
	}
	if n := strings.Count(logs.String(), "sendUIEvent"); n != 1 {
		t.Fatalf("deprecation said %d times:\n%s", n, logs)
	}
	if !strings.Contains(logs.String(), `'quantity_set' arrived on the deprecated 'client-message' envelope`) {
		t.Fatalf("logs:\n%s", logs)
	}
}

// The app's own requests share client-message: a name this set does not hold
// is not a deprecated event.
func TestAppEventAMessageThatWasNeverAnEventIsNotADeprecation(t *testing.T) {
	clientMessageWarned.Store(false)
	t.Cleanup(func() { clientMessageWarned.Store(false) })
	logs := captureLogs(t)
	if got, ok := testEvents(t).Parse(context.Background(), clientMessage(t, "open_the_pod_bay_doors", map[string]any{})); ok {
		t.Fatalf("Parse = %#v", got)
	}
	if strings.Contains(logs.String(), "deprecated") || clientMessageWarned.Load() {
		t.Fatalf("logs:\n%s", logs)
	}
}

func TestAppEventNothingAnAppCanSendFails(t *testing.T) {
	ev := testEvents(t)
	cases := map[string]RTVIMessage{
		"unknown name":         uiEvent(t, "never_heard_of_it", map[string]any{}),
		"missing field":        uiEvent(t, "quantity_set", map[string]any{"item_id": "li3"}),
		"extra field":          uiEvent(t, "quantity_set", map[string]any{"item_id": "li3", "quantity": 5, "colour": "red"}),
		"payload not a dict":   uiEvent(t, "quantity_set", "not a payload at all"),
		"null payload":         uiEvent(t, "quantity_set", nil),
		"null name":            uiEvent(t, nil, map[string]any{}),
		"unknown on client":    clientMessage(t, "catalog_search", map[string]any{"query": "shelcal"}),
		"data a string":        {Type: wire.RTVITypeUIEvent, Data: wire.JSON(`"a string"`)},
		"other type":           {Type: wire.RTVITypeSendText, Data: wire.JSON(`{"event": "quantity_set"}`)},
		"no data":              {Type: wire.RTVITypeUIEvent},
		"wrong type of value":  uiEvent(t, "quantity_set", map[string]any{"item_id": "li3", "quantity": "five"}),
		"wrong case key":       uiEvent(t, "quantity_set", map[string]any{"Item_ID": "li3", "quantity": 5}),
		"wrong case duplicate": {Type: wire.RTVITypeUIEvent, Data: wire.JSON(`{"event": "quantity_set", "payload": {"item_id": "a", "quantity": 1, "ITEM_ID": "b"}}`)},
		"name not a string":    uiEvent(t, 7, map[string]any{}),
		"not JSON":             {Type: wire.RTVITypeUIEvent, Data: wire.JSON(`{`)},
	}
	for name, msg := range cases {
		if got, ok := ev.Parse(context.Background(), msg); ok || got != nil {
			t.Errorf("%s: Parse = %#v, %v", name, got, ok)
		}
	}
	var nilSet *AppEvents
	if got, ok := nilSet.Parse(context.Background(), uiEvent(t, "quantity_set", map[string]any{})); ok || got != nil || nilSet.Len() != 0 {
		t.Errorf("nil set: Parse = %#v, %v", got, ok)
	}
}

// An optional field may be left out (Python's field with a default); a
// payload that is not an object reads as {}.
func TestAppEventOptionalFieldsMayBeLeftOut(t *testing.T) {
	ev := testEvents(t)
	got, ok := ev.Parse(context.Background(), uiEvent(t, "row_removed", map[string]any{"item_id": "li3"}))
	if !ok || !reflect.DeepEqual(got, RowRemoved{ItemID: "li3"}) {
		t.Fatalf("Parse = %#v, %v", got, ok)
	}
	reason := "duplicate"
	got, ok = ev.Parse(context.Background(), uiEvent(t, "row_removed", map[string]any{"item_id": "li3", "reason": reason}))
	if !ok || !reflect.DeepEqual(got, RowRemoved{ItemID: "li3", Reason: &reason}) {
		t.Fatalf("Parse = %#v, %v", got, ok)
	}
	type Ping struct {
		N int `json:"n,omitempty"`
	}
	pings, err := NewAppEvents(Ping{})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := pings.Parse(context.Background(), uiEvent(t, "ping", "not an object")); !ok || got != (Ping{}) {
		t.Fatalf("Parse = %#v, %v", got, ok)
	}
}

// No global registry: two brains in one process may both declare RowRemoved.
func TestAppEventASetReadsOnlyTheEventsItWasHanded(t *testing.T) {
	narrow, err := NewAppEvents(QuantitySet{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := narrow.Parse(context.Background(), uiEvent(t, "row_removed", map[string]any{"item_id": "li3"})); ok {
		t.Fatal("parsed an event it was not handed")
	}
	if narrow.Len() != 1 {
		t.Fatalf("Len = %d", narrow.Len())
	}
	var names []string
	for e := range testEvents(t).All() {
		names = append(names, reflect.TypeOf(e).Name())
	}
	if !slices.Equal(names, []string{"QuantitySet", "RowRemoved", "OrderConfirmed"}) {
		t.Fatalf("All = %v", names)
	}
}

type RowRemovedToo struct {
	ItemID string `json:"item_id"`
}

func (*RowRemovedToo) EventName() string { return "row_removed" }

func TestAppEventTwoEventsAnsweringToOneNameIsAnError(t *testing.T) {
	_, err := NewAppEvents(RowRemoved{}, RowRemovedToo{})
	want := "voqalize: two events answer to 'row_removed': RowRemoved and RowRemovedToo. Pin one with an EventName method."
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v", err)
	}
	if _, err := NewAppEvents(QuantitySet{}, 7); err == nil || !strings.Contains(err.Error(), "struct or a pointer to one") {
		t.Fatalf("err = %v", err)
	}
}

// Python's alias: the json tag is the one wire name.
func TestAppEventTheJSONTagIsTheWireKey(t *testing.T) {
	got, ok := testEvents(t).Parse(context.Background(), uiEvent(t, "confirmed", map[string]any{"totalPaise": 4200}))
	if !ok || got != (OrderConfirmed{TotalPaise: 4200}) {
		t.Fatalf("Parse = %#v, %v", got, ok)
	}
}

// Fields promoted from an embedded struct are the event's own.
func TestAppEventEmbeddedFields(t *testing.T) {
	type Item struct {
		ItemID string `json:"item_id"`
	}
	type ItemOpened struct {
		Item
		Tab string `json:"tab"`
	}
	ev, err := NewAppEvents(ItemOpened{})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := ev.Parse(context.Background(), uiEvent(t, "item_opened", map[string]any{"item_id": "li3", "tab": "specs"}))
	if !ok || got != (ItemOpened{Item: Item{ItemID: "li3"}, Tab: "specs"}) {
		t.Fatalf("Parse = %#v, %v", got, ok)
	}
	if _, ok := ev.Parse(context.Background(), uiEvent(t, "item_opened", map[string]any{"tab": "specs"})); ok {
		t.Fatal("a promoted required field may not be left out")
	}
}

// Every line Parse logs carries the session of the ctx it is given (the
// hook's), session_id and agent_id both, as Python's parse logs inside the
// session's session_context.
func TestAppEventLogLinesCarryTheSession(t *testing.T) {
	clientMessageWarned.Store(false)
	t.Cleanup(func() { clientMessageWarned.Store(false) })
	logs := captureIdentityLogs(t)
	ctx := WithSession(context.Background(), "sess-1", "agent-1")
	ev := testEvents(t)
	ev.Parse(ctx, uiEvent(t, "never_heard_of_it", map[string]any{}))
	ev.Parse(ctx, clientMessage(t, "never_heard_of_it_either", map[string]any{}))
	ev.Parse(ctx, uiEvent(t, "quantity_set", map[string]any{"item_id": 3}))
	ev.Parse(ctx, clientMessage(t, "quantity_set", map[string]any{"item_id": "li3", "quantity": 5}))
	for _, prefix := range []string{
		"voqalize: no app event answers to this name", // ui-event: a warning
		"voqalize: app event did not fit",
		"'quantity_set' arrived on the deprecated 'client-message' envelope",
	} {
		line := logLine(t, logs, prefix)
		if line["session_id"] != "sess-1" || line["agent_id"] != "agent-1" {
			t.Errorf("%q: session_id %v, agent_id %v", prefix, line["session_id"], line["agent_id"])
		}
	}
	if n := strings.Count(logs.String(), `"session_id": "sess-1", "agent_id": "agent-1"`); n != 4 {
		t.Errorf("%d of 4 lines carry the session (the client-message debug line too):\n%s", n, logs)
	}
}
