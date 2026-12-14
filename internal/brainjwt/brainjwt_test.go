package brainjwt

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// python_cases.json is written by testdata/gen_python_cases.py from the
// Python SDK (verify_token, key_id, the conformance minter) at frozen
// instants, with fresh test-only keys. These tests need no Python.
type pythonCases struct {
	Keys map[string]struct {
		PrivatePEM string `json:"private_pem"`
		PublicPEM  string `json:"public_pem"`
	} `json:"keys"`
	Cases []struct {
		Name          string         `json:"name"`
		Token         string         `json:"token"`
		SessionID     string         `json:"session_id"`
		Keys          []string       `json:"keys"`
		Now           float64        `json:"now"`
		PythonAccepts bool           `json:"python_accepts"`
		Claims        map[string]any `json:"claims"`
		GoDiffers     string         `json:"go_differs"`
	} `json:"cases"`
	KeyForms []struct {
		Name      string `json:"name"`
		PEM       string `json:"pem"`
		KID       string `json:"kid"`
		VerifiesA bool   `json:"verifies_A"`
		GoDiffers string `json:"go_differs"`
	} `json:"key_forms"`
	Mint []struct {
		PrivatePEM     string  `json:"private_pem"`
		SessionID      string  `json:"session_id"`
		AgentID        string  `json:"agent_id"`
		OrganizationID string  `json:"organization_id"`
		TTLSeconds     int     `json:"ttl_seconds"`
		Now            float64 `json:"now"`
		Token          string  `json:"token"`
	} `json:"mint"`
}

func loadPythonCases(t *testing.T) pythonCases {
	t.Helper()
	b, err := os.ReadFile("testdata/python_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var pc pythonCases
	if err := json.Unmarshal(b, &pc); err != nil {
		t.Fatal(err)
	}
	return pc
}

// pyTime is datetime.fromtimestamp(ts): whole microseconds.
func pyTime(ts float64) time.Time {
	sec := math.Floor(ts)
	micros := math.RoundToEven((ts - sec) * 1e6)
	return time.Unix(int64(sec), int64(micros)*1000)
}

// normalize round-trips v through JSON, so Go's claims and Python's compare
// as the same Go types.
func normalize(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPythonCases(t *testing.T) {
	pc := loadPythonCases(t)
	if len(pc.Cases) < 100 {
		t.Fatalf("only %d cases", len(pc.Cases))
	}
	for _, c := range pc.Cases {
		t.Run(c.Name, func(t *testing.T) {
			want := c.PythonAccepts
			if c.GoDiffers != "" {
				if !c.PythonAccepts {
					t.Fatalf("go_differs on a case Python refuses: Go must never be looser")
				}
				want = false
			}
			claims, err := Verify(c.Token, c.SessionID, c.Keys, pyTime(c.Now))
			if got := err == nil; got != want {
				t.Fatalf("Go accepts = %v (err %v), want %v (python accepts %v, go_differs %q)",
					got, err, want, c.PythonAccepts, c.GoDiffers)
			}
			if err == nil && !reflect.DeepEqual(normalize(t, claims), normalize(t, c.Claims)) {
				t.Fatalf("claims differ:\n go     %v\n python %v", claims, c.Claims)
			}
		})
	}
}

func TestPythonKeyForms(t *testing.T) {
	pc := loadPythonCases(t)
	var good pythonCasesToken
	for _, c := range pc.Cases {
		if c.Name == "valid" {
			good = pythonCasesToken{c.Token, c.SessionID, c.Now}
		}
	}
	if good.token == "" {
		t.Fatal(`no "valid" case`)
	}
	for _, f := range pc.KeyForms {
		t.Run(f.Name, func(t *testing.T) {
			if got := KeyID(f.PEM); got != f.KID {
				t.Errorf("KeyID = %q, python key_id = %q", got, f.KID)
			}
			want := f.VerifiesA
			if f.GoDiffers != "" {
				if !f.VerifiesA {
					t.Fatalf("go_differs on a form Python refuses: Go must never be looser")
				}
				want = false
			}
			_, err := Verify(good.token, good.sessionID, []string{f.PEM}, pyTime(good.now))
			if got := err == nil; got != want {
				t.Errorf("verifies = %v (err %v), want %v (python %v)", got, err, want, f.VerifiesA)
			}
		})
	}
}

type pythonCasesToken struct {
	token, sessionID string
	now              float64
}

// TestMintMatchesPython: RS256 is deterministic, so Go's token for the same
// key, claims and instant must be byte for byte the conformance minter's.
func TestMintMatchesPython(t *testing.T) {
	pc := loadPythonCases(t)
	for i, m := range pc.Mint {
		got, err := Mint([]byte(m.PrivatePEM), Claims{
			SessionID:      m.SessionID,
			AgentID:        m.AgentID,
			OrganizationID: m.OrganizationID,
			TTL:            time.Duration(m.TTLSeconds) * time.Second,
			Now:            pyTime(m.Now),
		})
		if err != nil {
			t.Fatalf("mint %d: %v", i, err)
		}
		if got != m.Token {
			t.Errorf("mint %d differs:\n go     %s\n python %s", i, got, m.Token)
		}
	}
}

func testKey(t *testing.T) (privPEM []byte, pubPEM string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p8, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	spki, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p8}),
		string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: spki}))
}

