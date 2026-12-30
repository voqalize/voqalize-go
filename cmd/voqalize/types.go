package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/voqalize/voqalize-go/internal/tsgen"
)

// typesFlags are `voqalize types`' flags, named and documented as in
// Python's `voqalize types`. --scene writes a Stage Spec's moves as Go, as
// `voqalize stage gen --go` does.
type typesFlags struct {
	pkg            string
	out            string
	scene          string
	unionName      string
	eventUnionName string
	// unrecognized are the arguments it does not take, in order; the
	// top-level parser reports them (see run).
	unrecognized []string
}

const typesProg = "voqalize types"

// typesUsage and typesHelp are argparse's, for prog "voqalize types".
const typesUsage = `usage: voqalize types [-h] [--scene SCENE] [-o OUT] [--union-name UNION_NAME]
                      [--event-union-name EVENT_UNION_NAME]
                      [package]
`

const typesHelp = typesUsage + `
positional arguments:
  package               the Go package declaring your actions and events, as
                        ` + "`go list`" + ` names it (./brain, example.com/app/brain)

options:
  -h, --help            show this help message and exit
  --scene SCENE         a Stage Spec (JSON): write its moves as Go instead
                        (` + "`voqalize stage gen --go`" + `)
  -o OUT, --out OUT     file to write; stdout when omitted
  --union-name UNION_NAME
                        name of the action union
  --event-union-name EVENT_UNION_NAME
                        name of the app-event union

Differences from Python's voqalize types: a struct is an action or an event
when it has an ActionName or EventName method, is passed to Dispatch,
ActionPayload or NewAppEvents in the package, or its doc comment holds
//voqalize:action or //voqalize:event; time.Duration is a number
(nanoseconds); two structs of one name are an error; a field is optional
when tagged omitempty or omitzero, or default where only events reach it;
--scene writes Go. See "go doc
github.com/voqalize/voqalize-go/cmd/voqalize".
`

// parseTypes reads the arguments of `voqalize types`, which generates
// TypeScript action and event types from a brain package.
//
// The arguments are parsed the way Python's argparse parses them: "--opt
// value", "--opt=value", "-o value", "-ovalue", any unambiguous prefix of a
// long option, -h/--help, "--" ending the options, one positional,
// argparse's error messages. Arguments it does not take are returned in
// unrecognized: argparse reports them from the top-level parser, as
// "voqalize: error: unrecognized arguments: ..." under the root usage.
func parseTypes(args []string) (*typesFlags, error) {
	var f typesFlags
	// The positional is parsed by hand below; the directive declares it to
	// the parity bench (parity/CONTRACT.md, "CLI"), help as in typesHelp.
	//parity:positional package ? the Go package declaring your actions and events, as `go list` names it (./brain, example.com/app/brain)
	fs := flag.NewFlagSet("voqalize types", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.out, "o", "", "file to write; stdout when omitted")
	fs.StringVar(&f.out, "out", "", "file to write; stdout when omitted")
	fs.StringVar(&f.unionName, "union-name", "UiAction", "name of the action union")
	fs.StringVar(&f.eventUnionName, "event-union-name", "AppEvent", "name of the app-event union")
	fs.StringVar(&f.scene, "scene", "", "a Stage Spec (JSON): write its moves as Go instead (`voqalize stage gen --go`)")

	options := []string{"--help", "--scene", "--out", "--union-name", "--event-union-name"}
	// rest holds the positionals and the unrecognized options in the order
	// given: the first positional is the package, the others are
	// unrecognized, reported in that order as argparse does.
	type restArg struct {
		text       string
		positional bool
	}
	var rest []restArg
	set := func(opt, value string) error {
		name := strings.TrimLeft(opt, "-")
		return fs.Set(name, value)
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			for _, a := range args[i+1:] {
				rest = append(rest, restArg{a, true})
			}
			i = len(args)
			continue
		case strings.HasPrefix(arg, "-h"):
			if err := helpCluster(arg); err != nil {
				return nil, err
			}
			return nil, errHelp
		case arg == "-o" || (strings.HasPrefix(arg, "-o") && !strings.HasPrefix(arg, "--")):
			value := strings.TrimPrefix(arg, "-o")
			if value == "" {
				if i+1 >= len(args) || looksLikeOption(args[i+1]) {
					return nil, &usageError{"argument -o/--out: expected one argument"}
				}
				i++
				value = args[i]
			}
			if err := set("o", value); err != nil {
				return nil, err
			}
			continue
		case !strings.HasPrefix(arg, "-") || arg == "-" || !looksLikeOption(arg):
			rest = append(rest, restArg{arg, true})
			continue
		case !strings.HasPrefix(arg, "--"):
			rest = append(rest, restArg{arg, false})
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		opt, err := resolve(options, name)
		if err != nil {
			return nil, err
		}
		if opt == "" {
			rest = append(rest, restArg{arg, false})
			continue
		}
		if opt == "--help" {
			if hasValue {
				return nil, &usageError{"argument -h/--help: ignored explicit argument " + pyRepr(value)}
			}
			return nil, errHelp
		}
		if !hasValue {
			if i+1 >= len(args) || looksLikeOption(args[i+1]) {
				display := opt
				if opt == "--out" {
					display = "-o/--out"
				}
				return nil, &usageError{fmt.Sprintf("argument %s: expected one argument", display)}
			}
			i++
			value = args[i]
		}
		if err := set(opt, value); err != nil {
			return nil, err
		}
	}
	for _, r := range rest {
		if r.positional && f.pkg == "" {
			f.pkg = r.text
			continue
		}
		f.unrecognized = append(f.unrecognized, r.text)
	}
	return &f, nil
}

