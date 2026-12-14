package brainjwt

// Key loading, matched to what the Python SDK accepts. Python verifies with
// PyJWT's RSAAlgorithm.prepare_key (cryptography 51 underneath) and computes a
// kid with cryptography's load_pem_public_key; both read PEM through the Rust
// `pem` crate. This file ports the parts that decide which inputs load:
//
//   - pemParse: the `pem` crate's first-block parser, quirks included (a
//     naive marker search, so "------BEGIN" with six dashes is not found; a
//     blank line inside the block starts the headers; the base64 body drops
//     every Unicode whitespace and must be canonically padded).
//   - publicFromPEM: load_pem_public_key ("PUBLIC KEY" SPKI, "RSA PUBLIC
//     KEY" PKCS#1).
//   - verifyKey: prepare_key: an "ssh-rsa" line, else a PEM private key
//     ("PRIVATE KEY", "RSA PRIVATE KEY"), else a PEM public key.
//
// Where Go cannot load what Python can (an SSH certificate, an RSA-PSS SPKI,
// a key under 1024 bits) the key is refused: Go is stricter, never looser.

import (
	"bytes"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"unicode"
	"unicode/utf8"
)

// pemBlock is one parsed PEM block.
type pemBlock struct {
	label   string
	headers []string // raw header lines ("Proc-Type: 4,ENCRYPTED")
	der     []byte
}

// readUntil is the pem crate's read_until: the input after the first match of
// marker, and the bytes before it. The search does not back up on a partial
// match (so "------BEGIN " is missed); that is the crate's behaviour, kept.
func readUntil(input []byte, marker string) (rest, matched []byte, ok bool) {
	index, found := 0, 0
	for len(input)-index >= len(marker)-found {
		if input[index] == marker[found] {
			found++
		} else {
			found = 0
		}
		index++
		if found == len(marker) {
			return input[index:], input[:index-found], true
		}
	}
	return nil, nil, false
}

func skipPEMWhitespace(b []byte) []byte {
	for len(b) > 0 && (b[0] == ' ' || b[0] == '\t' || b[0] == '\n' || b[0] == '\r') {
		b = b[1:]
	}
	return b
}

// pemParse reads the first PEM block of input as the pem crate's parse does.
func pemParse(input []byte) (pemBlock, error) {
	blk, next, err := pemParseNext(input)
	if err == nil && next == nil {
		err = errors.New("malformed PEM framing")
	}
	return blk, err
}

// pemParseNext reads the next PEM block: the block and the input after it, a
// nil rest when there is no further block (framing not found), or an error
// for a framed block that does not decode.
func pemParseNext(input []byte) (pemBlock, []byte, error) {
	none := func() (pemBlock, []byte, error) { return pemBlock{}, nil, nil }
	fail := func(why string) (pemBlock, []byte, error) { return pemBlock{}, nil, errors.New(why) }
	rest, _, ok := readUntil(input, "-----BEGIN ")
	if !ok {
		return none()
	}
	rest, begin, ok := readUntil(rest, "-----")
	if !ok {
		return none()
	}
	rest = skipPEMWhitespace(rest)
	rest, payload, ok := readUntil(rest, "-----END ")
	if !ok {
		return none()
	}
	var headers, data []byte
	if r, h, ok := readUntil(payload, "\n\n"); ok {
		headers, data = h, r
	} else if r, h, ok := readUntil(payload, "\r\n\r\n"); ok {
		headers, data = h, r
	} else {
		data = payload
	}
	rest, end, ok := readUntil(rest, "-----")
	if !ok {
		return none()
	}
	next := append([]byte{}, skipPEMWhitespace(rest)...)
	if !utf8.Valid(begin) || !utf8.Valid(end) || !utf8.Valid(data) || !utf8.Valid(headers) {
		return fail("PEM is not UTF-8")
	}
	if len(begin) == 0 || len(end) == 0 {
		return fail("PEM BEGIN or END label missing")
	}
	if string(begin) != string(end) {
		return fail("PEM BEGIN and END labels differ")
	}
	var lines []string
	if len(headers) > 0 {
		for _, l := range strings.Split(strings.TrimSuffix(string(headers), "\n"), "\n") {
			l = strings.TrimSuffix(l, "\r")
			if !strings.Contains(l, ":") {
				return fail("invalid PEM header line")
			}
			lines = append(lines, l)
		}
	}
	b64 := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, string(data))
	der, err := base64.StdEncoding.Strict().DecodeString(b64)
	if err != nil {
		return fail("invalid PEM base64")
	}
	return pemBlock{label: string(begin), headers: lines, der: der}, next, nil
}

