package conformance

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/voqalize/voqalize-go/internal/brainjwt"
	"github.com/voqalize/voqalize-go/internal/clock"
)

// conformanceAccount is the organization_id the kit's tokens name, mirroring
// production's claims (Python's CONFORMANCE_ACCOUNT).
const conformanceAccount = "organization_conformance"

// maxMessage is the largest message the driver reads: Python websockets'
// default max_size (1 MiB).
const maxMessage = 1 << 20

// withSessionID returns brainURL with session_id set, replacing any it had,
// the way Voqalize dials it (Python's with_session_id: the other query
// parameters keep their order, blank values included).
func withSessionID(brainURL, sessionID string) string {
	u, err := url.Parse(brainURL)
	if err != nil {
		return brainURL + "?" + url.Values{"session_id": {sessionID}}.Encode()
	}
	var parts []string
	if u.RawQuery != "" {
		for _, kv := range strings.Split(u.RawQuery, "&") {
			if kv == "" {
				continue
			}
			k, v, _ := strings.Cut(kv, "=")
			key, err1 := url.QueryUnescape(k)
			val, err2 := url.QueryUnescape(v)
			if err1 != nil || err2 != nil {
				key, val = k, v
			}
			if key == "session_id" {
				continue
			}
			parts = append(parts, pyQuotePlus(key)+"="+pyQuotePlus(val))
		}
	}
	parts = append(parts, "session_id="+pyQuotePlus(sessionID))
	u.RawQuery = strings.Join(parts, "&")
	u.ForceQuery = false
	return u.String()
}

// pyQuotePlus is Python's urllib.parse.quote_plus (urlencode's quoting):
// letters, digits and "_.-~" stay, a space is "+", the rest %XX.
func pyQuotePlus(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', strings.IndexByte("_.-~", c) >= 0:
			b.WriteByte(c)
		case c == ' ':
			b.WriteByte('+')
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// DirectConnection is a single-session voice→brain WebSocket, dialled the way
// Voqalize dials it: the brain's own URL with session_id added as a query
// parameter, an "Authorization: Bearer <token>" header, and one protobuf
// envelope per binary message. It does no retry or backoff: the driver wants
// explicit control over the socket's lifecycle.
type DirectConnection struct {
	_ struct{}

	url   string
	token string

	mu sync.Mutex
	ws *websocket.Conn
	// The close frames seen, for CloseCode and for the error a send after
	// the close returns (worded as Python websockets' ConnectionClosed).
	rcvd, sent         *websocket.CloseError
	rcvdThenSent, done bool
	// readErr is the error that ended the pump when it was no close.
	readErr error

	// The pump reads the socket in the background, as Python websockets
	// does, into msgs (closed when the socket is done). So a close frame is
	// seen as soon as it arrives, even while earlier messages wait to be
	// received: from then on a send fails, as in Python, and RecvPayload
	// still returns the messages that came before it.
	msgs chan []byte
	stop chan struct{}
}

// recvQueue is how many received messages wait before the pump stops
// reading: Python websockets' default max_queue.
const recvQueue = 16

// NewDirectConnection prepares (does not dial) a connection to brainURL for
// sessionID. token "" sends no Authorization header.
func NewDirectConnection(brainURL, sessionID, token string) *DirectConnection {
	return &DirectConnection{url: withSessionID(brainURL, sessionID), token: token}
}

// URL returns the URL dialled: brainURL with session_id set (replacing any
// session_id it had).
func (c *DirectConnection) URL() string {
	return c.url
}

// Connect dials the brain.
func (c *DirectConnection) Connect(ctx context.Context) error {
	var hdr http.Header
	if c.token != "" {
		hdr = http.Header{"Authorization": {"Bearer " + c.token}}
	}
	ws, resp, err := websocket.Dial(ctx, c.url, &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		return dialError(c.url, resp, err)
	}
	ws.SetReadLimit(maxMessage)
	msgs, stop := make(chan []byte, recvQueue), make(chan struct{})
	c.mu.Lock()
	c.ws, c.msgs, c.stop = ws, msgs, stop
	c.mu.Unlock()
	go c.pump(ws, msgs, stop)
	return nil
}

// pump reads every message into msgs until the socket is done, then records
// how it ended and closes msgs.
func (c *DirectConnection) pump(ws *websocket.Conn, msgs chan<- []byte, stop <-chan struct{}) {
	defer close(msgs)
	for {
		typ, data, err := ws.Read(context.Background())
		if err != nil {
			c.readEnded(err)
			return
		}
		if typ == websocket.MessageText {
			data = []byte{}
		}
		select {
		case msgs <- data:
		case <-stop:
			return
		}
	}
}

// readEnded records the end of the read side: the close frame received, and
// the one the client echoes.
func (c *DirectConnection) readEnded(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		return
	}
	c.done = true
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		c.rcvd = &ce
		if c.sent == nil {
			// The client echoes the peer's close frame.
			c.sent = &ce
			c.rcvdThenSent = true
		}
		return
	}
	c.readErr = err
}

