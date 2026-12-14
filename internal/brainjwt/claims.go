package brainjwt

// The token's JSON and claim checks, matched to PyJWT 2.15 as the Python SDK
// calls it (jwt.decode with algorithms=["RS256"], audience "brain", issuer
// "pygato", require exp/aud/iss, leeway 0).

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// maxIntDigits is CPython's int max_str_digits default: json.loads, and
// int(str), refuse an integer with more digits.
const maxIntDigits = 4300

const base64URLAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

// decodeSegment is PyJWS._decode_base64url_segment: unpadded base64url, up to
// two '=' accepted only when they complete a quantum, canonical bits.
func decodeSegment(seg []byte, name string) ([]byte, error) {
	bad := fmt.Errorf("Invalid %s padding", name)
	stripped := seg
	padding := 0
	for bytes.HasSuffix(stripped, []byte("=")) {
		stripped = stripped[:len(stripped)-1]
		padding++
		if padding > 2 {
			return nil, bad
		}
	}
	if padding > 0 && len(seg)%4 != 0 {
		return nil, bad
	}
	if len(stripped)%4 == 1 {
		return nil, bad
	}
	for _, c := range stripped {
		if strings.IndexByte(base64URLAlphabet, c) < 0 {
			return nil, bad
		}
	}
	out, err := base64.RawURLEncoding.Strict().DecodeString(string(stripped))
	if err != nil {
		return nil, bad
	}
	return out, nil
}

// loadJSONObject is json.loads(bytes) for a JWT segment that must be an
// object. Numbers stay json.Number so claim checks see them exactly. Where Go
// and Python read JSON differently the token is refused: invalid UTF-8 (Python
// fails to decode it), a lone surrogate escape (Python keeps it, Go would
// rewrite it), an integer over 4300 digits (Python refuses it), and NaN or
// Infinity (Python reads them; Go refuses them, the stricter way).
func loadJSONObject(data []byte, what string) (map[string]any, error) {
	bad := func(why string) error { return fmt.Errorf("Invalid %s string: %s", what, why) }
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) // json.loads(bytes) reads utf-8-sig
	if !utf8.Valid(data) {
		return nil, bad("not UTF-8")
	}
	if err := checkSurrogates(data); err != nil {
		return nil, bad(err.Error())
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, bad(err.Error())
	}
	if len(bytes.Trim(data[dec.InputOffset():], " \t\n\r")) != 0 {
		return nil, bad("extra data")
	}
	if err := checkIntDigits(v); err != nil {
		return nil, bad(err.Error())
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, bad("must be a json object")
	}
	return m, nil
}

// checkSurrogates refuses a \u escape that is half of a surrogate pair
// without its other half.
func checkSurrogates(data []byte) error {
	hex4 := func(i int) (int, bool) {
		if i+6 > len(data) || data[i] != '\\' || data[i+1] != 'u' {
			return 0, false
		}
		n, err := strconv.ParseUint(string(data[i+2:i+6]), 16, 16)
		return int(n), err == nil
	}
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		if i+1 < len(data) && data[i+1] != 'u' {
			i++ // a two-character escape such as \\ or \"
			continue
		}
		r, ok := hex4(i)
		if !ok {
			continue // json.Decode reports it
		}
		switch {
		case r >= 0xd800 && r <= 0xdbff:
			lo, ok := hex4(i + 6)
			if !ok || lo < 0xdc00 || lo > 0xdfff {
				return errors.New("lone surrogate escape")
			}
			i += 11
		case r >= 0xdc00 && r <= 0xdfff:
			return errors.New("lone surrogate escape")
		default:
			i += 5
		}
	}
	return nil
}

func checkIntDigits(v any) error {
	switch t := v.(type) {
	case json.Number:
		s := strings.TrimPrefix(string(t), "-")
		if !strings.ContainsAny(s, ".eE") && len(s) > maxIntDigits {
			return errors.New("integer exceeds 4300 digits")
		}
	case []any:
		for _, e := range t {
			if err := checkIntDigits(e); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, e := range t {
			if err := checkIntDigits(e); err != nil {
				return err
			}
		}
	}
	return nil
}

// plainClaims turns the json.Number leaves into float64, the type
// encoding/json gives a map[string]any. Integers above 2^53 lose precision
// (Python keeps them exact).
func plainClaims(v any) any {
	switch t := v.(type) {
	case json.Number:
		f, _ := strconv.ParseFloat(string(t), 64) // ±Inf on overflow, as Python's float
		return f
	case []any:
		for i, e := range t {
			t[i] = plainClaims(e)
		}
	case map[string]any:
		for k, e := range t {
			t[k] = plainClaims(e)
		}
	}
	return v
}

// pySpace is str.isspace for one code point.
func pySpace(r rune) bool { return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f) }

