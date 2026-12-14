package relay

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/voqalize/voqalize-go/parity/internal/calltrace"
	"github.com/voqalize/voqalize-go/wire"
)

// A fake brain: answers each binary message with the same bytes plus one
// SpeechEnd, and closes with 4000 when the query says so; refuses the
// upgrade with 401 when there is no Authorization header.
func fakeBrain(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		if r.URL.Query().Get("close") == "4000" {
			c.Close(4000, "unauthorized")
			return
		}
		ctx := context.Background()
		for {
			typ, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			c.Write(ctx, typ, b)
			end, _ := wire.WireSerializer{}.Serialize(&wire.SpeechEndFrame{SpeechID: 7})
			c.Write(ctx, websocket.MessageBinary, end)
		}
	}))
}

func TestRelay(t *testing.T) {
	brain := fakeBrain(t)
	defer brain.Close()
	var trace bytes.Buffer
	r, err := New("ws"+strings.TrimPrefix(brain.URL, "http"), &trace)
	if err != nil {
		t.Fatal(err)
	}
	url, err := r.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	auth := &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer x.y.z"}}}

	// 1: frames both ways, bytes untouched, then the driver's close.
	c, _, err := websocket.Dial(ctx, url+"/brain?session_id=s1", auth)
	if err != nil {
		t.Fatal(err)
	}
	msg, _ := wire.WireSerializer{}.Serialize(&wire.UserMessageFrame{TurnID: 2, Text: "héllo"})
	odd := []byte{0xff, 0x01}
	for _, b := range [][]byte{msg, odd} {
		if err := c.Write(ctx, websocket.MessageBinary, b); err != nil {
			t.Fatal(err)
		}
		_, echo, err := c.Read(ctx)
		if err != nil || !bytes.Equal(echo, b) {
			t.Fatalf("echo %x, %v; want %x", echo, err, b)
		}
		if _, _, err := c.Read(ctx); err != nil {
			t.Fatal(err)
		}
	}
	c.Close(websocket.StatusNormalClosure, "bye")

	// 2: the brain's close code reaches the driver.
	c2, _, err := websocket.Dial(ctx, url+"/?session_id=s2&close=4000", auth)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c2.Read(ctx)
	if websocket.CloseStatus(err) != 4000 {
		t.Fatalf("close %v, want 4000", err)
	}

	// 3: a refused upgrade reaches the driver as the same status.
	_, resp, err := websocket.Dial(ctx, url+"/?session_id=s3", nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("dial without auth: %v, %v; want HTTP 401", err, resp)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}

	conns, err := calltrace.Read(&trace)
	if err != nil {
		t.Fatal(err)
	}
	if len(conns) != 3 || r.Connections() != 3 {
		t.Fatalf("%d connections traced, %d accepted; want 3", len(conns), r.Connections())
	}
	n := calltrace.Normalize(conns[1], calltrace.Keys{})
	wantDriver := []string{
		`open {"auth":{"error":"illegal base64 data at input byte 0","scheme":"bearer"},"path":"/brain","query":{"session_id":"<session>"}}`,
		`UserMessage {"language":"","text":"héllo","turn_id":2}`,
		`(undecodable) error="wire: envelope parse failed: proto: cannot parse invalid wire-format data" hex=ff01`,
		`close {"code":1000,"reason":"bye"}`,
	}
	wantBrain := []string{
		`UserMessage {"language":"","text":"héllo","turn_id":2}`,
		`SpeechEnd {"speech_id":7}`,
		`(undecodable) error="wire: envelope parse failed: proto: cannot parse invalid wire-format data" hex=ff01`,
		`SpeechEnd {"speech_id":7}`,
	}
	if d := calltrace.Diff("got", n.Driver, "want", wantDriver); d != "" {
		t.Error(d)
	}
	if d := calltrace.Diff("got", n.Brain, "want", wantBrain); d != "" {
		t.Error(d)
	}
	if n := calltrace.Normalize(conns[2], calltrace.Keys{}); len(n.Brain) != 1 || n.Brain[0] != `close {"code":4000,"reason":"unauthorized"}` {
		t.Errorf("conn 2 brain: %q", n.Brain)
	}
	if n := calltrace.Normalize(conns[3], calltrace.Keys{}); len(n.Brain) != 1 || n.Brain[0] != "rejected 401" {
		t.Errorf("conn 3 brain: %q", n.Brain)
	}
}
