// Command voqalize is the Go SDK's command line. It has three subcommands.
//
// types writes the TypeScript half of your app contract from the Action and
// AppEvent types of a Go package, the same file Python's `voqalize types`
// writes for the equivalent Python module, byte for byte:
//
//	voqalize types ./brain -o frontend/src/actions.gen.ts
//
// stage reads Stage Specs, as Python's `voqalize stage` does: gen writes a
// spec out as the page's TypeScript (--ts), the page's JSON (--json) and the
// prompt's cue lines (--prompt), byte for byte Python's, and the brain's
// moves as Go (--go, --go-package; Python's --py writes Python); check lints
// specs with Python's findings, output and exit codes; schema prints
// stage.schema.json:
//
//	voqalize stage gen scene.json --go stagegen/moves.go --ts web/scene.gen.ts
//	voqalize stage check scene.json
//
// conformance runs the conformance suite against a running brain and prints
// a pass/fail report, with the same flags, output and exit code as the Python
// kit's `python -m voqalize.conformance`:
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
// does, and 2 for a usage error. With --fail-on-skip (Go only, for now) a
// skipped scenario fails the run too: after the report, one line on stderr
// names the skipped scenarios, and the exit code is 1.
//
// Where the Python kit dies with a traceback (exit 1), this command prints one
// line instead, "voqalize conformance: error: <cause>", on stderr and exits
// 1, with no report on stdout, as Python prints none:
//   - the run stopped because a driver's reader died (a brain frame the
//     driver could not decode, or a send that failed while it answered one;
//     see conformance.RunSuite);
//   - the --private-key file cannot be read.
//
// # voqalize types: differences from Python
//
// The file differs from Python's only where Go types cannot say what the
// Python classes say:
//
//   - Which types are actions and events. Python generates the Action and
//     AppEvent subclasses a module names; a Go action is any struct, so the
//     command looks for what marks one in the package: an ActionName() or
//     EventName() string method, a struct passed to (*voqalize.Session).Dispatch,
//     voqalize.ActionPayload or voqalize.NewAppEvents in the package (a type
//     from another package included), or a doc comment holding the
//     directive line //voqalize:action or //voqalize:event. A struct with
//     none of these marks is not generated. The wire name is the constant
//     ActionName/EventName returns, else the type name in snake_case
//     (OpenURL is open_url), as Python names a class.
//   - time.Duration is a number (integer nanoseconds, as encoding/json
//     writes it), where Python's timedelta is a string; a Duration field
//     tagged unit:"ms" is a number of whole milliseconds on the wire (the
//     SDK reads and writes it so), as the Stage messages' timings are.
//   - Two structs of one name in different packages are an error ("two
//     types are named ..."), where pydantic qualifies the names with their
//     modules. Rename one.
//   - A field is optional (name?:) exactly when its json tag says omitempty
//     or omitzero, in every shape. One with a default or default_factory tag
//     follows Python: optional only in a shape no action reaches.
//   - A nil slice or map is sent as null but typed T[] or Record<...>, as
//     Python types list[T] and dict; use *[]T for one that may be null.
//   - Descriptions come from doc comments only. What the model reads (a
//     jsonschema tag, a JSONSchemaDescription method) stays out of the file,
//     which ships in your web page, where Python writes a class's docstring
//     and its Field(description=...) for the model and the page alike. The
//     directive line //voqalize:nodoc in a type's doc comment keeps its
//     comments and its fields' out too. gofmt turns a doc comment's pair of
//     backquotes into a curly quote: write one backquote (`x`) where a
//     Python docstring writes two.
//   - --scene writes the Stage Spec's moves as Go (stage gen --go), where
//     Python's writes them as Python.
//
// An instantiated generic struct is named as pydantic names the Python
// generic model, by its type arguments' Python names (Box[string] is
// Box_str_, Box[[]int] Box_list_int__). internal/tsgen documents the whole
// mapping of Go types.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/voqalize/voqalize-go/conformance"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// rootUsage and rootHelp are argparse's for Python's `voqalize` parser,
// with Go's three commands.
const rootUsage = "usage: voqalize [-h] {types,stage,conformance} ...\n"

const rootHelp = rootUsage + `
Voqalize agent SDK developer tools.

positional arguments:
  {types,stage,conformance}
    types               generate TypeScript action and event types from a
                        brain package
    stage               Stage Spec tools: generate, check, schema
    conformance         run the conformance suite against a brain

options:
  -h, --help            show this help message and exit
`