// pyInt is Python's int(x) for a JSON value: an int as is, a float truncated
// (infinite is an error), a bool as 0/1, a string of decimal digits (ASCII
// only; Python also takes other Unicode digits, which Go refuses). None,
// lists and objects are errors.
func pyInt(v any) (*big.Int, error) {
	notInt := errors.New("not an integer")
	switch t := v.(type) {
	case bool:
		if t {
			return big.NewInt(1), nil
		}
		return big.NewInt(0), nil
	case json.Number:
		s := string(t)
		if strings.ContainsAny(s, ".eE") {
			f, err := strconv.ParseFloat(s, 64)
			if err != nil && !errors.Is(err, strconv.ErrRange) {
				return nil, notInt
			}
			if math.IsInf(f, 0) || math.IsNaN(f) {
				return nil, notInt
			}
			i, _ := new(big.Float).SetFloat64(f).Int(nil)
			return i, nil
		}
		i, ok := new(big.Int).SetString(s, 10)
		if !ok {
			return nil, notInt
		}
		return i, nil
	case string:
		return pyIntFromString(t)
	}
	return nil, notInt
}

func pyIntFromString(s string) (*big.Int, error) {
	notInt := errors.New("not an integer")
	s = strings.TrimFunc(s, pySpace)
	sign := ""
	if s != "" && (s[0] == '+' || s[0] == '-') {
		if s[0] == '-' {
			sign = "-"
		}
		s = s[1:]
	}
	if s == "" || s[0] == '_' || s[len(s)-1] == '_' || strings.Contains(s, "__") {
		return nil, notInt
	}
	digits := strings.ReplaceAll(s, "_", "")
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return nil, notInt
		}
	}
	if len(digits) > maxIntDigits {
		return nil, notInt
	}
	i, _ := new(big.Int).SetString(sign+digits, 10)
	return i, nil
}

// cmpIntTime compares a whole number of seconds since the epoch with now,
// exactly. (Python compares with now as a float of microseconds; a
// microsecond is never within a float's error of a whole second, so the
// verdicts agree.)
func cmpIntTime(secs *big.Int, now time.Time) int {
	billion := big.NewInt(1e9)
	lhs := new(big.Int).Mul(secs, billion)
	rhs := new(big.Int).Mul(big.NewInt(now.Unix()), billion)
	rhs.Add(rhs, big.NewInt(int64(now.Nanosecond())))
	return lhs.Cmp(rhs)
}

// truthy is Python's bool(x) for a JSON value.
func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case []any:
		return len(t) > 0
	case map[string]any:
		return len(t) > 0
	case json.Number:
		if strings.ContainsAny(string(t), ".eE") {
			f, _ := strconv.ParseFloat(string(t), 64)
			return f != 0
		}
		i, _ := new(big.Int).SetString(string(t), 10)
		return i == nil || i.Sign() != 0
	}
	return true
}

// validateClaims is PyJWT._validate_claims with the SDK's options, in
// PyJWT's order, with PyJWT's messages. with no leeway.
func validateClaims(p map[string]any, now time.Time) error {
	for _, c := range []string{"exp", "aud", "iss"} {
		if p[c] == nil {
			return fmt.Errorf("Token is missing the %q claim", c)
		}
	}
	if v, ok := p["iat"]; ok {
		iat, err := pyInt(v)
		if err != nil {
			return errors.New("Issued At claim (iat) must be an integer.")
		}
		if cmpIntTime(iat, now) > 0 {
			return errors.New("The token is not yet valid (iat)")
		}
	}
	if v, ok := p["nbf"]; ok {
		nbf, err := pyInt(v)
		if err != nil {
			return errors.New("Not Before claim (nbf) must be an integer.")
		}
		if cmpIntTime(nbf, now) > 0 {
			return errors.New("The token is not yet valid (nbf)")
		}
	}
	exp, err := pyInt(p["exp"])
	if err != nil {
		return errors.New("Expiration Time claim (exp) must be an integer.")
	}
	if cmpIntTime(exp, now) <= 0 {
		return errors.New("Signature has expired")
	}
	if iss, ok := p["iss"].(string); !ok {
		return errors.New("Payload Issuer (iss) must be a string")
	} else if iss != Issuer {
		return errors.New("Invalid issuer")
	}
	if !truthy(p["aud"]) {
		return errors.New(`Token is missing the "aud" claim`)
	}
	var auds []any
	switch a := p["aud"].(type) {
	case string:
		auds = []any{a}
	case []any:
		auds = a
	default:
		return errors.New("Invalid claim format in token")
	}
	match := false
	for _, a := range auds {
		s, ok := a.(string)
		if !ok {
			return errors.New("Invalid claim format in token")
		}
		match = match || s == Audience
	}
	if !match {
		return errors.New("Audience doesn't match")
	}
	if v, ok := p["sub"]; ok {
		if _, ok := v.(string); !ok {
			return errors.New("Subject must be a string")
		}
	}
	if v, ok := p["jti"]; ok {
		if _, ok := v.(string); !ok {
			return errors.New("JWT ID must be a string")
		}
	}
	return nil
}