// publicFromPEM is cryptography's load_pem_public_key: the first block, an
// SPKI "PUBLIC KEY" (any algorithm Go parses) or a PKCS#1 "RSA PUBLIC KEY".
func publicFromPEM(input []byte) (any, error) {
	blk, err := pemParse(input)
	if err != nil {
		return nil, err
	}
	switch blk.label {
	case "PUBLIC KEY":
		return x509.ParsePKIXPublicKey(blk.der)
	case "RSA PUBLIC KEY":
		return x509.ParsePKCS1PublicKey(blk.der)
	}
	return nil, errors.New("not a PEM public key (label " + blk.label + ")")
}

// KeyID is the kid Voqalize stamps on a token signed with this public key's
// private half: the first 16 hex characters of the SHA-256 of the key's DER
// SubjectPublicKeyInfo. It returns "" for a PEM that does not parse (such a
// key never matches a kid).
func KeyID(publicPEM string) string {
	pub, err := publicFromPEM([]byte(publicPEM))
	if err != nil {
		return ""
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])[:16]
}

// errKeyRefused is prepare_key raising something other than ValueError: the
// key is refused without trying the next form.
var errKeyRefused = errors.New("key refused")

// verifyKey is PyJWT's RSAAlgorithm.prepare_key followed by its verify: the
// RSA public key a token is checked with.
//
// prepare_key reads an "ssh-rsa" line, else a private key (the first block
// anywhere in the text with a private-key label), else a public key (the
// first block only). A private key loads but cannot verify (RSAPrivateKey has
// no verify method, so PyJWT fails), so any text holding a private-key block
// is refused. Python falls back to the public key when some block in the
// text is malformed; Go refuses it then too, the stricter way.
func verifyKey(pemText string) (*rsa.PublicKey, error) {
	in := []byte(pemText)
	var pub any
	if bytes.HasPrefix(in, []byte("ssh-rsa")) {
		k, err := sshRSAPublic(in)
		if errors.Is(err, errKeyRefused) {
			return nil, err
		}
		if err == nil {
			pub = k
		}
	} else if hasPrivateBlock(in) {
		return nil, errors.New("a private key cannot verify")
	}
	if pub == nil { // Python's ValueError path: a PEM public key
		var err error
		if pub, err = publicFromPEM(in); err != nil {
			return nil, err
		}
	}
	k, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("not an RSA key")
	}
	return k, nil
}

// privateLabels are the labels cryptography's load_pem_private_key looks for.
var privateLabels = map[string]bool{
	"PRIVATE KEY": true, "ENCRYPTED PRIVATE KEY": true, "RSA PRIVATE KEY": true,
	"EC PRIVATE KEY": true, "DSA PRIVATE KEY": true,
}

// hasPrivateBlock reports whether any PEM block the pem crate frames in input
// carries a private-key label.
func hasPrivateBlock(input []byte) bool {
	for len(input) > 0 {
		rest, _, ok := readUntil(input, "-----BEGIN ")
		if !ok {
			return false
		}
		rest, label, ok := readUntil(rest, "-----")
		if !ok {
			return false
		}
		if privateLabels[string(label)] {
			return true
		}
		if rest, _, ok = readUntil(skipPEMWhitespace(rest), "-----END "); !ok {
			return false
		}
		if rest, _, ok = readUntil(rest, "-----"); !ok {
			return false
		}
		input = skipPEMWhitespace(rest)
	}
	return false
}

// rsaPrivateFromPEM is load_pem_private_key with no password, for an RSA
// key: the first block with a private-key label, PKCS#8 "PRIVATE KEY" or
// PKCS#1 "RSA PRIVATE KEY".
func rsaPrivateFromPEM(input []byte) (*rsa.PrivateKey, error) {
	var blk pemBlock
	found := false
	for rest := input; len(rest) > 0 && !found; {
		b, next, err := pemParseNext(rest)
		if err != nil {
			return nil, err
		}
		if next == nil {
			break
		}
		blk, found, rest = b, privateLabels[b.label], next
	}
	if !found {
		return nil, errors.New("no PEM private key")
	}
	switch blk.label {
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(blk.der)
		if err != nil {
			return nil, err
		}
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("not an RSA private key")
		}
		return rk, nil
	case "RSA PRIVATE KEY":
		for _, h := range blk.headers {
			if name, _, _ := strings.Cut(h, ":"); strings.TrimSpace(name) == "Proc-Type" {
				return nil, errors.New("the private key is encrypted")
			}
		}
		return x509.ParsePKCS1PrivateKey(blk.der)
	}
	return nil, errors.New("not an unencrypted RSA private key (" + blk.label + ")")
}

