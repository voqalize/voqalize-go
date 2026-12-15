package voqalize

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// A time.Duration field tagged unit:"ms" travels as Python's whole
// milliseconds, both ways; a wire.JSON keeps any value as Python writes it.

type timed struct {
	Took  time.Duration  `json:"ms" unit:"ms"`
	Lag   *time.Duration `json:"lag_ms,omitzero" unit:"ms"`
	Raw   time.Duration  `json:"raw,omitzero"`
	Extra wire.JSON      `json:"extra,omitzero"`
}

func (timed) EventName() string { return "timed" }

func TestMillisecondFieldsAreReadAsPythonsInts(t *testing.T) {
	set, err := NewAppEvents(timed{})
	if err != nil {
		t.Fatal(err)
	}
	parse := func(payload string) (AppEvent, bool) {
		return set.Parse(context.Background(), RTVIMessage{Type: wire.RTVITypeUIEvent,
			Data: wire.JSON(`{"event": "timed", "payload": ` + payload + `}`)})
	}
	for _, c := range []struct {
		payload string
		want    timed
	}{
		{`{"ms": 1500}`, timed{Took: 1500 * time.Millisecond}},
		{`{"ms": "2_000", "lag_ms": -3}`, timed{Took: 2 * time.Second, Lag: ptrTo(-3 * time.Millisecond)}},
		{`{"ms": 2.0, "lag_ms": null}`, timed{Took: 2 * time.Millisecond}},
		{`{"ms": true, "raw": 7}`, timed{Took: time.Millisecond, Raw: 7}},
		{`{"ms": 9223372036854}`, timed{Took: 9223372036854 * time.Millisecond}},
		{`{"ms": 0, "extra": {"b": NaN, "a": [1.0, Infinity]}}`, timed{Extra: wire.JSON(`{"b": NaN, "a": [1.0, Infinity]}`)}},
	} {
		got, ok := parse(c.payload)
		if !ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %#v", c.payload, got)
		}
	}
	for _, bad := range []string{`{"ms": 1.5}`, `{"ms": null}`, `{"ms": "x"}`, `{"ms": 9223372036855}`, `{"ms": -9223372036855}`, `{}`} {
		if got, ok := parse(bad); ok {
			t.Errorf("%s: %#v", bad, got)
		}
	}
}

func TestMillisecondFieldsAreWrittenAsWholeMilliseconds(t *testing.T) {
	for _, c := range []struct {
		v    timed
		want string
	}{
		{timed{Took: 1999 * time.Microsecond}, `{"ms": 1}`},
		{timed{Took: -1999 * time.Microsecond, Lag: ptrTo(time.Duration(0))}, `{"ms": -1, "lag_ms": 0}`},
		{timed{Took: time.Second, Raw: 5}, `{"ms": 1000, "raw": 5}`},
	} {
		got, err := ActionPayload(c.v)
		if err != nil || string(got) != c.want {
			t.Errorf("%#v: %s %v, want %s", c.v, got, err, c.want)
		}
	}
}

func ptrTo[T any](v T) *T { return &v }
