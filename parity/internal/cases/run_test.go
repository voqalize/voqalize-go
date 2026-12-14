package cases

// The Go runner of layer 3 (parity/CONTRACT.md, "Layer 3: frame behavior").
//
// Each case runs one session through the public RunSession over an in-memory
// Channel, inside a testing/synctest bubble: the bubble's clock is the fake
// clock (time moves only when every goroutine of the session is blocked, so
// a step's advance_ms and the SDK's own timers run in virtual time), and
// synctest.Wait is "the session settled". The test records what Go did and
// never judges it: the report compares (as TestGoldenResults does for layer 2).
// Run it with -v to see how each case compares with its expect.

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	voqalize "github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/framespb"
	"github.com/voqalize/voqalize-go/parity/brains/scripted"
)

// failsafe bounds the final wait in virtual time: a session still running
// after it is "hung".
const failsafe = time.Hour

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "parity", "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no parity/go.mod above the test directory")
		}
		dir = parent
	}
}

// TestCaseResults runs every case Go can run and, with
// PARITY_WRITE_RESULTS=1, writes parity/cases/results/go.json.
func TestCaseResults(t *testing.T) {
	root := repoRoot(t)
	all, err := Load(filepath.Join(root, "parity", "cases"))
	if err != nil {
		t.Fatal(err)
	}
	results := &Results{Source: "github.com/voqalize/voqalize-go@dev", Cases: []Result{}}
	for _, c := range all {
		if !c.GoRuns() {
			t.Logf("PENDING %s (phase %d: an action the Go SDK does not have yet)", c.Name, c.Phase)
			continue
		}
		var got Result
		t.Run(c.Name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { got = runCase(t, c) })
		})
		if got.Name == "" {
			t.Errorf("%s: the runner recorded nothing", c.Name)
			continue
		}
		results.Cases = append(results.Cases, got)
		if diffs := Compare(c, got); len(diffs) == 0 {
			t.Logf("same    %s", c.Name)
		} else {
			t.Logf("DIFFERS %s", c.Name)
			for _, d := range diffs {
				t.Logf("    %s", d)
			}
		}
	}
	// PARITY_PIN_GO=1 (make parity-cases-pin) pins Go's result of every
	// go_differs case, and removes the pin of every other case.
	if os.Getenv("PARITY_PIN_GO") == "1" {
		dir := filepath.Join(root, "parity", "cases", PinDir)
		got := map[string]Result{}
		for _, r := range results.Cases {
			got[r.Name] = r
		}
		for _, c := range all {
			r, ran := got[c.Name]
			switch {
			case c.GoDiffers != "" && ran:
				if err := r.WritePin(dir); err != nil {
					t.Fatal(err)
				}
			case c.GoDiffers == "":
				if err := os.Remove(filepath.Join(dir, c.Name+".json")); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
		}
	}
	if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
		if err := results.Write(filepath.Join(root, "parity", "cases", "results", "go.json")); err != nil {
			t.Fatal(err)
		}
	}
}

// ─── The in-memory socket ─────────────────────────────────────────────────────

// memChannel is RunSession's Channel. Recv fails once the case closes it;
// Send blocks while writes are held. Made inside the bubble, so every wait
// on it is one synctest sees.
type memChannel struct {
	inbox chan []byte // nil = closed

	mu      sync.Mutex
	out     [][]byte
	release chan struct{} // non-nil while writes are held
}

func newMemChannel() *memChannel { return &memChannel{inbox: make(chan []byte, 4096)} }

func (c *memChannel) Send(ctx context.Context, data []byte) error {
	for {
		c.mu.Lock()
		rel := c.release
		if rel == nil {
			c.out = append(c.out, append([]byte(nil), data...))
			c.mu.Unlock()
			return nil
		}
		c.mu.Unlock()
		select {
		case <-rel:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

var errClosed = errors.New("closed by the case")

func (c *memChannel) Recv(ctx context.Context) ([]byte, error) {
	select {
	case b := <-c.inbox:
		if b == nil {
			c.inbox <- nil // stays closed
			return nil, errClosed
		}
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *memChannel) hold(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if on && c.release == nil {
		c.release = make(chan struct{})
	} else if !on && c.release != nil {
		close(c.release)
		c.release = nil
	}
}

func (c *memChannel) take() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.out
	c.out = nil
	return out
}

// ─── Frames as protobuf JSON ──────────────────────────────────────────────────

// encode is a step's "send": an Envelope from protobuf JSON.
func encode(raw json.RawMessage) ([]byte, error) {
	var env framespb.Envelope
	if err := protojson.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	return proto.Marshal(&env)
}

// render is one frame the brain wrote, as protobuf JSON with proto field
// names (Python: json_format.MessageToDict(preserving_proto_field_name=True)).
func render(b []byte) any {
	var env framespb.Envelope
	if err := proto.Unmarshal(b, &env); err != nil {
		return map[string]any{"(undecodable)": hex.EncodeToString(b), "error": err.Error()}
	}
	j, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(&env)
	if err != nil {
		return map[string]any{"(unrenderable)": hex.EncodeToString(b), "error": err.Error()}
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(j))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return map[string]any{"(unrenderable)": hex.EncodeToString(b), "error": err.Error()}
	}
	return v
}

// ─── One case ─────────────────────────────────────────────────────────────────

func runCase(t *testing.T, c Case) Result {
	ch := newMemChannel()
	log := &scripted.Log{}
	gates := &scripted.Gates{}
	brain := scripted.New(c.Brain, log, gates)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- voqalize.RunSession(ctx, ch, func(context.Context, voqalize.Identity) (voqalize.Brain, error) {
			return brain, nil
		}, voqalize.RunOptions{SessionID: "s", AllowUnverified: true, InboundQueueSize: c.InboundQueueSize})
	}()
	synctest.Wait()

	res := Result{Name: c.Name}
	var runErr error
	finished := false
	for i, s := range c.Steps {
		switch s.Action() {
		case "send":
			b, err := encode(s.Send)
			if err != nil {
				t.Fatalf("step %d: send: %v", i+1, err)
			}
			ch.inbox <- b
		case "send_hex":
			b, err := hex.DecodeString(s.SendHex)
			if err != nil {
				t.Fatalf("step %d: send_hex: %v", i+1, err)
			}
			ch.inbox <- b
		case "open":
			gates.Open(s.Open)
		case "advance_ms":
			time.Sleep(time.Duration(s.AdvanceMs) * time.Millisecond)
		case "hold_writes":
			ch.hold(*s.HoldWrites)
		case "close":
			ch.inbox <- nil
		}
		wasRunning := !finished
		if i == len(c.Steps)-1 {
			if !finished {
				select {
				case runErr = <-done:
					finished = true
				case <-time.After(failsafe):
				}
			}
		} else {
			synctest.Wait()
			if !finished {
				select {
				case runErr = <-done:
					finished = true
				default:
				}
			}
		}
		step := StepResult{Log: log.Take(), Returned: wasRunning && finished}
		for _, b := range ch.take() {
			step.Frames = append(step.Frames, render(b))
		}
		res.Steps = append(res.Steps, step)
	}
	switch {
	case !finished:
		res.Ended = "hung"
		cancel()
		ch.hold(false)
		<-done
	case runErr != nil:
		t.Logf("RunSession returned %v", runErr)
		res.Ended = "error"
	default:
		res.Ended = "ok"
	}
	return res
}
