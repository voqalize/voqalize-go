package wire

// Ports of the Python SDK's tests/wire/test_wire_framing.py and
// test_wire_auth_rejected.py, plus the multiplexed framing and the error
// values. Reconnect, backoff and close-code handling are tested where they
// live, in internal/transport.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func wsServer(t *testing.T, handle func(ws *websocket.Conn)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		handle(ws)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func refusingServer(t *testing.T, status int) (url string, attempts func() int) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
		http.Error(w, "no", status)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/agent", func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
}

func testCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// test_send_writes_the_payload_and_nothing_else
func TestWireSendWritesThePayloadAndNothingElse(t *testing.T) {
	got := make(chan []byte, 4)
	url := wsServer(t, func(ws *websocket.Conn) {
		for {
			_, data, err := ws.Read(context.Background())
			if err != nil {
				close(got)
				return
			}
			got <- data
		}
	})
	w := NewWire(WireConfig{URL: url}, nil)
	ctx := testCtx(t)
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range [][]byte{[]byte("abc"), {0, 1, 2}} {
		if err := w.Send(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var all []string
	for m := range got {
		all = append(all, string(m))
	}
	if strings.Join(all, "|") != "abc|\x00\x01\x02" {
		t.Fatalf("server got %q", all)
	}
}

// test_recv_returns_the_payload_verbatim, test_a_text_message_is_an_error,
// and an empty message is an error.
func TestWireRecv(t *testing.T) {
	url := wsServer(t, func(ws *websocket.Conn) {
		ctx := context.Background()
		_ = ws.Write(ctx, websocket.MessageBinary, []byte("hello"))
		_ = ws.Write(ctx, websocket.MessageBinary, []byte{0xff, 0xfe})
		_ = ws.Write(ctx, websocket.MessageText, []byte("hello"))
		_ = ws.Write(ctx, websocket.MessageBinary, []byte{})
		_ = ws.Write(ctx, websocket.MessageBinary, []byte("after"))
		_, _, _ = ws.Read(ctx)
	})
	w := NewWire(WireConfig{URL: url}, nil)
	defer w.Close()
	ctx := testCtx(t)
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"hello", "\xff\xfe", "err:TEXT", "err:empty", "after"} {
		got, err := w.Recv(ctx)
		switch {
		case strings.HasPrefix(want, "err:"):
			if err == nil || !strings.Contains(err.Error(), strings.TrimPrefix(want, "err:")) {
				t.Fatalf("Recv = %q, %v; want an error naming %s", got, err, want[4:])
			}
		case err != nil || string(got) != want:
			t.Fatalf("Recv = %q, %v; want %q", got, err, want)
		}
	}
}

// The multiplexed leg prefixes and strips the 16-byte session id; a message
// shorter than the prefix is an error.
func TestMultiplexedWireFraming(t *testing.T) {
	got := make(chan []byte, 1)
	url := wsServer(t, func(ws *websocket.Conn) {
		ctx := context.Background()
		_, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		got <- data
		_ = ws.Write(ctx, websocket.MessageBinary, []byte("short"))
		_ = ws.Write(ctx, websocket.MessageBinary, append([]byte("0123456789abcdef"), "pay"...))
		_ = ws.Write(ctx, websocket.MessageBinary, []byte("0123456789abcdef"))
		_, _, _ = ws.Read(ctx)
	})
	w := NewMultiplexedWire(WireConfig{URL: url}, nil)
	defer w.Close()
	ctx := testCtx(t)
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	sid := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	if err := w.Send(ctx, sid, []byte("payload")); err != nil {
		t.Fatal(err)
	}
	if m := <-got; string(m) != string(sid[:])+"payload" {
		t.Fatalf("server got %q", m)
	}
	if _, _, err := w.Recv(ctx); err == nil || err.Error() != "multiplexed wire received short message (5 bytes); need at least 16" {
		t.Fatalf("short message: %v", err)
	}
	gotSID, payload, err := w.Recv(ctx)
	if err != nil || string(gotSID[:]) != "0123456789abcdef" || string(payload) != "pay" {
		t.Fatalf("Recv = %q, %q, %v", gotSID, payload, err)
	}
	gotSID, payload, err = w.Recv(ctx)
	if err != nil || string(gotSID[:]) != "0123456789abcdef" || len(payload) != 0 {
		t.Fatalf("prefix only: Recv = %q, %q, %v", gotSID, payload, err)
	}
}

// test_start_raises_instead_of_retrying
func TestStartRaisesAuthRejectedInsteadOfRetrying(t *testing.T) {
	for _, status := range []int{401, 403} {
		url, attempts := refusingServer(t, status)
		w := NewMultiplexedWire(WireConfig{URL: url, Headers: map[string]string{"Authorization": "Bearer sk_wrong"}}, nil)
		err := w.Start(testCtx(t))
		var ar *AuthRejected
		if !errors.As(err, &ar) {
			t.Fatalf("%d: Start = %v, want *AuthRejected", status, err)
		}
		if ar.Status != status || ar.Code != status || ar.Reason != "" {
			t.Fatalf("%d: %+v", status, ar)
		}
		msg := err.Error()
		if !strings.Contains(msg, fmt.Sprintf("HTTP %d", status)) || !strings.Contains(msg, "sk_") {
			t.Fatalf("%d: message %q must name the status and sk_", status, msg)
		}
		// Callers that catch PermanentClose keep working.
		var pc *PermanentClose
		if !errors.As(err, &pc) || pc.Code != status {
			t.Fatalf("%d: errors.As PermanentClose = %v", status, pc)
		}
		if attempts() != 1 {
			t.Fatalf("%d: %d attempts", status, attempts())
		}
		_ = w.Close()
	}
}

func TestErrorTexts(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&PermanentClose{Code: 4000}, "wire permanently closed: code=4000 reason=''"},
		{&PermanentClose{Code: 4000, Reason: "no_agent"}, "wire permanently closed: code=4000 reason='no_agent'"},
		{&AuthRejected{Code: 401, Status: 401}, "Cortex refused the connection: HTTP 401. The API key is missing, " +
			"revoked, or is not an sk_ secret key for this agent — check VOQAL_API_KEY against the key shown in the console."},
		{ErrWireClosed, "Wire was closed by caller"},
	} {
		if got := tc.err.Error(); got != tc.want {
			t.Errorf("got %q\nwant %q", got, tc.want)
		}
	}
}

