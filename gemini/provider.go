package gemini

import (
	"context"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"weak"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/laxhook"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/pyunicode"
	"github.com/voqalize/voqalize-go/voice"
)

// provider is Gemini's half of the brain (Python: GeminiBrain's provider-layer
// methods), the voice.Provider the core drives.
type provider struct {
	models Models
	model  string
	core   *voice.VoiceCore[*genai.Content, *genai.GenerateContentConfig]

	// config is the base config every turn's starts from (Python's
	// self._config): the system instruction and the thinking setting. It is
	// replaced, never changed (Python's model_copy), so a request built from
	// an older one keeps it.
	config atomic.Pointer[genai.GenerateContentConfig]
	// prompt is the system instruction as text (Python's str(...) of it).
	prompt atomic.Pointer[string]

	// declared is what each turn's tools were declared from: the
	// voice.Tool of each name, and a declaration that failed. It is keyed
	// weakly by the turn's *genai.Tool, which every request of the turn
	// shares (AnswerNowRequest and the choices copy the config, not the
	// tools), and an entry leaves with its tool.
	mu       sync.Mutex
	declared map[weak.Pointer[genai.Tool]]*declaration
}

// declaration is one turn's tools as declared.
type declaration struct {
	tools map[string]voice.Tool
	err   error // a tool that could not be declared: the request fails
}

// retryNote is the retry's note, as Gemini takes it (Python's _RETRY_NOTE):
// one value, so a request can be checked for carrying it by identity. It is
// never stored in the context, and ModelStream sends a copy.
var retryNote = &genai.Content{Role: "user", Parts: []*genai.Part{{Text: voice.RetryText}}}

// answerNow is the tool config of a turn's last request once MaxToolHops is
// spent, and of every request made with voice.ToolChoiceNone (Python's
// _ANSWER_NOW): the tools stay declared, so the calls already in the context
// still read, and the model may not make another.
func answerNow() *genai.ToolConfig {
	return &genai.ToolConfig{FunctionCallingConfig: &genai.FunctionCallingConfig{
		Mode: genai.FunctionCallingConfigModeNone,
	}}
}

func newProvider(models Models, model, prompt string, thinking *genai.ThinkingConfig) *provider {
	p := &provider{models: models, model: model, declared: map[weak.Pointer[genai.Tool]]*declaration{}}
	p.setSystemInstruction(prompt, thinking)
	return p
}

// setSystemInstruction replaces the base config's prompt (and, at New, sets
// its thinking): the system instruction is sent as google-genai sends a str,
// a user Content of one text part.
func (p *provider) setSystemInstruction(prompt string, thinking *genai.ThinkingConfig) {
	if thinking == nil {
		thinking = p.config.Load().ThinkingConfig
	}
	p.prompt.Store(&prompt)
	p.config.Store(&genai.GenerateContentConfig{
		SystemInstruction: &genai.Content{Role: "user", Parts: []*genai.Part{{Text: prompt}}},
		ThinkingConfig:    thinking,
	})
}

// ─── The context ─────────────────────────────────────────────────────────────

func (p *provider) NewUserTurn(text string) *genai.Content {
	return &genai.Content{Role: "user", Parts: []*genai.Part{{Text: text}}}
}

func (p *provider) NewModelTurn(parts []any) *genai.Content {
	return &genai.Content{Role: "model", Parts: toParts(parts)}
}

func (p *provider) NewResultsTurn() *genai.Content {
	return &genai.Content{Role: "user", Parts: []*genai.Part{}}
}

func (p *provider) RetryNoteTurn() *genai.Content { return retryNote }

func (p *provider) TurnParts(turn *genai.Content) []any {
	out := make([]any, len(turn.Parts))
	for i, part := range turn.Parts {
		out[i] = part
	}
	return out
}

func (p *provider) SetTurnParts(turn *genai.Content, parts []any) {
	turn.Parts = toParts(parts)
}

