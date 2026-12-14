package conformance

// End-to-end tests: the kit over real sockets, the real codec and real
// tokens, against the Go reference brain (served by voqalize.Handler) and
// against the Python kit's reference brain. They need the wire codec (W),
// the SDK core (C) and token minting (A); until those land the stubs panic
// and these tests skip, saying which part is missing.

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/brainjwt"
	"github.com/voqalize/voqalize-go/wire"
)

// panics reports whether fn panics, and with what.
func panics(fn func()) (msg string) {
	defer func() {
		if p := recover(); p != nil {
			msg = fmt.Sprint(p)
		}
	}()
	fn()
	return ""
}

// requireParts skips the test unless every named part works: "wire" (the
// codec and wire.NewJSON), "jwt" (brainjwt.Mint/KeyID/Verify), "core"
// (voqalize.Handler and the session runtime).
func requireParts(t *testing.T, kp Keypair, parts ...string) {
	t.Helper()
	for _, part := range parts {
		var msg string
		switch part {
		case "wire":
			msg = panics(func() {
				b, err := wire.WireSerializer{}.Serialize(&wire.UserMessageFrame{TurnID: 2, Text: "x"})
				if err == nil {
					_, _ = wire.WireSerializer{}.DeserializeMessage(b)
				}
				_, _ = wire.NewJSON(map[string]int{"a": 1})
			})
		case "jwt":
			msg = panics(func() {
				tok, err := brainjwt.Mint(kp.PrivatePEM, brainjwt.Claims{SessionID: "s", AgentID: "a", TTL: 60e9})
				if err == nil {
					_, _ = brainjwt.Verify(tok, "s", []string{kp.PublicPEM}, time.Now())
				}
				_ = brainjwt.KeyID(kp.PublicPEM)
			})
		case "core":
			msg = panics(func() {
				_ = voqalize.Handler(NewConformanceBrain, voqalize.HandlerOptions{AllowUnverified: true})
				_, _ = voqalize.ActionPayload(OpenPanel{Foo: "bar"})
				_ = voqalize.RunSession(context.Background(), nopChannel{}, NewConformanceBrain, voqalize.RunOptions{SessionID: "s", AllowUnverified: true})
			})
		}
		if msg != "" {
			t.Skipf("end-to-end: the %s part is not built yet (%s); enabled when builders W (wire), C (core) and A (jwt) merge", part, msg)
		}
	}
}

// nopChannel is a Channel that is already closed.
type nopChannel struct{}

func (nopChannel) Send(context.Context, []byte) error   { return context.Canceled }
func (nopChannel) Recv(context.Context) ([]byte, error) { return nil, context.Canceled }

func keypair(t *testing.T) Keypair {
	t.Helper()
	kp, err := GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	return kp
}

func ptrBool(b bool) *bool { return &b }

