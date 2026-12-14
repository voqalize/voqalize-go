package conformance

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// golden.json is written by the Python kit (testdata/golden.py): the report
// text, check messages and value formatting the Go kit must reproduce byte for
// byte.
type golden struct {
	Reports []struct {
		Results []struct {
			Name       string  `json:"name"`
			Passed     bool    `json:"passed"`
			NS         int64   `json:"ns"`
			Error      *string `json:"error"`
			Skipped    bool    `json:"skipped"`
			SkipReason *string `json:"skip_reason"`
		} `json:"results"`
		Summary string `json:"summary"`
		OK      bool   `json:"ok"`
		Passed  int    `json:"passed"`
		Failed  int    `json:"failed"`
		Skipped int    `json:"skipped"`
	} `json:"reports"`
	Values []struct {
		JSON   string `json:"json"`
		Repr   string `json:"repr"`
		Str    string `json:"str"`
		Dumps  string `json:"dumps"`
		Truthy bool   `json:"truthy"`
	} `json:"values"`
	Equality []struct {
		A     string `json:"a"`
		B     string `json:"b"`
		Equal bool   `json:"equal"`
	} `json:"equality"`
	Checks []goldenCheck `json:"checks"`
}

type goldenCheck struct {
	Check     string      `json:"check"`
	Turn      *goldenTurn `json:"turn"`
	Forbidden string      `json:"forbidden"`
	Opened    []uint64    `json:"opened"`
	Driver    struct {
		Turns []goldenTurn `json:"turns"`
		Log   []string     `json:"log"`
	} `json:"driver"`
	State    string  `json:"state"`
	Expected string  `json:"expected"`
	Error    *string `json:"error"`
}

type goldenTurn struct {
	TurnID    uint64 `json:"turn_id"`
	Completed *bool  `json:"completed"`
	Units     []struct {
		ID    uint64   `json:"id"`
		Texts []string `json:"texts"`
		Ended *bool    `json:"ended"`
	} `json:"units"`
}

func (g goldenTurn) units() []SpeechObs {
	var out []SpeechObs
	for _, u := range g.Units {
		out = append(out, SpeechObs{SpeechID: u.ID, Texts: u.Texts, Ended: u.Ended == nil || *u.Ended})
	}
	return out
}

func (g goldenTurn) turn() *Turn {
	return &Turn{TurnID: g.TurnID, Units: g.units(), Completed: g.Completed == nil || *g.Completed}
}

