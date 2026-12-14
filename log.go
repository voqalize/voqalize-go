package voqalize

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// LogOptions configures NewLogHandler.
type LogOptions struct {
	// Level is the lowest level written; nil means slog.LevelInfo (Python's
	// level="INFO").
	Level slog.Leveler
	// JSON writes one JSON object per line, with the identity fields at the
	// top level: the shape a log shipper indexes on, and the shape Voqalize
	// writes (Python's json_logs=True). False writes one plain line per
	// record.
	JSON bool
}

// NewLogHandler returns a slog.Handler that renders the call's identity on
// every line: service ("brain"), session_id and agent_id, the names Voqalize
// writes, so a brain's own lines join the rest of the call. The identity comes
// from the record's context (see WithSession; every hook's ctx carries it) or
// from top-level attributes of those names (the SDK's own lines carry
// session_id); an attribute wins over the context. w is where lines go; nil
// means os.Stderr.
//
// Opt in: the SDK never installs it. Install it from your own entry point when
// you have no logging setup of your own:
//
//	slog.SetDefault(slog.New(voqalize.NewLogHandler(os.Stderr, voqalize.LogOptions{})))
//
// and log with the hook's context, slog.InfoContext(ctx, "scored", "candidate",
// id), so the line carries the session. If you have a handler of your own,
// read the identity into it instead; a handler that never prints the fields
// looks exactly like one that works.
//
// It is Python's configure_logging, as far as slog maps onto loguru:
//
//   - The plain line is loguru's format, "15:04:05.000 INFO     <session_id>
//     <message>", session_id "-" outside a session, then the record's other
//     attributes as " key=value" (groups dotted: " g.key=value"), which
//     Python's format does not print. It is never coloured.
//   - A JSON line is {"timestamp", "level", "message", "logger", "function",
//     "line", "service", "session_id", "agent_id", "fields"}, written as
//     Python's json.dumps writes it. timestamp is the record's time in
//     Python's isoformat ("2026-12-14T10:11:12.123456+05:30", no fraction
//     when the microseconds are 0). session_id and agent_id are left out when
//     empty. fields holds the other attributes (groups as nested objects) and
//     is left out when there are none. logger is the calling function's
//     package path and function the rest of its name ("(*Brain).OnUserMessage"),
//     where Python writes the module name and the bare function name; both
//     are "" and line 0 when the record has no PC. A time value in fields is
//     written as Python's str(datetime) and a duration as Go's
//     Duration.String; an error as its message, a value Python's json.dumps
//     cannot take natively as fmt.Sprint writes it (Python: default=str).
//     There is no "exception" key: slog records carry no traceback; log the
//     error as an attribute.
//   - Levels are named as loguru names them: below slog.LevelDebug TRACE,
//     then DEBUG, INFO, WARNING (slog's WARN), ERROR, and CRITICAL from
//     slog.LevelError+4 up.
func NewLogHandler(w io.Writer, opts LogOptions) slog.Handler {
	if w == nil {
		w = os.Stderr
	}
	level := opts.Level
	if level == nil {
		level = slog.LevelInfo
	}
	return &logHandler{w: w, mu: &sync.Mutex{}, level: level, json: opts.JSON}
}

// boundAttr is an attribute given to WithAttrs, under the groups open then.
type boundAttr struct {
	groups []string
	attr   slog.Attr
}

type logHandler struct {
	w      io.Writer
	mu     *sync.Mutex // shared by every handler derived from one NewLogHandler
	level  slog.Leveler
	json   bool
	bound  []boundAttr
	groups []string
}

func (h *logHandler) Enabled(_ context.Context, l slog.Level) bool {
	return l >= h.level.Level()
}

func (h *logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	c := *h
	c.bound = make([]boundAttr, len(h.bound), len(h.bound)+len(attrs))
	copy(c.bound, h.bound)
	for _, a := range attrs {
		c.bound = append(c.bound, boundAttr{groups: h.groups, attr: a})
	}
	return &c
}