// generate is the generator; tests replace it.
var generate = tsgen.Generate

// runTypes writes the TypeScript half of the app contract: the package's
// actions as a union over command, its app events as a union over event,
// as Python's `voqalize types <module>` does for a Python module; or, with
// --scene, a Stage Spec's moves as Go (`voqalize stage gen SCENE --go OUT`,
// where Python writes Python). Errors
// Python raises as SystemExit (a message, exit 1) are "voqalize types: ..."
// on stderr, exit 1.
func runTypes(args, topUnknown []string, stdout, stderr io.Writer) int {
	f, err := parseTypes(args)
	if err == errHelp {
		fmt.Fprint(stdout, typesHelp)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s%s: error: %s\n", typesUsage, typesProg, err.Error())
		return 2
	}
	if code := unrecognized(stderr, topUnknown, f.unrecognized); code >= 0 {
		return code
	}
	if f.scene != "" {
		// Python's `types --scene`: `stage gen SCENE --py OUT`; here --go.
		if f.out == "" {
			fmt.Fprintf(stderr, "%s --scene: say where with -o\n", typesProg)
			return 1
		}
		return stageGen(&stageGenFlags{spec: f.scene, goOut: f.out}, stderr)
	}
	if f.pkg == "" {
		fmt.Fprintf(stderr, "%s: name the package declaring your actions\n", typesProg)
		return 1
	}
	command := typesProg + " " + f.pkg
	if f.out != "" {
		command += " -o " + f.out
	}
	res, err := generate(f.pkg, tsgen.Options{
		UnionName:      f.unionName,
		EventUnionName: f.eventUnionName,
		Source:         f.pkg,
		Command:        command,
	})
	var le *tsgen.LoadError
	switch {
	case errors.As(err, &le):
		fmt.Fprintf(stderr, "%s: cannot load %s: %v\n", typesProg, f.pkg, le.Err)
		return 1
	case errors.Is(err, tsgen.ErrNothing):
		fmt.Fprintf(stderr, "%s: no Action or AppEvent types in %s\n", typesProg, f.pkg)
		return 1
	case err != nil:
		fmt.Fprintf(stderr, "%s: %s: %v\n", typesProg, f.pkg, err)
		return 1
	}
	if f.out == "" {
		fmt.Fprint(stdout, res.Text)
		return 0
	}
	if err := os.WriteFile(f.out, []byte(res.Text), 0o644); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", typesProg, err)
		return 1
	}
	var counted []string
	for _, c := range []struct {
		n    int
		noun string
	}{{res.Actions, "action"}, {res.Events, "event"}} {
		if c.n > 0 {
			counted = append(counted, tally(c.n, c.noun))
		}
	}
	fmt.Fprintf(stderr, "%s → %s\n", strings.Join(counted, ", "), f.out)
	return 0
}

// tally is Python's _tally: "1 action", "2 events".
func tally(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
