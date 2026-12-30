# voqalize-go

The Go SDK for [Voqalize](https://voqalize.com) brains.

Voqalize puts an agent in your app that users talk to. You write its **brain**:
it receives each user turn as text and streams back speech and screen actions.
Voqalize runs the rest of the call, so your code never touches audio.

Choose Go to host many live calls on less CPU, or when your backend is already
in Go. [Write the brain in Go](https://docs.voqalize.com/build/go-sdk/) has the
full guide and a measured comparison with the Python SDK.

## Install

You need Go 1.26 or later.

```sh
go get github.com/voqalize/voqalize-go@v0.4.0
```

Pin the version: releases before 1.0 may change the API.

## A brain

Only `OnUserMessage` is required. This one greets the user and repeats what they
say, on a WebSocket route that Voqalize dials once per call.

```go
package main

import (
	"context"
	"log"
	"net/http"
	"os"

	"github.com/voqalize/voqalize-go"
)

type Concierge struct{}

func (b *Concierge) Greet(ctx context.Context, s *voqalize.Session) (string, error) {
	return "Hi, what can I do for you?", nil
}

func (b *Concierge) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	if _, err := out.Start(); err != nil {
		return err
	}
	if err := out.Chunk("You said: " + msg.Text); err != nil {
		return err
	}
	return out.End()
}

// newBrain runs once per session, so each call gets its own brain.
func newBrain(ctx context.Context, id voqalize.Identity) (voqalize.Brain, error) {
	return &Concierge{}, nil
}

func main() {
	agentID := os.Getenv("VOQALIZE_AGENT_ID")
	if agentID == "" {
		log.Fatal("set VOQALIZE_AGENT_ID to the agent this route serves")
	}
	http.Handle("/voice", voqalize.Handler(newBrain, voqalize.HandlerOptions{
		ExpectAgent: []string{agentID},
	}))
	log.Fatal(http.ListenAndServe(":8080", nil))
}
```

To run a brain from a laptop with no public route, use `voqalize.Serve`, which
dials out through the Cortex relay.

## Packages

| Package | What it is |
|---|---|
| `voqalize` | Brains, sessions, hosting, actions and app events |
| `openai`, `gemini` | Ready-made model brains: `OpenAIBrain` and `GeminiBrain` |
| `voice` | Tools for those brains, and the core they share |
| `stage` | Stage: an agent that acts on the page as it speaks |
| `wire` | Session settings (`Config`) and the message types |
| `conformance` | The test harness: drive a brain in text from `go test` |
| `cmd/voqalize` | The command line: `types`, `stage` and `conformance` |

Every signature is on [pkg.go.dev](https://pkg.go.dev/github.com/voqalize/voqalize-go).

## The Python SDK

v0.4.0 matches [`voqalize-agent-sdk`](https://pypi.org/project/voqalize-agent-sdk/)
0.18.0. Python is the reference, and the tests in [`parity/`](parity/) compare the
two in CI. The Go SDK has its own version numbers. `LiteLLMBrain` and
`GeminiInteractionsBrain` are only in Python.

## Contributing

[AGENTS.md](AGENTS.md) has the layout, the commands and the rules for changes.

## License

[Apache-2.0](LICENSE)