func loadGolden(t *testing.T) golden {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var g golden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestGoldenReportSummary(t *testing.T) {
	g := loadGolden(t)
	for i, c := range g.Reports {
		r := &Report{}
		for _, res := range c.Results {
			sr := ScenarioResult{Name: res.Name, Passed: res.Passed, Duration: time.Duration(res.NS), Skipped: res.Skipped}
			if res.Error != nil {
				sr.Error = *res.Error
			}
			if res.SkipReason != nil {
				sr.SkipReason = *res.SkipReason
			}
			r.Results = append(r.Results, sr)
		}
		if got := r.Summary(); got != c.Summary {
			t.Errorf("report %d summary:\ngot:\n%s\nwant:\n%s", i, got, c.Summary)
		}
		if r.OK() != c.OK || r.Passed() != c.Passed || r.Failed() != c.Failed || r.Skipped() != c.Skipped {
			t.Errorf("report %d counts: got ok=%v %d/%d/%d, want ok=%v %d/%d/%d", i,
				r.OK(), r.Passed(), r.Failed(), r.Skipped(), c.OK, c.Passed, c.Failed, c.Skipped)
		}
	}
}

func TestGoldenValues(t *testing.T) {
	g := loadGolden(t)
	for _, c := range g.Values {
		v, err := parseValue(wire.JSON(c.JSON))
		if err != nil {
			t.Errorf("parse %s: %v", c.JSON, err)
			continue
		}
		if got := pyRepr(v); got != c.Repr {
			t.Errorf("repr(%s) = %s, want %s", c.JSON, got, c.Repr)
		}
		if got := pyStr(v); got != c.Str {
			t.Errorf("str(%s) = %s, want %s", c.JSON, got, c.Str)
		}
		if got := string(dumpValue(v)); got != c.Dumps {
			t.Errorf("dumps(%s) = %s, want %s", c.JSON, got, c.Dumps)
		}
		if got := pyTruthy(v); got != c.Truthy {
			t.Errorf("bool(%s) = %v, want %v", c.JSON, got, c.Truthy)
		}
	}
	for _, c := range g.Equality {
		a, _ := parseValue(wire.JSON(c.A))
		b, _ := parseValue(wire.JSON(c.B))
		if got := pyEqual(a, b); got != c.Equal {
			t.Errorf("%s == %s: got %v, want %v", c.A, c.B, got, c.Equal)
		}
	}
}

func TestGoldenCheckMessages(t *testing.T) {
	g := loadGolden(t)
	for i, c := range g.Checks {
		turns := map[uint64]TurnObs{}
		for _, gt := range c.Driver.Turns {
			turns[gt.TurnID] = TurnObs{TurnID: gt.TurnID, Units: gt.units()}
		}
		var log []Recorded
		for _, k := range c.Driver.Log {
			switch k {
			case "interruption":
				log = append(log, Recorded{Frame: &wire.InterruptionFrame{ThroughTurn: 2}})
			case "end":
				log = append(log, Recorded{Frame: &wire.SpeechEndFrame{SpeechID: 1}})
			}
		}
		var turn *Turn
		if c.Turn != nil {
			turn = c.Turn.turn()
		}
		var err error
		switch c.Check {
		case "brackets_closed":
			err = checkBracketsClosed(turn)
		case "speech_ids_monotonic":
			err = checkSpeechIDsMonotonic(turn, 1)
		case "bound_to_turn":
			err = checkBoundToTurn(turns, turn)
		case "completed":
			err = checkCompleted(turn)
		case "spoke":
			err = checkSpoke(turn)
		case "greeting":
			err = checkGreeting(turn)
		case "watermark_not_echoed":
			err = checkWatermarkNotEchoed(log)
		case "no_speech_after_barge_in":
			err = checkNoSpeechAfterBargeIn(turns, turn, c.Forbidden)
		case "no_unsolicited_turns":
			err = checkNoUnsolicitedTurns(turns, c.Opened...)
		case "conversation_sequence", "conversation_heard":
			state, perr := parseValue(wire.JSON(c.State))
			if perr != nil {
				t.Fatal(perr)
			}
			expected, perr := parseValue(wire.JSON(c.Expected))
			if perr != nil {
				t.Fatal(perr)
			}
			if c.Check == "conversation_sequence" {
				err = checkConversationSequence(state, expected.([]any))
			} else {
				err = checkConversationHeard(state, expected.([]any))
			}
		default:
			t.Fatalf("unknown check %q", c.Check)
		}
		var got *string
		if err != nil {
			s := errorText(err)
			got = &s
		}
		if (got == nil) != (c.Error == nil) || (got != nil && *got != *c.Error) {
			t.Errorf("check %d (%s): got %s, want %s", i, c.Check, strOrNone(got), strOrNone(c.Error))
		}
	}
}

func strOrNone(s *string) string {
	if s == nil {
		return "None"
	}
	return *s
}

// parityPython is the Python with the pinned SDK named by PARITY_PYTHON
// ("1" means the repository's parity/.venv), or "" when unset.
func parityPython(t *testing.T) string {
	t.Helper()
	p := os.Getenv("PARITY_PYTHON")
	switch p {
	case "":
		return ""
	case "1":
		root, err := filepath.Abs("..")
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(root, "parity", ".venv", "bin", "python")
	}
	return p
}

// TestGoldenFresh re-runs testdata/golden.py (with PARITY_PYTHON) and fails if
// golden.json is stale.
func TestGoldenFresh(t *testing.T) {
	py := parityPython(t)
	if py == "" {
		t.Skip("PARITY_PYTHON not set: not re-running testdata/golden.py against the Python kit")
	}
	out, err := exec.Command(py, "-I", filepath.Join("testdata", "golden.py")).Output()
	if err != nil {
		t.Fatalf("golden.py: %v", err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, want) {
		t.Fatal("testdata/golden.json is stale: regenerate it with testdata/golden.py")
	}
}
