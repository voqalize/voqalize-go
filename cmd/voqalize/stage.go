package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/voqalize/voqalize-go/internal/pystr"
	"github.com/voqalize/voqalize-go/stage"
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

// stageUsage and stageHelp are argparse's, for prog "voqalize stage".
const stageUsage = "usage: voqalize stage [-h] {gen,check,schema} ...\n"

const stageHelp = stageUsage + `
positional arguments:
  {gen,check,schema}
    gen               write a spec out as Go, TypeScript and prompt lines
    check             validate and lint one or more specs
    schema            print stage.schema.json

options:
  -h, --help          show this help message and exit
`

const stageGenUsage = `usage: voqalize stage gen [-h] [--go GO] [--go-package GO_PACKAGE] [--ts TS]
                          [--json JSON] [--prompt PROMPT]
                          spec
`

const stageGenHelp = stageGenUsage + `
positional arguments:
  spec                  path to the Stage Spec (JSON)

options:
  -h, --help            show this help message and exit
  --go GO               the brain's moves, as a Go file
  --go-package GO_PACKAGE
                        the Go file's package; the spec's id when omitted
  --ts TS               the page's scene, as a TypeScript module
  --json JSON           the page's spec, kits merged, for a page with no build
                        step
  --prompt PROMPT       the line each cue is taught with

Differences from Python's voqalize stage gen: --go (and --go-package) write
the brain's moves as a Go file where Python's --py writes a Python module.
`

const stageCheckUsage = "usage: voqalize stage check [-h] [--strict] [--budget BUDGET] spec [spec ...]\n"

const stageCheckHelp = stageCheckUsage + `
positional arguments:
  spec             path to a Stage Spec (JSON)

options:
  -h, --help       show this help message and exit
  --strict         fail on a warning too
  --budget BUDGET  tokens the cue lines may take (default 800)
`

