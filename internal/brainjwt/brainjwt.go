// Package brainjwt is the brain-connection token, both halves: the check
// voqalize.VerifyToken makes and the token conformance.MintVoqalizeToken
// signs, so the two cannot drift. Voqalize presents an RS256 JWT on every
// brain connection: iss "pygato", aud "brain", sub = the session id, exp, plus
// agent_id (and organization_id, kind); the header names the signing key as
// kid.
package brainjwt

import "time"

// The fixed claims.
const (
	Issuer   = "pygato" // iss, and kind
	Audience = "brain"  // aud: a wire constant, not per-agent
)

// KeyID is the kid Voqalize stamps on a token signed with this public key's
// private half: the first 16 hex characters of the SHA-256 of the key's DER
// SubjectPublicKeyInfo. It returns "" for a PEM that does not parse (such a
// key never matches a kid).
func KeyID(publicPEM string) string {
	panic("voqalize: not implemented")
}

// Claims are what Mint signs beyond the fixed ones.
type Claims struct {
	SessionID      string // sub
	AgentID        string // agent_id
	OrganizationID string // organization_id
	TTL            time.Duration
	Now            time.Time // iat; exp = Now + TTL
}

// Mint signs a token as Voqalize does, with the kid header, using a PKCS#8 (or
// PKCS#1) PEM RSA private key.
func Mint(privateKeyPEM []byte, c Claims) (string, error) {
	panic("voqalize: not implemented")
}

// Verify checks token (a bare JWT, or "Bearer <jwt>" in any case) against
// publicKeys, trying the key its kid names first and then the rest in order:
// RS256 signature, iss, aud, exp (required), and sub == sessionID. It returns
// the claims, or an error saying why not.
func Verify(token, sessionID string, publicKeys []string, now time.Time) (map[string]any, error) {
	panic("voqalize: not implemented")
}