// dialError words a failed dial the way Python's websockets client reports
// it, so a report reads the same from either kit.
func dialError(rawURL string, resp *http.Response, err error) error {
	if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
		return &pyError{"InvalidStatus", fmt.Sprintf("server rejected WebSocket connection: HTTP %d", resp.StatusCode)}
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && errno == syscall.ECONNREFUSED {
		if u, perr := url.Parse(rawURL); perr == nil {
			host, port := u.Hostname(), u.Port()
			if port == "" {
				port = "80"
				if u.Scheme == "wss" {
					port = "443"
				}
			}
			if ip := net.ParseIP(host); ip != nil {
				addr := fmt.Sprintf("('%s', %s)", host, port)
				if ip.To4() == nil {
					addr = fmt.Sprintf("('%s', %s, 0, 0)", host, port)
				}
				return &pyError{"ConnectionRefusedError", fmt.Sprintf("[Errno %d] Connect call failed %s", int(errno), addr)}
			}
		}
	}
	return err
}

func (c *DirectConnection) conn() *websocket.Conn {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ws
}

// SendPayload sends one binary message. Once the brain's close frame has
// arrived (or the socket is otherwise done) it fails with Python websockets'
// ConnectionClosed wording, even if messages sent before the close are still
// waiting to be received.
func (c *DirectConnection) SendPayload(ctx context.Context, payload []byte) error {
	ws := c.conn()
	if ws == nil {
		return errors.New("conformance: connect() first")
	}
	if closed := c.closedError(); closed != nil {
		return closed
	}
	if err := ws.Write(ctx, websocket.MessageBinary, payload); err != nil {
		if closed := c.closedError(); closed != nil {
			return closed
		}
		return err
	}
	return nil
}

