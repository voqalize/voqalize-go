// Command calls is the parity bench's layer 4 runner (`make parity-calls`):
// it runs both conformance kits (Python's `python -m voqalize.conformance`,
// Go's `voqalize conformance`) against both reference brains and both plain
// brains (parity/brains/), every call through the relay (parity/cmd/relay),
// then compares verdicts and normalized call traces and writes
// parity/calls/results.json, which parity/cmd/report renders as layer 4.
// Formats and rules: parity/CONTRACT.md, "Layer 4".
//
//	go run ./cmd/calls -python parity/.venv/bin/python [-repeat N]
//
// It exits 1 when the bench itself could not run (a build, a brain or a kit
// would not start); differences are results, written to the file, and
// counted as errors by the report.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/voqalize/voqalize-go/conformance"
	"github.com/voqalize/voqalize-go/parity/internal/calltrace"
	"github.com/voqalize/voqalize-go/parity/internal/relay"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

// Kits and brain languages.
const (
	langPython = "python"
	langGo     = "go"
)

// runSpec is one kit against one brain.
type runSpec struct {
	Group string `json:"group"` // "reference" or "plain"
	Kit   string `json:"kit"`
	Brain string `json:"brain"`
}

func (s runSpec) name() string { return s.Group + "/" + s.Kit + "-kit/" + s.Brain + "-brain" }

var specs = func() []runSpec {
	var out []runSpec
	for _, g := range []string{"reference", "plain"} {
		for _, k := range []string{langPython, langGo} {
			for _, b := range []string{langPython, langGo} {
				out = append(out, runSpec{g, k, b})
			}
		}
	}
	return out
}()

// probe is the name of the connection the suite's grammar probe opens.
const probe = "(probe)"

// probeText is what the probe says (the kits' "say " + probe word).
const probeText = "say conformance-probe"

type env struct {
	root, python, tmp string
	goKit, goBrain    string
	privKey, pubKey   string
	timeout           time.Duration
	traceDir          string
}

func run(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("calls", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", "", "repo root (default: nearest dir containing parity/go.mod)")
	python := fs.String("python", "parity/.venv/bin/python", "Python with the pinned SDK (relative to -root)")
	out := fs.String("out", "parity/calls", "output directory: results.json and traces/ (relative to -root)")
	repeat := fs.Int("repeat", 1, "run the whole matrix this many times and compare the repeats")
	timeout := fs.Duration("run-timeout", 3*time.Minute, "limit for one kit run")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *repeat < 1 || fs.NArg() > 0 {
		fs.Usage()
		return 2
	}
	base := *root
	if base == "" {
		base = findRoot()
	}
	at := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, p)
	}
	e := &env{root: base, python: at(*python), timeout: *timeout}
	if err := e.setup(at(*out)); err != nil {
		fmt.Fprintln(stderr, "calls:", err)
		return 1
	}
	defer os.RemoveAll(e.tmp)

	var repeats [][]*runResult
	for r := 1; r <= *repeat; r++ {
		var results []*runResult
		for _, s := range specs {
			fmt.Fprintf(stderr, "calls: repeat %d: %s\n", r, s.name())
			res, err := e.runOne(s, r)
			if err != nil {
				fmt.Fprintf(stderr, "calls: %s: %v\n", s.name(), err)
				return 1
			}
			results = append(results, res)
		}
		repeats = append(repeats, results)
	}
	res := compare(repeats)
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		fmt.Fprintln(stderr, "calls:", err)
		return 1
	}
	path := filepath.Join(at(*out), "results.json")
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		fmt.Fprintln(stderr, "calls:", err)
		return 1
	}
	fmt.Fprintf(stderr, "calls: wrote %s (%d differences, %d bench errors)\n", path, res.Differences(), len(res.Errors))
	return 0
}

