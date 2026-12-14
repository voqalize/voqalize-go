package conformance

// Fault tests: brains that misbehave in ways where the Go kit once gave a
// different verdict from the Python kit. Each fault is played by faultProxy,
// a WebSocket proxy in front of the Go reference brain that adds the one
// deviation; with PARITY_PYTHON set, TestFaultBrainParityPython also runs
// both kits against testdata/faultbrain.py, the raw-wire Python brain the
// differences were found with.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	"github.com/voqalize/voqalize-go/internal/framespb"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// The proxy's faults, named as testdata/faultbrain.py names them.
const (
	// faultBadFrameAfterAction: after the open_panel ui-command, a frame no
	// decoder accepts (an RTVI frame whose data is "{").
	faultBadFrameAfterAction = "bad_frame_after_action"
	// faultChunkOnDump: on each dump request, one more chunk " (late)" on the
	// last unit the brain opened, sent before the state answer.
	faultChunkOnDump = "chunk_on_dump"
	// faultCloseNoStatus: the brain's close reaches the kit as a close frame
	// with no status code (1005).
	faultCloseNoStatus = "close_nostatus"
)

// startFaultBrain serves the Go reference brain behind a faultProxy playing
// fault, and returns the proxy's URL.
func startFaultBrain(t *testing.T, kp Keypair, fault string) string {
	t.Helper()
	requireParts(t, kp, "wire", "jwt", "core")
	srv, err := StartBrainServer(t.Context(), NewConformanceBrain, BrainServerOptions{PublicKeys: []string{kp.PublicPEM}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	p := &faultProxy{t: t, fault: fault, upstream: srv.URL()}
	hs := httptest.NewServer(p)
	t.Cleanup(hs.Close)
	return "ws" + strings.TrimPrefix(hs.URL, "http")
}

// faultProxy forwards one kit session to the brain, frame for frame, adding
// its fault.
type faultProxy struct {
	t        *testing.T
	fault    string
	upstream string
}

func (p *faultProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := context.Background()
	u, err := url.Parse(p.upstream)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	u.Path, u.RawQuery = r.URL.Path, r.URL.RawQuery
	hdr := http.Header{}
	if a := r.Header.Get("Authorization"); a != "" {
		hdr.Set("Authorization", a)
	}
	brain, _, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer brain.CloseNow()
	kit, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer kit.CloseNow()
	brain.SetReadLimit(-1)
	kit.SetReadLimit(-1)

	var lastSpeech atomic.Uint64
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.kitToBrain(ctx, kit, brain, &lastSpeech)
	}()
	p.brainToKit(ctx, brain, kit, &lastSpeech)
	<-done
}

func (p *faultProxy) kitToBrain(ctx context.Context, kit, brain *websocket.Conn, lastSpeech *atomic.Uint64) {
	for {
		typ, data, err := kit.Read(ctx)
		if err != nil {
			closeLike(brain, err, false)
			return
		}
		f, _ := wire.WireSerializer{}.DeserializeMessage(data)
		if p.fault == faultChunkOnDump && isDump(f) && lastSpeech.Load() != 0 {
			late, _ := wire.WireSerializer{}.Serialize(&wire.SpeechChunkFrame{SpeechID: lastSpeech.Load(), Text: " (late)"})
			_ = kit.Write(ctx, websocket.MessageBinary, late)
		}
		if err := brain.Write(ctx, typ, data); err != nil {
			return
		}
	}
}

func (p *faultProxy) brainToKit(ctx context.Context, brain, kit *websocket.Conn, lastSpeech *atomic.Uint64) {
	for {
		typ, data, err := brain.Read(ctx)
		if err != nil {
			closeLike(kit, err, p.fault == faultCloseNoStatus)
			return
		}
		f, _ := wire.WireSerializer{}.DeserializeMessage(data)
		if s, ok := f.(*wire.SpeechStartFrame); ok {
			lastSpeech.Store(s.SpeechID)
		}
		if err := kit.Write(ctx, typ, data); err != nil {
			return
		}
		if p.fault == faultBadFrameAfterAction && isUICommand(f, "open_panel") {
			bad, err := proto.Marshal(&framespb.Envelope{Body: &framespb.Envelope_Rtvi{
				Rtvi: &framespb.RTVIFrame{Type: framespb.RTVIType_RTVI_TYPE_UI_COMMAND, Data: "{"},
			}})
			if err != nil {
				p.t.Error(err)
				return
			}
			_ = kit.Write(ctx, websocket.MessageBinary, bad)
		}
	}
}

// closeLike closes c the way the other side closed (with no status code
// when noStatus).
func closeLike(c *websocket.Conn, err error, noStatus bool) {
	var ce websocket.CloseError
	switch {
	case !errors.As(err, &ce):
		_ = c.CloseNow()
	case noStatus:
		_ = c.Close(websocket.StatusNoStatusRcvd, "")
	default:
		_ = c.Close(ce.Code, ce.Reason)
	}
}

func isDump(f wire.Frame) bool {
	r, ok := f.(*wire.RTVIFrame)
	if !ok || r.Type != wire.RTVITypeClientMessage {
		return false
	}
	v, err := parseValue(r.Data)
	if err != nil {
		return false
	}
	o, ok := v.(pyjson.Object)
	if !ok {
		return false
	}
	name, _ := o.Get("t")
	return pyEqual(name, ConformanceDumpEvent)
}

func isUICommand(f wire.Frame, command string) bool {
	r, ok := f.(*wire.RTVIFrame)
	if !ok || r.Type != wire.RTVITypeUICommand {
		return false
	}
	v, err := parseValue(r.Data)
	if err != nil {
		return false
	}
	o, ok := v.(pyjson.Object)
	if !ok {
		return false
	}
	name, _ := o.Get("command")
	return pyEqual(name, command)
}

// runAbortedBy runs the suite and returns the error RunSuite panicked with,
// or nil and the report.
func runAbortedBy(ctx context.Context, url string, opts SuiteOptions) (report *Report, aborted error) {
	defer func() {
		if p := recover(); p != nil {
			err, ok := p.(interface {
				error
				RunAborted()
			})
			if !ok {
				panic(p)
			}
			aborted = err
		}
	}()
	return RunSuite(ctx, url, opts), nil
}

// TestFaultReaderDeathStopsRun: the driver's reader dies on a frame it cannot
// decode. Python's aclose re-raises the reader's error and the run dies with
// no report; RunSuite panics with it (after the scenario that hit it), and
// Run fails the test.
func TestFaultReaderDeathStopsRun(t *testing.T) {
	kp := keypair(t)
	brain := startFaultBrain(t, kp, faultBadFrameAfterAction)
	report, err := runAbortedBy(t.Context(), brain, SuiteOptions{
		PrivateKeyPEM: kp.PrivatePEM, IncludeReference: ptrBool(true), Only: []string{"action_dispatch", "user_idle"},
	})
	if err == nil {
		t.Fatalf("the run did not stop:\n%s", report.Summary())
	}
	var re *readerError
	if !errors.As(err, &re) || !strings.Contains(err.Error(), "MalformedFrameError: wire: decoder for 'rtvi' failed") {
		t.Fatalf("stopped on %T %v", err, err)
	}
	// The scenario still ran to its end before the run stopped: the reader
	// dying is not a close, so waits run out as in Python.
	sc := NewScenarioContext(brain, kp.PrivatePEM)
	runErr := scnActionDispatch(t.Context(), sc)
	if closeErr := sc.Close(); runErr != nil || closeErr == nil {
		t.Fatalf("scenario %v, close %v", runErr, closeErr)
	}
}

// TestFaultLateChunk: a chunk that arrives after the turn returned, while the
// scenario waits for the dump. Python's Turn holds the live units, so the
// heard-truth it compares includes the late chunk: both heard-truth scenarios
// fail, with Python's words.
func TestFaultLateChunk(t *testing.T) {
	kp := keypair(t)
	brain := startFaultBrain(t, kp, faultChunkOnDump)
	report := RunSuite(t.Context(), brain, SuiteOptions{
		PrivateKeyPEM: kp.PrivatePEM, IncludeReference: ptrBool(true),
		Only: []string{"heard_truth_barge_in", "heard_truth_multi_interruption", "speech_cancel"},
	})
	want := []struct {
		passed bool
		err    string
	}{
		{false, "ConformanceError: committed heard 'one. two. three. ' != driver-finalized heard-truth 'one. two. three.  (late)'"},
		{false, "ConformanceError: committed conversation does not match heard-truth\n" +
			"  got:      [{'role': 'assistant', 'content': 'hello'}, {'role': 'user', 'content': 'tell me beanstalk'}, " +
			"{'role': 'assistant', 'content': 'Once upon a time, the story of beanstalk. '}, {'role': 'user', 'content': 'tell me jack and jill'}, " +
			"{'role': 'assistant', 'content': 'Once upon a time, the story of jack and jill. '}, {'role': 'user', 'content': 'tell me giant killer'}, " +
			"{'role': 'assistant', 'content': 'Once upon a time, the story of giant killer. unfolds to its conclusion. NEVER_HEARD_AFTER_BARGE_IN'}]\n" +
			"  expected: [{'role': 'assistant', 'content': 'hello'}, {'role': 'user', 'content': 'tell me beanstalk'}, " +
			"{'role': 'assistant', 'content': 'Once upon a time, the story of beanstalk. '}, {'role': 'user', 'content': 'tell me jack and jill'}, " +
			"{'role': 'assistant', 'content': 'Once upon a time, the story of jack and jill. '}, {'role': 'user', 'content': 'tell me giant killer'}, " +
			"{'role': 'assistant', 'content': 'Once upon a time, the story of giant killer. unfolds to its conclusion. NEVER_HEARD_AFTER_BARGE_IN (late)'}]"},
		{true, ""},
	}
	if len(report.Results) != len(want) {
		t.Fatalf("\n%s", report.Summary())
	}
	for i, w := range want {
		if r := report.Results[i]; r.Passed != w.passed || r.Error != w.err {
			t.Errorf("%s: passed %v, error:\n%s\nwant:\n%s", r.Name, r.Passed, r.Error, w.err)
		}
	}
}

// TestFaultCloseNoStatus: a close with no status code is websockets' 1005,
// which Python prints as the CloseCode member.
func TestFaultCloseNoStatus(t *testing.T) {
	kp := keypair(t)
	brain := startFaultBrain(t, kp, faultCloseNoStatus)
	report := RunSuite(t.Context(), brain, SuiteOptions{PrivateKeyPEM: kp.PrivatePEM, Only: []string{"reject_bad_token"}})
	want := "ConformanceError: brain accepted a wrong-key token (close code <CloseCode.NO_STATUS_RCVD: 1005>, expected 4000) — " +
		"auth MUST reject a token it can't verify"
	if len(report.Results) != 1 || report.Results[0].Error != want {
		t.Fatalf("\n%s", report.Summary())
	}
}

func TestCloseCodeRepr(t *testing.T) {
	for code, want := range map[int]string{
		0: "None", 1000: "<CloseCode.NORMAL_CLOSURE: 1000>", 1004: "1004", 1005: "<CloseCode.NO_STATUS_RCVD: 1005>",
		1015: "<CloseCode.TLS_HANDSHAKE: 1015>", 1016: "1016", 4000: "4000",
	} {
		if got := closeCodeRepr(code); got != want {
			t.Errorf("closeCodeRepr(%d) = %s, want %s", code, got, want)
		}
	}
}

// TestFaultBrainParityPython runs the Python kit's CLI and the Go kit against
// testdata/faultbrain.py for each fault, and compares the report (durations
// masked) and the exit code: a run that stops prints no report and exits 1 in
// both. configure_then_close is left out: whether the close or the configure
// reaches either kit's reader first is a race, in both kits.
func TestFaultBrainParityPython(t *testing.T) {
	py := parityPython(t)
	if py == "" {
		t.Skip("PARITY_PYTHON not set: not starting testdata/faultbrain.py")
	}
	dir := t.TempDir()
	kp := keypair(t)
	requireParts(t, kp, "wire", "jwt")
	pub, priv := filepath.Join(dir, "pub.pem"), filepath.Join(dir, "priv.pem")
	if err := os.WriteFile(pub, []byte(kp.PublicPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(priv, kp.PrivatePEM, 0o600); err != nil {
		t.Fatal(err)
	}
	faultBrain, err := filepath.Abs(filepath.Join("testdata", "faultbrain.py"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ fault, only string }{
		{faultBadFrameAfterAction, "action_dispatch,user_idle"},
		{faultChunkOnDump, "heard_truth_barge_in,heard_truth_multi_interruption,speech_cancel"},
		{faultCloseNoStatus, "reject_bad_token"},
		{"none", "greeting,single_turn,barge_in,reject_bad_token"},
	} {
		t.Run(c.fault, func(t *testing.T) {
			port := freePort(t)
			brain := exec.Command(py, "-I", faultBrain, fmt.Sprint(port), pub, c.fault)
			brain.Stderr = os.Stderr
			if err := brain.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = brain.Process.Kill(); _ = brain.Wait() })
			waitListening(t, port)
			brainURL := fmt.Sprintf("ws://127.0.0.1:%d", port)

			cmd := exec.Command(py, "-I", "-m", "voqalize.conformance", "--brain-url", brainURL, "--private-key", priv, "--only", c.only)
			var pyOut bytes.Buffer
			cmd.Stdout = &pyOut
			_ = cmd.Run()
			pyCode := cmd.ProcessState.ExitCode()

			goOut, goCode := "", 1
			report, aborted := runAbortedBy(t.Context(), brainURL, SuiteOptions{PrivateKeyPEM: kp.PrivatePEM, Only: strings.Split(c.only, ",")})
			if aborted == nil {
				goOut = report.Summary() + "\n"
				if report.OK() {
					goCode = 0
				}
			}
			pyText, goText := msRE.ReplaceAllString(pyOut.String(), "(N ms)"), msRE.ReplaceAllString(goOut, "(N ms)")
			if pyCode != goCode || pyText != goText {
				t.Fatalf("Python kit (exit %d):\n%s\nGo kit (exit %d, stopped: %v):\n%s", pyCode, pyText, goCode, aborted, goText)
			}
		})
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func waitListening(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("nothing listening on %d", port)
}
