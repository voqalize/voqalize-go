// Package brainjwt is the brain-connection token, both halves: the check
// voqalize.VerifyToken makes and the token conformance.MintVoqalizeToken
// signs, so the two cannot drift. Voqalize presents an RS256 JWT on every
// brain connection: iss "pygato", aud "brain", sub = the session id, exp, plus
// agent_id (and organization_id, kind); the header names the signing key as
// kid.
package brainjwt

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// The fixed claims.
const (
	Issuer   = "pygato" // iss, and kind
	Audience = "brain"  // aud: a wire constant, not per-agent
)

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
//
// The bytes are the Python SDK's (PyJWT jwt.encode of conformance._mint): the
// header {"alg":"RS256","kid":...,"typ":"JWT"} with sorted keys, the claims in
// the order iss, aud, sub, kind, agent_id, organization_id, iat, exp, compact
// JSON with non-ASCII escaped, iat and exp as whole seconds (Now and Now+TTL
// rounded down). RS256 is deterministic, so the same key, claims and time
// give the same token in both languages.
func Mint(privateKeyPEM []byte, c Claims) (string, error) {
	key, err := rsaPrivateFromPEM(privateKeyPEM)
	if err != nil {
		return "", fmt.Errorf("brainjwt: private key: %w", err)
	}
	spki, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", fmt.Errorf("brainjwt: private key: %w", err)
	}
	kid := KeyID(string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: spki})))
	header := `{"alg":"RS256","kid":` + pyQuote(kid) + `,"typ":"JWT"}`
	payload := `{"iss":` + pyQuote(Issuer) +
		`,"aud":` + pyQuote(Audience) +
		`,"sub":` + pyQuote(c.SessionID) +
		`,"kind":` + pyQuote(Issuer) +
		`,"agent_id":` + pyQuote(c.AgentID) +
		`,"organization_id":` + pyQuote(c.OrganizationID) +
		`,"iat":` + strconv.FormatInt(c.Now.Unix(), 10) +
		`,"exp":` + strconv.FormatInt(c.Now.Add(c.TTL).Unix(), 10) + `}`
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString([]byte(header)) + "." + enc.EncodeToString([]byte(payload))
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("brainjwt: sign: %w", err)
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

// pyQuote is json.dumps for a string with ensure_ascii (the default).
func pyQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			switch {
			case r < 0x20 || (r > 0x7e && r <= 0xffff):
				fmt.Fprintf(&b, `\u%04x`, r)
			case r > 0xffff:
				hi, lo := utf16.EncodeRune(r)
				fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
			default:
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Verify checks token (a bare JWT, or "Bearer <jwt>" in any case) against
// publicKeys, trying the key its kid names first and then the rest in order:
// RS256 signature, iss, aud, exp (required), and sub == sessionID. It returns
// the claims, or an error saying why not.
//
// It accepts exactly the tokens the Python SDK's verify_token accepts at the
// same instant (PyJWT 2.15, leeway 0): iat and nbf, when present, must not be
// in the future; exp must be after now; aud is "brain" or a list of strings
// holding it; sub and jti, when present, are strings; alg is exactly
// "RS256". A key may be an SPKI or PKCS#1 public PEM (the first block of the
// text) or an OpenSSH "ssh-rsa" line, as PyJWT reads them; a private-key PEM
// never verifies (in PyJWT it loads but cannot verify). Where Go and Python
// differ Go refuses (keys under 1024 bits, NaN in the JSON; see
// testdata/python_cases.json "go_differs"). Numbers in the returned claims
// are float64.
func Verify(token, sessionID string, publicKeys []string, now time.Time) (map[string]any, error) {
	if token == "" {
		return nil, errors.New("no token")
	}
	if len(token) >= 7 && strings.EqualFold(token[:7], "bearer ") {
		token = strings.TrimFunc(token[7:], pySpace)
	}
	tok, err := parseToken([]byte(token))
	if err != nil {
		return nil, err
	}
	var claimErr error
	tried := 0
	for _, pemText := range keysFor(tok.kid, publicKeys) {
		key, err := verifyKey(pemText)
		if err != nil {
			continue
		}
		tried++
		if verifyRS256(key, tok.signingInput, tok.signature) != nil {
			continue
		}
		claims, err := loadJSONObject(tok.payload, "payload")
		if err == nil {
			err = validateClaims(claims, now)
		}
		if err != nil {
			claimErr = err
			continue
		}
		if sub, ok := claims["sub"].(string); !ok || sub != sessionID {
			return nil, fmt.Errorf("token sub != session id %s", sessionID)
		}
		return plainClaims(claims).(map[string]any), nil
	}
	switch {
	case claimErr != nil:
		return nil, claimErr
	case len(publicKeys) == 0:
		return nil, errors.New("no verification keys")
	case tried == 0:
		return nil, errors.New("no verification key could be loaded")
	}
	return nil, errors.New("Signature verification failed")
}

// verifyRS256 checks an RSASSA-PKCS1-v1_5 SHA-256 signature. A signature
// shorter or longer than the modulus fails, as in Python.
func verifyRS256(key *rsa.PublicKey, signingInput, sig []byte) error {
	digest := sha256.Sum256(signingInput)
	return rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig)
}

