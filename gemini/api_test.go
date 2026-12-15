package gemini_test

import (
	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/gemini"
)

// A GeminiBrain is a whole brain: the required hook and every optional one.
var (
	_ voqalize.Brain          = (*gemini.GeminiBrain)(nil)
	_ voqalize.Greeter        = (*gemini.GeminiBrain)(nil)
	_ voqalize.IdleHandler    = (*gemini.GeminiBrain)(nil)
	_ voqalize.RTVIHandler    = (*gemini.GeminiBrain)(nil)
	_ voqalize.Finalizer      = (*gemini.GeminiBrain)(nil)
	_ voqalize.ErrorHandler   = (*gemini.GeminiBrain)(nil)
	_ voqalize.SessionStarter = (*gemini.GeminiBrain)(nil)
	_ voqalize.SessionEnder   = (*gemini.GeminiBrain)(nil)
)

// client.Models is a Models.
var _ gemini.Models = (*genai.Models)(nil)
