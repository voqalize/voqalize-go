package stage

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/voqalize/voqalize-go/internal/pyunicode"
)

// Cues in a reply: the page moves when the voice says the sentence (Python's
// stage.cues).
//
// A tool call moves the page once, when the model has finished writing — and
// a model writes a whole reply in about a second, which the voice then takes
// fifteen to say. A reply that walks through three steps would have the page
// at the first and the voice at the third. So the model writes its moves
// into the reply, right before the first word of the sentence they belong
// to:
//
//	It's an oasis in the desert. {show: Included with Your Stay} Everything
//	is included. {show: Explorations} There are nearly fifty to choose from.
//
// [CueParser] takes one unit of speech as it streams, chunk by chunk, and
// hands back the text with the cues taken out — the voice never reads one —
// and each cue as a [RawCue], with the spoken text that follows it (At) and
// how many characters were said before it (Before). The page segments At
// into words the same way it segments what it hears, so the brain never
// splits words itself and anchors work in any script.
//
// The grammar:
//
//	cue  := "{" verb [ ":" arg ( "|" arg ){0,3} ] "}"
//	verb := [a-z]{2,12}      one of the brain's registered verbs
//	arg  := at most 80 characters, no braces or newline; trimmed
//
// Anything else in braces is not spoken either, and a cue whose verb is not
// registered is dropped. A brace the model opens and never closes is given
// up once it runs past [MaxCue], and what followed it is spoken.
//
// The model does not always write cues. Each sentence, once complete, is
// handed to an optional Auto backstop with the cues the model placed in it
// that will actually be sent — a Check (the director's resolver) runs on
// them first, so a cue it drops leaves the sentence to the backstop rather
// than silencing it. Whatever cues the backstop returns are anchored to the
// sentence's start like the model's own, or, with an offset, to the word at
// that offset: a sentence naming four places can ring four times.
//
// Every count here is in Unicode code points, as Python's len counts.

// MaxCue is the longest a cue may run, braces included, before it is given
// up as text.
const MaxCue = 220

// MaxArg is the longest one argument may be.
const MaxArg = 80

// AtChars is how much of the following spoken text a cue carries as At.
const AtChars = 48

// ReleaseTokens is how many whitespace-separated tokens must follow a cue
// before it is released...
const ReleaseTokens = 3

// ReleaseChars is ...or how many characters, in a script written without
// spaces (Thai, Lao, Myanmar, Khmer, kana, CJK ideographs, half-width
// katakana).
const ReleaseChars = 12

// Sentences returns text cut into its sentences, by the same ends a cue's
// sentence has, and at every line break; each one stripped, empty ones left
// out. A sentence ends at a full stop, question or exclamation mark, ellipsis
// or danda with whitespace after it — so "$39.99" and a stop still at the end
// of a chunk do not end one — or at a full-width stop, which never needs a
// space.
func Sentences(text string) []string {
	out := []string{}
	for _, line := range strings.Split(text, "\n") {
		rs := []rune(line)
		start := 0
		for k := range rs {
			if endsAt(rs, k) {
				if s := pyunicode.Strip(string(rs[start : k+1])); s != "" {
					out = append(out, s)
				}
				start = k + 1
			}
		}
		if s := pyunicode.Strip(string(rs[start:])); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// endsAt is Python's _END matching at rs[k]: a full stop, question or
// exclamation mark, ellipsis or danda with whitespace after it, or a
// full-width stop.
func endsAt(rs []rune, k int) bool {
	switch rs[k] {
	case '.', '!', '?', '\u2026', '\u0964', '\u0965':
		return k+1 < len(rs) && pyunicode.IsSpace(rs[k+1])
	case '\u3002', '\uff01', '\uff1f':
		return true
	}
	return false
}

// searchEnd is _END.search(rs, from): where the first sentence end at or
// after from ends, or -1.
func searchEnd(rs []rune, from int) int {
	for k := from; k < len(rs); k++ {
		if endsAt(rs, k) {
			return k + 1
		}
	}
	return -1
}

// spaceless is Python's _SPACELESS: a script written without spaces.
func spaceless(r rune) bool {
	return (r >= 0x0e00 && r <= 0x0eff) || (r >= 0x1000 && r <= 0x109f) || (r >= 0x1780 && r <= 0x17ff) ||
		(r >= 0x3040 && r <= 0x30ff) || (r >= 0x3400 && r <= 0x4dbf) || (r >= 0x4e00 && r <= 0x9fff) ||
		(r >= 0xf900 && r <= 0xfaff) || (r >= 0xff66 && r <= 0xff9f)
}

func hasSpaceless(rs []rune) bool { return slices.ContainsFunc(rs, spaceless) }

// fields is Python's str.split() over code points.
func fields(rs []rune) []string { return pyunicode.Fields(string(rs)) }

// sentenceChars is the most of a cue's sentence a RawCue carries, for the
// logs (Python's _SENTENCE_CHARS).
const sentenceChars = 160

// head is s[:n] in code points.
func head(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n])
}