func (h *logHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.groups = append(h.groups[:len(h.groups):len(h.groups)], name)
	return &c
}

// identity field names, as Voqalize writes them.
const (
	fieldService   = "service"
	fieldSessionID = "session_id"
	fieldAgentID   = "agent_id"
)

func (h *logHandler) Handle(ctx context.Context, r slog.Record) error {
	service, sessionID, agentID := serviceName, "", ""
	if f, ok := sessionOf(ctx); ok {
		sessionID, agentID = f.sessionID, f.agentID
	}

	// The other attributes, bound first, then the record's, as a tree
	// (groups are nested objects). A top-level identity attribute is
	// promoted instead, overriding the context, as a loguru bind() overrides
	// contextualize().
	var fields pyjson.Object
	var text []string // " key=value" pieces of the plain line
	add := func(groups []string, a slog.Attr) {
		a.Value = a.Value.Resolve()
		if len(groups) == 0 && a.Value.Kind() != slog.KindGroup {
			switch a.Key {
			case fieldService:
				service = a.Value.String()
				return
			case fieldSessionID:
				sessionID = a.Value.String()
				return
			case fieldAgentID:
				agentID = a.Value.String()
				return
			}
		}
		if h.json {
			fields = insertAttr(fields, groups, a)
		} else {
			text = appendText(text, strings.Join(groups, "."), a)
		}
	}
	for _, b := range h.bound {
		add(b.groups, b.attr)
	}
	r.Attrs(func(a slog.Attr) bool {
		add(h.groups, a)
		return true
	})

	var line []byte
	if h.json {
		logger, function, lineNo := caller(r.PC)
		entry := pyjson.Object{
			{Key: "timestamp", Value: isoformat(r.Time)},
			{Key: "level", Value: levelName(r.Level)},
			{Key: "message", Value: r.Message},
			{Key: "logger", Value: logger},
			{Key: "function", Value: function},
			{Key: "line", Value: int64(lineNo)},
			{Key: fieldService, Value: service},
		}
		if sessionID != "" {
			entry = append(entry, pyjson.Member{Key: fieldSessionID, Value: sessionID})
		}
		if agentID != "" {
			entry = append(entry, pyjson.Member{Key: fieldAgentID, Value: agentID})
		}
		if len(fields) > 0 {
			entry = append(entry, pyjson.Member{Key: "fields", Value: fields})
		}
		b, err := pyjson.Dump(entry)
		if err != nil {
			return err
		}
		line = append(b, '\n')
	} else {
		if sessionID == "" {
			sessionID = "-"
		}
		var b strings.Builder
		b.WriteString(r.Time.Format("15:04:05.000"))
		b.WriteByte(' ')
		fmt.Fprintf(&b, "%-8s", levelName(r.Level))
		b.WriteByte(' ')
		b.WriteString(sessionID)
		b.WriteByte(' ')
		b.WriteString(r.Message)
		for _, t := range text {
			b.WriteString(t)
		}
		b.WriteByte('\n')
		line = []byte(b.String())
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := h.w.Write(line)
	return err
}

// insertAttr puts a (resolved) attribute into obj under groups, following
// slog's rules: an empty key is dropped, an empty group is dropped, a group
// with an empty key is inlined. A key already present is replaced in place,
// as a Python dict keeps a key's first position.
func insertAttr(obj pyjson.Object, groups []string, a slog.Attr) pyjson.Object {
	if a.Value.Kind() == slog.KindGroup {
		attrs := a.Value.Group()
		if len(attrs) == 0 {
			return obj
		}
		if a.Key != "" {
			groups = append(groups[:len(groups):len(groups)], a.Key)
		}
		for _, g := range attrs {
			g.Value = g.Value.Resolve()
			obj = insertAttr(obj, groups, g)
		}
		return obj
	}
	if a.Key == "" {
		return obj
	}
	return setPath(obj, groups, a.Key, jsonValue(a.Value))
}

func setPath(obj pyjson.Object, groups []string, key string, v any) pyjson.Object {
	if len(groups) == 0 {
		for i, m := range obj {
			if m.Key == key {
				obj[i].Value = v
				return obj
			}
		}
		return append(obj, pyjson.Member{Key: key, Value: v})
	}
	for i, m := range obj {
		if m.Key == groups[0] {
			sub, _ := m.Value.(pyjson.Object)
			obj[i].Value = setPath(sub, groups[1:], key, v)
			return obj
		}
	}
	return append(obj, pyjson.Member{Key: groups[0], Value: setPath(nil, groups[1:], key, v)})
}

// jsonValue is a (non-group) attribute value as a pyjson tree.
func jsonValue(v slog.Value) any {
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	case slog.KindInt64:
		return v.Int64()
	case slog.KindUint64:
		return v.Uint64()
	case slog.KindFloat64:
		return v.Float64()
	case slog.KindBool:
		return v.Bool()
	case slog.KindDuration:
		return v.Duration().String()
	case slog.KindTime:
		return pyTimeStr(v.Time())
	}
	x := v.Any()
	if err, ok := x.(error); ok {
		return err.Error()
	}
	if t, err := pyjson.ToTree(x); err == nil {
		return t
	}
	return fmt.Sprint(x)
}