// run is the whole command, for tests: it returns the exit code.
//
// The arguments before the command are read as Python's top-level argparse
// parser reads them: -h/--help (or a prefix, or an -h cluster) prints the
// root help and exits 0; any other option is unrecognized, reported (after
// the command's own arguments are parsed, with the command's unrecognized
// ones) as "voqalize: error: unrecognized arguments: ..." under the root
// usage, exit 2; no command, or one that is not types, stage or conformance, is a
// root usage error too.
func run(args []string, stdout, stderr io.Writer) int {
	var unknown []string
	i := 0
	for ; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || !looksLikeOption(arg) {
			break // the command (argparse takes a "--" here as one, and refuses it)
		}
		if strings.HasPrefix(arg, "-h") {
			if err := helpCluster(arg); err != nil {
				return rootFail(stderr, err.Error())
			}
			fmt.Fprint(stdout, rootHelp)
			return 0
		}
		if name, value, hasValue := strings.Cut(arg, "="); strings.HasPrefix(name, "--") && strings.HasPrefix("--help", name) && name != "--" {
			if hasValue {
				return rootFail(stderr, "argument -h/--help: ignored explicit argument "+pyRepr(value))
			}
			fmt.Fprint(stdout, rootHelp)
			return 0
		}
		unknown = append(unknown, arg)
	}
	if i == len(args) {
		return rootFail(stderr, "the following arguments are required: command")
	}
	switch args[i] {
	case "conformance":
		return runConformance(args[i+1:], unknown, stdout, stderr)
	case "types":
		return runTypes(args[i+1:], unknown, stdout, stderr)
	case "stage":
		return runStage(args[i+1:], unknown, stdout, stderr)
	default:
		return rootFail(stderr, fmt.Sprintf("argument command: invalid choice: %s (choose from 'types', 'stage', 'conformance')", pyRepr(args[i])))
	}
}

// rootFail is the top-level parser's error: root usage and the message on
// stderr, exit 2.
func rootFail(stderr io.Writer, msg string) int {
	fmt.Fprintf(stderr, "%svoqalize: error: %s\n", rootUsage, msg)
	return 2
}

// unrecognized reports the arguments neither the top-level parser nor the
// command's read, as argparse does once both have parsed: top-level ones
// first. It returns -1 when there are none.
func unrecognized(stderr io.Writer, top, sub []string) int {
	all := append(slices.Clone(top), sub...)
	if len(all) == 0 {
		return -1
	}
	return rootFail(stderr, "unrecognized arguments: "+strings.Join(all, " "))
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
	failOnSkip  bool
}

const prog = "voqalize conformance"

// usage and help are argparse's, for prog "voqalize conformance".
const usage = `usage: voqalize conformance [-h] [--brain-url BRAIN_URL]
                            [--private-key PRIVATE_KEY] [--no-auth]
                            [--no-reference] [--reference] [--only ONLY]
                            [--timeout TIMEOUT] [--self-test] [--fail-on-skip]
`

const help = usage + `
options:
  -h, --help            show this help message and exit
  --brain-url BRAIN_URL
                        ws://host:port base URL of the brain under test
  --private-key PRIVATE_KEY
                        PEM file to sign the token Voqalize presents to the
                        brain
  --no-auth             send no Authorization header (brain must run
                        allow_unverified)
  --no-reference        force-skip the scenarios that need the reference
                        command grammar (by default the suite probes for it
                        and skips them itself)
  --reference           force-run them even if the probe says the brain
                        doesn't speak the grammar
  --only ONLY           comma-separated scenario names to run
  --timeout TIMEOUT     per-wait timeout (s)
  --self-test           host the bundled reference brain and run the full
                        catalog against it
  --fail-on-skip        exit 1 when a scenario is skipped
`

// usageError is argparse's parser.error: usage and the message on stderr,
// exit code 2.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

// errHelp is -h/--help: help on stdout, exit 0.
var errHelp = &usageError{"help"}

