package contract

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/voqalize/voqalize-go/voice"
)

// Verdict is one assertion's outcome on one run.
type Verdict struct {
	// Check is the assertion, as "<check>" or "<check> (step n)".
	Check string
	// Fail is why it does not hold; "" when it holds.
	Fail string
}

// Evaluate applies the script's assertions to a run (Python's, which must
// pass them all, or Go's). An assertion limited to other engines is skipped.
func Evaluate(s Script, r Run) []Verdict {
	var out []Verdict
	for _, a := range s.Assert {
		if len(a.Engines) > 0 && !slices.Contains(a.Engines, r.Engine) {
			continue
		}
		name := a.Check
		if a.Step > 0 {
			name = fmt.Sprintf("%s (step %d)", a.Check, a.Step)
		}
		out = append(out, Verdict{Check: name, Fail: evaluate(a, r)})
	}
	return out
}

// Failed are the verdicts that do not hold, as "<check>: <why>".
func Failed(vs []Verdict) []string {
	var out []string
	for _, v := range vs {
		if v.Fail != "" {
			out = append(out, v.Check+": "+v.Fail)
		}
	}
	return out
}

func evaluate(a Assertion, r Run) string {
	if len(r.Steps) == 0 {
		return "the run has no steps"
	}
	if a.Step >= len(r.Steps) {
		return fmt.Sprintf("the run has no step %d", a.Step)
	}
	last := r.Steps[len(r.Steps)-1].Context
	switch a.Check {
	case "shape":
		var want []string
		if err := json.Unmarshal(a.Equals, &want); err != nil {
			return "equals: " + err.Error()
		}
		return eqList(want, shape(r.Steps[a.Step].Frames))
	case "units":
		var want int
		if err := json.Unmarshal(a.Equals, &want); err != nil {
			return "equals: " + err.Error()
		}
		if d := balance(r); d != "" {
			return d
		}
		if n := count(allShape(r), "["); n != want {
			return fmt.Sprintf("%d units, want %d", n, want)
		}
		return ""
	case "units_balance":
		return balance(r)
	case "tools":
		var want []string
		if err := json.Unmarshal(a.Equals, &want); err != nil {
			return "equals: " + err.Error()
		}
		return eqList(want, invocations(r))
	case "tool_count_max":
		n := 0
		for _, t := range invocations(r) {
			if strings.SplitN(t, " ", 2)[0] == a.Name {
				n++
			}
		}
		if a.Max == nil || n > *a.Max {
			return fmt.Sprintf("%s ran %d times, more than %v", a.Name, n, a.Max)
		}
		return ""
	case "unanswered":
		if u := unanswered(last); len(u) > 0 {
			return fmt.Sprintf("calls with no result: %q", u)
		}
		return ""
	case "result_has":
		for _, line := range last {
			if !strings.HasPrefix(line, "result: ") {
				continue
			}
			all := true
			for _, w := range a.All {
				all = all && strings.Contains(line, w)
			}
			if all {
				return ""
			}
		}
		return fmt.Sprintf("no result line holds all of %q: %q", a.All, prefixed(last, "result: "))
	case "declare":
		var want map[string]string
		if err := json.Unmarshal(a.Equals, &want); err != nil {
			return "equals: " + err.Error()
		}
		reqs := requests(r)
		if len(reqs) == 0 {
			return "no request went out"
		}
		got := map[string]string{}
		for _, d := range declarations(r.Engine, reqs[0]) {
			got[d.name] = d.description
		}
		if !mapsEqual(want, got) {
			return fmt.Sprintf("declared %v, want %v", got, want)
		}
		return ""
	case "declared_every_request":
		var want []string
		if err := json.Unmarshal(a.Equals, &want); err != nil {
			return "equals: " + err.Error()
		}
		reqs := requests(r)
		if len(reqs) == 0 {
			return "no request went out"
		}
		for i, q := range reqs {
			var names []string
			for _, d := range declarations(r.Engine, q) {
				names = append(names, d.name)
			}
			if d := eqList(want, names); d != "" {
				return fmt.Sprintf("request %d: %s", i+1, d)
			}
		}
		return ""
	case "session_seen":
		inv := allTools(r)
		if len(inv) == 0 {
			return "no tool ran"
		}
		for _, t := range inv {
			if !strings.HasSuffix(t, " session=true") {
				return fmt.Sprintf("%q ran without the session", t)
			}
		}
		return ""
	case "tools_read":
		var want int
		if err := json.Unmarshal(a.Equals, &want); err != nil {
			return "equals: " + err.Error()
		}
		if got := r.Steps[a.Step].ToolsRead; got != want {
			return fmt.Sprintf("tools read %d times, want %d", got, want)
		}
		return ""
	case "said":
		var want []string
		if err := json.Unmarshal(a.Equals, &want); err != nil {
			return "equals: " + err.Error()
		}
		return eqList(want, said(last))
	case "said_last":
		var want string
		if err := json.Unmarshal(a.Equals, &want); err != nil {
			return "equals: " + err.Error()
		}
		s := said(last)
		if len(s) == 0 || s[len(s)-1] != want {
			return fmt.Sprintf("said %q, want it to end with %q", s, want)
		}
		return ""
	case "context":
		var want []string
		if err := json.Unmarshal(a.Equals, &want); err != nil {
			return "equals: " + err.Error()
		}
		return eqList(want, last)
	case "calls_in_context":
		var want []string
		if err := json.Unmarshal(a.Equals, &want); err != nil {
			return "equals: " + err.Error()
		}
		return eqList(want, prefixed(last, "call: "))
	case "requests_extend":
		reqs := requests(r)
		var sent [][]string
		for _, q := range reqs {
			sent = append(sent, sentText(r.Engine, q))
		}
		for i := 1; i < len(sent); i++ {
			before, after := sent[i-1], sent[i]
			if len(after) < len(before) || !slices.Equal(after[:len(before)], before) {
				return fmt.Sprintf("request %d's text %q is not a prefix of request %d's %q", i, before, i+1, after)
			}
		}
		if len(sent) == 0 {
			return "no request went out"
		}
		at := -1
		for _, w := range a.Order {
			i := slices.Index(sent[len(sent)-1], w)
			if i <= at {
				return fmt.Sprintf("the last request's text %q does not hold %q in order", sent[len(sent)-1], a.Order)
			}
			at = i
		}
		return ""
	case "requests":
		n := len(requests(r))
		if a.Min != nil && n < *a.Min {
			return fmt.Sprintf("%d requests, want at least %d", n, *a.Min)
		}
		if len(a.Equals) > 0 {
			var want int
			if err := json.Unmarshal(a.Equals, &want); err != nil {
				return "equals: " + err.Error()
			}
			if n != want {
				return fmt.Sprintf("%d requests, want %d", n, want)
			}
		}
		return ""
	case "raised":
		got := r.Steps[a.Step].Raised
		if got == "" || !strings.Contains(got, a.Contains) {
			return fmt.Sprintf("raised %q, want it to contain %q", got, a.Contains)
		}
		return ""
	case "answer_now":
		reqs := requests(r)
		if a.Request < 1 || a.Request > len(reqs) {
			return fmt.Sprintf("no request %d (%d went out)", a.Request, len(reqs))
		}
		for i, q := range reqs {
			if now := answerNow(r.Engine, q); now != (i+1 == a.Request) {
				return fmt.Sprintf("request %d: may-not-call is %v", i+1, now)
			}
		}
		return ""
	case "retry_note":
		reqs := requests(r)
		if a.Request < 1 || a.Request > len(reqs) {
			return fmt.Sprintf("no request %d (%d went out)", a.Request, len(reqs))
		}
		for i, q := range reqs {
			if has := lastText(r.Engine, q) == voice.RetryText; has != (i+1 == a.Request) {
				return fmt.Sprintf("request %d: carries the retry note: %v", i+1, has)
			}
		}
		for _, line := range last {
			if strings.Contains(line, voice.RetryText) {
				return "the retry note is in the context"
			}
		}
		return ""
	case "turn_steps":
		var want []string
		if err := json.Unmarshal(a.Equals, &want); err != nil {
			return "equals: " + err.Error()
		}
		var got []string
		for _, st := range turnSteps(r) {
			if k, _ := st["kind"].(string); k == "tool" {
				got = append(got, "tool "+fmt.Sprint(st["name"]))
			} else {
				got = append(got, k)
			}
		}
		return eqList(want, got)
	case "step_counts":
		steps := turnSteps(r)
		if a.Index < 1 || a.Index > len(steps) {
			return fmt.Sprintf("no turn step %d (%d went out)", a.Index, len(steps))
		}
		got, _ := json.Marshal(steps[a.Index-1]["counts"])
		if d := JSONDiff(a.Equals, got); d != "" {
			return "counts: " + d
		}
		return ""
	}
	return "unknown check " + a.Check
}