// clip is Python's _clip: text cut to AtChars, on a space when one falls
// inside.
func clip(text string) string {
	rs := []rune(text)
	if len(rs) <= AtChars {
		return text
	}
	if rs[AtChars] == ' ' {
		return string(rs[:AtChars])
	}
	cut := rs[:AtChars]
	if space := lastIndex(cut, ' '); space > 0 {
		return string(cut[:space])
	}
	return string(cut)
}

func index(rs []rune, r rune, from int) int {
	if i := slices.Index(rs[from:], r); i >= 0 {
		return from + i
	}
	return -1
}

func lastIndex(rs []rune, r rune) int {
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i] == r {
			return i
		}
	}
	return -1
}

// parseCue is Python's _parse: a cue's verb and arguments, or false when
// body (from "{" to the first "}") is not one. A cue with no arguments has
// a non-nil empty Args (Python's ()).
func parseCue(body []rune) (string, []string, bool) {
	// _CUE = \{\s*([A-Za-z]+)\s*(?::(.*))?\} (DOTALL), fullmatch; body holds
	// one "}", its last character.
	last := len(body) - 1
	j := 1
	for j < last && pyunicode.IsSpace(body[j]) {
		j++
	}
	from := j
	for j < last && (body[j] >= 'a' && body[j] <= 'z' || body[j] >= 'A' && body[j] <= 'Z') {
		j++
	}
	if j == from {
		return "", nil, false
	}
	verb := strings.ToLower(string(body[from:j]))
	for j < last && pyunicode.IsSpace(body[j]) {
		j++
	}
	if len(verb) < 2 || len(verb) > 12 {
		return "", nil, false
	}
	if j == last {
		return verb, []string{}, true
	}
	if body[j] != ':' {
		return "", nil, false
	}
	raw := string(body[j+1 : last])
	if strings.ContainsAny(raw, "\n\r") {
		return "", nil, false
	}
	parts := strings.Split(raw, "|")
	if len(parts) > MaxArgs {
		return "", nil, false
	}
	args := make([]string, len(parts))
	for i, a := range parts {
		args[i] = strings.Join(pyunicode.Fields(a), " ")
		if n := len([]rune(args[i])); n == 0 || n > MaxArg {
			return "", nil, false
		}
	}
	return verb, args, true
}

// waiting is a cue not yet released (Python's _Waiting).
type waiting struct {
	verb string
	args []string
	// pos is where in the unit's spoken text the words after it begin.
	pos  int
	seq  int
	auto bool
	// resolved is what Check resolved it to; nil before (Python's None).
	resolved []string
}

// AutoCue is one cue a backstop adds: Verb and Args, anchored at the word at
// code point Offset of the sentence it was handed. Offset 0 anchors it at
// the sentence's start (Python's two-element tuple); an offset inside a word
// moves back to that word's start, and one outside the sentence is clamped
// to it.
type AutoCue struct {
	Verb   string
	Args   []string
	Offset int
}

// PlacedCue is one of the model's own cues in a sentence handed to a
// backstop, as it will be sent: its verb and its arguments, resolved.
type PlacedCue struct {
	Verb string
	Args []string
}

// AutoCues is a backstop: given a finished sentence (stripped), its index in
// the unit, and the model's own cues in it that will be sent, in order, it
// returns the cues to add, in order.
type AutoCues func(sentence string, index int, placed []PlacedCue) []AutoCue

// CheckCue is the director's say on one of the model's cues, once its
// sentence is done: the cue to send (its arguments resolved into Resolved),
// and true; or false when it will be dropped (and the director has said
// why).
type CheckCue func(raw RawCue) (RawCue, bool)

