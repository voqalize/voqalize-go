package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/stage"
)

// `voqalize stage schema`, as Python's. Owner: SP (doc/phase3-seams.md).

// stageSchemaFlags are `voqalize stage schema`'s flags.
type stageSchemaFlags struct {
	out          string
	unrecognized []string
}

const stageSchemaProg = "voqalize stage schema"

// stageSchemaUsage and stageSchemaHelp are argparse's, for prog "voqalize
// stage schema".
const stageSchemaUsage = "usage: voqalize stage schema [-h] [-o OUT]\n"

const stageSchemaHelp = stageSchemaUsage + `
options:
  -h, --help         show this help message and exit
  -o OUT, --out OUT  file to write; stdout when omitted
`

// parseStageSchema reads the arguments of `voqalize stage schema`, which
// prints stage.schema.json.
//
// The arguments are parsed the way Python's argparse parses them: "-o
// value", "-ovalue", "-o=value", "--out value", "--out=value", any
// unambiguous prefix of a long option, -h/--help, argparse's error
// messages. Arguments it does not take (it takes no positional; "--" and
// everything after it included) are returned in unrecognized: argparse
// reports them from the top-level parser.
func parseStageSchema(args []string) (*stageSchemaFlags, error) {
	var f stageSchemaFlags
	fs := flag.NewFlagSet("voqalize stage schema", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.out, "o", "", "file to write; stdout when omitted")
	fs.StringVar(&f.out, "out", "", "file to write; stdout when omitted")

	options := []string{"--help", "--out"}
	expected := &usageError{"argument -o/--out: expected one argument"}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			f.unrecognized = append(f.unrecognized, args[i:]...)
			return &f, nil
		case strings.HasPrefix(arg, "-h"):
			if err := helpCluster(arg); err != nil {
				return nil, err
			}
			return nil, errHelp
		case strings.HasPrefix(arg, "-o"):
			value := strings.TrimPrefix(strings.TrimPrefix(arg, "-o"), "=")
			if arg == "-o" {
				if i+1 >= len(args) || looksLikeOption(args[i+1]) {
					return nil, expected
				}
				i++
				value = args[i]
			}
			if err := fs.Set("o", value); err != nil {
				return nil, err
			}
			continue
		case !looksLikeOption(arg) || !strings.HasPrefix(arg, "--"):
			f.unrecognized = append(f.unrecognized, arg)
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		opt, err := resolve(options, name)
		if err != nil {
			return nil, err
		}
		switch opt {
		case "":
			f.unrecognized = append(f.unrecognized, arg)
			continue
		case "--help":
			if hasValue {
				return nil, &usageError{"argument -h/--help: ignored explicit argument " + pyRepr(value)}
			}
			return nil, errHelp
		}
		if !hasValue {
			if i+1 >= len(args) || looksLikeOption(args[i+1]) {
				return nil, expected
			}
			i++
			value = args[i]
		}
		if err := fs.Set("out", value); err != nil {
			return nil, err
		}
	}
	return &f, nil
}

// runStageSchema runs `voqalize stage schema`: stage.SpecSchema written as
// Python's json.dumps(indent=2, ensure_ascii=False) writes it, then a
// newline, to -o (naming it on stderr, "stage.schema.json → <out>") or
// stdout, byte for byte Python's. runStage calls it with the arguments after
// "schema".
func runStageSchema(args, topUnknown []string, stdout, stderr io.Writer) int {
	f, err := parseStageSchema(args)
	if err == errHelp {
		fmt.Fprint(stdout, stageSchemaHelp)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s%s: error: %s\n", stageSchemaUsage, stageSchemaProg, err.Error())
		return 2
	}
	if code := unrecognized(stderr, topUnknown, f.unrecognized); code >= 0 {
		return code
	}
	text, err := stageSchemaText()
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", stageSchemaProg, err)
		return 1
	}
	if f.out == "" {
		_, _ = io.WriteString(stdout, text)
		return 0
	}
	if err := os.WriteFile(f.out, []byte(text), 0o644); err != nil {
		// Python dies here with a traceback (exit 1).
		fmt.Fprintf(stderr, "%s: %v\n", stageSchemaProg, err)
		return 1
	}
	fmt.Fprintf(stderr, "stage.schema.json → %s\n", f.out)
	return 0
}

// stageSchemaText is json.dumps(spec_schema(), indent=2,
// ensure_ascii=False) + "\n".
func stageSchemaText() (string, error) {
	tree, err := pyjson.Parse(stage.SpecSchema())
	if err != nil {
		return "", err
	}
	b, err := pyjson.DumpWith(tree, pyjson.DumpOptions{Indent: 2, NoASCII: true})
	if err != nil {
		return "", err
	}
	return string(b) + "\n", nil
}
