package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	sdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"
	"github.com/openai/openai-go/v4/responses"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/voice"
)

// ─── The voice core, while it is being built ─────────────────────────────────

// requireCore skips a test that runs a whole turn while package voice's
// bodies are still the phase-4 skeleton's stubs (builder VC lands them in
// parallel; the test runs at merge).
func requireCore(t *testing.T) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Skipf("needs the voice core (builder VC), which still panics: %v", r)
		}
	}()
	voice.New[*turn, *request](&provider{}, voice.Options{}).Model()
	_ = voice.NewTool("probe", "", func(context.Context, *voqalize.Session, struct{}) (string, error) { return "", nil })
	_ = voice.ModelUsage{}.Counts()
}

// ─── The stream, scripted as the API sends it ────────────────────────────────
//
// The same events python_requests.py scripts (Python's test_openai_brain.py
// builds them as SimpleNamespaces; these are the JSON the API sends).

type event = map[string]any

func say(text string) event {
	return event{"type": "response.output_text.delta", "item_id": "msg_1", "output_index": 0,
		"content_index": 0, "delta": text, "logprobs": []any{}, "sequence_number": 1}
}

func refuse(text string) event {
	return event{"type": "response.refusal.delta", "item_id": "msg_1", "output_index": 0,
		"content_index": 0, "delta": text, "sequence_number": 1}
}

// phased is one message of a response as the API sends it, under its phase;
// "" is a message that says none.
func phased(index int, phase string, pieces ...string) []event {
	item := map[string]any{"type": "message", "id": fmt.Sprintf("msg_%d", index), "role": "assistant",
		"status": "in_progress", "content": []any{}}
	if phase != "" {
		item["phase"] = phase
	}
	out := []event{{"type": "response.output_item.added", "output_index": index, "sequence_number": 0, "item": item}}
	for _, text := range pieces {
		e := say(text)
		e["item_id"], e["output_index"] = item["id"], index
		out = append(out, e)
	}
	whole := map[string]any{"type": "message", "id": item["id"], "role": "assistant", "status": "completed",
		"content": []any{map[string]any{"type": "output_text", "text": strings.Join(pieces, ""), "annotations": []any{}}}}
	if phase != "" {
		whole["phase"] = phase
	}
	return append(out, event{"type": "response.output_item.done", "output_index": index, "sequence_number": 0, "item": whole})
}

func callEv(name, arguments, callID string) event {
	return event{"type": "response.output_item.done", "output_index": 0, "sequence_number": 2,
		"item": map[string]any{"type": "function_call", "id": "fc_1", "call_id": callID, "name": name,
			"arguments": arguments, "status": "completed"}}
}

func thought() event {
	return event{"type": "response.output_item.done", "output_index": 0, "sequence_number": 0,
		"item": map[string]any{"type": "reasoning", "id": "rs_1", "summary": []any{},
			"encrypted_content": "opaque", "status": "completed"}}
}

func done() event { return doneWith(100, 0, 0, 10, 0) }

func doneWith(input, cached, write, output, reasoning int) event {
	return event{"type": "response.completed", "sequence_number": 9, "response": map[string]any{
		"id": "resp_1", "object": "response", "status": "completed", "output": []any{},
		"usage": map[string]any{
			"input_tokens":          input,
			"input_tokens_details":  map[string]any{"cached_tokens": cached, "cache_write_tokens": write},
			"output_tokens":         output,
			"output_tokens_details": map[string]any{"reasoning_tokens": reasoning},
			"total_tokens":          input + output,
		}}}
}