// parseStage reads the arguments of `voqalize stage`: Stage Spec tools:
// generate, check, schema. It returns the subcommand and its arguments.
//
// As argparse's parent parser: -h/--help (or a prefix of --help, or an -h
// cluster) is the help; any other option before the subcommand is
// unrecognized (returned in rest's place by runStage, reported by the root);
// the first other argument is the subcommand, and everything after it is
// the subcommand's.
func parseStage(args []string) (sub string, rest []string, err error) {
	fs := flag.NewFlagSet("voqalize stage", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	_ = fs
	sub, unknown, rest, err := parseStageArgs(args)
	return sub, append(unknown, rest...), err
}

// parseStageArgs is parseStage with the unrecognized options before the
// subcommand apart from the subcommand's arguments.
func parseStageArgs(args []string) (sub string, unknown, rest []string, err error) {
	for i, arg := range args {
		if arg != "--" && looksLikeOption(arg) && !strings.Contains(arg, " ") {
			if strings.HasPrefix(arg, "-h") {
				if err := helpCluster(arg); err != nil {
					return "", nil, nil, err
				}
				return "", nil, nil, errHelp
			}
			if name, value, hasValue := strings.Cut(arg, "="); strings.HasPrefix(name, "--") && len(name) > 2 && strings.HasPrefix("--help", name) {
				if hasValue {
					return "", nil, nil, &usageError{"argument -h/--help: ignored explicit argument " + pyRepr(value)}
				}
				return "", nil, nil, errHelp
			}
			unknown = append(unknown, arg)
			continue
		}
		switch arg {
		case "gen", "check", "schema":
			return arg, unknown, args[i+1:], nil
		}
		return "", nil, nil, &usageError{fmt.Sprintf("argument stage_command: invalid choice: %s (choose from 'gen', 'check', 'schema')", pyRepr(arg))}
	}
	return "", nil, nil, &usageError{"the following arguments are required: stage_command"}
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
	p := argParser{
		options: []string{"--help", "--go", "--go-package", "--ts", "--json", "--prompt"},
		set:     func(opt, value string) error { return fs.Set(opt[2:], value) },
		nargs:   "1",
		name:    "spec",
	}
	pos, extra, err := p.parse(args)
	if err != nil {
		return nil, err
	}
	f.spec = pos[0]
	f.unrecognized = extra
	return &f, nil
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
	p := argParser{
		options: []string{"--help", "--strict", "--budget"},
		bools:   map[string]bool{"--strict": true},
		set: func(opt, value string) error {
			if opt == "--budget" {
				n, ok := pyInt(value)
				if !ok {
					return &usageError{"argument --budget: invalid int value: " + pyRepr(value)}
				}
				f.budget = n
				return nil
			}
			return fs.Set(opt[2:], value)
		},
		nargs: "+",
		name:  "spec",
	}
	pos, extra, err := p.parse(args)
	if err != nil {
		return nil, err
	}
	f.specs = pos
	f.unrecognized = extra
	return &f, nil
}

// argParser is argparse's reading of a parser with long options (each
// taking one value, or none for bools), -h/--help, and one positional of
// nargs 1 or +: arguments classified first (an unambiguous prefix of an
// option is it; an ambiguous one is an error; a negative number, a "-" or
// anything with a space in it is a positional; after "--" everything is),
// then options and runs of positionals consumed in order, as
// _parse_known_args does. What it does not take is returned in order.
type argParser struct {
	options []string // "--help" first, then as declared
	bools   map[string]bool
	set     func(opt, value string) error
	nargs   string // "1" or "+"
	name    string
}

func (p argParser) parse(args []string) (pos, extra []string, err error) {
	// Classify: 'O' an option (opts[i] its full name, values[i] an explicit
	// "=" value), 'A' an argument, '-' the first "--".
	kinds := make([]byte, len(args))
	opts := make([]string, len(args))
	values := make([]*string, len(args))
	dashed := false
	for i, arg := range args {
		switch {
		case dashed:
			kinds[i] = 'A'
		case arg == "--":
			kinds[i], dashed = '-', true
		case !strings.HasPrefix(arg, "-") || arg == "-":
			kinds[i] = 'A'
		case strings.HasPrefix(arg, "-h"):
			kinds[i], opts[i] = 'O', "-h"
		case strings.HasPrefix(arg, "--"):
			name, value, hasValue := strings.Cut(arg, "=")
			opt, err := resolve(p.options, name)
			if err != nil {
				return nil, nil, err
			}
			switch {
			case opt != "":
				kinds[i], opts[i] = 'O', opt
				if hasValue {
					values[i] = &value
				}
			case strings.Contains(arg, " "):
				kinds[i] = 'A'
			default:
				kinds[i] = 'O'
			}
		case !looksLikeOption(arg) || strings.Contains(arg, " "):
			kinds[i] = 'A'
		default:
			kinds[i] = 'O' // an unknown single-dash option
		}
	}

	done := false // the positional is consumed
	// consume takes the run of positionals at i ('A' and '-'), as
	// consume_positionals does, and returns where it stopped.
	consume := func(i int) int {
		if done {
			return i
		}
		j := i
		for j < len(args) && kinds[j] == '-' {
			j++
		}
		if j == len(args) || kinds[j] != 'A' {
			return i
		}
		end := j + 1
		if p.nargs == "+" {
			for end < len(args) && (kinds[end] == 'A' || kinds[end] == '-') {
				end++
			}
		} else {
			for end < len(args) && kinds[end] == '-' {
				end++
			}
		}
		removed := false
		for _, a := range args[i:end] {
			if a == "--" && !removed {
				removed = true
				continue
			}
			pos = append(pos, a)
		}
		done = true
		return end
	}
	i := 0
	for i < len(args) {
		next := i
		for next < len(args) && kinds[next] != 'O' {
			next++
		}
		if next == len(args) {
			break
		}
		if i != next {
			if end := consume(i); end > i {
				i = end
				continue
			}
			extra = append(extra, args[i:next]...)
			i = next
		}
		// The option at i.
		arg, opt := args[i], opts[i]
		switch {
		case opt == "-h":
			if err := helpCluster(arg); err != nil {
				return nil, nil, err
			}
			return nil, nil, errHelp
		case opt == "":
			extra = append(extra, arg)
			i++
			continue
		case opt == "--help":
			if values[i] != nil {
				return nil, nil, &usageError{"argument -h/--help: ignored explicit argument " + pyRepr(*values[i])}
			}
			return nil, nil, errHelp
		case p.bools[opt]:
			if values[i] != nil {
				return nil, nil, &usageError{fmt.Sprintf("argument %s: ignored explicit argument %s", opt, pyRepr(*values[i]))}
			}
			if err := p.set(opt, "true"); err != nil {
				return nil, nil, err
			}
			i++
			continue
		}
		var value string
		if values[i] != nil {
			value = *values[i]
			i++
		} else {
			if i+1 >= len(args) || kinds[i+1] != 'A' {
				return nil, nil, &usageError{fmt.Sprintf("argument %s: expected one argument", opt)}
			}
			value = args[i+1]
			i += 2
		}
		if err := p.set(opt, value); err != nil {
			var ue *usageError
			if errors.As(err, &ue) {
				return nil, nil, err
			}
			return nil, nil, &usageError{fmt.Sprintf("argument %s: %v", opt, err)}
		}
	}
	end := consume(i)
	extra = append(extra, args[end:]...)
	if !done {
		return nil, nil, &usageError{"the following arguments are required: " + p.name}
	}
	return pos, extra, nil
}

// pyInt is Python's int(text): surrounding whitespace, a sign, decimal
// digits (any script's) with single underscores between them. A value past
// Go's int is clamped to it.
func pyInt(text string) (int, bool) {
	s := strings.TrimFunc(text, pystr.IsSpace)
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" || s[0] == '_' || s[len(s)-1] == '_' || strings.Contains(s, "__") {
		return 0, false
	}
	n := 0
	over := false
	for _, r := range s {
		if r == '_' {
			continue
		}
		d, ok := digitValue(r)
		if !ok {
			return 0, false
		}
		if n > (math.MaxInt-d)/10 {
			over = true
			continue
		}
		n = n*10 + d
	}
	switch {
	case over && neg:
		return math.MinInt, true
	case over:
		return math.MaxInt, true
	case neg:
		return -n, true
	}
	return n, true
}

