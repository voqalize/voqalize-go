package stage

import (
	"regexp"
	"slices"
	"strings"
)

// Hearing a promise in one sentence of a reply (Python's stage.promises).
//
// A sentence promises a move in one of two ways. It says one of the move's
// claims — a phrase written out for it, "opening the * calendar". Or it has
// the shape of a promise about one of the move's objects: a first person
// saying what it is about to do ("I'll", "I'm", "let me", "voy a", "te
// abro"), then a verb, then, a few words on, a thing the move acts on ("the
// calendar", "three nights", "las habitaciones").
//
// What is never a promise: a question (an offer); a sentence that only names
// the thing; a negation ("I'm not opening the calendar"); a condition ("If
// you like, I'll open the calendar"); and the past ("I opened the
// calendar"), which reports a move rather than promising one.
//
// Everything is compared folded ([Tokens]: NFKC, case folded, Latin accents
// off) and on whole words.

// ClaimGap is the most words a * in a claim stands for, and the most words
// between a promise's verb and its object (none is fine too).
const ClaimGap = 3

// VerbReach is the most words from a promise's lead to its verb ("I'll just
// quickly open"): the verb is one of the next this many words.
const VerbReach = 3

// ClaimIn reports whether sentence says claim, as whole folded words, each *
// in it standing for up to ClaimGap words.
func ClaimIn(claim, sentence string) bool {
	words := Tokens(sentence)
	var parts [][]string
	for _, p := range strings.Split(claim, "*") {
		parts = append(parts, Tokens(p))
	}
	for i := range words {
		if claimAt(parts, words, i, 0) {
			return true
		}
	}
	return false
}

// pySlice is Python's xs[i:j], clamped.
func pySlice(xs []string, i, j int) []string {
	i, j = min(i, len(xs)), min(j, len(xs))
	if i > j {
		return nil
	}
	return xs[i:j]
}

func claimAt(parts [][]string, words []string, i, k int) bool {
	part := parts[k]
	if !slices.Equal(pySlice(words, i, i+len(part)), part) {
		return false
	}
	j := i + len(part)
	if k == len(parts)-1 {
		return true
	}
	for gap := 0; gap <= ClaimGap; gap++ {
		if claimAt(parts, words, j+gap, k+1) {
			return true
		}
	}
	return false
}

// leadKind is which of Python's lead tables a lead comes from, and so what
// its verb must look like.
type leadKind int

const (
	anyVerb leadKind = iota
	ingLead
	infinitiveLead
	gerundLead
)

type lead struct {
	words []string
	kind  leadKind
}

// leads is Python's _LEADS, in its order (_ANY_VERB, _ING, _INFINITIVE,
// _GERUND): the first lead that yields verbs wins.
var leads = func() []lead {
	var out []lead
	add := func(kind leadKind, phrases ...string) {
		for _, p := range phrases {
			out = append(out, lead{strings.Fields(p), kind})
		}
	}
	add(anyVerb, "i'll", "i will", "let me", "i'm going to", "i am going to", "i'm about to",
		"i am about to", "we'll", "let's")
	add(ingLead, "i'm", "i am", "we're")
	add(infinitiveLead, "voy a", "vamos a", "dejame", "permiteme", "deja que", "ahora mismo voy a")
	add(gerundLead, "estoy", "estamos")
	return out
}()

func wordSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

// esVerbs is Python's _ES_VERBS: Spanish first-person verbs that are the
// promise themselves (folded: no accents).
var esVerbs = wordSet("abro", "muestro", "enseno", "busco", "reviso", "consulto", "compruebo",
	"verifico", "miro", "cargo", "pongo", "selecciono", "elijo", "escojo", "marco", "preparo",
	"lleno", "relleno", "completo", "envio", "mando", "agrego", "anado", "traigo", "saco")

const clitics = `(?:me|te|se|lo|la|le|los|las|les|nos)*`

var (
	ingForm        = regexp.MustCompile(`^(?:[a-z]{2,}ing)$`)
	infinitiveForm = regexp.MustCompile(`^(?:[a-z]{2,}(?:ar|er|ir)` + clitics + `)$`)
	gerundForm     = regexp.MustCompile(`^(?:[a-z]{2,}(?:ando|iendo|yendo)` + clitics + `)$`)
)

// notWords turn a promise into its opposite (Python's _NOT).
var notWords = wordSet("not", "never", "no", "nunca", "jamas", "won't", "can't", "cannot")

// ifWords before a lead make it a condition (Python's _IF).
var ifWords = wordSet("if", "when", "whenever", "cuando")

// siIf is what follows a Spanish "si" that is "if" (Python's _SI_IF).
var siIf = wordSet("quieres", "quiere", "prefieres", "prefiere", "deseas", "desea", "te", "le", "me", "lo", "la")

func conditional(words []string) bool {
	for j, w := range words {
		if ifWords[w] || (w == "si" && j+1 < len(words) && siIf[words[j+1]]) {
			return true
		}
	}
	return false
}

func names(word, obj string) bool {
	return word == obj || word == obj+"s" || word == obj+"es" ||
		(strings.HasSuffix(obj, "y") && word == obj[:len(obj)-1]+"ies")
}

func objectAt(words []string, i int, objects [][]string) (int, bool) {
	for _, obj := range objects {
		n := len(obj)
		last := i + n - 1
		if last < len(words) && slices.Equal(pySlice(words, i, last), obj[:n-1]) && names(words[last], obj[n-1]) {
			return i + n, true
		}
	}
	return 0, false
}

func verbsAfter(words []string, at int, l lead) []int {
	var fits *regexp.Regexp
	switch l.kind {
	case ingLead:
		fits = ingForm
	case infinitiveLead:
		fits = infinitiveForm
	case gerundLead:
		fits = gerundForm
	}
	var out []int
	for j := at; j < min(at+VerbReach, len(words)); j++ {
		if notWords[words[j]] {
			break
		}
		if fits == nil || fits.MatchString(words[j]) {
			out = append(out, j)
		}
	}
	return out
}

// PromiseIn returns the words of sentence that promise to act on one of
// objects, from the verb to the object ("opening the rooms", "open the
// calendar"), as folded words joined by spaces, and true; or false when it
// makes no such promise. A question is not checked here: the caller skips
// it, as it skips it for a claim.
func PromiseIn(objects []string, sentence string) (string, bool) {
	words := Tokens(sentence)
	var wanted [][]string
	for _, o := range objects {
		if t := Tokens(o); len(t) > 0 {
			wanted = append(wanted, t)
		}
	}
	if len(wanted) == 0 {
		return "", false
	}
	for i := range words {
		if conditional(words[:i]) {
			return "", false
		}
		if i > 0 && notWords[words[i-1]] {
			continue
		}
		var verbs []int
		if esVerbs[words[i]] {
			verbs = []int{i}
		} else {
			for _, l := range leads {
				if slices.Equal(pySlice(words, i, i+len(l.words)), l.words) {
					verbs = verbsAfter(words, i+len(l.words), l)
					if len(verbs) > 0 {
						break
					}
				}
			}
		}
		for _, v := range verbs {
			for k := v + 1; k < min(v+2+ClaimGap, len(words)); k++ {
				if end, ok := objectAt(words, k, wanted); ok {
					return strings.Join(words[v:end], " "), true
				}
			}
		}
	}
	return "", false
}