func parseConformance(args []string) (*conformanceFlags, error) {
	// The flags are declared on a FlagSet (the parity bench reads them from
	// here), and parsed the way Python's argparse parses them: "--opt value"
	// or "--opt=value", any unambiguous prefix of an option, -h/--help,
	// unrecognized arguments reported together after the rest, argparse's
	// error messages.
	var f conformanceFlags
	fs := flag.NewFlagSet("voqalize conformance", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.brainURL, "brain-url", "", "ws://host:port base URL of the brain under test")
	fs.StringVar(&f.privateKey, "private-key", "", "PEM file to sign the token Voqalize presents to the brain")
	fs.BoolVar(&f.noAuth, "no-auth", false, "send no Authorization header (brain must run allow_unverified)")
	fs.BoolVar(&f.noReference, "no-reference", false, "force-skip the scenarios that need the reference command grammar (by default the suite probes for it and skips them itself)")
	fs.BoolVar(&f.reference, "reference", false, "force-run them even if the probe says the brain doesn't speak the grammar")
	fs.StringVar(&f.only, "only", "", "comma-separated scenario names to run")
	fs.Float64Var(&f.timeout, "timeout", 5.0, "per-wait timeout (s)")
	fs.BoolVar(&f.selfTest, "self-test", false, "host the bundled reference brain and run the full catalog against it")
	// Go only (owner 2026-12-14); the Python kit's flag is a follow-up.
	fs.BoolVar(&f.failOnSkip, "fail-on-skip", false, "exit 1 when a scenario is skipped")

	// argparse's option order: -h/--help first, then as declared. An
	// ambiguous prefix lists its matches in this order.
	options := []string{"--help"}
	for _, name := range []string{"brain-url", "private-key", "no-auth", "no-reference", "reference", "only", "timeout", "self-test", "fail-on-skip"} {
		options = append(options, "--"+name)
	}

	var unrecognized []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			// argparse keeps "--" itself among the unrecognized arguments
			// when there are no positionals.
			unrecognized = append(unrecognized, args[i:]...)
			break
		}
		if strings.HasPrefix(arg, "-h") {
			if err := helpCluster(arg); err != nil {
				return nil, err
			}
			return nil, errHelp
		}
		if !strings.HasPrefix(arg, "--") {
			unrecognized = append(unrecognized, arg)
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		opt, err := resolve(options, name)
		if err != nil {
			return nil, err
		}
		if opt == "" {
			unrecognized = append(unrecognized, arg)
			continue
		}
		if opt == "--help" {
			return nil, errHelp
		}
		fl := fs.Lookup(opt[2:])
		isBool := false
		if bf, ok := fl.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			isBool = true
		}
		switch {
		case isBool && hasValue:
			return nil, &usageError{fmt.Sprintf("argument %s: ignored explicit argument %s", opt, pyRepr(value))}
		case isBool:
			value = "true"
		case !hasValue:
			if i+1 >= len(args) || looksLikeOption(args[i+1]) {
				return nil, &usageError{fmt.Sprintf("argument %s: expected one argument", opt)}
			}
			i++
			value = args[i]
		}
		if opt == "--timeout" {
			// Python's float() allows surrounding whitespace.
			if _, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err != nil {
				return nil, &usageError{fmt.Sprintf("argument --timeout: invalid float value: %s", pyRepr(value))}
			}
			value = strings.TrimSpace(value)
		}
		if err := fs.Set(opt[2:], value); err != nil {
			return nil, &usageError{fmt.Sprintf("argument %s: %v", opt, err)}
		}
	}
	if len(unrecognized) > 0 {
		return nil, &usageError{"unrecognized arguments: " + strings.Join(unrecognized, " ")}
	}
	return &f, nil
}

// helpCluster is how argparse reads a single-dash argument starting with
// "-h": "-h" takes no value, so the rest is more single-dash flags ("-hx" is
// -h then -x). -h runs as soon as the cluster is read, printing the help, so
// anything after it that is not an option is ignored ("-hx", "-hh"). A value
// given to -h with "=", or a "-" where the next flag would be, is an error.
func helpCluster(arg string) error {
	rest := arg[2:]
	sep := false
	if strings.HasPrefix(rest, "=") {
		rest, sep = rest[1:], true
	}
	for {
		switch {
		case rest == "" && !sep:
			return nil
		case sep || rest == "" || rest[0] == '-':
			return &usageError{"argument -h/--help: ignored explicit argument " + pyRepr(rest)}
		case rest[0] != 'h':
			// -<c> is no option: argparse sets it aside, and -h runs.
			return nil
		}
		rest = rest[1:]
		if strings.HasPrefix(rest, "=") {
			rest, sep = rest[1:], true
		}
	}
}

// resolve maps an option (or an unambiguous prefix of one) to its full name;
// "" when it matches none.
func resolve(options []string, name string) (string, error) {
	var matches []string
	for _, o := range options {
		if o == name {
			return name, nil
		}
		if strings.HasPrefix(o, name) {
			matches = append(matches, o)
		}
	}
	switch len(matches) {
	case 0:
		return "", nil
	case 1:
		return matches[0], nil
	}
	return "", &usageError{fmt.Sprintf("ambiguous option: %s could match %s", name, strings.Join(matches, ", "))}
}

// looksLikeOption is argparse's test for an argument that cannot be an
// option's value: it starts with "-" and is not a negative number.
func looksLikeOption(arg string) bool {
	if !strings.HasPrefix(arg, "-") || arg == "-" {
		return false
	}
	_, err := strconv.ParseFloat(arg, 64)
	return err != nil
}