func TestMintVerifyRoundTrip(t *testing.T) {
	priv, pub := testKey(t)
	_, other := testKey(t)
	now := time.Unix(1765700000, 0)
	tok, err := Mint(priv, Claims{SessionID: "s1", AgentID: "agent_1", OrganizationID: "org", TTL: time.Minute, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	header, _, _ := strings.Cut(tok, ".")
	if h, _ := decodeSegment([]byte(header), "header"); !strings.Contains(string(h), `"kid":"`+KeyID(pub)+`"`) {
		t.Fatalf("header %s lacks kid %s", h, KeyID(pub))
	}
	claims, err := Verify("Bearer "+tok, "s1", []string{other, pub}, now.Add(59*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"iss": "pygato", "aud": "brain", "sub": "s1", "kind": "pygato", "agent_id": "agent_1",
		"organization_id": "org", "iat": float64(now.Unix()), "exp": float64(now.Unix() + 60),
	}
	if !reflect.DeepEqual(claims, want) {
		t.Fatalf("claims %v, want %v", claims, want)
	}
	for name, check := range map[string]func() error{
		"expired":        func() error { _, err := Verify(tok, "s1", []string{pub}, now.Add(time.Minute)); return err },
		"other session":  func() error { _, err := Verify(tok, "s2", []string{pub}, now); return err },
		"untrusted key":  func() error { _, err := Verify(tok, "s1", []string{other}, now); return err },
		"no keys":        func() error { _, err := Verify(tok, "s1", nil, now); return err },
		"issued later":   func() error { _, err := Verify(tok, "s1", []string{pub}, now.Add(-time.Nanosecond)); return err },
		"empty token":    func() error { _, err := Verify("", "s1", []string{pub}, now); return err },
		"bearer nothing": func() error { _, err := Verify("Bearer ", "s1", []string{pub}, now); return err },
	} {
		if check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestMintRefusesBadKeys(t *testing.T) {
	_, pub := testKey(t)
	for name, key := range map[string]string{
		"public key": pub,
		"garbage":    "not a key",
		"empty":      "",
	} {
		if _, err := Mint([]byte(key), Claims{SessionID: "s"}); err == nil {
			t.Errorf("%s: minted", name)
		}
	}
}

func TestKeysForPutsNamedKeyFirst(t *testing.T) {
	_, a := testKey(t)
	_, b := testKey(t)
	if got := keysFor(KeyID(b), []string{"junk", a, b}); !reflect.DeepEqual(got, []string{b, "junk", a}) {
		t.Fatalf("order %q", got)
	}
	if got := keysFor("", []string{a, b}); !reflect.DeepEqual(got, []string{a, b}) {
		t.Fatalf("order %q", got)
	}
}
