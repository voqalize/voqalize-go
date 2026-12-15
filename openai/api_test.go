package openai_test

import (
	"github.com/openai/openai-go/v4/responses"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/openai"
)

// A OpenAIBrain is a whole brain: the required hook and every optional one.
var (
	_ voqalize.Brain          = (*openai.OpenAIBrain)(nil)
	_ voqalize.Greeter        = (*openai.OpenAIBrain)(nil)
	_ voqalize.IdleHandler    = (*openai.OpenAIBrain)(nil)
	_ voqalize.RTVIHandler    = (*openai.OpenAIBrain)(nil)
	_ voqalize.Finalizer      = (*openai.OpenAIBrain)(nil)
	_ voqalize.ErrorHandler   = (*openai.OpenAIBrain)(nil)
	_ voqalize.SessionStarter = (*openai.OpenAIBrain)(nil)
	_ voqalize.SessionEnder   = (*openai.OpenAIBrain)(nil)
)

// &client.Responses is a Responses.
var _ openai.Responses = (*responses.ResponseService)(nil)
