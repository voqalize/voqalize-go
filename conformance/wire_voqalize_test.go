package conformance

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

// wsServer serves one WebSocket per request with handle.
func wsServer(t *testing.T, handle func(r *http.Request, c *websocket.Conn)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		handle(r, c)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func TestDirectConnectionRoundTrip(t *testing.T) {
	got := make(chan *http.Request, 1)
	url := wsServer(t, func(r *http.Request, c *websocket.Conn) {
		got <- r
		ctx := context.Background()
		typ, data, err := c.Read(ctx)
		if err != nil || typ != websocket.MessageBinary {
			return
		}
		_ = c.Write(ctx, websocket.MessageText, []byte("text is skipped"))
		_ = c.Write(ctx, websocket.MessageBinary, append([]byte("echo:"), data...))
		_ = c.Close(4000, "unauthorized")
	})
	conn := NewDirectConnection(url+"/brain?x=1", "conf-abc", "tok")
	if err := conn.Connect(bg); err != nil {
		t.Fatal(err)
	}
	r := <-got
	if r.URL.Path != "/brain" || r.URL.RawQuery != "x=1&session_id=conf-abc" || r.Header.Get("Authorization") != "Bearer tok" {
		t.Fatalf("request %s %s %q", r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"))
	}
	if err := conn.SendPayload(bg, []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	if p, err := conn.RecvPayload(bg); err != nil || len(p) != 0 {
		t.Fatalf("text message read as %q, %v", p, err)
	}
	if p, err := conn.RecvPayload(bg); err != nil || string(p) != "echo:\x01\x02" {
		t.Fatalf("binary %q, %v", p, err)
	}
	if conn.CloseCode() != 0 {
		t.Fatal("close code before close")
	}
	_, err := conn.RecvPayload(bg)
	if err == nil || conn.CloseCode() != 4000 {
		t.Fatalf("err %v code %d", err, conn.CloseCode())
	}
	if got := errorText(err); got != "ConnectionClosedError: received 4000 (private use) unauthorized; then sent 4000 (private use) unauthorized" {
		t.Fatalf("recv after close: %s", got)
	}
	err = conn.SendPayload(bg, []byte{1})
	if got := errorText(err); got != "ConnectionClosedError: received 4000 (private use) unauthorized; then sent 4000 (private use) unauthorized" {
		t.Fatalf("send after close: %s", got)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDirectConnectionNoToken(t *testing.T) {
	got := make(chan *http.Request, 1)
	url := wsServer(t, func(r *http.Request, c *websocket.Conn) {
		got <- r
		_ = c.Close(websocket.StatusNormalClosure, "")
	})
	conn := NewDirectConnection(url, "s", "")
	if err := conn.Connect(bg); err != nil {
		t.Fatal(err)
	}
	if h, ok := (<-got).Header["Authorization"]; ok {
		t.Fatalf("Authorization %q sent", h)
	}
	if _, err := conn.RecvPayload(bg); conn.CloseCode() != 1000 || errorText(err) != "ConnectionClosedOK: received 1000 (OK); then sent 1000 (OK)" {
		t.Fatalf("code %d err %s", conn.CloseCode(), errorText(err))
	}
}

func TestDirectConnectionDialErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer srv.Close()
	err := NewDirectConnection("ws"+strings.TrimPrefix(srv.URL, "http"), "s", "").Connect(bg)
	if got := errorText(err); got != "InvalidStatus: server rejected WebSocket connection: HTTP 403" {
		t.Fatalf("403: %s", got)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	ln.Close()
	err = NewDirectConnection("ws://"+addr.String(), "s", "").Connect(bg)
	want := "ConnectionRefusedError: [Errno 111] Connect call failed ('127.0.0.1', " + strconv.Itoa(addr.Port) + ")"
	if got := errorText(err); got != want {
		t.Fatalf("refused: %s, want %s", got, want)
	}
}

func TestGenerateKeypair(t *testing.T) {
	kp, err := GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	priv, _ := pem.Decode(kp.PrivatePEM)
	pub, _ := pem.Decode([]byte(kp.PublicPEM))
	if priv == nil || priv.Type != "PRIVATE KEY" || pub == nil || pub.Type != "PUBLIC KEY" {
		t.Fatal("bad PEM blocks")
	}
	if _, err := x509.ParsePKCS8PrivateKey(priv.Bytes); err != nil {
		t.Fatal(err)
	}
	if _, err := x509.ParsePKIXPublicKey(pub.Bytes); err != nil {
		t.Fatal(err)
	}
}

func TestNewBrainServerNeedsKeys(t *testing.T) {
	if _, err := NewBrainServer(NewConformanceBrain, BrainServerOptions{}); err == nil ||
		err.Error() != "brain_server: pass public_keys= (see generate_keypair) or allow_unverified=True" {
		t.Fatalf("err %v", err)
	}
}
