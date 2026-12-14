package voqalize

import "context"

// serviceName is the service field every line of a brain carries (Python's
// _logging.SERVICE_NAME), so the brain's lines join Voqalize's own.
const serviceName = "brain"

// sessionKey is the context key WithSession stores the call's identity under.
type sessionKey struct{}

// sessionFields is the call identity a context carries.
type sessionFields struct {
	sessionID string
	agentID   string
}

// WithSession returns a copy of ctx that carries a call's identity: the
// session id and, when not empty, the agent id. The log handler from
// NewLogHandler renders them (as session_id and agent_id, beside service
// "brain") on every line logged with that context, slog.InfoContext(ctx, ...)
// and the like, and so on every line logged with any context derived from it.
// The field names are the ones Voqalize writes, so a brain's own lines join
// the rest of the call.
//
// RunSession, Handler and Serve already do this: every brain hook's ctx
// carries the session's identity, taken from the verified token, never from
// anything the caller passed beside it. Call WithSession yourself only for
// work that runs outside a hook's ctx. Ids are carried whole: a truncated id
// matches nothing on the other side of a query.
//
// It is Python's session_context, which tags a block (and the tasks it
// spawns) through a ContextVar; Go passes the identity in the
// context.Context instead.
func WithSession(ctx context.Context, sessionID, agentID string) context.Context {
	return context.WithValue(ctx, sessionKey{}, sessionFields{sessionID: sessionID, agentID: agentID})
}

// sessionOf returns the identity WithSession put on ctx, if any.
func sessionOf(ctx context.Context) (sessionFields, bool) {
	if ctx == nil {
		return sessionFields{}, false
	}
	f, ok := ctx.Value(sessionKey{}).(sessionFields)
	return f, ok
}