// RecvPayload receives one message's bytes; a text message reads as empty.
// Messages that arrived before the close are returned first; then it returns
// an error, and CloseCode says how the socket closed (for example 4000 for an
// auth rejection).
func (c *DirectConnection) RecvPayload(ctx context.Context) ([]byte, error) {
	c.mu.Lock()
	msgs := c.msgs
	c.mu.Unlock()
	if msgs == nil {
		return nil, errors.New("conformance: connect() first")
	}
	select {
	case data, ok := <-msgs:
		if ok {
			return data, nil
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if closed := c.closedError(); closed != nil {
		return nil, closed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.readErr != nil {
		return nil, c.readErr
	}
	return nil, errors.New("conformance: connection closed")
}

// Close closes the socket (normal closure).
func (c *DirectConnection) Close() error {
	c.mu.Lock()
	ws, stop := c.ws, c.stop
	if ws != nil && c.sent == nil && c.rcvd == nil {
		c.sent = &websocket.CloseError{Code: websocket.StatusNormalClosure}
	}
	c.stop = nil
	c.mu.Unlock()
	if ws == nil {
		return nil
	}
	if stop != nil {
		close(stop)
	}
	// Closing an already-closed socket is not an error, as in Python.
	_ = ws.Close(websocket.StatusNormalClosure, "")
	return nil
}

// CloseCode returns the close code the brain closed the socket with, or 0
// while it is open or when it closed without one (Python's None).
func (c *DirectConnection) CloseCode() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rcvd == nil {
		return 0
	}
	return int(c.rcvd.Code)
}

// closedError is the error Python websockets raises for an operation on a
// closed connection: ConnectionClosedOK when both sides closed with 1000 or
// 1001 (or no status), ConnectionClosedError otherwise. nil while open.
func (c *DirectConnection) closedError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.done && c.sent == nil {
		return nil
	}
	var msg string
	switch {
	case c.rcvd == nil && c.sent == nil:
		msg = "no close frame received or sent"
	case c.rcvd == nil:
		msg = fmt.Sprintf("sent %s; no close frame received", closeText(c.sent))
	case c.sent == nil:
		msg = fmt.Sprintf("received %s; no close frame sent", closeText(c.rcvd))
	case c.rcvdThenSent:
		msg = fmt.Sprintf("received %s; then sent %s", closeText(c.rcvd), closeText(c.sent))
	default:
		msg = fmt.Sprintf("sent %s; then received %s", closeText(c.sent), closeText(c.rcvd))
	}
	class := "ConnectionClosedError"
	if c.rcvd != nil && c.sent != nil && okClose(c.rcvd.Code) && okClose(c.sent.Code) {
		class = "ConnectionClosedOK"
	}
	return &pyError{class, msg}
}

func okClose(code websocket.StatusCode) bool {
	return code == 1000 || code == 1001 || code == 1005
}

// closeText is str(websockets.frames.Close): "4000 (private use) reason".
func closeText(ce *websocket.CloseError) string {
	code := int(ce.Code)
	var explanation string
	switch {
	case code >= 3000 && code < 4000:
		explanation = "registered"
	case code >= 4000 && code < 5000:
		explanation = "private use"
	default:
		explanation = map[int]string{
			1000: "OK", 1001: "going away", 1002: "protocol error", 1003: "unsupported data",
			1005: "no status received [internal]", 1006: "abnormal closure [internal]",
			1007: "invalid frame payload data", 1008: "policy violation", 1009: "message too big",
			1010: "mandatory extension", 1011: "internal error", 1012: "service restart",
			1013: "try again later", 1014: "bad gateway", 1015: "TLS handshake failure [internal]",
		}[code]
		if explanation == "" {
			explanation = "unknown"
		}
	}
	s := fmt.Sprintf("%d (%s)", code, explanation)
	if ce.Reason != "" {
		s += " " + ce.Reason
	}
	return s
}

// ─── The RS256 brain token Voqalize presents ─────────────────────────────────

// Keypair is an RSA keypair for a conformance run: sign with PrivatePEM,
// configure the brain under test to verify against PublicPEM.
type Keypair struct {
	// PrivatePEM is the PKCS#8 private key, PEM.
	PrivatePEM []byte
	// PublicPEM is the SubjectPublicKeyInfo public key, PEM.
	PublicPEM string
}

// GenerateKeypair returns a fresh 2048-bit RSA keypair.
func GenerateKeypair() (Keypair, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return Keypair{}, err
	}
	priv, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return Keypair{}, err
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return Keypair{}, err
	}
	return Keypair{
		PrivatePEM: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv}),
		PublicPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub})),
	}, nil
}

// MintVoqalizeToken mints the short-lived RS256 token Voqalize presents on a
// brain connection, claim for claim: iss "pygato", aud "brain", sub sessionID,
// kind "pygato", agent_id, a placeholder organization_id, iat and exp, with
// the signing key's kid in the header. ttl 0 means 60 s. A brain that accepts
// this token accepts production's.
func MintVoqalizeToken(privateKeyPEM []byte, sessionID, agentID string, ttl time.Duration) (string, error) {
	if ttl == 0 {
		ttl = 60 * time.Second
	}
	return mint(privateKeyPEM, sessionID, agentID, ttl, clock.Real)
}

func mint(privateKeyPEM []byte, sessionID, agentID string, ttl time.Duration, clk clock.Clock) (string, error) {
	return brainjwt.Mint(privateKeyPEM, brainjwt.Claims{
		SessionID:      sessionID,
		AgentID:        agentID,
		OrganizationID: conformanceAccount,
		TTL:            ttl,
		Now:            clk.Now(),
	})
}
