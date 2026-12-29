package voice

import (
	"strings"
	"unicode/utf8"

	"github.com/voqalize/voqalize-go/internal/callguard"
)

// leak is a unit's verdict on whether it is a function call written as text
// (Python's _Unit.leaked: None, False, True).
type leak int8

const (
	// undecided: the opening could still be a call.
	undecided leak = iota
	// speech: the unit is speech (Python's False).
	speech
	// leaked: a call written as text, from its opening or from a point after
	// speech began; nothing more of it is spoken (Python's True).
	leaked
)

// unit is one model turn, held by identity while it is still being written
// (Python's _Unit). It also holds back the unit's opening while that opening
// could still be a function call the model wrote out as text, and, once it
// is speaking, the short tail that could still be the start of one.
//
// Its fields are the turn's goroutine's; content is the core's history
// entry, read and changed only through the Provider under the core's lock.
type unit[M comparable] struct {
	// content is the provider's model turn, in the context from the moment
	// the unit opens.
	content M
	// socket is the number of the socket it was spoken on (VoiceCore.socket).
	socket int
	// held is text not yet spoken, because the opening is still undecided.
	held []string
	// leaked is the verdict (see leak).
	leaked leak
	// malformed: the response ended malformed; the call it tried never ran.
	malformed bool
	// called: the model made a real function call in this unit.
	called bool
	// responses is the turn holding this unit's function responses, right
	// after the unit in the context once the first tool returns.
	responses    M
	hasResponses bool
	// speaking: a Start for this unit has gone out, and an End is owed.
	speaking bool
	// tail is the end of speech under way that could still be the start of a
	// call written as text ("default", `{"na`, one backtick).
	tail string
	// said is every piece released to be spoken, in order.
	said []string
}

// release takes one piece of text and returns what may be spoken now
// (Python's _Unit.release).
func (u *unit[M]) release(text string) []string {
	if u.leaked == leaked {
		return nil
	}
	var pieces []string
	if u.leaked == undecided {
		u.held = append(u.held, text)
		call, decided := callguard.LooksLikeCall(strings.Join(u.held, ""))
		switch {
		case !decided:
			return nil
		case call:
			u.leaked = leaked
			return nil
		}
		u.leaked = speech
		pieces, u.held = u.held, nil
	} else {
		pieces = []string{text}
	}
	var out []string
	for _, piece := range pieces {
		out = append(out, u.scan(piece)...)
	}
	return out
}

// settle closes the unit and returns held text that turned out to be speech
// (Python's _Unit.settle).
func (u *unit[M]) settle(malformed bool) []string {
	u.malformed = malformed
	if malformed && u.leaked == undecided {
		u.leaked = leaked
	}
	var out []string
	if u.leaked == undecided {
		u.leaked = speech
		held := u.held
		u.held = nil
		for _, piece := range held {
			out = append(out, u.scan(piece)...)
		}
	}
	if u.tail != "" && u.leaked == speech && !malformed {
		out = append(out, u.tail)
		u.said = append(u.said, u.tail)
	}
	u.tail = ""
	return out
}

// scan is speech under way: text less anything from a call marker on, and
// less the tail that could still become one (Python's _Unit._scan). The
// released text keeps the piece boundaries it arrived with: the old tail,
// then the new piece. Positions are code points, as Python's.
func (u *unit[M]) scan(text string) []string {
	if u.leaked == leaked {
		return nil
	}
	// The character before the tail, so a marker must start a word.
	context := ""
	if n := len(u.said); n > 0 {
		last := u.said[n-1]
		_, size := utf8.DecodeLastRuneInString(last)
		context = last[len(last)-size:]
	}
	full := context + u.tail + text
	rs := []rune(full)
	start := utf8.RuneCountInString(context)
	split := start + utf8.RuneCountInString(u.tail)
	var end int
	if hit := callguard.SpokenCallIndex(full, start); hit >= 0 {
		end, u.leaked, u.tail = hit, leaked, ""
	} else {
		end = callguard.TailStart(full, start)
		u.tail = string(rs[end:])
	}
	var out []string
	if a := min(end, split); a > start {
		out = append(out, string(rs[start:a]))
	}
	if end > split {
		out = append(out, string(rs[split:end]))
	}
	u.said = append(u.said, out...)
	return out
}

// failedCall reports whether the model tried to call a tool here, nothing
// ran, and it did not go on to make a real call (Python's failed_call).
func (u *unit[M]) failedCall() bool {
	return (u.leaked == leaked || u.malformed) && !u.called
}
