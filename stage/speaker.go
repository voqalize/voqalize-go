package stage

import "github.com/voqalize/voqalize-go"

// cuedSpeaker is the Speaker Stage.Cued returns: Python's cued(turn), one
// call per speech event. It is used from the hook's goroutine only; the
// Stage it feeds takes its own lock, and its parser's callbacks (Check,
// OnUnknown, the backstop) run with the Stage unlocked.
type cuedSpeaker struct {
	s      *Stage
	out    voqalize.Speaker
	unit   int
	opened bool
	// parser reads the open unit. Python makes the unit-0 parser up front;
	// here it is made when first needed, which reads the same.
	parser *CueParser
}

func (c *cuedSpeaker) current() *CueParser {
	if c.parser == nil {
		c.parser = c.s.parser(c.unit)
	}
	return c.parser
}

// Start opens a unit: a fresh parser for it (after the first, the next unit
// number, and a line break in what the turn said), then out's Start.
func (c *cuedSpeaker) Start() (int64, error) {
	if c.opened {
		c.unit++
		c.s.said("\n")
	}
	c.opened = true
	c.parser = c.s.parser(c.unit)
	return c.out.Start()
}

// Chunk feeds text to the parser, sends the cues it releases, and passes the
// speakable text on. A Dispatch error is returned before the text is passed
// on, as Python raises before it yields the text.
func (c *cuedSpeaker) Chunk(text string) error {
	spoken, raw := c.current().Feed(text)
	if err := c.s.cueAll(raw); err != nil {
		return err
	}
	if spoken == "" {
		return nil
	}
	c.s.said(spoken)
	return c.out.Chunk(spoken)
}

// End flushes the parser, sends its cues, passes on what it held back, then
// ends out's unit.
func (c *cuedSpeaker) End() error {
	rest, raw := c.current().Flush()
	if err := c.s.cueAll(raw); err != nil {
		return err
	}
	if rest != "" {
		c.s.said(rest)
		if err := c.out.Chunk(rest); err != nil {
			return err
		}
	}
	return c.out.End()
}

// parser is a parser for one unit of this turn's speech.
func (s *Stage) parser(unit int) *CueParser {
	return NewCueParser(s.moves.Verbs(), CueParserOptions{
		Auto:      s.opts.Backstop,
		Unit:      unit,
		OnUnknown: s.unknownVerb,
		Check:     s.check,
		Logger:    s.opts.Logger,
	})
}

// said records text the turn passed on to the voice.
func (s *Stage) said(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turnSaid = append(s.turnSaid, text)
}

// cueAll sends each cue, stopping at the first Dispatch error.
func (s *Stage) cueAll(raw []RawCue) error {
	for _, cue := range raw {
		if _, err := s.Cue(cue); err != nil {
			return err
		}
	}
	return nil
}
