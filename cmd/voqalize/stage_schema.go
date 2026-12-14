package main

import (
	"flag"
	"io"
)

// `voqalize stage schema`, as Python's. Owner: SP (doc/phase3-seams.md).

// stageSchemaFlags are `voqalize stage schema`'s flags.
type stageSchemaFlags struct {
	out          string
	unrecognized []string
}

// parseStageSchema reads the arguments of `voqalize stage schema`, which
// prints stage.schema.json.
func parseStageSchema(args []string) (*stageSchemaFlags, error) {
	var f stageSchemaFlags
	fs := flag.NewFlagSet("voqalize stage schema", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.out, "o", "", "file to write; stdout when omitted")
	fs.StringVar(&f.out, "out", "", "file to write; stdout when omitted")
	panic("voqalize: not implemented")
}

// runStageSchema runs `voqalize stage schema`: stage.SpecSchema written as
// Python's json.dumps(indent=2, ensure_ascii=False) writes it, then a
// newline, to -o (naming it on stderr, "stage.schema.json → <out>") or
// stdout, byte for byte Python's. runStage calls it with the arguments after
// "schema".
func runStageSchema(args, topUnknown []string, stdout, stderr io.Writer) int {
	panic("voqalize: not implemented")
}