func toParts(parts []any) []*genai.Part {
	out := make([]*genai.Part, 0, len(parts))
	for _, part := range parts {
		if g, ok := part.(*genai.Part); ok {
			out = append(out, g)
		}
	}
	return out
}

func (p *provider) NewTextPart(text string) any { return &genai.Part{Text: text} }

func (p *provider) PartText(part any) string {
	if g, ok := part.(*genai.Part); ok && g != nil {
		return g.Text
	}
	return ""
}

func (p *provider) SetPartText(part any, text string) {
	if g, ok := part.(*genai.Part); ok && g != nil {
		g.Text = text
	}
}

func (p *provider) PartIsThought(part any) bool {
	g, ok := part.(*genai.Part)
	return ok && g != nil && g.Thought
}

func (p *provider) PartIsCall(part any) bool {
	g, ok := part.(*genai.Part)
	return ok && g != nil && g.FunctionCall != nil
}

// ─── The request ─────────────────────────────────────────────────────────────

// TurnRequest is Python's _turn_request over _turn_config: the base config
// when there are no tools (then a choice changes nothing), else a copy
// declaring every tool, limited by choice.
func (p *provider) TurnRequest(tools []voice.Tool, choice voice.ToolChoice) *genai.GenerateContentConfig {
	base := p.config.Load()
	if len(tools) == 0 {
		return base
	}
	config := *base
	config.Tools = []*genai.Tool{p.declare(tools)}
	switch choice.Mode {
	case voice.ChoiceNone:
		config.ToolConfig = answerNow()
	case voice.ChoiceOnly:
		config.ToolConfig = &genai.ToolConfig{FunctionCallingConfig: &genai.FunctionCallingConfig{
			Mode:                 genai.FunctionCallingConfigModeAny,
			AllowedFunctionNames: []string{choice.Name},
		}}
	}
	return &config
}

// declare builds one turn's genai.Tool, every function in it (google-genai's
// t_tools merges them into one), and files what it was built from.
func (p *provider) declare(tools []voice.Tool) *genai.Tool {
	tool := &genai.Tool{}
	d := &declaration{tools: make(map[string]voice.Tool, len(tools))}
	for _, t := range tools {
		fd, err := declare(t)
		if err != nil {
			if d.err == nil {
				d.err = err
			}
			continue
		}
		tool.FunctionDeclarations = append(tool.FunctionDeclarations, fd)
		// Python's {fn.__name__: fn}: a later tool of a name wins.
		d.tools[t.Name] = t
	}
	key := weak.Make(tool)
	p.mu.Lock()
	p.declared[key] = d
	p.mu.Unlock()
	runtime.AddCleanup(tool, func(k weak.Pointer[genai.Tool]) {
		p.mu.Lock()
		delete(p.declared, k)
		p.mu.Unlock()
	}, key)
	return tool
}

// declarationOf returns what request's tools were declared from; nil when it
// declares none.
func (p *provider) declarationOf(request *genai.GenerateContentConfig) *declaration {
	if request == nil || len(request.Tools) == 0 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.declared[weak.Make(request.Tools[0])]
}

func (p *provider) AnswerNowRequest(request *genai.GenerateContentConfig) *genai.GenerateContentConfig {
	config := *request
	config.ToolConfig = answerNow()
	return &config
}

func (p *provider) RequestTools(request *genai.GenerateContentConfig) map[string]voice.Tool {
	d := p.declarationOf(request)
	if d == nil {
		return map[string]voice.Tool{}
	}
	return maps.Clone(d.tools)
}

func (p *provider) CallName(call any) string {
	if fc, ok := call.(*genai.FunctionCall); ok && fc != nil {
		return fc.Name
	}
	return ""
}

// ─── A call ──────────────────────────────────────────────────────────────────