func (e *env) setup(out string) error {
	var err error
	if e.tmp, err = os.MkdirTemp("", "parity-calls-"); err != nil {
		return err
	}
	if _, err := os.Stat(e.python); err != nil {
		return fmt.Errorf("no Python at %s (run make parity-python): %w", e.python, err)
	}
	e.traceDir = filepath.Join(out, "traces")
	if err := os.RemoveAll(e.traceDir); err != nil {
		return err
	}
	if err := os.MkdirAll(e.traceDir, 0o755); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(out, "results.json"))
	e.goKit = filepath.Join(e.tmp, "voqalize")
	e.goBrain = filepath.Join(e.tmp, "gobrain")
	for _, b := range []struct{ dir, out, pkg string }{
		{e.root, e.goKit, "./cmd/voqalize"},
		{filepath.Join(e.root, "parity"), e.goBrain, "./brains/go"},
	} {
		cmd := exec.Command("go", "build", "-o", b.out, b.pkg)
		cmd.Dir = b.dir
		if msg, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("go build %s: %v\n%s", b.pkg, err, msg)
		}
	}
	kp, err := conformance.GenerateKeypair()
	if err != nil {
		return err
	}
	e.privKey, e.pubKey = filepath.Join(e.tmp, "priv.pem"), filepath.Join(e.tmp, "pub.pem")
	if err := os.WriteFile(e.privKey, kp.PrivatePEM, 0o600); err != nil {
		return err
	}
	return os.WriteFile(e.pubKey, []byte(kp.PublicPEM), 0o600)
}

// verdict is one scenario line of a kit's report.
type verdict struct {
	Name  string `json:"name"`
	Mark  string `json:"mark"` // PASS, FAIL or SKIP
	Error string `json:"error,omitempty"`
}

// runResult is one kit run against one brain.
type runResult struct {
	Spec     runSpec
	Repeat   int
	Exit     int
	Summary  string
	Verdicts []verdict
	Passed   int
	Failed   int
	Skipped  int
	// Conns maps a connection (probe or scenario name) to its normalized
	// trace.
	Conns map[string]calltrace.Normalized
	// Notes are the relay's notes (a write not delivered, a close code
	// substituted), by connection.
	Notes  []string
	Errors []string // the run's bench errors
}

// startBrain starts parity/brains/<lang> serving kind and returns its URL
// and a stop function.
func (e *env) startBrain(lang, kind string) (string, func(), error) {
	var cmd *exec.Cmd
	if lang == langPython {
		cmd = exec.Command(e.python, "-I", filepath.Join(e.root, "parity", "brains", "python", "brain.py"), kind, e.pubKey)
	} else {
		cmd = exec.Command(e.goBrain, kind, e.pubKey)
	}
	cmd.Dir = e.tmp
	var logs bytes.Buffer
	cmd.Stderr = &logs
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", nil, err
	}
	if err := cmd.Start(); err != nil {
		return "", nil, err
	}
	stop := func() {
		_ = stdin.Close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		stop()
		return "", nil, fmt.Errorf("%s brain did not print its URL: %v\n%s", lang, err, logs.String())
	}
	return strings.TrimSpace(line), stop, nil
}

var (
	markRE = regexp.MustCompile(`^  \[(PASS|FAIL|SKIP)\] (\S+)`)
	msRE   = regexp.MustCompile(`\(\d+ ms\)`)
)