func eqList(want, got []string) string {
	if want == nil {
		want = []string{}
	}
	if got == nil {
		got = []string{}
	}
	if slices.Equal(want, got) {
		return ""
	}
	return fmt.Sprintf("got %q, want %q", got, want)
}

func count(xs []string, x string) int {
	n := 0
	for _, v := range xs {
		if v == x {
			n++
		}
	}
	return n
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func frame(raw json.RawMessage) map[string]any {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return m
}

// shape is a step's speech as engines.py's shape writes it: "[" for a
// SpeechStart, the chunk's text, "]" for a SpeechEnd.
func shape(frames []json.RawMessage) []string {
	out := []string{}
	for _, raw := range frames {
		f := frame(raw)
		switch {
		case f["speech_start"] != nil:
			out = append(out, "[")
		case f["speech_end"] != nil:
			out = append(out, "]")
		case f["speech_chunk"] != nil:
			c, _ := f["speech_chunk"].(map[string]any)
			t, _ := c["text"].(string)
			out = append(out, t)
		}
	}
	return out
}

func allShape(r Run) []string {
	var out []string
	for _, s := range r.Steps {
		out = append(out, shape(s.Frames)...)
	}
	return out
}

// balance: every SpeechStart is followed by its SpeechEnd before the next
// start, and none is left open.
func balance(r Run) string {
	open := false
	for _, x := range allShape(r) {
		switch x {
		case "[":
			if open {
				return "a unit started while another was open"
			}
			open = true
		case "]":
			if !open {
				return "a SpeechEnd with no unit open"
			}
			open = false
		}
	}
	if open {
		return "a unit was left open"
	}
	return ""
}

func allTools(r Run) []string {
	var out []string
	for _, s := range r.Steps {
		out = append(out, s.Tools...)
	}
	return out
}

// invocations are the tool invocations without the session flag.
func invocations(r Run) []string {
	out := []string{}
	for _, t := range allTools(r) {
		if i := strings.LastIndex(t, " session="); i >= 0 {
			t = t[:i]
		}
		out = append(out, t)
	}
	return out
}

func prefixed(lines []string, p string) []string {
	out := []string{}
	for _, l := range lines {
		if strings.HasPrefix(l, p) {
			out = append(out, l)
		}
	}
	return out
}

func said(lines []string) []string {
	out := []string{}
	for _, l := range prefixed(lines, "model: ") {
		out = append(out, strings.TrimPrefix(l, "model: "))
	}
	return out
}

// unanswered is test_brain_contract.py's _unanswered: calls with no result
// behind them, by name.
func unanswered(lines []string) []string {
	var called []string
	for _, l := range prefixed(lines, "call: ") {
		called = append(called, strings.SplitN(strings.TrimPrefix(l, "call: "), "{", 2)[0])
	}
	for _, l := range prefixed(lines, "result: ") {
		name := strings.SplitN(strings.TrimPrefix(l, "result: "), " -> ", 2)[0]
		if i := slices.Index(called, name); i >= 0 {
			called = slices.Delete(called, i, i+1)
		}
	}
	return called
}

func requests(r Run) []map[string]any {
	var out []map[string]any
	for _, s := range r.Steps {
		for _, q := range s.Requests {
			out = append(out, frame(q))
		}
	}
	return out
}

type decl struct{ name, description string }

// declarations are a request's tools: Gemini's config.tools (function
// declarations, flattened), OpenAI's tools.
func declarations(engine string, q map[string]any) []decl {
	var list []any
	if engine == "gemini" {
		cfg, _ := q["config"].(map[string]any)
		list, _ = cfg["tools"].([]any)
	} else {
		list, _ = q["tools"].([]any)
	}
	var out []decl
	for _, t := range list {
		m, _ := t.(map[string]any)
		n, _ := m["name"].(string)
		d, _ := m["description"].(string)
		out = append(out, decl{n, d})
	}
	return out
}

// sentText is a request's plain text in order (engines.py's sent_text):
// Gemini, every part's text; OpenAI, every input message's content.
func sentText(engine string, q map[string]any) []string {
	out := []string{}
	if engine == "gemini" {
		contents, _ := q["contents"].([]any)
		for _, c := range contents {
			cm, _ := c.(map[string]any)
			parts, _ := cm["parts"].([]any)
			for _, p := range parts {
				pm, _ := p.(map[string]any)
				if t, _ := pm["text"].(string); t != "" {
					out = append(out, t)
				}
			}
		}
		return out
	}
	input, _ := q["input"].([]any)
	for _, it := range input {
		m, _ := it.(map[string]any)
		if t, ok := m["content"].(string); ok && t != "" {
			out = append(out, t)
		}
	}
	return out
}

func lastText(engine string, q map[string]any) string {
	s := sentText(engine, q)
	if len(s) == 0 {
		return ""
	}
	return s[len(s)-1]
}

// answerNow: the request may not call a tool (Gemini tool_config mode NONE,
// OpenAI tool_choice "none").
func answerNow(engine string, q map[string]any) bool {
	if engine == "gemini" {
		cfg, _ := q["config"].(map[string]any)
		tc, _ := cfg["toolConfig"].(map[string]any)
		fc, _ := tc["functionCallingConfig"].(map[string]any)
		return fc["mode"] == "NONE"
	}
	return q["tool_choice"] == "none"
}

func turnSteps(r Run) []map[string]any {
	var out []map[string]any
	for _, s := range r.Steps {
		for _, raw := range s.Frames {
			if st, ok := frame(raw)["turn_step"].(map[string]any); ok {
				out = append(out, st)
			}
		}
	}
	return out
}
