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
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/voqalize/voqalize-go/conformance"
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
		return runConformance(args[1:], stdout, stderr)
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

const prog = "voqalize conformance"

// usage and help are argparse's, for prog "voqalize conformance".
const usage = `usage: voqalize conformance [-h] [--brain-url BRAIN_URL]
                            [--private-key PRIVATE_KEY] [--no-auth]
                            [--no-reference] [--reference] [--only ONLY]
                            [--timeout TIMEOUT] [--self-test]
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

	// argparse's option order: -h/--help first, then as declared. An
	// ambiguous prefix lists its matches in this order.
	options := []string{"--help"}
	for _, name := range []string{"brain-url", "private-key", "no-auth", "no-reference", "reference", "only", "timeout", "self-test"} {
		options = append(options, "--"+name)
	}

	var unrecognized []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			unrecognized = append(unrecognized, args[i+1:]...)
			break
		}
		if arg == "-h" {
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
func runConformance(args []string, stdout, stderr io.Writer) int {
	f, err := parseConformance(args)
	if err == errHelp {
		fmt.Fprint(stdout, help)
		return 0
	}
	if err != nil {
		return usageFail(stderr, err.Error())
	}
	timeout := secondsToDuration(f.timeout)
	ctx := context.Background()

	var report *conformance.Report
	if f.selfTest {
		report, err = selfTest(ctx, timeout)
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", prog, err)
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
			if key, err = os.ReadFile(f.privateKey); err != nil {
				fmt.Fprintf(stderr, "%s: %v\n", prog, err)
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
		report = suite(ctx, f.brainURL, conformance.SuiteOptions{
			PrivateKeyPEM:    key,
			IncludeReference: includeReference,
			// An unverified brain cannot reject a bad token: skip auth scenarios.
			NoAuth:         f.noAuth,
			Only:           only,
			DefaultTimeout: timeout,
		})
	}
	fmt.Fprintln(stdout, report.Summary())
	if report.OK() {
		return 0
	}
	return 1
}

// selfTest hosts the bundled reference brain on an ephemeral port and runs
// the full catalog against it: proof the driver and checks are consistent.
func selfTest(ctx context.Context, timeout time.Duration) (*conformance.Report, error) {
	kp, err := conformance.GenerateKeypair()
	if err != nil {
		return nil, err
	}
	srv, err := conformance.StartBrainServer(ctx, conformance.NewConformanceBrain,
		conformance.BrainServerOptions{PublicKeys: []string{kp.PublicPEM}})
	if err != nil {
		return nil, err
	}
	defer srv.Close()
	return suite(ctx, srv.URL(), conformance.SuiteOptions{
		PrivateKeyPEM:    kp.PrivatePEM,
		IncludeReference: ptr(true),
		DefaultTimeout:   timeout,
	}), nil
}

// secondsToDuration converts --timeout. Go's zero Duration means "the
// default", so a timeout of 0 or less (Python: every wait returns at once)
// becomes the smallest positive one.
func secondsToDuration(s float64) time.Duration {
	d := time.Duration(s * float64(time.Second))
	if d <= 0 || s != s {
		return time.Nanosecond
	}
	return d
}

func usageFail(stderr io.Writer, msg string) int {
	fmt.Fprintf(stderr, "%s%s: error: %s\n", usage, prog, msg)
	return 2
}

func ptr[T any](v T) *T { return &v }