func (e *env) runOne(s runSpec, repeat int) (*runResult, error) {
	brainURL, stop, err := e.startBrain(s.Brain, s.Group)
	if err != nil {
		return nil, err
	}
	defer stop()

	tracePath := filepath.Join(e.traceDir, fmt.Sprintf("%d-%s-%s-kit-%s-brain.jsonl", repeat, s.Group, s.Kit, s.Brain))
	tf, err := os.Create(tracePath)
	if err != nil {
		return nil, err
	}
	defer tf.Close()
	rl, err := relay.New(brainURL, tf)
	if err != nil {
		return nil, err
	}
	relayURL, err := rl.Start("127.0.0.1:0")
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), e.timeout)
	defer cancel()
	var cmd *exec.Cmd
	if s.Kit == langPython {
		cmd = exec.CommandContext(ctx, e.python, "-I", "-m", "voqalize.conformance", "--brain-url", relayURL, "--private-key", e.privKey)
	} else {
		cmd = exec.CommandContext(ctx, e.goKit, "conformance", "--brain-url", relayURL, "--private-key", e.privKey)
	}
	cmd.Dir = e.tmp
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	_ = rl.Close()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return nil, fmt.Errorf("%s kit: %v\n%s", s.Kit, err, stderr.String())
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s kit: timed out after %s\n%s", s.Kit, e.timeout, stderr.String())
	}
	_ = os.WriteFile(strings.TrimSuffix(tracePath, ".jsonl")+".txt", append(stdout.Bytes(), stderr.Bytes()...), 0o644)
	res := &runResult{Spec: s, Repeat: repeat, Exit: cmd.ProcessState.ExitCode(), Summary: msRE.ReplaceAllString(stdout.String(), "(N ms)")}
	if res.Exit > 1 {
		return nil, fmt.Errorf("%s kit exited %d\n%s%s", s.Kit, res.Exit, stdout.String(), stderr.String())
	}
	lines := strings.Split(stdout.String(), "\n")
	for i, l := range lines {
		m := markRE.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		v := verdict{Name: m[2], Mark: m[1]}
		if m[1] == "FAIL" && i+1 < len(lines) {
			if msg, ok := strings.CutPrefix(strings.TrimSpace(lines[i+1]), "→ "); ok {
				v.Error = msg
			}
		}
		switch v.Mark {
		case "PASS":
			res.Passed++
		case "FAIL":
			res.Failed++
		case "SKIP":
			res.Skipped++
		}
		res.Verdicts = append(res.Verdicts, v)
	}
	if len(res.Verdicts) == 0 {
		return nil, fmt.Errorf("%s kit printed no scenario lines\n%s%s", s.Kit, stdout.String(), stderr.String())
	}
	if err := res.mapConnections(tracePath); err != nil {
		return nil, err
	}
	return res, nil
}

// mapConnections splits the trace into connections and names each: the
// probe first (both kits probe, as no run forces the grammar on or off),
// then one connection per scenario that ran (not skipped), in catalog order.
// Any other count breaks the one-connection-per-scenario assumption and is a
// bench error.
func (r *runResult) mapConnections(tracePath string) error {
	conns, err := calltrace.ReadFile(tracePath)
	if err != nil {
		return err
	}
	names := []string{probe}
	for _, v := range r.Verdicts {
		if v.Mark != "SKIP" {
			names = append(names, v.Name)
		}
	}
	if len(conns) != len(names) {
		r.Errors = append(r.Errors, fmt.Sprintf("%s: %d connections for %d expected (the probe + %d scenarios that ran): one connection per scenario does not hold",
			r.Spec.name(), len(conns), len(names), len(names)-1))
	}
	keys := calltrace.Keys{}
	r.Conns = map[string]calltrace.Normalized{}
	for i, name := range names {
		evs, ok := conns[i+1]
		if !ok {
			continue
		}
		for _, e := range evs {
			if e.Note != "" && (e.Kind == calltrace.KindFrame || e.Kind == calltrace.KindClose || e.Kind == calltrace.KindText) {
				r.Notes = append(r.Notes, fmt.Sprintf("%s %s %s: %s", r.Spec.name(), name, e.Dir, e.Note))
			}
		}
		if name == probe && !probeSays(evs) {
			r.Errors = append(r.Errors, fmt.Sprintf("%s: connection 1 is not the grammar probe (no UserMessage %q)", r.Spec.name(), probeText))
		}
		r.Conns[name] = calltrace.Normalize(evs, keys)
	}
	return nil
}

func probeSays(evs []calltrace.Event) bool {
	for _, e := range evs {
		if e.Kind == calltrace.KindFrame && e.Frame == "UserMessage" && e.Fields["text"] == probeText {
			return true
		}
	}
	return false
}

// ─── comparison ──────────────────────────────────────────────────────────────