// appendText adds a (resolved) attribute to the plain line's pieces as
// " key=value", groups dotted.
func appendText(text []string, prefix string, a slog.Attr) []string {
	if a.Value.Kind() == slog.KindGroup {
		attrs := a.Value.Group()
		if a.Key != "" {
			if prefix != "" {
				prefix += "."
			}
			prefix += a.Key
		}
		for _, g := range attrs {
			g.Value = g.Value.Resolve()
			text = appendText(text, prefix, g)
		}
		return text
	}
	if a.Key == "" {
		return text
	}
	key := a.Key
	if prefix != "" {
		key = prefix + "." + key
	}
	var val string
	if err, ok := a.Value.Any().(error); ok && a.Value.Kind() == slog.KindAny {
		val = err.Error()
	} else {
		val = a.Value.String()
	}
	return append(text, " "+key+"="+quoteIfNeeded(val))
}

// quoteIfNeeded quotes a plain-line value as slog's TextHandler does: when
// it is empty or holds a space, '=', '"' or a non-printing character.
func quoteIfNeeded(s string) string {
	if s == "" {
		return `""`
	}
	for _, r := range s {
		if r == '=' || r == '"' || unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return strconv.Quote(s)
		}
	}
	return s
}

// levelName is loguru's name for a slog level.
func levelName(l slog.Level) string {
	switch {
	case l < slog.LevelDebug:
		return "TRACE"
	case l < slog.LevelInfo:
		return "DEBUG"
	case l < slog.LevelWarn:
		return "INFO"
	case l < slog.LevelError:
		return "WARNING"
	case l < slog.LevelError+4:
		return "ERROR"
	}
	return "CRITICAL"
}

// caller splits the function at pc into its package path and the rest of
// its name, with its line.
func caller(pc uintptr) (pkg, function string, line int) {
	if pc == 0 {
		return "", "", 0
	}
	f, _ := runtime.CallersFrames([]uintptr{pc}).Next()
	name := f.Function
	start := strings.LastIndex(name, "/") + 1
	if dot := strings.IndexByte(name[start:], '.'); dot >= 0 {
		return name[:start+dot], name[start+dot+1:], f.Line
	}
	return name, "", f.Line
}

// isoformat is Python's datetime.isoformat of an aware time: microseconds
// only when not 0, offset as +hh:mm.
func isoformat(t time.Time) string {
	if t.Nanosecond()/1000 != 0 {
		return t.Format("2006-01-02T15:04:05.000000-07:00")
	}
	return t.Format("2006-01-02T15:04:05-07:00")
}

// pyTimeStr is Python's str(datetime): isoformat with a space.
func pyTimeStr(t time.Time) string {
	if t.Nanosecond()/1000 != 0 {
		return t.Format("2006-01-02 15:04:05.000000-07:00")
	}
	return t.Format("2006-01-02 15:04:05-07:00")
}