// Run is Python's _run: the arguments built as google-genai's own loop builds
// them (whole numbers back to integers, the args parameter validated into
// the tool's model), run through the core's InvokeTool, answered with a
// FunctionResponse part carrying the call's id.
func (p *provider) Run(ctx context.Context, s *voqalize.Session, tool *voice.Tool, call any) any {
	fc, _ := call.(*genai.FunctionCall)
	if fc == nil {
		fc = &genai.FunctionCall{}
	}
	name := fc.Name
	var args map[string]any
	if tool != nil {
		args, _ = wholeNumbers(fc.Args).(map[string]any)
	}
	response := p.core.InvokeTool(ctx, tool, name, func() (any, error) {
		return invoke(ctx, s, *tool, args)
	})
	return &genai.Part{FunctionResponse: &genai.FunctionResponse{ID: fc.ID, Name: name, Response: response}}
}

// invoke calls t with a call's arguments, as
// _extra_utils.invoke_function_from_dict_args_async does: a tool with the
// args parameter is handed args["args"] (validated into its model by
// Tool.Call; a call that left it out is the TypeError Python's call raises);
// a tool with none is called with nothing, whatever the call carried; a Tool
// built by hand or declared with voice.FlatParams gets the arguments object as
// it came.
//
// A failure comes back in google-genai's wrapper text. The call failing is
// FunctionInvocationError: "Failed to invoke function <name> with converted
// arguments <repr> from model returned function call argument <repr> because
// of error <error>". Arguments the model got wrong are refused before the
// call (UnknownFunctionCallArgumentError): "Failed to parse parameter args
// for function <name> from function call part because function call argument
// value <repr> is not compatible with parameter annotation <class '<type>'>,
// due to error <error>" — where the error is Go's decoder's, not pydantic's,
// and the class is the Go type's package path, not a Python module.
func invoke(ctx context.Context, s *voqalize.Session, t voice.Tool, args map[string]any) (result any, err error) {
	converted := "{}"
	param := paramOf(t)
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
		if err != nil && isArgumentError(err, t) {
			if v, ok := args[param]; ok {
				err = invocationError{fmt.Sprintf(
					"Failed to parse parameter %s for function %s from function call part because function call argument value %s is not compatible with parameter annotation <class %s>, due to error %s",
					param, t.Name, argValueRepr(v, t), pyunicode.Repr(argsClass(t)), err.Error())}
			}
		} else if _, refused := err.(invocationError); err != nil && !refused {
			err = invocationError{fmt.Sprintf(
				"Failed to invoke function %s with converted arguments %s from model returned function call argument %s because of error %s",
				t.Name, converted, callRepr(args, t), err.Error())}
		}
	}()
	switch {
	case takesArgs(t) && param != voice.FlatParams:
		v, ok := args[param]
		if !ok {
			return nil, errors.New(t.Name + "() missing 1 required positional argument: '" + param + "'")
		}
		if _, isObject := v.(map[string]any); !isObject {
			// google-genai validates only a dict into the model; any other
			// value is refused before the call, with no pydantic error.
			return nil, invocationError{fmt.Sprintf(
				"Failed to parse parameter %s for function %s from function call part because function call argument value %s is not compatible with parameter annotation <class %s>.",
				param, t.Name, pyStr(v), pyunicode.Repr(argsClass(t)))}
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		converted = "{" + pyunicode.Repr(param) + ": " + modelRepr(reflect.TypeOf(t.Args), raw) + "}"
		return t.Call(ctx, s, raw)
	case t.Args == nil || takesArgs(t):
		raw, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		converted = callRepr(args, t)
		if args == nil {
			raw = nil
		}
		return t.Call(ctx, s, raw)
	default:
		return t.Call(ctx, s, nil)
	}
}