// RawCue is a cue taken out of the speech, not yet resolved against the page.
type RawCue struct {
	// Verb is the verb as the model wrote it, lowercased.
	Verb string
	// Args are the arguments as the model wrote them, whitespace collapsed.
	Args []string
	// At is the spoken text that follows the cue, whitespace collapsed, up to
	// AtChars code points cut on a space where one falls; "" when nothing
	// was said after it.
	At string
	// Before is how many code points of the unit's spoken text come before
	// it: the page's clock when it hears no spoken text to follow.
	Before int
	// Unit is which unit of speech of the turn it belongs to.
	Unit int
	// Auto is whether the backstop added it, rather than the model.
	Auto bool
	// Resolved is the arguments Check already resolved them to, sent as they
	// are and not resolved again; nil before that (Python's None). A non-nil
	// empty slice is a cue resolved to no arguments: keep it non-nil. Args
	// stays as the model wrote it, so what the brain shows the model of its
	// own cue is its own grammar.
	Resolved []string
	// Sentence is the sentence it belongs to, as far as it was said (at most
	// 160 code points, whitespace collapsed): for the logs.
	Sentence string
}

// CueParserOptions are a CueParser's optional parts (Python's keyword
// arguments). The zero value has none.
type CueParserOptions struct {
	// Auto is the backstop; nil for none. With one, a cue also waits for its
	// sentence to finish, so that a cue the backstop adds at that sentence's
	// start is sent before it.
	Auto AutoCues
	// Unit is the unit of speech of the turn this parser reads (RawCue.Unit).
	Unit int
	// OnUnknown is told of every well-formed cue whose verb is not one of
	// the parser's verbs, with At "" and Before where it stood.
	OnUnknown func(RawCue)
	// Check settles each of the model's cues once its sentence is done, when
	// there is a backstop; nil for none.
	Check CheckCue
	// Logger receives the parser's log lines (Python's loguru lines, same
	// text and levels); nil is slog.Default().
	Logger *slog.Logger
}

// CueParser is one unit of speech: feed it chunks, get spoken text and cues
// back.
//
// A cue comes back once ReleaseTokens whitespace-separated tokens (or
// ReleaseChars code points of a script written without spaces) have followed
// it, or at Flush, in the order of where it sits in the speech. With a
// backstop, a cue also waits for its sentence to finish.
//
// A CueParser is used from one goroutine; it is not safe for concurrent use.
type CueParser struct {
	verbs map[string]bool
	opts  CueParserOptions
	// said is everything the unit has said so far, in code points: a word
	// split across two chunks is still one word here.
	said    []rune
	pending []rune
	// partial is the incomplete UTF-8 sequence a chunk ended with, held
	// back until the next chunk completes it.
	partial []byte
	waiting []*waiting
	seq     int
	// sentenceFrom is where the next sentence starts; sentences how many
	// came before it; ends where each finished sentence ends.
	sentenceFrom int
	sentences    int
	ends         []int
}

// NewCueParser returns a parser for one unit of speech that knows these
// verbs.
func NewCueParser(verbs []string, opts CueParserOptions) *CueParser {
	set := make(map[string]bool, len(verbs))
	for _, v := range verbs {
		set[v] = true
	}
	return &CueParser{verbs: set, opts: opts}
}

func (p *CueParser) logInfo(msg string) {
	l := p.opts.Logger
	if l == nil {
		l = slog.Default()
	}
	l.Log(context.Background(), slog.LevelInfo, msg)
}

