// Package callguard is the SDK's leaked-call guard: how a reply that is a
// function call written out as text is told from speech (Python's private
// voqalize.sdk.voice helpers _CALL_KEYS, _looks_like_call and _SPOKEN_CALL).
//
// Phase 3 uses it to refuse a verb that names a call (stage.Move.Validate)
// and to check that no cue trips the guard (stage.CheckSpec); phase 4's
// VoiceCore holds speech back with the same functions, so the two can never
// disagree.
package callguard

import (
	"sort"
	"strings"

	"github.com/voqalize/voqalize-go/internal/pyunicode"
)

// isSpace is Python's str.isspace() from the pinned Python's own tables
// (Unicode 15.0.0), not Go's unicode package, whose tables move with Go.
var isSpace = pyunicode.IsSpace

// CallKeys are the words that name a function call in a JSON-ish opening
// ({"name": …): Python's _CALL_KEYS. A cue's verb is never one of them.
var CallKeys = map[string]bool{
	"name":       true,
	"function":   true,
	"tool":       true,
	"call":       true,
	"args":       true,
	"arguments":  true,
	"action":     true,
	"parameters": true,
}

// LooksLikeCall is Python's _looks_like_call: whether a unit that opens with
// text is a function call written as text. decided false means the opening
// is still a prefix of one and the next piece decides (Python's None); call
// is then false. Owner: GN.
func LooksLikeCall(text string) (call, decided bool) {
	s := casefold(strings.TrimLeftFunc(text, isSpace))
	if s == "" {
		return false, false
	}
	if hasHead(s, callHeads) {
		return true, true
	}
	for _, head := range callHeads {
		if strings.HasPrefix(head, s) {
			return false, false
		}
	}
	wrapped := strings.IndexByte(wrappers, s[0]) >= 0
	if wrapped {
		s = strings.TrimLeft(s, wrappers+" \t\r\n")
		if s == "" {
			return false, false
		}
		if hasHead(s, callHeads) {
			return true, true
		}
	}
	end := identifier(s)
	if end == 0 {
		return false, true
	}
	if strings.Contains(s[:end], "_") {
		// `read_screen(`, `open_itinerary:`: nobody says an underscore.
		return true, true
	}
	if !wrapped {
		return false, true
	}
	if end == len(s) {
		return false, false
	}
	return CallKeys[s[:end]] && strings.IndexByte("\"':", s[end]) >= 0, true
}

// callHeads are how a function call written as text begins (_CALL_HEADS).
var callHeads = []string{
	"```",
	"tool_call",
	"tool_code",
	"tool_use",
	"certain_tool_call",
	"function_call",
	"functions.",
	"default_api",
	"print(default_api",
}

// wrappers open a JSON object, a list, a tag or a quote (_WRAPPERS).
const wrappers = "{[<\"'"

func hasHead(s string, heads []string) bool {
	for _, h := range heads {
		if strings.HasPrefix(s, h) {
			return true
		}
	}
	return false
}

// identifier is the length of _IDENTIFIER's match ([a-z_][a-z0-9_]*) at the
// start of s, 0 for none.
func identifier(s string) int {
	i := 0
	for i < len(s) {
		c := s[i]
		if c == '_' || c >= 'a' && c <= 'z' || i > 0 && c >= '0' && c <= '9' {
			i++
			continue
		}
		break
	}
	return i
}

// casefold is Python's str.casefold as far as the guard can tell: ASCII
// lowercased, and every code point whose casefold holds an ASCII character
// replaced by that casefold. Any other code point folds to text with no ASCII
// in it, which no head, wrapper or identifier holds, so it is kept as it is.
func casefold(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + 'a' - 'A')
		case r < 0x80:
			b.WriteRune(r)
		default:
			if f, ok := fold[r]; ok {
				b.WriteString(f)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// SpokenCall reports whether text holds a marker of a function call written
// as text after speech has started (Python's _SPOKEN_CALL.search(text) is not
// None): a code fence, a call tag, certain_tool_call, default_api: or
// default_api., or a JSON opening whose first key is one of CallKeys, in any
// case. Owner: GN.
func SpokenCall(text string) bool {
	rs := []rune(text)
	for i := range rs {
		if spokenCallAt(rs, i) {
			return true
		}
	}
	return false
}

// spokenCallKeys are CallKeys, sorted (the regex's alternation).
var spokenCallKeys = func() []string {
	keys := make([]string, 0, len(CallKeys))
	for k := range CallKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}()

// spokenCallAt reports whether _SPOKEN_CALL matches at rs[i]:
//
//	```|<(?:tool_call|tool_code|function_call)
//	|(?<!\w)(?:certain_tool_call|default_api[:.])
//	|\{\s*["'](?:<keys>)["']\s*:
//
// with re.IGNORECASE, as Python's re reads it.
func spokenCallAt(rs []rune, i int) bool {
	if literalAt(rs, i, "```") >= 0 {
		return true
	}
	if rs[i] == '<' {
		for _, tag := range []string{"tool_call", "tool_code", "function_call"} {
			if literalAt(rs, i+1, tag) >= 0 {
				return true
			}
		}
	}
	if i == 0 || !IsWord(rs[i-1]) {
		if literalAt(rs, i, "certain_tool_call") >= 0 {
			return true
		}
		if j := literalAt(rs, i, "default_api"); j >= 0 && j < len(rs) && (rs[j] == ':' || rs[j] == '.') {
			return true
		}
	}
	if rs[i] != '{' {
		return false
	}
	j := i + 1
	for j < len(rs) && isSpace(rs[j]) {
		j++
	}
	if j >= len(rs) || rs[j] != '"' && rs[j] != '\'' {
		return false
	}
	for _, key := range spokenCallKeys {
		k := literalAt(rs, j+1, key)
		if k < 0 || k >= len(rs) || rs[k] != '"' && rs[k] != '\'' {
			continue
		}
		k++
		for k < len(rs) && isSpace(rs[k]) {
			k++
		}
		if k < len(rs) && rs[k] == ':' {
			return true
		}
	}
	return false
}

// literalAt matches lit (ASCII) at rs[i] the way re.IGNORECASE matches it
// and returns the index after it, or -1.
func literalAt(rs []rune, i int, lit string) int {
	if i+len(lit) > len(rs) {
		return -1
	}
	for k := 0; k < len(lit); k++ {
		if !sameIgnoringCase(rs[i+k], lit[k]) {
			return -1
		}
	}
	return i + len(lit)
}

// sameIgnoringCase reports whether re.IGNORECASE matches r with the ASCII
// character c.
func sameIgnoringCase(r rune, c byte) bool {
	if c >= 'a' && c <= 'z' {
		if r == rune(c) || r == rune(c-'a'+'A') {
			return true
		}
		l, ok := ignoreCase[r]
		return ok && l == c
	}
	return r == rune(c)
}

// IsWord reports whether Python's re \w (str pattern) matches r, with
// Python's Unicode tables.
func IsWord(r rune) bool { return inRanges(wordRanges, r) }

// IsPrintable is Python's str.isprintable() for one character, with
// Python's Unicode tables: repr writes it as itself rather than escaped.
func IsPrintable(r rune) bool { return !inRanges(unprintableRanges, r) }

type runeRange struct{ lo, hi rune }

func inRanges(rs []runeRange, r rune) bool {
	i := sort.Search(len(rs), func(i int) bool { return rs[i].hi >= r })
	return i < len(rs) && rs[i].lo <= r
}
