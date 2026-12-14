package brainjwt

import (
	"bytes"
	"crypto"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestPythonAgreesWithGo is the live half of the cross-language check: Go
// mints and crafts tokens (fresh keys, a seeded generator), the Python SDK
// verifies them (testdata/pyverify.py: verify_token, key_id and the
// conformance minter, at frozen instants), and every verdict, claim set, kid
// and minted token must match Go's.
//
// It runs only when PARITY_PYTHON names the parity venv's interpreter:
//
//	make parity-python
//	PARITY_PYTHON=$PWD/parity/.venv/bin/python go test ./internal/brainjwt/
//
// so CI without Python still passes on the committed python_cases.json.
func TestPythonAgreesWithGo(t *testing.T) {
	python := os.Getenv("PARITY_PYTHON")
	if python == "" {
		t.Skip("PARITY_PYTHON not set (the parity venv's python; see the test's doc)")
	}
	rng := rand.New(rand.NewPCG(1, 2))
	type key struct {
		priv []byte
		pub  string
		k    *rsa.PrivateKey
	}
	newKey := func() key {
		priv, pub := testKey(t)
		k, err := rsaPrivateFromPEM(priv)
		if err != nil {
			t.Fatal(err)
		}
		return key{priv, pub, k}
	}
	A, B, C := newKey(), newKey(), newKey()
	const sid = "3f2c9a4e-6b1d-4c8e-9a7f-2d5e8b1c0a93"

	var ops []map[string]any
	type check struct {
		name string
		goOK bool
		go_  any // claims, token or kid
		kind string
	}
	var checks []check
	verify := func(name, token, session string, keys []string, now float64) {
		claims, err := Verify(token, session, keys, pyTime(now))
		ops = append(ops, map[string]any{"op": "verify", "token": token, "session_id": session, "keys": keys, "now": now})
		checks = append(checks, check{name, err == nil, claims, "verify"})
	}

	enc := base64.RawURLEncoding
	craft := func(header, payload string, k *rsa.PrivateKey, alg string) string {
		si := enc.EncodeToString([]byte(header)) + "." + enc.EncodeToString([]byte(payload))
		var sig []byte
		switch alg {
		case "RS512":
			d := sha512.Sum512([]byte(si))
			sig, _ = rsa.SignPKCS1v15(nil, k, crypto.SHA512, d[:])
		case "HS256":
			m := hmac.New(sha256.New, []byte(A.pub))
			m.Write([]byte(si))
			sig = m.Sum(nil)
		case "none":
		default:
			d := sha256.Sum256([]byte(si))
			sig, _ = rsa.SignPKCS1v15(nil, k, crypto.SHA256, d[:])
		}
		return si + "." + enc.EncodeToString(sig)
	}
	pick := func(xs ...string) string { return xs[rng.IntN(len(xs))] }
	member := func(name, v string) string {
		if v == "" {
			return ""
		}
		return fmt.Sprintf(`,%q:%s`, name, v)
	}

	// Random claim and header combinations: half vary every field at random,
	// half keep a valid token and vary one field, so both verdicts are
	// exercised. dim(k, valid, others...) is field k's value.
	for i := range 600 {
		base := int64(1765700000 + rng.IntN(1000))
		now := float64(base)
		if rng.IntN(2) == 0 {
			now += float64(rng.IntN(1_000_000)) / 1e6
		}
		n := func(d int64) string { return fmt.Sprint(base + d) }
		all, vary := i%2 == 0, rng.IntN(12)
		dim := func(k int, valid string, others ...string) string {
			if all || k == vary {
				return pick(append(others, valid)...)
			}
			return valid
		}
		payload := `{"kind":"pygato","agent_id":` + dim(0, `"agent_1"`, `"agent_é"`, `7`, `null`) +
			member("exp", dim(1, n(60), n(-1), n(0), n(1), `"`+n(60)+`"`, `" `+n(60)+` "`, `"`+n(60)+`.0"`, `true`, `null`, "", n(60)+`.5`, n(0)+`.9`, `[1]`, `1000000000000000000000000000000`)) +
			member("iat", dim(2, n(-10), "", n(10), n(0), `null`, `"x"`, `"`+n(-5)+`"`)) +
			member("nbf", dim(3, "", n(-10), n(10), n(0), n(1), `null`)) +
			member("aud", dim(4, `"brain"`, `["x","brain"]`, `"x"`, `""`, `[]`, `0`, `["brain",1]`, "", `{"a":1}`)) +
			member("iss", dim(5, `"pygato"`, `"x"`, `1`, "")) +
			member("sub", dim(6, `"`+sid+`"`, `"other"`, `5`, `null`, "")) +
			member("jti", dim(7, "", `"j"`, `5`)) + `}`
		alg := dim(8, "RS256", "RS512", "none", "HS256", "rs256")
		algJSON := `"` + alg + `"`
		if all || vary == 8 {
			algJSON = pick(algJSON, algJSON, `null`, "")
		}
		signer := A
		if all || vary == 9 {
			signer = []key{A, B, C}[rng.IntN(3)]
		}
		header := `{"typ":"JWT"` + member("alg", algJSON) +
			member("kid", dim(10, `"`+KeyID(signer.pub)+`"`, "", `"`+KeyID(A.pub)+`"`, `""`, `5`)) +
			dim(11, "", `,"crit":["b64"],"b64":true`, `,"crit":["x"]`, `,"crit":[]`, `,"b64":false`) + `}`
		keys := []string{A.pub}
		if all || vary == 9 {
			keys = [][]string{{A.pub}, {B.pub, A.pub}, {C.pub}, {"junk", B.pub}}[rng.IntN(4)]
		}
		verify(fmt.Sprintf("combo %d", i), craft(header, payload, signer.k, alg), sid, keys, now)
	}

	// Mutations of a minted token: one character changed, dropped or added.
	now := 1765700000.5
	good, err := Mint(A.priv, Claims{SessionID: sid, AgentID: "agent_1", OrganizationID: "org", TTL: time.Minute, Now: pyTime(now)})
	if err != nil {
		t.Fatal(err)
	}
	const chars = "ABCabcz019-_=.+/ \t"
	for i := range 400 {
		p := rng.IntN(len(good))
		c := string(chars[rng.IntN(len(chars))])
		var m string
		switch rng.IntN(3) {
		case 0:
			m = good[:p] + c + good[p+1:]
		case 1:
			m = good[:p] + good[p+1:]
		default:
			m = good[:p] + c + good[p:]
		}
		verify(fmt.Sprintf("mutation %d", i), m, sid, []string{A.pub}, now)
	}
	for _, pre := range []string{"", "Bearer ", "bearer ", "BEARER  ", "Bearer\t", " Bearer ", "Bearer  ", "Bear "} {
		verify(fmt.Sprintf("prefix %q", pre), pre+good+pick("", " ", "\n"), sid, []string{A.pub}, now)
	}

	// Minting: same bytes for the same key, claims and instant.
	strs := []string{"", "a", "agent_01Abc", "é", "😀", " ", "q\"b\\s\n\t\x01\x7f", "日本語", "<>&"}
	for i := range 30 {
		now := float64(1700000000+rng.IntN(100_000_000)) + float64(rng.IntN(1_000_000))/1e6
		s, a, o := strs[rng.IntN(len(strs))], strs[rng.IntN(len(strs))], strs[rng.IntN(len(strs))]
		ttl := rng.IntN(7200)
		tok, err := Mint(A.priv, Claims{SessionID: s, AgentID: a, OrganizationID: o, TTL: time.Duration(ttl) * time.Second, Now: pyTime(now)})
		ops = append(ops, map[string]any{"op": "mint", "private_pem": string(A.priv), "session_id": s, "agent_id": a,
			"organization_id": o, "ttl_seconds": ttl, "now": now})
		checks = append(checks, check{fmt.Sprintf("mint %d", i), err == nil, tok, "mint"})
	}

	// kid for key texts Go writes.
	for i, pemText := range []string{A.pub, B.pub, string(A.priv), "", A.pub[:len(A.pub)-30], strings.ReplaceAll(A.pub, "\n", "\r\n")} {
		ops = append(ops, map[string]any{"op": "key_id", "pem": pemText})
		checks = append(checks, check{fmt.Sprintf("key_id %d", i), true, KeyID(pemText), "key_id"})
	}

	in, err := json.Marshal(ops)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-B", "testdata/pyverify.py")
	cmd.Stdin = bytes.NewReader(in)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("pyverify.py: %v\n%s", err, stderr.String())
	}
	var answers []map[string]any
	if err := json.Unmarshal(out, &answers); err != nil {
		t.Fatal(err)
	}
	if len(answers) != len(checks) {
		t.Fatalf("%d answers for %d checks", len(answers), len(checks))
	}
	accepted := 0
	for i, c := range checks {
		a := answers[i]
		switch c.kind {
		case "verify":
			pyOK := a["claims"] != nil
			if pyOK != c.goOK {
				t.Errorf("%s: go accepts %v, python %v\n token %s", c.name, c.goOK, pyOK, ops[i]["token"])
				continue
			}
			if pyOK {
				accepted++
				if !reflect.DeepEqual(normalize(t, c.go_), normalize(t, a["claims"])) {
					t.Errorf("%s: claims differ\n go     %v\n python %v", c.name, c.go_, a["claims"])
				}
			}
		case "mint":
			if a["token"] != c.go_ {
				t.Errorf("%s: tokens differ\n go     %v\n python %v", c.name, c.go_, a["token"])
			}
		case "key_id":
			if a["kid"] != c.go_ {
				t.Errorf("%s: kid go %q, python %q", c.name, c.go_, a["kid"])
			}
		}
	}
	t.Logf("%d operations agree (%d tokens accepted by both)", len(checks), accepted)
	if accepted < 20 {
		t.Errorf("only %d accepted tokens: the generator is not exercising the accept path", accepted)
	}
}