// Feed reads one chunk and returns its speakable part and the cues now
// anchored. A cue still open at the chunk's end waits for the next chunk.
//
// As in Python, where a chunk starts after a space already said, the spaces
// and tabs it opens with are skipped (the space after a removed cue would
// otherwise be said twice); so the spoken text can depend on where the
// chunks end. A chunk is read as code points: a code point split between
// two chunks (a chunk ending part-way through a UTF-8 sequence) is held
// back until the next chunk completes it, so byte-split streaming reads as
// the whole text does; any other byte that is not UTF-8 reads as U+FFFD,
// which a Python str cannot hold.
func (p *CueParser) Feed(chunk string) (string, []RawCue) {
	if len(p.partial) > 0 {
		chunk = string(p.partial) + chunk
		p.partial = nil
	}
	if cut := incompleteTail(chunk); cut < len(chunk) {
		p.partial = []byte(chunk[cut:])
		chunk = chunk[:cut]
	}
	text := append(p.pending[:len(p.pending):len(p.pending)], []rune(chunk)...)
	p.pending = nil
	var out []rune
	i := 0
	for i < len(text) {
		// A space already said, then a cue taken out: the space after the
		// cue would be a second one. Skipped here rather than tidied after,
		// so every recorded position stays true.
		tail := out
		if len(tail) == 0 {
			tail = p.said
		}
		if n := len(tail); n > 0 && (tail[n-1] == ' ' || tail[n-1] == '\t') {
			for i < len(text) && (text[i] == ' ' || text[i] == '\t') {
				i++
			}
		}
		start := index(text, '{', i)
		if start < 0 {
			out = append(out, text[i:]...)
			break
		}
		out = append(out, text[i:start]...)
		end := index(text, '}', start)
		if end < 0 {
			if len(text)-start > MaxCue {
				// Never closed: not a cue. Drop the brace, speak the rest.
				out = append(out, text[start+1:]...)
			} else {
				p.pending = slices.Clone(text[start:])
			}
			break
		}
		body := text[start : end+1]
		verb, args, ok := parseCue(body)
		switch {
		case ok && p.verbs[verb]:
			p.wait(verb, args, len(p.said)+len(out), false)
		case ok:
			p.logInfo("stage: " + pyunicode.Repr(string(body)) + " is not a move of this brain; dropped")
			if p.opts.OnUnknown != nil {
				p.opts.OnUnknown(RawCue{Verb: verb, Args: args, Before: len(p.said) + len(out), Unit: p.opts.Unit})
			}
		}
		// Anything else in braces is not for the voice either.
		i = end + 1
	}
	p.said = append(p.said, out...)
	p.complete(false)
	return string(out), p.release(false)
}

// Flush ends the unit: an unclosed brace is text, and every cue still
// waiting comes back with what followed it.
func (p *CueParser) Flush() (string, []RawCue) {
	if len(p.partial) > 0 {
		// Never completed: each byte reads as U+FFFD, as Feed reads it.
		p.pending = append(p.pending, []rune(string(p.partial))...)
		p.partial = nil
	}
	rest := p.pending
	for len(rest) > 0 && rest[0] == '{' {
		rest = rest[1:]
	}
	p.pending = nil
	p.said = append(p.said, rest...)
	p.complete(true)
	return string(rest), p.release(true)
}

// incompleteTail is where s's trailing incomplete UTF-8 sequence starts:
// the start of a multi-byte code point whose remaining bytes have not come
// yet; len(s) when s ends on a whole code point (or on bytes no later byte
// could make UTF-8).
func incompleteTail(s string) int {
	for i := len(s) - 1; i >= 0 && i >= len(s)-utf8.UTFMax+1; i-- {
		if utf8.RuneStart(s[i]) {
			if !utf8.FullRuneInString(s[i:]) {
				return i
			}
			break
		}
	}
	return len(s)
}

func (p *CueParser) wait(verb string, args []string, pos int, auto bool) {
	p.waiting = append(p.waiting, &waiting{verb: verb, args: args, pos: pos, seq: p.seq, auto: auto})
	p.seq++
}

// complete offers each sentence finished since the last call to the
// backstop, with the model's cues inside it, and queues what it adds at its
// start.
func (p *CueParser) complete(final bool) {
	for {
		end := searchEnd(p.said, p.sentenceFrom)
		if end < 0 {
			if !final || pyunicode.Strip(string(p.said[p.sentenceFrom:])) == "" {
				return
			}
			end = len(p.said)
		}
		start := p.sentenceFrom
		p.sentenceFrom = end
		p.ends = append(p.ends, end)
		body := string(p.said[start:end])
		if p.opts.Auto != nil && pyunicode.Strip(body) != "" {
			p.backstop(start, body)
		}
		p.sentences++
	}
}