// digitValue is a decimal digit's value. Unicode's decimal digits come in
// runs of ten, zero first, so a digit's value is its place in its run.
func digitValue(r rune) (int, bool) {
	if r >= '0' && r <= '9' {
		return int(r - '0'), true
	}
	if !unicode.IsDigit(r) {
		return 0, false
	}
	k := 0
	for unicode.IsDigit(r - rune(k) - 1) {
		k++
	}
	return k % 10, true
}

// runStage runs `voqalize stage <gen|check|schema>`, with the same output,
// messages and exit codes as Python's: gen writes the files it is asked
// for (--go in place of Python's --py) and names each on stderr; check
// prints each spec's summary line and findings and exits 1 on an error (or
// a warning with --strict); schema is runStageSchema's. Errors Python
// raises as SystemExit are "voqalize stage...: ..." on stderr, exit 1; usage
// errors are argparse's, exit 2.
func runStage(args, topUnknown []string, stdout, stderr io.Writer) int {
	sub, unknown, rest, err := parseStageArgs(args)
	if err == errHelp {
		fmt.Fprint(stdout, stageHelp)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "%svoqalize stage: error: %s\n", stageUsage, err.Error())
		return 2
	}
	// argparse reports the stage parser's unrecognized arguments after the
	// top-level parser's and before the subcommand's.
	top := append(slices.Clone(topUnknown), unknown...)
	switch sub {
	case "gen":
		return runStageGen(rest, top, stdout, stderr)
	case "check":
		return runStageCheck(rest, top, stdout, stderr)
	default:
		return runStageSchema(rest, top, stdout, stderr)
	}
}

func runStageGen(args, topUnknown []string, stdout, stderr io.Writer) int {
	f, err := parseStageGen(args)
	if err == errHelp {
		fmt.Fprint(stdout, stageGenHelp)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "%svoqalize stage gen: error: %s\n", stageGenUsage, err.Error())
		return 2
	}
	if code := unrecognized(stderr, topUnknown, f.unrecognized); code >= 0 {
		return code
	}
	return stageGen(f, stderr)
}

