package callguard

// The speaking unit's half of the guard (phase 4, VC): where a marker of a
// call written as text starts in speech already under way, and how much of
// the end of a piece could still become one. Python's private
// voqalize.sdk.voice helpers _SPOKEN_CALL.search(text, start), _tail_start and
// _may_open_spoken_call. Positions are code points, as Python's len counts.

// tailScan caps how far back a held tail may start (Python's _TAIL_SCAN): a
// head's length at most, bar whitespace inside a JSON opening.
const tailScan = 64

// spokenCallHeads are the literal heads of a spoken-call marker
// (_SPOKEN_CALL_HEADS), lowercase.
var spokenCallHeads = []string{
	"```",
	"<tool_call",
	"<tool_code",
	"<function_call",
	"certain_tool_call",
	"default_api:",
	"default_api.",
}

// MaxSpokenCallHead is the length of the longest spoken-call head, in code
// points: the most a speaking unit's held tail holds outside a JSON opening.
var MaxSpokenCallHead = func() int {
	n := 0
	for _, h := range spokenCallHeads {
		n = max(n, len(h))
	}
	return n
}()

// SpokenCallIndex returns where the first marker of a function call written
// as text (see [SpokenCall]) starts in text at or after the code point
// start, in code points, or -1 when there is none: Python's
// _SPOKEN_CALL.search(text, start). As Python's re does with a start
// position, the look-behind that makes a letter head start a word reads the
// code point before start.
func SpokenCallIndex(text string, start int) int {
	rs := []rune(text)
	for i := max(start, 0); i < len(rs); i++ {
		if spokenCallAt(rs, i) {
			return i
		}
	}
	return -1
}

// TailStart returns where the end of text could still be the start of a call
// written as text, in code points, searching from the code point start, or
// the length of text in code points when it cannot (Python's _tail_start):
// so a piece that ends on a space, a full stop or any Devanagari holds
// nothing back. A letter head (certain_tool_call, default_api:) counts only
// where it starts a word; the code point before start is the one already
// spoken before it.
func TailStart(text string, start int) int {
	rs := []rune(text)
	for i := max(start, len(rs)-tailScan, 0); i < len(rs); i++ {
		ch := rs[i]
		switch ch {
		case '`', '<', '{':
		case 'c', 'C', 'd', 'D':
			if i > 0 && IsWord(rs[i-1]) {
				continue
			}
		default:
			continue
		}
		if mayOpenSpokenCall(rs[i:]) {
			return i
		}
	}
	return len(rs)
}

// MayOpenSpokenCall reports whether s is a strict prefix of a spoken-call
// marker, so the next piece could complete it (Python's
// _may_open_spoken_call).
func MayOpenSpokenCall(s string) bool { return mayOpenSpokenCall([]rune(s)) }

func mayOpenSpokenCall(rs []rune) bool {
	low, ascii := lowerASCII(rs)
	if ascii {
		for _, h := range spokenCallHeads {
			if len(low) <= len(h) && h[:len(low)] == low {
				return true
			}
		}
	}
	// _JSON_OPENING.fullmatch(s): \{\s*(?:(["'])([a-z]*)(?:\1\s*)?)? with
	// re.IGNORECASE.
	if len(rs) == 0 || rs[0] != '{' {
		return false
	}
	i := 1
	for i < len(rs) && isSpace(rs[i]) {
		i++
	}
	if i == len(rs) {
		return true // no key yet
	}
	quote := rs[i]
	if quote != '"' && quote != '\'' {
		return false
	}
	i++
	keyStart := i
	for i < len(rs) && isLetterIgnoringCase(rs[i]) {
		i++
	}
	key := rs[keyStart:i]
	if i == len(rs) {
		// The key may still grow: any call key it is a prefix of.
		k, ok := lowerASCII(key)
		if !ok {
			return false
		}
		for name := range CallKeys {
			if len(k) <= len(name) && name[:len(k)] == k {
				return true
			}
		}
		return false
	}
	if rs[i] != quote {
		return false
	}
	i++
	for i < len(rs) && isSpace(rs[i]) {
		i++
	}
	if i != len(rs) {
		return false
	}
	// The key's closing quote has come; only a call's key can still become one.
	k, ok := lowerASCII(key)
	return ok && CallKeys[k]
}

// isLetterIgnoringCase reports whether [a-z] matches r under re.IGNORECASE.
func isLetterIgnoringCase(r rune) bool {
	if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
		return true
	}
	_, ok := ignoreCase[r]
	return ok
}

// lowerASCII is Python's str.lower() of rs when the result is ASCII, and
// whether it is. Only A-Z and the Kelvin sign (U+212A, "k") lower to ASCII
// from outside a-z; any other code point outside ASCII lowers to text with
// no ASCII in it (U+0130's "i̇" carries a combining dot), so no head or key
// can start with it.
func lowerASCII(rs []rune) (string, bool) {
	b := make([]byte, 0, len(rs))
	for _, r := range rs {
		switch {
		case r >= 'A' && r <= 'Z':
			b = append(b, byte(r-'A'+'a'))
		case r < 0x80:
			b = append(b, byte(r))
		case r == 0x212A:
			b = append(b, 'k')
		default:
			return "", false
		}
	}
	return string(b), true
}
