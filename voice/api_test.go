package voice_test

import (
	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/voice"
)

// A VoiceCore is a whole brain: the required hook and every optional one.
var (
	_ voqalize.Brain          = (*voice.VoiceCore[*int, int])(nil)
	_ voqalize.Greeter        = (*voice.VoiceCore[*int, int])(nil)
	_ voqalize.IdleHandler    = (*voice.VoiceCore[*int, int])(nil)
	_ voqalize.RTVIHandler    = (*voice.VoiceCore[*int, int])(nil)
	_ voqalize.Finalizer      = (*voice.VoiceCore[*int, int])(nil)
	_ voqalize.ErrorHandler   = (*voice.VoiceCore[*int, int])(nil)
	_ voqalize.SessionStarter = (*voice.VoiceCore[*int, int])(nil)
	_ voqalize.SessionEnder   = (*voice.VoiceCore[*int, int])(nil)
)
