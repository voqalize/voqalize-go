// Command voqalize is the Go SDK's command line. Today it has one
// subcommand, conformance, which runs the conformance suite against a running
// brain and prints a pass/fail report, with the same flags, output and exit
// code as the Python kit's `python -m voqalize.conformance`:
//
//	# A brain that verifies tokens against a public key: sign with the private key.
//	voqalize conformance --brain-url ws://127.0.0.1:8787 --private-key ./voqalize_priv.pem
//
//	# A brain running AllowUnverified (local dev): no token.
//	voqalize conformance --brain-url ws://127.0.0.1:8787 --no-auth
//
//	# Host the bundled reference brain and self-test the kit.
//	voqalize conformance --self-test
//
// The exit code is 0 unless a scenario fails (skips do not fail), 1 when one
// does, and 2 for a usage error.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the whole command, for tests: it returns the exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: voqalize <command> [flags]\n\ncommands:\n  conformance  run the conformance suite against a brain")
		return 2
	}
	switch args[0] {
	case "conformance":
		return conformance(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "voqalize: unknown command %q\n", args[0])
		return 2
	}
}

// conformanceFlags are `voqalize conformance`'s flags, named and documented as
// in `python -m voqalize.conformance`.
type conformanceFlags struct {
	brainURL    string
	privateKey  string
	noAuth      bool
	noReference bool
	reference   bool
	only        string
	timeout     float64
	selfTest    bool
}

func parseConformance(args []string, stderr io.Writer) (*conformanceFlags, *flag.FlagSet, error) {
	var f conformanceFlags
	fs := flag.NewFlagSet("voqalize conformance", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.brainURL, "brain-url", "", "ws://host:port base URL of the brain under test")
	fs.StringVar(&f.privateKey, "private-key", "", "PEM file to sign the token Voqalize presents to the brain")
	fs.BoolVar(&f.noAuth, "no-auth", false, "send no Authorization header (brain must run allow_unverified)")
	fs.BoolVar(&f.noReference, "no-reference", false, "force-skip the scenarios that need the reference command grammar (by default the suite probes for it and skips them itself)")
	fs.BoolVar(&f.reference, "reference", false, "force-run them even if the probe says the brain doesn't speak the grammar")
	fs.StringVar(&f.only, "only", "", "comma-separated scenario names to run")
	fs.Float64Var(&f.timeout, "timeout", 5.0, "per-wait timeout (s)")
	fs.BoolVar(&f.selfTest, "self-test", false, "host the bundled reference brain and run the full catalog against it")
	err := fs.Parse(args)
	return &f, fs, err
}

// conformance runs the suite and prints conformance.Report.Summary.
func conformance(args []string, stdout, stderr io.Writer) int {
	if _, _, err := parseConformance(args, stderr); err != nil {
		return 2
	}
	panic("voqalize: not implemented")
}
