package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pythonSchema is `voqalize stage schema`'s output from the pinned Python
// SDK, committed (stage/testdata/stage.schema.json, kept current by
// stage.TestSpecSchemaIsCurrent).
func pythonSchema(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "stage", "testdata", "stage.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestStageSchemaIsPythons(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runStageSchema(nil, nil, &stdout, &stderr); code != 0 || stderr.Len() > 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if !bytes.Equal(stdout.Bytes(), pythonSchema(t)) {
		t.Fatalf("stdout differs from Python's stage schema:\n%s", stdout.String())
	}

	out := filepath.Join(t.TempDir(), "stage.schema.json")
	stdout.Reset()
	if code := runStageSchema([]string{"-o", out}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if got := stderr.String(); got != "stage.schema.json → "+out+"\n" || stdout.Len() > 0 {
		t.Fatalf("stderr %q, stdout %q", got, stdout.String())
	}
	if b, _ := os.ReadFile(out); !bytes.Equal(b, pythonSchema(t)) {
		t.Fatal("the file differs from Python's stage schema")
	}
}

// TestStageSchemaParsesLikeArgparse: each argument list and what Python's
// `voqalize stage schema` does with it (recorded from the pinned SDK): the
// exit code, whether it writes the schema or the help on stdout, and the
// last stderr line (the root parser's usage line is Go's own).
func TestStageSchemaParsesLikeArgparse(t *testing.T) {
	out := filepath.Join(t.TempDir(), "s.json")
	const (
		schema = "SCHEMA"
		help   = "HELP"
	)
	cases := []struct {
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{[]string{"-h"}, 0, help, ""},
		{[]string{"--help"}, 0, help, ""},
		{[]string{"--he"}, 0, help, ""},
		{[]string{"-hx"}, 0, help, ""},
		{[]string{"--help=x"}, 2, "", "voqalize stage schema: error: argument -h/--help: ignored explicit argument 'x'"},
		{[]string{"-x"}, 2, "", "voqalize: error: unrecognized arguments: -x"},
		{[]string{"x"}, 2, "", "voqalize: error: unrecognized arguments: x"},
		{[]string{"--"}, 2, "", "voqalize: error: unrecognized arguments: --"},
		{[]string{"--", "x"}, 2, "", "voqalize: error: unrecognized arguments: -- x"},
		{[]string{"-o"}, 2, "", "voqalize stage schema: error: argument -o/--out: expected one argument"},
		{[]string{"--out"}, 2, "", "voqalize stage schema: error: argument -o/--out: expected one argument"},
		{[]string{"--o"}, 2, "", "voqalize stage schema: error: argument -o/--out: expected one argument"},
		{[]string{"-o", "-x"}, 2, "", "voqalize stage schema: error: argument -o/--out: expected one argument"},
		{[]string{"-o", "--"}, 2, "", "voqalize stage schema: error: argument -o/--out: expected one argument"},
		{[]string{"-5"}, 2, "", "voqalize: error: unrecognized arguments: -5"},
		{[]string{"-"}, 2, "", "voqalize: error: unrecognized arguments: -"},
		{[]string{"--ou", "--x"}, 2, "", "voqalize stage schema: error: argument -o/--out: expected one argument"},
		{[]string{"--bogus"}, 2, "", "voqalize: error: unrecognized arguments: --bogus"},
		{[]string{"--bogus=1", "y"}, 2, "", "voqalize: error: unrecognized arguments: --bogus=1 y"},
		{[]string{"-h=x"}, 2, "", "voqalize stage schema: error: argument -h/--help: ignored explicit argument 'x'"},
		{[]string{"-o", out}, 0, "", "stage.schema.json → " + out},
		{[]string{"-o" + out}, 0, "", "stage.schema.json → " + out},
		{[]string{"-o=" + out}, 0, "", "stage.schema.json → " + out},
		{[]string{"--out=" + out}, 0, "", "stage.schema.json → " + out},
		{[]string{"--o", out}, 0, "", "stage.schema.json → " + out},
		{[]string{"-o", "a", "-o", out}, 0, "", "stage.schema.json → " + out},
		{[]string{"-o="}, 0, schema, ""},
		{nil, 0, schema, ""},
	}
	for _, c := range cases {
		var stdout, stderr bytes.Buffer
		code := runStageSchema(c.args, nil, &stdout, &stderr)
		lines := strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n")
		last := lines[len(lines)-1]
		got := stdout.String()
		switch {
		case got == stageSchemaHelp:
			got = help
		case got == string(pythonSchema(t)):
			got = schema
		}
		if code != c.code || got != c.stdout || last != c.stderr {
			t.Errorf("%q: exit %d, stdout %.40q, stderr %q; Python: exit %d, %s, %q", c.args, code, got, last, c.code, c.stdout, c.stderr)
		}
		if c.code == 2 && strings.Contains(c.stderr, "stage schema: error") && lines[0] != strings.TrimSuffix(stageSchemaUsage, "\n") {
			t.Errorf("%q: usage line %q", c.args, lines[0])
		}
	}
}

func TestStageSchemaUnrecognizedTopLevelFirst(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runStageSchema([]string{"y"}, []string{"-q"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if !strings.HasSuffix(stderr.String(), "voqalize: error: unrecognized arguments: -q y\n") {
		t.Fatalf("stderr %q", stderr.String())
	}
}

func TestStageSchemaHelpIsArgparses(t *testing.T) {
	want := "usage: voqalize stage schema [-h] [-o OUT]\n\noptions:\n  -h, --help         show this help message and exit\n  -o OUT, --out OUT  file to write; stdout when omitted\n"
	if stageSchemaHelp != want {
		t.Fatalf("help:\n%s", stageSchemaHelp)
	}
}
