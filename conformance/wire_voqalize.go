package conformance

import (
	"context"
	"time"
)

// DirectConnection is a single-session voice→brain WebSocket, dialled the way
// Voqalize dials it: the brain's own URL with session_id added as a query
// parameter, an "Authorization: Bearer <token>" header, and one protobuf
// envelope per binary message. It does no retry or backoff: the driver wants
// explicit control over the socket's lifecycle.
type DirectConnection struct {
	_ struct{}
}

// NewDirectConnection prepares (does not dial) a connection to brainURL for
// sessionID. token "" sends no Authorization header.
func NewDirectConnection(brainURL, sessionID, token string) *DirectConnection {
	panic("voqalize: not implemented")
}

// URL returns the URL dialled: brainURL with session_id set (replacing any
// session_id it had).
func (c *DirectConnection) URL() string {
	panic("voqalize: not implemented")
}

// Connect dials the brain.
func (c *DirectConnection) Connect(ctx context.Context) error {
	panic("voqalize: not implemented")
}

// SendPayload sends one binary message.
func (c *DirectConnection) SendPayload(ctx context.Context, payload []byte) error {
	panic("voqalize: not implemented")
}

// RecvPayload receives one message's bytes; a text message reads as empty. It
// returns an error once the socket is closed; CloseCode then says how (for
// example 4000 for an auth rejection).
func (c *DirectConnection) RecvPayload(ctx context.Context) ([]byte, error) {
	panic("voqalize: not implemented")
}

// Close closes the socket (normal closure).
func (c *DirectConnection) Close() error {
	panic("voqalize: not implemented")
}

// CloseCode returns the close code the brain closed the socket with, or 0
// while it is open or when it closed without one (Python's None).
func (c *DirectConnection) CloseCode() int {
	panic("voqalize: not implemented")
}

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
	panic("voqalize: not implemented")
}

// MintVoqalizeToken mints the short-lived RS256 token Voqalize presents on a
// brain connection, claim for claim: iss "pygato", aud "brain", sub sessionID,
// kind "pygato", agent_id, a placeholder organization_id, iat and exp, with
// the signing key's kid in the header. ttl 0 means 60 s. A brain that accepts
// this token accepts production's.
func MintVoqalizeToken(privateKeyPEM []byte, sessionID, agentID string, ttl time.Duration) (string, error) {
	panic("voqalize: not implemented")
}
