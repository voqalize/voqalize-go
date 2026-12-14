// Command relay sits between a conformance driver and a brain: it forwards
// every WebSocket message both ways untouched and records each one, decoded
// with the SDK's wire codec, to a JSONL trace (parity/CONTRACT.md, "Layer 4").
//
//	go run ./cmd/relay -upstream ws://127.0.0.1:8787 -trace calls.jsonl
//
// It prints the URL to dial (ws://127.0.0.1:PORT) as its first line of
// stdout and runs until stdin closes or it is interrupted. One connection is
// one session; connections are numbered in the order they were accepted.
// parity/cmd/calls runs the same relay in-process.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/voqalize/voqalize-go/parity/internal/relay"
)

func main() {
	upstream := flag.String("upstream", "", "the brain's ws:// base URL (required)")
	listen := flag.String("listen", "127.0.0.1:0", "address to listen on")
	trace := flag.String("trace", "", "JSONL trace to write (\"\" or \"-\" = stderr)")
	flag.Parse()
	if *upstream == "" || flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}
	var out io.Writer = os.Stderr
	if *trace != "" && *trace != "-" {
		f, err := os.Create(*trace)
		if err != nil {
			fmt.Fprintln(os.Stderr, "relay:", err)
			os.Exit(1)
		}
		defer f.Close()
		out = f
	}
	r, err := relay.New(*upstream, out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	url, err := r.Start(*listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "relay:", err)
		os.Exit(1)
	}
	fmt.Println(url)

	done := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(done) }()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	select {
	case <-done:
	case <-sig:
	}
	_ = r.Close()
}