func eventJSON(t testing.TB, e event) []byte {
	t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// ─── Two scripted clients ────────────────────────────────────────────────────

// scriptedResponses is the seam's scripted Responses (doc/phase4-seams.md,
// section 5): one scripted response per request, its events decoded by
// openai-go from their JSON through ssestream, and every request's params
// recorded as the JSON they marshal to.
type scriptedResponses struct {
	mu      sync.Mutex
	script  [][][]byte
	bodies  []map[string]any
	options [][]option.RequestOption
}

func newScripted(t testing.TB, script ...[]event) *scriptedResponses {
	f := &scriptedResponses{}
	for _, hop := range script {
		var evs [][]byte
		for _, e := range hop {
			evs = append(evs, eventJSON(t, e))
		}
		f.script = append(f.script, evs)
	}
	return f
}

func (f *scriptedResponses) NewStreaming(ctx context.Context, body responses.ResponseNewParams, opts ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
	b, err := json.Marshal(body)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		return ssestream.NewStream[responses.ResponseStreamEventUnion](nil, err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	f.bodies = append(f.bodies, m)
	f.options = append(f.options, opts)
	if len(f.script) == 0 {
		return ssestream.NewStream[responses.ResponseStreamEventUnion](nil, errors.New("no scripted response left"))
	}
	next := f.script[0]
	f.script = f.script[1:]
	return ssestream.NewStream[responses.ResponseStreamEventUnion](&eventDecoder{events: next}, nil)
}

// eventDecoder yields each scripted event as the SSE decoder would.
type eventDecoder struct {
	events [][]byte
	cur    ssestream.Event
}

func (d *eventDecoder) Next() bool {
	if len(d.events) == 0 {
		return false
	}
	data := d.events[0]
	d.events = d.events[1:]
	var head struct{ Type string }
	_ = json.Unmarshal(data, &head)
	d.cur = ssestream.Event{Type: head.Type, Data: data}
	return true
}

func (d *eventDecoder) Event() ssestream.Event { return d.cur }
func (d *eventDecoder) Close() error           { return nil }
func (d *eventDecoder) Err() error             { return nil }

// httpResponses is a real openai-go client whose transport answers each
// request with the next scripted response as server-sent events and records
// the HTTP body: what OpenAI would receive, RequestOptions and "stream"
// included. No network.
type httpResponses struct {
	mu     sync.Mutex
	script [][][]byte
	bodies [][]byte
	client sdk.Client
}

func newHTTP(t testing.TB, script ...[]event) *httpResponses {
	h := &httpResponses{}
	for _, hop := range script {
		var evs [][]byte
		for _, e := range hop {
			evs = append(evs, eventJSON(t, e))
		}
		h.script = append(h.script, evs)
	}
	h.client = sdk.NewClient(
		option.WithAPIKey("sk-test"),
		option.WithBaseURL("https://openai.test/v1/"),
		option.WithMaxRetries(0),
		option.WithHTTPClient(&http.Client{Transport: h}),
	)
	return h
}

func newHTTPRaw(script [][][]byte) *httpResponses {
	h := &httpResponses{script: script}
	h.client = sdk.NewClient(
		option.WithAPIKey("sk-test"),
		option.WithBaseURL("https://openai.test/v1/"),
		option.WithMaxRetries(0),
		option.WithHTTPClient(&http.Client{Transport: h}),
	)
	return h
}

func (h *httpResponses) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bodies = append(h.bodies, body)
	if req.URL.Path != "/v1/responses" {
		return nil, fmt.Errorf("unexpected path %s", req.URL.Path)
	}
	if len(h.script) == 0 {
		return nil, errors.New("no scripted response left")
	}
	next := h.script[0]
	h.script = h.script[1:]
	var sse bytes.Buffer
	for _, data := range next {
		var head struct{ Type string }
		_ = json.Unmarshal(data, &head)
		var line bytes.Buffer
		if err := json.Compact(&line, data); err != nil {
			return nil, err
		}
		fmt.Fprintf(&sse, "event: %s\ndata: %s\n\n", head.Type, line.Bytes())
	}
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sse.String())),
		Request:    req,
	}, nil
}

// requests returns every request body, decoded.
func (h *httpResponses) requests(t testing.TB) []map[string]any {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]map[string]any, len(h.bodies))
	for i, b := range h.bodies {
		if err := json.Unmarshal(b, &out[i]); err != nil {
			t.Fatalf("request %d: %v: %s", i, err, b)
		}
	}
	return out
}

func (h *httpResponses) responses() Responses { return &h.client.Responses }

// ─── The speaker ─────────────────────────────────────────────────────────────

// speaker records what a turn said, in test_openai_brain.py's _shape form:
// "[" for a start, each chunk's text, "]" for an end.
type speaker struct {
	mu    sync.Mutex
	next  int64
	shape []string
}

func (s *speaker) Start() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.shape = append(s.shape, "[")
	return s.next, nil
}

func (s *speaker) Chunk(text string) error {
	if text == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shape = append(s.shape, text)
	return nil
}

func (s *speaker) End() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shape = append(s.shape, "]")
	return nil
}

func (s *speaker) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.shape...)
}