// After Close, Start, Send and Recv return ErrWireClosed.
func TestWireClosed(t *testing.T) {
	url := wsServer(t, func(ws *websocket.Conn) { _, _, _ = ws.Read(context.Background()) })
	w := NewWire(WireConfig{URL: url}, nil)
	ctx := testCtx(t)
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	if err := w.Send(ctx, []byte("x")); !errors.Is(err, ErrWireClosed) {
		t.Fatalf("Send = %v", err)
	}
	if _, err := w.Recv(ctx); !errors.Is(err, ErrWireClosed) {
		t.Fatalf("Recv = %v", err)
	}
	if err := w.Start(ctx); !errors.Is(err, ErrWireClosed) {
		t.Fatalf("Start = %v", err)
	}
}

// Zero WireConfig values are Python's defaults; a negative InitialBackoff,
// MaxBackoff or BackoffJitter is zero, as Python takes an explicit 0.0.
func TestWireConfigDefaults(t *testing.T) {
	tc := transportConfig(WireConfig{URL: "ws://x"}, nil)
	if tc.InitialBackoff != 100*time.Millisecond || tc.MaxBackoff != 60*time.Second ||
		tc.BackoffMultiplier != 2 || tc.BackoffJitter != 0.1 || tc.ConnectTimeout != 10*time.Second {
		t.Fatalf("defaults: %+v", tc)
	}
	tc = transportConfig(WireConfig{URL: "ws://x", BackoffJitter: -1, InitialBackoff: time.Second, MaxBackoff: 5 * time.Second}, nil)
	if tc.BackoffJitter != 0 || tc.InitialBackoff != time.Second || tc.MaxBackoff != 5*time.Second {
		t.Fatalf("explicit: %+v", tc)
	}
	tc = transportConfig(WireConfig{URL: "ws://x", InitialBackoff: -1, MaxBackoff: -1, BackoffJitter: -0.5}, nil)
	if tc.InitialBackoff != 0 || tc.MaxBackoff != 0 || tc.BackoffJitter != 0 {
		t.Fatalf("negative means zero: %+v", tc)
	}
}
