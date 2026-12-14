package voqalize

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/internal/brainjwt"
)

// The token rules themselves are tested against the Python SDK in
// internal/brainjwt; this checks VerifyToken's own contract.
func TestVerifyToken(t *testing.T) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p8, _ := x509.MarshalPKCS8PrivateKey(k)
	spki, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	priv := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p8})
	pub := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: spki}))
	tok, err := brainjwt.Mint(priv, brainjwt.Claims{
		SessionID: "sess-1", AgentID: "agent_1", OrganizationID: "org", TTL: time.Minute, Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}

	claims, err := VerifyToken("Bearer "+tok, "sess-1", []string{pub})
	if err != nil {
		t.Fatal(err)
	}
	if claims["agent_id"] != "agent_1" || claims["aud"] != BrainAudience {
		t.Fatalf("claims %v", claims)
	}

	for name, keys := range map[string][]string{
		"nil keys mean the embedded production keys": nil,
		"empty key list": {},
	} {
		claims, err := VerifyToken(tok, "sess-1", keys)
		if claims != nil || !errors.Is(err, ErrSessionRejected) {
			t.Errorf("%s: claims %v, err %v", name, claims, err)
		}
	}
	claims, err = VerifyToken(tok, "sess-2", []string{pub})
	if claims != nil || !errors.Is(err, ErrSessionRejected) || !strings.Contains(err.Error(), "unauthorized session sess-2") {
		t.Errorf("other session: claims %v, err %v", claims, err)
	}
}

func TestPublicKeysIsAFreshCopy(t *testing.T) {
	a := PublicKeys()
	a[0] = "changed"
	if PublicKeys()[0] == "changed" {
		t.Fatal("PublicKeys shares its slice")
	}
	// voqalize.sdk.session.key_id of the Python SDK's embedded key.
	if got := brainjwt.KeyID(PublicKeys()[0]); got != "5bdf529e75df87c3" {
		t.Fatalf("production kid %q, Python's is 5bdf529e75df87c3", got)
	}
}