// stageGen is Python's _stage_gen, with --go and --go-package for --py.
func stageGen(f *stageGenFlags, stderr io.Writer) int {
	spec, code := specOrExit(f.spec, stderr)
	if spec == nil {
		return code
	}
	if f.goOut == "" && f.ts == "" && f.json == "" && f.prompt == "" {
		fmt.Fprintln(stderr, "voqalize stage gen: say what to write: --go, --ts, --json and/or --prompt")
		return 1
	}
	command := "voqalize stage gen " + f.spec
	for _, o := range []struct{ flag, out string }{
		{"go", f.goOut}, {"go-package", f.goPackage}, {"ts", f.ts}, {"json", f.json}, {"prompt", f.prompt},
	} {
		if o.out != "" {
			command += " --" + o.flag + " " + o.out
		}
	}
	moves := tally(len(spec.Moves), "move")
	files := []struct{ out, text, what string }{}
	if f.goOut != "" {
		text, err := stage.RenderGo(spec, f.goPackage, f.spec, command)
		if err != nil {
			fmt.Fprintf(stderr, "voqalize stage gen: %v\n", err)
			return 1
		}
		files = append(files, struct{ out, text, what string }{f.goOut, text, moves})
	}
	if f.ts != "" {
		files = append(files, struct{ out, text, what string }{f.ts, stage.RenderTypeScript(spec, f.spec, command), moves})
	}
	if f.json != "" {
		files = append(files, struct{ out, text, what string }{f.json, stage.RenderJSON(spec), moves})
	}
	if f.prompt != "" {
		files = append(files, struct{ out, text, what string }{f.prompt, stage.RenderPrompt(spec), tally(len(spec.PromptLines()), "cue line")})
	}
	for _, file := range files {
		// Python's write_text dies with a traceback (exit 1) on an error.
		if err := os.WriteFile(file.out, []byte(file.text), 0o644); err != nil {
			fmt.Fprintf(stderr, "voqalize stage gen: %v\n", err)
			return 1
		}
		fmt.Fprintf(stderr, "%s → %s\n", file.what, file.out)
	}
	return 0
}

// specOrExit is Python's _spec_or_exit: the spec at path, or nil and the
// exit code after its message.
func specOrExit(path string, stderr io.Writer) (*stage.StageSpec, int) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(stderr, "voqalize stage: no spec at %s\n", path)
		return nil, 1
	}
	if err != nil {
		// Python dies with a traceback (exit 1): a directory, no permission.
		fmt.Fprintf(stderr, "voqalize stage: %v\n", err)
		return nil, 1
	}
	spec, err := stage.LoadSpec(data)
	if err != nil {
		fmt.Fprintf(stderr, "voqalize stage: %s is not a valid Stage Spec\n%v\n", path, err)
		return nil, 1
	}
	return spec, 0
}

func runStageCheck(args, topUnknown []string, stdout, stderr io.Writer) int {
	f, err := parseStageCheck(args)
	if err == errHelp {
		fmt.Fprint(stdout, stageCheckHelp)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "%svoqalize stage check: error: %s\n", stageCheckUsage, err.Error())
		return 2
	}
	if code := unrecognized(stderr, topUnknown, f.unrecognized); code >= 0 {
		return code
	}
	errs, warnings := 0, 0
	for _, path := range f.specs {
		spec, code := specOrExit(path, stderr)
		if spec == nil {
			return code
		}
		cues := 0
		for _, m := range spec.Moves {
			if m.Verb != "" {
				cues++
			}
		}
		fmt.Fprintf(stdout, "%s: %s, %s; %s\n", path, tally(len(spec.Moves), "move"), tally(cues, "cue"), spec.SHA256()[:12])
		for _, finding := range stage.CheckSpec(spec, f.budget) {
			fmt.Fprintf(stdout, "  %s\n", finding)
			switch finding.Level {
			case "error":
				errs++
			case "warning":
				warnings++
			}
		}
	}
	if errs > 0 || warnings > 0 {
		fmt.Fprintf(stdout, "%s, %s\n", tally(errs, "error"), tally(warnings, "warning"))
	}
	if errs > 0 || (f.strict && warnings > 0) {
		return 1
	}
	return 0
}