// asciiSpace reports whether Python's bytes regex \s matches b.
func asciiSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' || b == '\v'
}

// sshRSAPublic is cryptography's load_ssh_public_key for a line that starts
// "ssh-rsa": `\A(\S+)[ \t]+(\S+)`, a lenient base64 body, then string
// "ssh-rsa", mpint e, mpint n, and nothing after. Certificates are refused.
func sshRSAPublic(line []byte) (any, error) {
	i := 0
	for i < len(line) && !asciiSpace(line[i]) {
		i++
	}
	keyType := string(line[:i])
	j := i
	for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
		j++
	}
	k := j
	for k < len(line) && !asciiSpace(line[k]) {
		k++
	}
	if i == 0 || j == i || k == j {
		return nil, errors.New("invalid ssh line format") // ValueError
	}
	if keyType != "ssh-rsa" {
		// UnsupportedAlgorithm, or an SSH certificate Go does not read.
		return nil, errKeyRefused
	}
	blob, err := a2bBase64(line[j:k])
	if err != nil {
		return nil, err
	}
	sshString := func(b []byte) ([]byte, []byte, error) {
		if len(b) < 4 {
			return nil, nil, errors.New("invalid ssh data")
		}
		n := binary.BigEndian.Uint32(b)
		b = b[4:]
		if uint64(n) > uint64(len(b)) {
			return nil, nil, errors.New("invalid ssh data")
		}
		return b[:n], b[n:], nil
	}
	mpint := func(b []byte) (*big.Int, []byte, error) {
		v, rest, err := sshString(b)
		if err != nil {
			return nil, nil, err
		}
		if len(v) > 0 && v[0] > 0x7f {
			return nil, nil, errors.New("invalid ssh data")
		}
		return new(big.Int).SetBytes(v), rest, nil
	}
	inner, rest, err := sshString(blob)
	if err != nil {
		return nil, err
	}
	if string(inner) != keyType {
		return nil, errors.New("invalid ssh key format")
	}
	e, rest, err := mpint(rest)
	if err != nil {
		return nil, err
	}
	n, rest, err := mpint(rest)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errors.New("unexpected data after ssh key")
	}
	// cryptography's RSAPublicNumbers checks.
	three := big.NewInt(3)
	if n.Cmp(three) < 0 || e.Cmp(three) < 0 || e.Cmp(n) >= 0 || e.Bit(0) == 0 || n.Bit(0) == 0 {
		return nil, errors.New("invalid RSA public numbers")
	}
	if !e.IsInt64() || e.Int64() > 1<<31-1 {
		return nil, errKeyRefused // valid for Python; Go's rsa cannot hold it
	}
	return &rsa.PublicKey{N: n, E: int(e.Int64())}, nil
}

// a2bBase64 is CPython's binascii.a2b_base64 in its default (non-strict)
// mode: characters outside the standard alphabet are skipped, a complete pad
// ends the input, and a partial final quantum is an error.
func a2bBase64(in []byte) ([]byte, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var out []byte
	quadPos, pads := 0, 0
	var left byte
	for _, c := range in {
		if c == '=' {
			if quadPos >= 2 {
				pads++
				if quadPos+pads >= 4 {
					return out, nil
				}
			}
			continue
		}
		v := strings.IndexByte(alphabet, c)
		if v < 0 {
			continue
		}
		ch := byte(v)
		pads = 0
		switch quadPos {
		case 0:
			quadPos, left = 1, ch
		case 1:
			quadPos = 2
			out = append(out, left<<2|ch>>4)
			left = ch & 0x0f
		case 2:
			quadPos = 3
			out = append(out, left<<4|ch>>2)
			left = ch & 0x03
		case 3:
			quadPos = 0
			out = append(out, left<<6|ch)
			left = 0
		}
	}
	if quadPos != 0 {
		return nil, errors.New("invalid base64 in ssh key")
	}
	return out, nil
}