// sentResponse is a function response's value as google-genai sends
// Python's: convert_to_dict's model_dump(exclude_none=True), so a struct
// (Python's model) leaves out its null fields while a map's or a slice's
// nulls stay, structs by their json tags, then json.dumps. Go cannot write
// what json.dumps writes for NaN and ±Infinity (NaN, Infinity: not JSON;
// genai's encoding/json refuses them and the request fails): they go as
// null, as pydantic's JSON mode writes them. The text on the wire is the Go
// SDK's: it re-encodes the request through map[string]any, so keys come
// sorted, a whole float is written without ".0", and an integer beyond 2⁵³
// is rounded to a float64 (Python sends the int). A value pyjson cannot read
// is left as it was (encoding/json then has the last word, as json.dumps
// has in Python).
func sentResponse(resp map[string]any) map[string]any {
	if resp == nil {
		return nil
	}
	tree, err := pyjson.ToTreeWith(resp, pyjson.TreeOptions{ExcludeNoneFields: true, NonFiniteNull: true})
	if err != nil {
		return resp
	}
	obj, ok := tree.(pyjson.Object)
	if !ok {
		return resp
	}
	out := make(map[string]any, len(obj))
	for _, m := range obj {
		out[m.Key] = sentValue(m.Value)
	}
	return out
}

// sentValue is a pyjson tree value as encoding/json values: numbers as
// json.Number (written as pyjson wrote them).
func sentValue(v any) any {
	switch x := v.(type) {
	case pyjson.Number:
		return json.Number(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = sentValue(e)
		}
		return out
	case pyjson.Object:
		out := make(map[string]any, len(x))
		for _, m := range x {
			out[m.Key] = sentValue(m.Value)
		}
		return out
	}
	return v
}

// argsClass is the argument type's name as the annotation's class: its
// package path and name (Python's module and class).
func argsClass(t voice.Tool) string {
	rt := reflect.TypeOf(t.Args)
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	class := rt.Name()
	if rt.PkgPath() != "" {
		class = rt.PkgPath() + "." + class
	}
	return class
}

// invocationError is google-genai's FunctionInvocationError text.
type invocationError struct{ msg string }

func (e invocationError) Error() string { return e.msg }

// argsTree is a call's arguments as the dict Python holds ({} for none).
func argsTree(args map[string]any) any {
	if args == nil {
		return map[string]any{}
	}
	return args
}