// keysFor is the SDK's _keys_for: the keys whose KeyID is kid first, then the
// rest, each group in its own order. No (or an empty) kid keeps the order.
func keysFor(kid string, keys []string) []string {
	if kid == "" {
		return keys
	}
	var named, rest []string
	for _, k := range keys {
		if KeyID(k) == kid {
			named = append(named, k)
		} else {
			rest = append(rest, k)
		}
	}
	return append(named, rest...)
}

type parsedToken struct {
	signingInput []byte
	payload      []byte // decoded, not yet parsed: Python parses it after the signature
	signature    []byte
	kid          string
}

// parseToken is PyJWS._load, _validate_headers and the alg check of
// _verify_signature: everything about the token that does not depend on the
// key.
func parseToken(jwt []byte) (parsedToken, error) {
	dot := bytes.LastIndexByte(jwt, '.')
	if dot < 0 {
		return parsedToken{}, errors.New("Not enough segments")
	}
	signingInput, cryptoSeg := jwt[:dot], jwt[dot+1:]
	headerSeg, payloadSeg, ok := bytes.Cut(signingInput, []byte("."))
	if !ok {
		return parsedToken{}, errors.New("Not enough segments")
	}
	headerJSON, err := decodeSegment(headerSeg, "header")
	if err != nil {
		return parsedToken{}, err
	}
	header, err := loadJSONObject(headerJSON, "header")
	if err != nil {
		return parsedToken{}, err
	}
	if b, ok := header["b64"].(bool); ok && !b {
		// RFC 7797 unencoded payload: the SDK never passes a detached
		// payload, so Python refuses every such token.
		return parsedToken{}, errors.New(`the "b64" header is false`)
	}
	payload, err := decodeSegment(payloadSeg, "payload")
	if err != nil {
		return parsedToken{}, err
	}
	sig, err := decodeSegment(cryptoSeg, "crypto")
	if err != nil {
		return parsedToken{}, err
	}
	var kid string
	if v, ok := header["kid"]; ok {
		if kid, ok = v.(string); !ok {
			return parsedToken{}, errors.New("Key ID header parameter must be a string")
		}
	}
	if v, ok := header["crit"]; ok {
		crit, ok := v.([]any)
		if !ok || len(crit) == 0 {
			return parsedToken{}, errors.New("Invalid 'crit' header: must be a non-empty list")
		}
		for _, e := range crit {
			s, ok := e.(string)
			if !ok {
				return parsedToken{}, errors.New("Invalid 'crit' header: values must be strings")
			}
			if s != "b64" {
				return parsedToken{}, fmt.Errorf("Unsupported critical extension: %s", s)
			}
			if _, ok := header[s]; !ok {
				return parsedToken{}, fmt.Errorf("Critical extension '%s' is missing from headers", s)
			}
		}
	}
	alg, present := header["alg"]
	if !present {
		return parsedToken{}, errors.New("Algorithm not specified")
	}
	if s, _ := alg.(string); s != "RS256" {
		return parsedToken{}, errors.New("The specified alg value is not allowed")
	}
	return parsedToken{signingInput: signingInput, payload: payload, signature: sig, kid: kid}, nil
}