// pyRepr is Python's repr of a str, for argparse's messages.
func pyRepr(s string) string {
	q := "'"
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		q = `"`
	}
	r := strings.NewReplacer(`\`, `\\`, q, `\`+q, "\n", `\n`, "\t", `\t`, "\r", `\r`)
	return q + r.Replace(s) + q
}

// suite runs the suite; tests replace it.
var suite = conformance.RunSuite

// runConformance runs the suite and prints conformance.Report.Summary.
func runConformance(args, topUnknown []string, stdout, stderr io.Writer) int {
	f, err := parseConformance(args)
	if err == errHelp {
		fmt.Fprint(stdout, help)
		return 0
	}
	if err != nil {
		return usageFail(stderr, err.Error())
	}
	if code := unrecognized(stderr, topUnknown, nil); code >= 0 {
		return code
	}
	timeout := secondsToDuration(f.timeout)
	ctx := context.Background()

	var report *conformance.Report
	var runErr error
	if f.selfTest {
		var setupErr error
		report, runErr, setupErr = selfTest(ctx, timeout, f.failOnSkip)
		if setupErr != nil {
			fmt.Fprintf(stderr, "%s: %v\n", prog, setupErr)
			return 1
		}
	} else {
		if f.brainURL == "" {
			return usageFail(stderr, "--brain-url is required (or use --self-test)")
		}
		if !f.noAuth && f.privateKey == "" {
			return usageFail(stderr, "pass --private-key to sign a token, or --no-auth")
		}
		var key []byte
		if f.privateKey != "" {
			// Python dies here with a FileNotFoundError traceback (exit 1).
			if key, err = os.ReadFile(f.privateKey); err != nil {
				fmt.Fprintf(stderr, "%s: error: %v\n", prog, err)
				return 1
			}
		}
		var only []string
		if f.only != "" {
			only = strings.Split(f.only, ",")
		}
		// nil probes the brain for the reference grammar; the flags are the
		// two overrides.
		var includeReference *bool
		switch {
		case f.reference:
			includeReference = ptr(true)
		case f.noReference:
			includeReference = ptr(false)
		}
		report, runErr = suite(ctx, f.brainURL, conformance.SuiteOptions{
			PrivateKeyPEM:    key,
			IncludeReference: includeReference,
			// An unverified brain cannot reject a bad token: skip auth scenarios.
			NoAuth:         f.noAuth,
			Only:           only,
			DefaultTimeout: timeout,
			FailOnSkip:     f.failOnSkip,
		})
	}
	if runErr != nil {
		// The run stopped: Python's run_suite raises, so it prints no
		// report and exits 1 with the traceback.
		fmt.Fprintf(stderr, "%s: error: %v\n", prog, runErr)
		return 1
	}
	fmt.Fprintln(stdout, report.Summary())
	if !report.OK() {
		return 1
	}
	if f.failOnSkip && report.Skipped() > 0 {
		var names []string
		for _, res := range report.Results {
			if res.Skipped {
				names = append(names, res.Name)
			}
		}
		fmt.Fprintf(stderr, "%s: --fail-on-skip: %d scenario(s) skipped: %s\n", prog, len(names), strings.Join(names, ", "))
		return 1
	}
	return 0
}

// selfTest hosts the bundled reference brain on an ephemeral port and runs
// the full catalog against it: proof the driver and checks are consistent.
// runErr is the suite's (the run stopped); setupErr is hosting the brain's.
func selfTest(ctx context.Context, timeout time.Duration, failOnSkip bool) (report *conformance.Report, runErr, setupErr error) {
	kp, err := conformance.GenerateKeypair()
	if err != nil {
		return nil, nil, err
	}
	srv, err := conformance.StartBrainServer(ctx, conformance.NewConformanceBrain,
		conformance.BrainServerOptions{PublicKeys: []string{kp.PublicPEM}})
	if err != nil {
		return nil, nil, err
	}
	defer srv.Close()
	report, runErr = suite(ctx, srv.URL(), conformance.SuiteOptions{
		PrivateKeyPEM:    kp.PrivatePEM,
		IncludeReference: ptr(true),
		DefaultTimeout:   timeout,
		FailOnSkip:       failOnSkip,
	})
	return report, runErr, nil
}

// secondsToDuration converts --timeout. Go's zero Duration means "the
// default", so a timeout of 0 or less (Python: every wait returns at once)
// becomes the smallest positive one. A timeout past the largest Duration
// (about 292 years; 1e10, inf) is that largest one: in Python it waits
// unbounded too.
func secondsToDuration(s float64) time.Duration {
	switch {
	case s != s || s <= 0:
		return time.Nanosecond
	case s >= float64(math.MaxInt64)/float64(time.Second):
		return time.Duration(math.MaxInt64)
	}
	if d := time.Duration(s * float64(time.Second)); d > 0 {
		return d
	}
	return time.Nanosecond
}

func usageFail(stderr io.Writer, msg string) int {
	fmt.Fprintf(stderr, "%s%s: error: %s\n", usage, prog, msg)
	return 2
}

func ptr[T any](v T) *T { return &v }
