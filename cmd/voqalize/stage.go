package main

import (
	"flag"
	"io"
)

// `voqalize stage gen|check|schema`, as Python's `voqalize stage`. Owner: GN,
// except `voqalize stage schema` (stage_schema.go, SP): doc/phase3-seams.md.
// Each command declares its flags on a FlagSet (the parity bench reads them
// from here) and parses them the way argparse does, as parseTypes does.

// stageGenFlags are `voqalize stage gen`'s flags.
type stageGenFlags struct {
	spec      string
	goOut     string
	goPackage string
	ts        string
	json      string
	prompt    string
	// unrecognized are the arguments it does not take, in order; the
	// top-level parser reports them (see run).
	unrecognized []string
}

// stageCheckFlags are `voqalize stage check`'s flags.
type stageCheckFlags struct {
	specs        []string
	strict       bool
	budget       int
	unrecognized []string
}

// parseStage reads the arguments of `voqalize stage`: Stage Spec tools:
// generate, check, schema. It returns the subcommand and its arguments.
func parseStage(args []string) (sub string, rest []string, err error) {
	fs := flag.NewFlagSet("voqalize stage", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	_ = fs
	panic("voqalize: not implemented")
}

// parseStageGen reads the arguments of `voqalize stage gen`, which writes a
// spec out as Go, TypeScript and prompt lines.
func parseStageGen(args []string) (*stageGenFlags, error) {
	var f stageGenFlags
	//parity:positional spec 1 path to the Stage Spec (JSON)
	fs := flag.NewFlagSet("voqalize stage gen", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.goOut, "go", "", "the brain's moves, as a Go file")
	fs.StringVar(&f.goPackage, "go-package", "", "the Go file's package; the spec's id when omitted")
	fs.StringVar(&f.ts, "ts", "", "the page's scene, as a TypeScript module")
	fs.StringVar(&f.json, "json", "", "the page's spec, kits merged, for a page with no build step")
	fs.StringVar(&f.prompt, "prompt", "", "the line each cue is taught with")
	panic("voqalize: not implemented")
}

// parseStageCheck reads the arguments of `voqalize stage check`, which
// validates and lints one or more specs.
func parseStageCheck(args []string) (*stageCheckFlags, error) {
	var f stageCheckFlags
	//parity:positional spec + path to a Stage Spec (JSON)
	fs := flag.NewFlagSet("voqalize stage check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&f.strict, "strict", false, "fail on a warning too")
	fs.IntVar(&f.budget, "budget", 800, "tokens the cue lines may take (default 800)")
	panic("voqalize: not implemented")
}

// runStage runs `voqalize stage <gen|check|schema>`, with the same output,
// messages and exit codes as Python's: gen writes the files it is asked
// for (--go in place of Python's --py) and names each on stderr; check
// prints each spec's summary line and findings and exits 1 on an error (or
// a warning with --strict); schema is runStageSchema's. Errors Python
// raises as SystemExit are "voqalize stage...: ..." on stderr, exit 1; usage
// errors are argparse's, exit 2.
func runStage(args, topUnknown []string, stdout, stderr io.Writer) int {
	panic("voqalize: not implemented")
}