// backstop settles the model's cues in one finished sentence, then offers it
// to the backstop with the ones that will be sent, and queues what it adds.
func (p *CueParser) backstop(start int, body string) {
	end := start + len([]rune(body))
	var mine []*waiting
	for _, w := range p.waiting {
		if !w.auto && start <= w.pos && w.pos < end {
			mine = append(mine, w)
		}
	}
	if p.opts.Check != nil {
		kept := mine[:0:0]
		for _, w := range mine {
			if w.resolved != nil {
				kept = append(kept, w)
				continue
			}
			raw := RawCue{
				Verb:     w.verb,
				Args:     slices.Clone(w.args),
				At:       p.at(w.pos, false),
				Before:   w.pos,
				Unit:     p.opts.Unit,
				Sentence: p.sentenceAt(w.pos),
			}
			got, ok := p.opts.Check(raw)
			if !ok {
				p.waiting = slices.DeleteFunc(p.waiting, func(x *waiting) bool { return x == w })
				continue
			}
			resolved := got.Resolved
			if resolved == nil {
				resolved = got.Args
			}
			w.resolved = append([]string{}, resolved...)
			kept = append(kept, w)
		}
		mine = kept
	}
	slices.SortStableFunc(mine, byPlace)
	placed := make([]PlacedCue, len(mine))
	verbs := make([]string, len(mine))
	for i, w := range mine {
		args := w.resolved
		if args == nil {
			args = w.args
		}
		placed[i] = PlacedCue{Verb: w.verb, Args: slices.Clone(args)}
		verbs[i] = w.verb
	}
	text := pyunicode.Strip(body)
	first := start + len([]rune(body)) - len([]rune(pyunicode.LStrip(body)))
	added := p.opts.Auto(text, p.sentences, placed)
	if len(added) == 0 {
		why := "nothing fits"
		if len(placed) > 0 {
			why = "the model placed " + strings.Join(verbs, ", ")
		}
		p.logInfo(fmt.Sprintf("stage: backstop sentence %d: none (%s) %s",
			p.sentences, why, pyunicode.Repr(head(text, sentenceChars))))
		return
	}
	textRunes := []rune(text)
	for _, cue := range added {
		if !p.verbs[cue.Verb] {
			p.logInfo("stage: backstop cue " + pyunicode.Repr(cue.Verb) + " is not a move; dropped")
			continue
		}
		pos := first + wordStart(textRunes, cue.Offset)
		p.logInfo(fmt.Sprintf("stage: backstop sentence %d: added {%s: %s} at %d %s",
			p.sentences, cue.Verb, strings.Join(cue.Args, " | "), pos-first,
			pyunicode.Repr(head(text, sentenceChars))))
		p.wait(cue.Verb, append([]string{}, cue.Args...), pos, true)
	}
}

func byPlace(a, b *waiting) int {
	if a.pos != b.pos {
		return a.pos - b.pos
	}
	return a.seq - b.seq
}

// wordStart is offset moved back to the start of the word it falls in,
// clamped to text.
func wordStart(text []rune, offset int) int {
	at := max(0, min(offset, len(text)))
	for at > 0 && !pyunicode.IsSpace(text[at-1]) {
		at--
	}
	return at
}

// sentenceAt is the sentence pos sits in, as far as it has been said.
func (p *CueParser) sentenceAt(pos int) string {
	start, end := 0, len(p.said)
	found := false
	for _, e := range p.ends {
		if e <= pos {
			start = max(start, e)
		} else if !found || e < end {
			end, found = e, true
		}
	}
	return head(strings.Join(fields(p.said[start:end]), " "), sentenceChars)
}

func (p *CueParser) ready(pos int) bool {
	if p.opts.Auto != nil && pos >= p.sentenceFrom {
		// Its sentence is not finished, so the backstop has not yet had its
		// say: a cue it adds at the sentence's start must go first.
		return false
	}
	after := p.said[pos:]
	tokens := fields(after)
	complete := len(tokens) - 1
	if len(after) > 0 && pyunicode.IsSpace(after[len(after)-1]) {
		complete = len(tokens)
	}
	if complete >= ReleaseTokens {
		return true
	}
	return hasSpaceless(after) && len([]rune(strings.Join(tokens, ""))) >= ReleaseChars
}

func (p *CueParser) at(pos int, final bool) string {
	after := p.said[pos:]
	if !final && !hasSpaceless(after) && (len(after) == 0 || !pyunicode.IsSpace(after[len(after)-1])) {
		// The last token may still be growing in the next chunk.
		cut := max(lastIndex(after, ' '), lastIndex(after, '\t'), lastIndex(after, '\n'), 0)
		after = after[:cut]
	}
	return clip(strings.Join(fields(after), " "))
}

func (p *CueParser) release(final bool) []RawCue {
	slices.SortStableFunc(p.waiting, byPlace)
	var done []RawCue
	for len(p.waiting) > 0 && (final || p.ready(p.waiting[0].pos)) {
		w := p.waiting[0]
		p.waiting = p.waiting[1:]
		done = append(done, RawCue{
			Verb:     w.verb,
			Args:     w.args,
			At:       p.at(w.pos, final),
			Before:   w.pos,
			Unit:     p.opts.Unit,
			Auto:     w.auto,
			Resolved: w.resolved,
			Sentence: p.sentenceAt(w.pos),
		})
	}
	return done
}
