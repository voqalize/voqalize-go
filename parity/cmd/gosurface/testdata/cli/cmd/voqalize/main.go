// Command voqalize is a CLI fixture. It is read, never built.
package main

import (
	fl "flag"
	"os"
	"time"
)

var rootFlags = fl.NewFlagSet("voqalize", fl.ContinueOnError)

var verbose = rootFlags.Bool("verbose", false, "say more")

func main() { _ = os.Args; _ = time.Second }

// check validates specs. It has two sentences of doc.
func check(args []string) {
	var budget int
	var out string
	// Positionals are parsed by hand.
	//parity:positional spec + path to a Stage Spec (JSON). More text.
	//parity:positional extra 2 two more
	fs := fl.NewFlagSet("voqalize stage check", fl.ContinueOnError)
	fs.IntVar(&budget, "budget", 800, "tokens the cue lines may take (default 800)")
	fs.BoolVar(new(bool), "strict", true, "fail on a warning too")
	fs.StringVar(&out, "o", "", "short for --out")
	fs.StringVar(&out, "out", "", "`file` to write; "+
		"stdout when omitted. More text.")
	fs.Float64("ratio", 2, "a ratio")
	fs.Int64("offset", -3, "an offset")
	fs.Uint("count", 0x10, "a count")
	fs.Duration("wait", 0, "how long")
	fs.String("name", `Ui"Action`, "union name")
	_ = fs.Parse(args)
}

func types(args []string) {
	//parity:positional module 1 the module
	fs := fl.NewFlagSet("voqalize types", fl.ContinueOnError)
	fs.String("union-name", "UiAction", "name of the action union")
	_ = fs.Parse(args)
}
