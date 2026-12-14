package voqalize

import (
	"fmt"
	"time"

	"github.com/voqalize/voqalize-go/internal/brainjwt"
)

// BrainAudience is the audience every brain-connection token carries: a wire
// constant, not a per-agent one. Every brain checks aud against it.
const BrainAudience = "brain"

// VerifyToken verifies Voqalize's RS256 brain-connection token against
// publicKeys (PEM; nil means the embedded keys, PublicKeys()) and returns its
// claims.
//
// Every brain verifies the same token the same way: the signature, iss
// "pygato", aud BrainAudience, an unexpired exp, and sub == sessionID (the
// token is scoped to exactly one session). The key the token's kid names is
// tried first, then the others. token may be a bare JWT or an "Authorization:
// Bearer <jwt>" header value. On failure it returns a nil map and an error
// wrapping ErrSessionRejected. Deciding whether to serve the claims' agent_id
// is the caller's (RunSession does it with ExpectAgent).
//
// It accepts what the Python SDK's verify_token accepts (PyJWT, no leeway):
// iat and nbf, when present, must not be in the future, and numbers in the
// claims are float64. The error reads "voqalize: session rejected:
// unauthorized session <id>: <reason>".
func VerifyToken(token, sessionID string, publicKeys []string) (map[string]any, error) {
	if publicKeys == nil {
		publicKeys = PublicKeys()
	}
	claims, err := brainjwt.Verify(token, sessionID, publicKeys, time.Now())
	if err != nil {
		return nil, fmt.Errorf("%w: unauthorized session %s: %v", ErrSessionRejected, sessionID, err)
	}
	return claims, nil
}

// PublicKeys returns the Voqalize public keys (PEM) the SDK verifies a
// connection with by default: a trust bundle, any of which may have signed a
// token, so keys rotate by shipping an SDK that carries both. It returns a new
// slice on each call.
func PublicKeys() []string {
	return []string{productionKey}
}

// productionKey is the production brain-token signer (RS256, SPKI PEM), the
// same key the Python SDK embeds (voqalize.sdk._keys).
const productionKey = `-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAnZqkG9xDlyjo9ONJruEt
assF7hCeNeS42hGs4U1Z6mht/hWFQoCgK6/DlsRTo1aXvrpFvw7K0WlGZgVXgwm2
iLOeiL1TioqAPt/AW8vta/1coKPLHiRl7UrPL+t8sOgAT9PFhT7THq+G/NWJ6Pog
va/+edcyOsYsvUYTeWxOoVf2sI95NNgIzzvTPMcORAq7/FrlZdAChN6RjrT4Uzjj
t7YGwisdUH/pr52PTiXAEoGwQkut+KzK+prQ+FzLd7vxA4+CBdPNu0FQgs4Rir00
kHs+GpZL175nsEJJ01k+M2hl/atxfFgrFucrLPqEk2Tyydtl9j4aQsNCaUKXUZfw
2QIDAQAB
-----END PUBLIC KEY-----`
