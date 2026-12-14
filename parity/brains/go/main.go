// Command go hosts a brain for the parity bench's layer 4
// (parity/CONTRACT.md):
//
//	go run ./brains/go {reference|plain} <public-key.pem>
//
// reference is the Go kit's conformance.NewConformanceBrain; plain is
// plainBrain below, a brain implementing only OnUserMessage. It serves the
// brain on an ephemeral localhost port (verifying tokens against the given
// public key), prints the URL as one line, and runs until stdin closes.
// parity/brains/python/brain.py is the same in Python.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/conformance"
)

// plainReply is what plainBrain says to every turn.
const plainReply = "Happy to help with that."

// plainBrain answers every turn in its own words and nothing else (no
// greeting, no other hook).
type plainBrain struct{}

func (plainBrain) OnUserMessage(_ context.Context, _ *voqalize.Session, _ voqalize.UserMessage, out voqalize.Speaker) error {
	if _, err := out.Start(); err != nil {
		return err
	}
	if err := out.Chunk(plainReply); err != nil {
		return err
	}
	return out.End()
}

func main() {
	brains := map[string]voqalize.BrainFactory{
		"reference": conformance.NewConformanceBrain,
		"plain": func(context.Context, voqalize.Identity) (voqalize.Brain, error) {
			return plainBrain{}, nil
		},
	}
	if len(os.Args) != 3 || brains[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, "usage: go {reference|plain} <public-key.pem>")
		os.Exit(2)
	}
	pub, err := os.ReadFile(os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	srv, err := conformance.StartBrainServer(context.Background(), brains[os.Args[1]],
		conformance.BrainServerOptions{PublicKeys: []string{string(pub)}})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(srv.URL())
	_, _ = io.Copy(io.Discard, os.Stdin)
	_ = srv.Close()
}
