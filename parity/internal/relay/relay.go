// Package relay is a WebSocket relay between a conformance driver and a
// brain. It forwards every message both ways byte for byte, and close frames
// with their code and reason, and records each message (decoded with the
// SDK's wire codec) as a calltrace.Event. See parity/CONTRACT.md, "Layer 4".
package relay

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/voqalize/voqalize-go/parity/internal/calltrace"
)

// maxMessage is the read limit on both legs (the SDKs' own is lower).
const maxMessage = 64 << 20

// Relay serves the driver's side and dials Upstream (the brain's ws:// base
// URL) once per connection, with the same path, query and Authorization
// header.
type Relay struct {
	upstream *url.URL
	out      io.Writer

	mu    sync.Mutex // guards out, conns
	conns int

	srv *http.Server
	ln  net.Listener
	wg  sync.WaitGroup
}

// New returns a relay to upstream that writes the trace, one JSON event per
// line, to out.
func New(upstream string, out io.Writer) (*Relay, error) {
	u, err := url.Parse(upstream)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return nil, fmt.Errorf("relay: upstream %q is not a ws:// or wss:// URL", upstream)
	}
	return &Relay{upstream: u, out: out}, nil
}

// Start listens on addr ("127.0.0.1:0" for an ephemeral port) and returns
// the URL a driver dials.
func (r *Relay) Start(addr string) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	r.ln = ln
	r.srv = &http.Server{Handler: http.HandlerFunc(r.serve)}
	go func() { _ = r.srv.Serve(ln) }()
	return "ws://" + ln.Addr().String(), nil
}

// Close stops accepting, closes open connections, and waits for every
// connection's recording to finish.
func (r *Relay) Close() error {
	var err error
	if r.srv != nil {
		err = r.srv.Close()
	}
	r.wg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

// Connections returns how many connections the relay has accepted.
func (r *Relay) Connections() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conns
}

// conn is one relayed connection's recorder.
type conn struct {
	r     *Relay
	n     int
	start time.Time

	mu       sync.Mutex
	seq      int
	closedBy string // the side whose close frame (or drop) ended the connection
}

func (c *conn) record(e calltrace.Event) {
	c.mu.Lock()
	c.seq++
	e.Conn, e.Seq = c.n, c.seq
	e.TMs = float64(time.Since(c.start).Microseconds()) / 1000
	b, err := json.Marshal(e)
	if err != nil {
		b, _ = json.Marshal(calltrace.Event{Conn: c.n, Seq: c.seq, Kind: e.Kind, Dir: e.Dir, Note: "relay: unencodable event: " + err.Error()})
	}
	c.mu.Unlock()
	c.r.mu.Lock()
	_, _ = c.r.out.Write(append(b, '\n'))
	c.r.mu.Unlock()
}

func (r *Relay) serve(w http.ResponseWriter, req *http.Request) {
	r.wg.Add(1)
	defer r.wg.Done()
	r.mu.Lock()
	r.conns++
	c := &conn{r: r, n: r.conns, start: time.Now()}
	r.mu.Unlock()

	query := map[string]string{}
	for k, v := range req.URL.Query() {
		query[k] = strings.Join(v, ",")
	}
	authz := req.Header.Get("Authorization")
	c.record(calltrace.Event{Kind: calltrace.KindOpen, Dir: calltrace.DriverToBrain, Path: req.URL.Path, Query: query, Auth: calltrace.ParseAuth(authz)})

	// Dial the brain first, so a refused upgrade reaches the driver as the
	// same HTTP status.
	up := *r.upstream
	up.Path = strings.TrimSuffix(up.Path, "/") + req.URL.Path
	up.RawQuery = req.URL.RawQuery
	var hdr http.Header
	if authz != "" {
		hdr = http.Header{"Authorization": {authz}}
	}
	ctx := req.Context()
	brain, resp, err := websocket.Dial(ctx, up.String(), &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		status := http.StatusBadGateway
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			status = resp.StatusCode
		}
		c.record(calltrace.Event{Kind: calltrace.KindRejected, Dir: calltrace.BrainToDriver, Status: status, Note: err.Error()})
		http.Error(w, http.StatusText(status), status)
		return
	}
	driver, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		brain.CloseNow()
		c.record(calltrace.Event{Kind: calltrace.KindDrop, Dir: calltrace.DriverToBrain, Note: "relay: accept: " + err.Error()})
		return
	}
	brain.SetReadLimit(maxMessage)
	driver.SetReadLimit(maxMessage)

	// The connection's context outlives the request's (hijacked) context
	// only through the relay's own Close.
	ctx = context.WithoutCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); c.pump(ctx, calltrace.DriverToBrain, driver, brain) }()
	go func() { defer wg.Done(); c.pump(ctx, calltrace.BrainToDriver, brain, driver) }()
	wg.Wait()
}

// pump forwards from src to dst until src ends, recording each message as
// dir. The first side to end (close frame or drop) ends the other the same
// way; the second side's end is the echo and is not recorded.
func (c *conn) pump(ctx context.Context, dir string, src, dst *websocket.Conn) {
	for {
		typ, b, err := src.Read(ctx)
		if err != nil {
			c.end(dir, src, dst, err)
			return
		}
		werr := dst.Write(ctx, typ, b)
		e := calltrace.Event{Kind: calltrace.KindFrame, Dir: dir}
		if typ == websocket.MessageText {
			e.Kind, e.Text = calltrace.KindText, string(b)
		} else {
			e.Frame, e.Fields, e.Error = calltrace.Decode(b)
			if e.Frame == "(unknown)" || e.Frame == "(undecodable)" {
				e.Hex = hex.EncodeToString(b)
			}
		}
		if werr != nil {
			e.Note = "relay: not delivered: " + werr.Error()
		}
		c.record(e)
	}
}

func (c *conn) end(dir string, src, dst *websocket.Conn, err error) {
	c.mu.Lock()
	first := c.closedBy == ""
	if first {
		c.closedBy = dir
	}
	c.mu.Unlock()
	if !first {
		return
	}
	code := websocket.CloseStatus(err)
	var ce websocket.CloseError
	if code == -1 || !errors.As(err, &ce) {
		c.record(calltrace.Event{Kind: calltrace.KindDrop, Dir: dir, Note: err.Error()})
		dst.CloseNow()
		return
	}
	e := calltrace.Event{Kind: calltrace.KindClose, Dir: dir, Code: ptr(int(ce.Code)), Reason: ce.Reason}
	sendCode := ce.Code
	switch ce.Code {
	case websocket.StatusNoStatusRcvd, websocket.StatusAbnormalClosure, websocket.StatusTLSHandshake:
		// Codes a close frame cannot carry: forward a normal closure.
		sendCode = websocket.StatusNormalClosure
		e.Note = fmt.Sprintf("relay: forwarded as %d", int(sendCode))
	}
	c.record(e)
	_ = dst.Close(sendCode, ce.Reason)
	src.CloseNow()
}

func ptr[T any](v T) *T { return &v }