// callRepr is Python's repr of the arguments dict the model sent. Python
// keeps the order the model wrote the keys in; genai's Go types hold a map,
// so the model's own fields go in the argument type's field order (the
// order its schema lists them, which a model follows), the rest sorted.
func callRepr(args map[string]any, t voice.Tool) string {
	switch {
	case !takesArgs(t):
		return pyStr(argsTree(args))
	case t.Param == voice.FlatParams:
		return argValueRepr(args, t)
	}
	parts := []string{}
	for _, k := range orderedKeys(args, []string{paramOf(t)}) {
		v := reprOf(args[k])
		if k == paramOf(t) {
			v = argValueRepr(args[k], t)
		}
		parts = append(parts, pyunicode.Repr(k)+": "+v)
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// argValueRepr is Python's repr of the args value the model sent, its keys
// in the argument type's field order (see callRepr).
func argValueRepr(v any, t voice.Tool) string {
	inner, ok := v.(map[string]any)
	if !ok {
		return reprOf(v)
	}
	rt := reflect.TypeOf(t.Args)
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	var order, in []string
	for _, f := range pyjson.Fields(rt) {
		order = append(order, f.Name)
	}
	for _, k := range orderedKeys(inner, order) {
		in = append(in, pyunicode.Repr(k)+": "+reprOf(inner[k]))
	}
	return "{" + strings.Join(in, ", ") + "}"
}

// orderedKeys is m's keys: first those in order, then the rest sorted.
func orderedKeys(m map[string]any, order []string) []string {
	var out []string
	for _, k := range order {
		if _, ok := m[k]; ok {
			out = append(out, k)
		}
	}
	var rest []string
	for k := range m {
		if !slices.Contains(order, k) {
			rest = append(rest, k)
		}
	}
	slices.Sort(rest)
	return append(out, rest...)
}

// reprOf is Python's repr of a JSON value.
func reprOf(v any) string {
	tree, err := pyjson.ToTree(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	var b strings.Builder
	pyRepr(&b, tree)
	return b.String()
}

// isArgumentError reports whether err is the tool's argument type refusing
// the arguments before the tool ran (a *voice.ArgumentsError: google-genai's
// UnknownFunctionCallArgumentError) rather than the tool failing (its
// FunctionInvocationError).
func isArgumentError(err error, t voice.Tool) bool {
	if _, wrapped := err.(invocationError); wrapped || t.Args == nil {
		return false
	}
	var ae *voice.ArgumentsError
	return errors.As(err, &ae)
}

// modelRepr is pydantic's repr of the model the arguments validate into:
// Type(field=value, ...), every field, in declaration order.
func modelRepr(rt reflect.Type, raw []byte) string {
	v := reflect.New(rt)
	// Read as Tool.Call read it (pydantic's lax mode), so "3" shows as 3.
	if err := laxhook.Decode(raw, v.Interface()); err != nil {
		return pyStr(json.RawMessage(raw))
	}
	return valueRepr(v.Elem())
}

func valueRepr(v reflect.Value) string {
	if !v.IsValid() {
		return "None"
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return "None"
		}
		return valueRepr(v.Elem())
	case reflect.Struct:
		if v.Type().Implements(marshalerType) || reflect.PointerTo(v.Type()).Implements(marshalerType) ||
			v.Type().Implements(textMarshalerType) || reflect.PointerTo(v.Type()).Implements(textMarshalerType) {
			return pyStr(v.Interface())
		}
		var b strings.Builder
		name := v.Type().Name()
		if name == "" {
			name = "arguments"
		}
		b.WriteString(name + "(")
		for i, f := range pyjson.Fields(v.Type()) {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(f.Name + "=" + valueRepr(v.FieldByIndex(f.Index)))
		}
		b.WriteString(")")
		return b.String()
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return pyStr(v.Interface())
		}
		parts := make([]string, v.Len())
		for i := range parts {
			parts[i] = valueRepr(v.Index(i))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case reflect.Map:
		keys := v.MapKeys()
		slices.SortFunc(keys, func(a, b reflect.Value) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = valueRepr(k) + ": " + valueRepr(v.MapIndex(k))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case reflect.String:
		return pyunicode.Repr(v.String())
	}
	tree, err := pyjson.ToTree(v.Interface())
	if err != nil {
		return fmt.Sprint(v.Interface())
	}
	var b strings.Builder
	pyRepr(&b, tree)
	return b.String()
}

var (
	marshalerType     = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

// wholeNumbers is _extra_utils.convert_number_values_for_function_call_args:
// a float with no fractional part becomes an integer, all the way down.
func wholeNumbers(v any) any {
	switch x := v.(type) {
	case float64:
		if x == math.Trunc(x) && !math.IsInf(x, 0) && math.Abs(x) < 1<<63 {
			return int64(x)
		}
		return x
	case float32:
		return wholeNumbers(float64(x))
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = wholeNumbers(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = wholeNumbers(e)
		}
		return out
	}
	return v
}

// ─── The stream ──────────────────────────────────────────────────────────────

// ModelStream is Python's _model_stream: one generateContent stream, each
// chunk as the core reads it. It sends a copy of contents (the core goes on
// editing its context while the stream plays) and stops when ctx is done.
func (p *provider) ModelStream(ctx context.Context, contents []*genai.Content, request *genai.GenerateContentConfig) iter.Seq2[voice.ModelChunk, error] {
	sent := copyContents(contents)
	d := p.declarationOf(request)
	return func(yield func(voice.ModelChunk, error) bool) {
		if d != nil && d.err != nil {
			// google-genai declares the tools as it builds the request, and
			// raises there for one it cannot.
			yield(voice.ModelChunk{}, d.err)
			return
		}
		if err := ctx.Err(); err != nil {
			yield(voice.ModelChunk{}, err)
			return
		}
		for resp, err := range p.models.GenerateContentStream(ctx, p.model, sent, request) {
			if err != nil {
				yield(voice.ModelChunk{}, err)
				return
			}
			if err := ctx.Err(); err != nil {
				yield(voice.ModelChunk{}, err)
				return
			}
			if !yield(modelChunk(resp), nil) {
				return
			}
		}
	}
}

// copyContents copies the turns and their parts: what a part holds below
// that (a call, a response) the core never changes. A function response is
// sent as google-genai sends Python's (sentResponse); the context keeps the
// tool's own value, as Python's does.
func copyContents(contents []*genai.Content) []*genai.Content {
	out := make([]*genai.Content, len(contents))
	for i, c := range contents {
		if c == nil {
			continue
		}
		cc := *c
		if c.Parts != nil {
			cc.Parts = make([]*genai.Part, len(c.Parts))
			for j, part := range c.Parts {
				if part != nil {
					pc := *part
					if fr := part.FunctionResponse; fr != nil {
						frc := *fr
						frc.Response = sentResponse(fr.Response)
						pc.FunctionResponse = &frc
					}
					cc.Parts[j] = &pc
				}
			}
		}
		out[i] = &cc
	}
	return out
}

// modelChunk is one response chunk as the core reads it.
func modelChunk(resp *genai.GenerateContentResponse) voice.ModelChunk {
	var chunk voice.ModelChunk
	if resp == nil {
		return chunk
	}
	for _, c := range resp.Candidates {
		if c == nil {
			continue
		}
		if c.Content != nil {
			for _, part := range c.Content.Parts {
				if part != nil && !blank(part) {
					chunk.Parts = append(chunk.Parts, modelPart(part))
				}
			}
		}
		if c.FinishReason != "" {
			chunk.Finished = true
		}
		if c.FinishReason == genai.FinishReasonMalformedFunctionCall || c.FinishReason == genai.FinishReasonMalformedResponse {
			chunk.Malformed = true
		}
	}
	chunk.Usage = usage(resp.UsageMetadata)
	return chunk
}

// blank says that a part holds nothing at all. A stream often ends with an empty text, and
// genai leaves an empty text out when it is sent back: Gemini refuses the whole request over a
// part without data (400, "required oneof field 'data'"). A thought signature alone is something.
func blank(part *genai.Part) bool {
	rest := *part
	rest.Thought = false
	return reflect.ValueOf(rest).IsZero()
}

// modelPart is Python's _model_part: one Gemini part, verbatim (so a thought
// signature survives into the context), and what the core reads of it.
func modelPart(part *genai.Part) voice.ModelPart {
	switch {
	case part.FunctionCall != nil:
		return voice.ModelPart{Kind: voice.KindCall, Raw: part, Call: part.FunctionCall}
	case part.Thought:
		return voice.ModelPart{Kind: voice.KindThought, Raw: part}
	case part.Text != "":
		return voice.ModelPart{Kind: voice.KindText, Raw: part, Text: part.Text}
	}
	return voice.ModelPart{Kind: voice.KindOther, Raw: part}
}

// usage is Python's _usage: Gemini's counts in the core's names.
// promptTokenCount already includes the cached part; thoughts are output,
// counted apart.
//
// Gemini leaves a count out when it is zero (no cache hit, no thinking), and
// genai's Go types read a missing count as 0, so 0 is "not reported" here, as
// Python's None; once the prompt is reported, a missing cached or thoughts
// count is a zero, not an unknown.
func usage(meta *genai.GenerateContentResponseUsageMetadata) *voice.ModelUsage {
	if meta == nil {
		return nil
	}
	count := func(n int32) *int64 {
		if n == 0 {
			return nil
		}
		v := int64(n)
		return &v
	}
	reported := meta.PromptTokenCount != 0
	orZero := func(n int32) *int64 {
		if c := count(n); c != nil || !reported {
			return c
		}
		var zero int64
		return &zero
	}
	return &voice.ModelUsage{
		Input:       count(meta.PromptTokenCount),
		CachedInput: orZero(meta.CachedContentTokenCount),
		Output:      count(meta.CandidatesTokenCount),
		Reasoning:   orZero(meta.ThoughtsTokenCount),
	}
}