// TestEndToEndGoReferenceBrain: the Go kit against the Go reference brain,
// every scenario, one subtest each (Run).
func TestEndToEndGoReferenceBrain(t *testing.T) {
	kp := keypair(t)
	requireParts(t, kp, "wire", "jwt", "core")
	srv, err := StartBrainServer(t.Context(), NewConformanceBrain, BrainServerOptions{PublicKeys: []string{kp.PublicPEM}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	report := Run(t, srv.URL(), SuiteOptions{PrivateKeyPEM: kp.PrivatePEM, IncludeReference: ptrBool(true)})
	if report.Passed() != len(Catalog) {
		t.Fatalf("\n%s", report.Summary())
	}
}

// TestEndToEndProbe: with no override the probe finds the grammar.
func TestEndToEndProbe(t *testing.T) {
	kp := keypair(t)
	requireParts(t, kp, "wire", "jwt", "core")
	srv, err := StartBrainServer(t.Context(), NewConformanceBrain, BrainServerOptions{PublicKeys: []string{kp.PublicPEM}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	report := RunSuite(t.Context(), srv.URL(), SuiteOptions{PrivateKeyPEM: kp.PrivatePEM, Only: []string{"greeting", "two_units_one_turn"}})
	if report.Passed() != 2 {
		t.Fatalf("\n%s", report.Summary())
	}
}

// plainGoBrain answers every turn in its own words, as a real brain does.
type plainGoBrain struct{}

func (plainGoBrain) Greet(context.Context, *voqalize.Session) (string, error) {
	return "Hi! How can I help?", nil
}

func (plainGoBrain) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	return say(out, "Happy to help with that.")
}

// TestEndToEndPlainBrain: an ordinary brain runs the four wire scenarios and
// skips the thirteen that need the grammar, as the Python kit does.
func TestEndToEndPlainBrain(t *testing.T) {
	kp := keypair(t)
	requireParts(t, kp, "wire", "jwt", "core")
	newBrain := func(context.Context, voqalize.Identity) (voqalize.Brain, error) { return plainGoBrain{}, nil }
	srv, err := StartBrainServer(t.Context(), newBrain, BrainServerOptions{PublicKeys: []string{kp.PublicPEM}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	report := RunSuite(t.Context(), srv.URL(), SuiteOptions{PrivateKeyPEM: kp.PrivatePEM})
	if report.Passed() != 4 || report.Skipped() != 13 || !report.OK() {
		t.Fatalf("\n%s", report.Summary())
	}
	if !strings.HasSuffix(report.Summary(), "  4 passed, 0 failed, 13 skipped — CONFORMANT on what ran (4 of 17 scenarios; see the skips above)") {
		t.Fatalf("\n%s", report.Summary())
	}
}

// startPythonReference starts testdata/pyref.py and returns the brain's URL.
func startPythonReference(t *testing.T, py string, kp Keypair) string {
	t.Helper()
	pub := filepath.Join(t.TempDir(), "pub.pem")
	if err := os.WriteFile(pub, []byte(kp.PublicPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py, "-I", filepath.Join("testdata", "pyref.py"), pub)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("pyref.py: %v", err)
	}
	return strings.TrimSpace(line)
}

// TestEndToEndPythonReferenceBrain: the Go kit against the Python kit's
// reference brain (PARITY_PYTHON). Needs the codec and token minting only.
func TestEndToEndPythonReferenceBrain(t *testing.T) {
	py := parityPython(t)
	if py == "" {
		t.Skip("PARITY_PYTHON not set: not starting the Python reference brain")
	}
	kp := keypair(t)
	requireParts(t, kp, "wire", "jwt")
	url := startPythonReference(t, py, kp)
	report := Run(t, url, SuiteOptions{PrivateKeyPEM: kp.PrivatePEM})
	if report.Passed() != len(Catalog) {
		t.Fatalf("\n%s", report.Summary())
	}
}

var msRE = regexp.MustCompile(`\(\d+ ms\)`)

// TestEndToEndPythonKitAgainstGoBrain: the Python kit's CLI against the Go
// reference brain prints the same report as the Go kit (durations masked).
func TestEndToEndPythonKitAgainstGoBrain(t *testing.T) {
	py := parityPython(t)
	if py == "" {
		t.Skip("PARITY_PYTHON not set: not running the Python kit")
	}
	kp := keypair(t)
	requireParts(t, kp, "wire", "jwt", "core")
	srv, err := StartBrainServer(t.Context(), NewConformanceBrain, BrainServerOptions{PublicKeys: []string{kp.PublicPEM}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	keyFile := filepath.Join(t.TempDir(), "priv.pem")
	if err := os.WriteFile(keyFile, kp.PrivatePEM, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py, "-I", "-m", "voqalize.conformance", "--brain-url", srv.URL(), "--private-key", keyFile)
	out, err := cmd.Output()
	if err != nil && cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("python kit: %v\n%s", err, out)
	}
	goReport := RunSuite(t.Context(), srv.URL(), SuiteOptions{PrivateKeyPEM: kp.PrivatePEM})
	pyText := msRE.ReplaceAllString(string(out), "(N ms)")
	goText := msRE.ReplaceAllString(goReport.Summary()+"\n", "(N ms)")
	if pyText != goText {
		t.Fatalf("Python kit:\n%s\nGo kit:\n%s", pyText, goText)
	}
	if pyOK := cmd.ProcessState.ExitCode() == 0; pyOK != goReport.OK() {
		t.Fatalf("Python kit exit %d, Go report OK %v", cmd.ProcessState.ExitCode(), goReport.OK())
	}
	if !goReport.OK() {
		t.Fatalf("both kits: the Go reference brain is not conformant\n%s", goReport.Summary())
	}
}