// The aspects of layer 4, per scenario.
const (
	aspectVerdict        = "verdict"
	aspectBrainPythonKit = "brain frames, Python kit"
	aspectBrainGoKit     = "brain frames, Go kit"
	aspectDriverPyBrain  = "driver frames, Python brain"
	aspectDriverGoBrain  = "driver frames, Go brain"
	aspectRepeat         = "same across repeats"
)

// Plain-brain expectation: the four wire scenarios run (auth included, as a
// key is given), the thirteen that need the grammar are skipped.
const plainRan, plainSkipped = 4, 13

func compare(repeats [][]*runResult) *calltrace.Results {
	res := &calltrace.Results{Repeats: len(repeats), Notes: []string{}, Errors: []string{}}
	res.Aspects = []string{aspectVerdict, aspectBrainPythonKit, aspectBrainGoKit, aspectDriverPyBrain, aspectDriverGoBrain}
	if len(repeats) > 1 {
		res.Aspects = append(res.Aspects, aspectRepeat)
	}
	first := repeats[0]
	for _, rr := range repeats {
		for _, r := range rr {
			res.Errors = append(res.Errors, r.Errors...)
			res.Notes = append(res.Notes, r.Notes...)
		}
	}
	for _, r := range first {
		res.Runs = append(res.Runs, calltrace.RunSummary{Group: r.Spec.Group, Kit: r.Spec.Kit, Brain: r.Spec.Brain, Exit: r.Exit, Passed: r.Passed, Failed: r.Failed, Skipped: r.Skipped})
		ran := r.Passed + r.Failed
		switch r.Spec.Group {
		case "reference":
			if r.Passed != len(r.Verdicts) {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %d passed, %d failed, %d skipped: the reference brain must pass every scenario",
					r.Spec.name(), r.Passed, r.Failed, r.Skipped))
			}
		case "plain":
			if ran != plainRan || r.Skipped != plainSkipped {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %d ran (%d passed, %d failed), %d skipped; expected %d ran and %d skipped",
					r.Spec.name(), ran, r.Passed, r.Failed, r.Skipped, plainRan, plainSkipped))
			}
		}
	}

	for _, group := range []string{"reference", "plain"} {
		get := func(rr []*runResult, kit, brain string) *runResult {
			for _, r := range rr {
				if r.Spec == (runSpec{group, kit, brain}) {
					return r
				}
			}
			panic("missing run")
		}
		pp, pg := get(first, langPython, langPython), get(first, langPython, langGo)
		gp, gg := get(first, langGo, langPython), get(first, langGo, langGo)
		four := []*runResult{pp, pg, gp, gg}
		// The kits print the same report for the same brain (durations masked).
		for _, pair := range [][2]*runResult{{pp, gp}, {pg, gg}} {
			a, b := strings.Split(pair[0].Summary, "\n"), strings.Split(pair[1].Summary, "\n")
			if d := calltrace.Diff(label(pair[0]), a, label(pair[1]), b); d != "" {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: the kits' printed reports differ: %s", group, d))
			}
		}

		names := []string{probe}
		for _, r := range four {
			for _, v := range r.Verdicts {
				if !slices.Contains(names, v.Name) {
					names = append(names, v.Name)
				}
			}
		}
		g := calltrace.Group{Name: group}
		for _, name := range names {
			sc := calltrace.Scenario{Name: name, Cells: map[string]calltrace.Cell{}}
			sc.Cells[aspectVerdict] = verdictCell(name, four)
			sc.Cells[aspectBrainPythonKit] = traceCell(name, pp, pg, func(n calltrace.Normalized) []string { return n.Brain })
			sc.Cells[aspectBrainGoKit] = traceCell(name, gp, gg, func(n calltrace.Normalized) []string { return n.Brain })
			sc.Cells[aspectDriverPyBrain] = traceCell(name, pp, gp, func(n calltrace.Normalized) []string { return n.Driver })
			sc.Cells[aspectDriverGoBrain] = traceCell(name, pg, gg, func(n calltrace.Normalized) []string { return n.Driver })
			if len(repeats) > 1 {
				sc.Cells[aspectRepeat] = repeatCell(name, group, repeats)
			}
			g.Scenarios = append(g.Scenarios, sc)
		}
		res.Groups = append(res.Groups, g)
	}
	return res
}

func label(r *runResult) string {
	return fmt.Sprintf("%s kit + %s brain", r.Spec.Kit, r.Spec.Brain)
}

func findVerdict(r *runResult, name string) (verdict, bool) {
	for _, v := range r.Verdicts {
		if v.Name == name {
			return v, true
		}
	}
	return verdict{}, false
}

func verdictCell(name string, runs []*runResult) calltrace.Cell {
	if name == probe {
		return calltrace.Cell{Status: calltrace.NA}
	}
	var lines []string
	seen := map[string]bool{}
	for _, r := range runs {
		v, ok := findVerdict(r, name)
		s := "(missing)"
		if ok {
			s = v.Mark
			if v.Error != "" {
				s += ": " + v.Error
			}
		}
		seen[s] = true
		lines = append(lines, fmt.Sprintf("  %s: %s", label(r), s))
	}
	if len(seen) == 1 {
		return calltrace.Cell{Status: calltrace.Same}
	}
	return calltrace.Cell{Status: calltrace.Differs, Detail: "verdicts differ:\n" + strings.Join(lines, "\n")}
}

func traceCell(name string, a, b *runResult, side func(calltrace.Normalized) []string) calltrace.Cell {
	na, oka := a.Conns[name]
	nb, okb := b.Conns[name]
	switch {
	case !oka && !okb:
		return calltrace.Cell{Status: calltrace.NA}
	case oka != okb:
		return calltrace.Cell{Status: calltrace.Differs, Detail: fmt.Sprintf("a call in one run only (%s: %v, %s: %v)", label(a), oka, label(b), okb)}
	}
	if d := calltrace.Diff(label(a), side(na), label(b), side(nb)); d != "" {
		return calltrace.Cell{Status: calltrace.Differs, Detail: d}
	}
	return calltrace.Cell{Status: calltrace.Same}
}

func repeatCell(name, group string, repeats [][]*runResult) calltrace.Cell {
	var diffs []string
	called := false
	for i, r0 := range repeats[0] {
		if r0.Spec.Group != group {
			continue
		}
		v0, _ := findVerdict(r0, name)
		n0, ok0 := r0.Conns[name]
		called = called || ok0
		for k := 1; k < len(repeats); k++ {
			rk := repeats[k][i]
			vk, _ := findVerdict(rk, name)
			nk, okk := rk.Conns[name]
			who := fmt.Sprintf("%s, repeat 1 vs %d", label(r0), k+1)
			switch {
			case v0 != vk:
				diffs = append(diffs, fmt.Sprintf("%s: verdict %s vs %s", who, v0.Mark, vk.Mark))
			case ok0 != okk:
				diffs = append(diffs, who+": a call in one repeat only")
			default:
				if d := calltrace.Diff("repeat 1", n0.Brain, fmt.Sprintf("repeat %d", k+1), nk.Brain); d != "" {
					diffs = append(diffs, who+", brain frames: "+d)
				}
				if d := calltrace.Diff("repeat 1", n0.Driver, fmt.Sprintf("repeat %d", k+1), nk.Driver); d != "" {
					diffs = append(diffs, who+", driver frames: "+d)
				}
			}
		}
	}
	if len(diffs) > 0 {
		return calltrace.Cell{Status: calltrace.Differs, Detail: strings.Join(diffs, "\n")}
	}
	if !called && name != probe {
		if _, ok := findVerdict(repeats[0][0], name); !ok {
			return calltrace.Cell{Status: calltrace.NA}
		}
	}
	return calltrace.Cell{Status: calltrace.Same}
}

// findRoot returns the nearest directory at or above the working directory
// that contains parity/go.mod, or ".".
func findRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "parity", "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "."
		}
		dir = parent
	}
}
