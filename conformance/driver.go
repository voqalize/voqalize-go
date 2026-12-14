package conformance

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/wire"
)

// The conformance backchannel. The wire never carries the brain's committed
// conversation, so the driver reuses the RTVI tunnel: it sends a client-message
// named ConformanceDumpEvent, and a conformance-aware brain answers with a
// ui-command named ConformanceStateAction carrying its committed state.
const (
	ConformanceDumpEvent   = "__voqal.conformance.dump"
	ConformanceStateAction = "__voqal.conformance.state"
)

// requestOps names the control leg's ops by the frame that carries each
// (Python's REQUEST_OPS). The driver answers every one, because Voqalize does.
const opConfigure = "configure"

// Driver defaults, as in Python.
const (
	defaultTimeout         = 5 * time.Second
	defaultQuietFor        = 250 * time.Millisecond
	defaultGreetingTimeout = 3 * time.Second
	defaultSpeakDelay      = 150 * time.Millisecond
	defaultIdle            = 30 * time.Second
)

// VoqalizeDriver drives a brain over one direct session, standing in for
// Voqalize: it mints a turn id per stimulus, plays each speech unit out and
// finalizes it with heard-truth text, cuts a barge-in with the interruption
// watermark, honours SpeechCancel, answers every configure request, and
// records everything the brain sends.
//
//	d := NewVoqalizeDriver(conn, sid)
//	d.Open(ctx)
//	d.StartSession(ctx, StartOptions{})        // the brain greets
//	turn, _ := d.UserSays(ctx, "hi", TurnOptions{})
//	d.EndSession(ctx, 0)
//	d.Close()
//
// A turn is over when every speech unit it opened has closed and the brain has
// then been quiet for QuietFor: the wire has no "the brain is done" frame.
// Waits are soft, as in Python: a timeout returns what was observed so far,
// and only a failure to send (or ctx ending) is an error.
//
// The exported fields configure the driver. They may be changed between
// driver calls on the goroutine that drives the session (the reader goroutine
// reads them under the driver's lock), so a scenario can set HeardOnCancel
// after Connect. The methods returning recorded frames return copies.
type VoqalizeDriver struct {
	// DefaultTimeout bounds each wait that is given no timeout (5 s).
	DefaultTimeout time.Duration
	// QuietFor is how long the brain must stay quiet for a turn to count as
	// over (250 ms).
	QuietFor time.Duration
	// Reject lists ops to refuse, op name ("configure") → the reason
	// Voqalize gives.
	Reject map[string]string
	// RejectCodes is the kind each refusal names, op name → code. An op
	// refused without one plays a Voqalize that predates the code.
	RejectCodes map[string]wire.ErrorCode
	// Withhold lists ops to leave unanswered: a Voqalize that stopped
	// answering mid-call.
	Withhold map[string]bool
	// Capabilities is what SessionStart advertises: all five by default.
	// Change it before StartSession to play an older Voqalize; without
	// wire.CapabilitySpeechCancel a SpeechCancel is recorded and ignored.
	Capabilities []wire.Capability
	// HeardOnCancel is the heard text a cancelled unit is finalized with. The
	// default is everything that arrived before the cut (u.Text()).
	HeardOnCancel func(u SpeechObs) string

	conn      payloadConn
	codec     frameCodec
	clk       clock.Clock
	sessionID string

	// mu guards everything below and the exported fields while the reader
	// runs. sendMu orders sends: it is taken under mu, so frames decided
	// under the lock go out in the order they were decided.
	mu     sync.Mutex
	sendMu sync.Mutex

	turnSeq    uint64
	log        []Recorded
	rtvi       []*wire.RTVIFrame
	uiCommands []uiCommand
	errors     []*wire.ErrorFrame
	requests   []*wire.ConfigureRequest
	cancels    []*wire.SpeechCancelFrame
	steps      []*wire.TurnStepFrame
	turns      map[uint64]*turnState
	speechTurn map[uint64]uint64

	tick      chan struct{} // closed and replaced on every wake
	closed    bool
	closing   bool
	closeCode int
	// readerErr is what stopped the reader when it died rather than saw
	// the socket close: Close reports it.
	readerErr error

	readerDone chan struct{}
	stopReader context.CancelFunc
}

// uiCommand is one recorded ui-command: its data as sent and as a value.
type uiCommand struct {
	raw   wire.JSON
	value pyjson.Object
}

// turnState is the live observation of one turn; TurnObs is its snapshot.
type turnState struct {
	id        uint64
	units     []*SpeechObs
	finalized map[uint64]bool
}

func newTurnState(id uint64) *turnState {
	return &turnState{id: id, finalized: map[uint64]bool{}}
}

func (s *turnState) unit(speechID uint64) *SpeechObs {
	for _, u := range s.units {
		if u.SpeechID == speechID {
			return u
		}
	}
	return nil
}

func (s *turnState) completed() bool {
	if len(s.units) == 0 {
		return false
	}
	for _, u := range s.units {
		if !u.Ended {
			return false
		}
	}
	return true
}

func (s *turnState) snapshot() TurnObs {
	o := TurnObs{TurnID: s.id, Units: s.unitsCopy(), Finalized: make(map[uint64]bool, len(s.finalized))}
	for id := range s.finalized {
		o.Finalized[id] = true
	}
	return o
}

func (s *turnState) unitsCopy() []SpeechObs {
	out := make([]SpeechObs, len(s.units))
	for i, u := range s.units {
		out[i] = u.clone()
	}
	return out
}

// payloadConn is what the driver needs of a connection; *DirectConnection
// satisfies it, and unit tests use an in-memory one.
type payloadConn interface {
	Connect(ctx context.Context) error
	SendPayload(ctx context.Context, payload []byte) error
	RecvPayload(ctx context.Context) ([]byte, error)
	Close() error
	CloseCode() int
}

// frameCodec turns frames into payloads and back; wireCodec is the real one.
type frameCodec interface {
	encode(f wire.Frame) ([]byte, error)
	// decode is lenient (Python's deserialize_message): a payload with no
	// body this build knows is (nil, nil).
	decode(b []byte) (wire.Frame, error)
}

type wireCodec struct{}

func (wireCodec) encode(f wire.Frame) ([]byte, error) { return wire.WireSerializer{}.Serialize(f) }
func (wireCodec) decode(b []byte) (wire.Frame, error) {
	return wire.WireSerializer{}.DeserializeMessage(b)
}

// NewVoqalizeDriver returns a driver for one session over conn, with the
// defaults above. Call Open to dial.
func NewVoqalizeDriver(conn *DirectConnection, sessionID string) *VoqalizeDriver {
	return newDriver(conn, wireCodec{}, clock.Real, sessionID)
}

func newDriver(conn payloadConn, codec frameCodec, clk clock.Clock, sessionID string) *VoqalizeDriver {
	return &VoqalizeDriver{
		DefaultTimeout: defaultTimeout,
		QuietFor:       defaultQuietFor,
		Reject:         map[string]string{},
		RejectCodes:    map[string]wire.ErrorCode{},
		Withhold:       map[string]bool{},
		Capabilities: []wire.Capability{
			wire.CapabilitySpeechCancel,
			wire.CapabilityStringConfig,
			wire.CapabilityTurnSteps,
			wire.CapabilityRedial,
			wire.CapabilityLate,
		},
		HeardOnCancel: func(u SpeechObs) string { return u.Text() },
		conn:          conn,
		codec:         codec,
		clk:           clk,
		sessionID:     sessionID,
		// SessionStart is turn 1, so the first stimulus after it is turn 2.
		turnSeq:    GreetingTurn,
		turns:      map[uint64]*turnState{},
		speechTurn: map[uint64]uint64{},
		tick:       make(chan struct{}),
	}
}

// SessionID returns the session id the driver plays.
func (d *VoqalizeDriver) SessionID() string {
	return d.sessionID
}

// ─── lifecycle ───────────────────────────────────────────────────────────────

// Open dials the brain and starts the reader.
func (d *VoqalizeDriver) Open(ctx context.Context) error {
	if err := d.conn.Connect(ctx); err != nil {
		return err
	}
	readCtx, cancel := context.WithCancel(context.Background())
	d.mu.Lock()
	d.stopReader = cancel
	d.readerDone = make(chan struct{})
	done := d.readerDone
	d.mu.Unlock()
	go d.readLoop(readCtx, done)
	return nil
}

// Close stops the reader and closes the socket.
//
// If the reader died before Close (a brain frame it could not decode, or a
// failed send while answering one), Close returns that error: Python's aclose
// re-raises it, and the suite stops the run on it. The socket is closed
// either way.
func (d *VoqalizeDriver) Close() error {
	d.mu.Lock()
	d.closing = true
	stop, done := d.stopReader, d.readerDone
	d.mu.Unlock()
	err := d.conn.Close()
	if stop != nil {
		stop()
		<-done
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.readerErr != nil {
		return &readerError{Err: d.readerErr}
	}
	return err
}

// readerError is the error that stopped a driver's reader: a brain frame it
// could not decode, or a send that failed while it answered one. The driver
// records nothing after it (waits run to their timeouts, as in Python, where
// the reader task dies), and Close returns it.
type readerError struct {
	Err error
}

func (e *readerError) Error() string {
	return "the driver's reader stopped: " + errorText(e.Err)
}

func (e *readerError) Unwrap() error { return e.Err }

// readerDied records why the reader stopped, unless Close is under way.
func (d *VoqalizeDriver) readerDied(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.closing && d.readerErr == nil {
		d.readerErr = err
	}
}

// ─── reader ──────────────────────────────────────────────────────────────────

func (d *VoqalizeDriver) readLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	for {
		payload, err := d.conn.RecvPayload(ctx)
		if err != nil {
			d.mu.Lock()
			if !d.closing {
				d.closeCode = d.conn.CloseCode()
			}
			d.closed = true
			d.wakeLocked()
			d.mu.Unlock()
			return
		}
		if len(payload) == 0 {
			continue
		}
		frame, err := d.codec.decode(payload)
		if err != nil {
			// Python's reader task dies on a payload it cannot decode: the
			// driver stops recording (it does not count as closed), and
			// Close reports the error.
			d.readerDied(err)
			return
		}
		d.mu.Lock()
		var out []wire.Frame
		if frame != nil {
			out = d.routeLocked(frame, d.clk.Now())
		}
		// Python sends the answers inside _route, before it wakes the
		// waiters; a send that fails there kills the reader task.
		if err := d.sendLocked(ctx, out); err != nil {
			d.readerDied(err)
			return
		}
		d.mu.Lock()
		d.wakeLocked()
		d.mu.Unlock()
	}
}

// wakeLocked wakes every waiter (Python's _tick set-then-clear).
func (d *VoqalizeDriver) wakeLocked() {
	close(d.tick)
	d.tick = make(chan struct{})
}

// routeLocked records one brain frame and returns the frames Voqalize answers
// it with.
func (d *VoqalizeDriver) routeLocked(frame wire.Frame, t time.Time) []wire.Frame {
	d.log = append(d.log, Recorded{Frame: frame, At: t})
	switch f := frame.(type) {
	case *wire.SpeechStartFrame:
		io := d.turns[f.TurnID]
		if io == nil {
			io = newTurnState(f.TurnID)
			d.turns[f.TurnID] = io
		}
		io.units = append(io.units, &SpeechObs{SpeechID: f.SpeechID, StartedAt: t})
		d.speechTurn[f.SpeechID] = f.TurnID
	case *wire.SpeechChunkFrame:
		if _, unit := d.unitAtLocked(f.SpeechID); unit != nil && !unit.Cancelled {
			unit.Texts = append(unit.Texts, f.Text)
			unit.TextTimes = append(unit.TextTimes, t)
		}
	case *wire.SpeechEndFrame:
		if _, unit := d.unitAtLocked(f.SpeechID); unit != nil && !unit.Cancelled {
			unit.Ended = true
			unit.EndedAt = t
		}
	case *wire.SpeechCancelFrame:
		d.cancels = append(d.cancels, f)
		if slices.Contains(d.Capabilities, wire.CapabilitySpeechCancel) {
			return d.cutLocked(f.SpeechID, t)
		}
	case *wire.RTVIFrame:
		d.rtvi = append(d.rtvi, f)
		if f.Type == wire.RTVITypeUICommand {
			if v, err := parseValue(f.Data); err == nil {
				if o, ok := v.(pyjson.Object); ok {
					d.uiCommands = append(d.uiCommands, uiCommand{raw: slices.Clone(f.Data), value: o})
				}
			}
		}
	case *wire.ErrorFrame:
		d.errors = append(d.errors, f)
	case *wire.TurnStepFrame:
		d.steps = append(d.steps, f)
	case *wire.ConfigureFrame:
		d.requests = append(d.requests, f)
		if d.Withhold[opConfigure] {
			return nil
		}
		detail := d.Reject[opConfigure]
		resp := &wire.ResponseFrame{RequestID: f.RequestID, Accepted: detail == "", Detail: detail}
		if detail != "" {
			if code, ok := d.RejectCodes[opConfigure]; ok {
				resp.Code = &code
			}
		}
		return []wire.Frame{resp}
	}
	return nil
}

func (d *VoqalizeDriver) unitAtLocked(speechID uint64) (*turnState, *SpeechObs) {
	turnID, ok := d.speechTurn[speechID]
	if !ok {
		return nil, nil
	}
	io := d.turns[turnID]
	if io == nil {
		return nil, nil
	}
	return io, io.unit(speechID)
}

// cutLocked honours one SpeechCancel the way Voqalize does (Python's _cut).
//
// An id the session never opened is a non-fatal protocol error. A unit
// already finalized, or already cancelled, is a no-op: its one Finalize has
// gone. Otherwise the unit closes here and its Finalize carries
// HeardOnCancel. Units of the same turn opened before it, ended and not yet
// finalized, are finalized first through the same HeardOnCancel, so Finalizes
// still go out oldest first. Units opened after it are inside the fence too:
// each is closed and finalized empty. Nothing else is sent.
func (d *VoqalizeDriver) cutLocked(speechID uint64, t time.Time) []wire.Frame {
	io, unit := d.unitAtLocked(speechID)
	if io == nil || unit == nil {
		return []wire.Frame{&wire.ErrorFrame{
			Code:    wire.ErrorCodeProtocol,
			Message: fmt.Sprintf("SpeechCancel names speech %d, which this session never opened", speechID),
			Fatal:   false,
		}}
	}
	if unit.Cancelled || io.finalized[speechID] {
		return nil
	}
	unit.Cancelled = true
	if !unit.Ended {
		unit.Ended = true
		unit.EndedAt = t
	}
	index := slices.Index(io.units, unit)
	var out []wire.Frame
	for _, earlier := range io.units[:index] {
		if earlier.Ended && !io.finalized[earlier.SpeechID] {
			out = append(out, &wire.FinalizeFrame{SpeechID: earlier.SpeechID, HeardText: d.HeardOnCancel(earlier.clone())})
			io.finalized[earlier.SpeechID] = true
		}
	}
	out = append(out, &wire.FinalizeFrame{SpeechID: speechID, HeardText: d.HeardOnCancel(unit.clone())})
	io.finalized[speechID] = true
	for _, later := range io.units[index+1:] {
		if io.finalized[later.SpeechID] {
			continue
		}
		later.Cancelled = true
		if !later.Ended {
			later.Ended = true
			later.EndedAt = t
		}
		out = append(out, &wire.FinalizeFrame{SpeechID: later.SpeechID, HeardText: ""})
		io.finalized[later.SpeechID] = true
	}
	return out
}

// ─── sending ─────────────────────────────────────────────────────────────────

// sendLocked is called with mu held and releases it: it takes sendMu before
// letting go of mu, so frames go out in the order they were decided.
func (d *VoqalizeDriver) sendLocked(ctx context.Context, frames []wire.Frame) error {
	d.sendMu.Lock()
	d.mu.Unlock()
	defer d.sendMu.Unlock()
	for _, f := range frames {
		if err := d.sendRaw(ctx, f); err != nil {
			return err
		}
	}
	return nil
}

// send serializes and sends one Voqalize→brain frame.
func (d *VoqalizeDriver) send(ctx context.Context, f wire.Frame) error {
	d.mu.Lock()
	return d.sendLocked(ctx, []wire.Frame{f})
}

func (d *VoqalizeDriver) sendRaw(ctx context.Context, f wire.Frame) error {
	b, err := d.codec.encode(f)
	if err != nil {
		return err
	}
	return d.conn.SendPayload(ctx, b)
}

// NextTurn mints the next turn id: Voqalize stamps every stimulus it commits.
func (d *VoqalizeDriver) NextTurn() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.turnSeq++
	return d.turnSeq
}

// ─── waiting ─────────────────────────────────────────────────────────────────

func (d *VoqalizeDriver) orDefault(timeout time.Duration) time.Duration {
	if timeout != 0 {
		return timeout
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.DefaultTimeout == 0 {
		return defaultTimeout
	}
	return d.DefaultTimeout
}

func (d *VoqalizeDriver) quiet(q time.Duration) time.Duration {
	if q != 0 {
		return q
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.QuietFor == 0 {
		return defaultQuietFor
	}
	return d.QuietFor
}

// waitFor waits until pred (called with mu held) holds or the socket closes,
// for at most timeout. It reports whether pred held (false on timeout or
// close); the error is ctx's when ctx ended first.
func (d *VoqalizeDriver) waitFor(ctx context.Context, pred func() bool, timeout time.Duration) (bool, error) {
	deadline := d.clk.Now().Add(timeout)
	check := func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return pred()
	}
	for {
		d.mu.Lock()
		ok, closed, tick := pred(), d.closed, d.tick
		d.mu.Unlock()
		if ok {
			return true, nil
		}
		if closed {
			return check(), nil
		}
		remaining := deadline.Sub(d.clk.Now())
		if remaining <= 0 {
			return check(), nil
		}
		timer := d.clk.NewTimer(remaining)
		select {
		case <-tick:
			timer.Stop()
		case <-timer.C():
			return check(), nil
		case <-ctx.Done():
			timer.Stop()
			return false, ctx.Err()
		}
	}
}

// quiesce waits until no brain frame arrives for quietFor (or timeout, or
// the socket closes).
func (d *VoqalizeDriver) quiesce(ctx context.Context, quietFor, timeout time.Duration) error {
	deadline := d.clk.Now().Add(timeout)
	for d.clk.Now().Before(deadline) {
		d.mu.Lock()
		closed, n, tick := d.closed, len(d.log), d.tick
		d.mu.Unlock()
		if closed {
			return nil
		}
		timer := d.clk.NewTimer(quietFor)
		select {
		case <-tick:
			timer.Stop()
		case <-timer.C():
			d.mu.Lock()
			same := len(d.log) == n
			d.mu.Unlock()
			if same {
				return nil
			}
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
	return nil
}

// sleep waits d on the driver clock (Python's asyncio.sleep).
func (d *VoqalizeDriver) sleep(ctx context.Context, dur time.Duration) error {
	timer := d.clk.NewTimer(dur)
	select {
	case <-timer.C():
		return nil
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	}
}

// ─── high-level driver operations ────────────────────────────────────────────

// StartOptions configures StartSession; zero values are the defaults.
type StartOptions struct {
	// Init is the session's init data; nil sends {}.
	Init wire.JSON
	// NoFinalize leaves the greeting unfinalized (Python finalize_greeting=False).
	NoFinalize bool
	// GreetingTimeout bounds the wait for the greeting (3 s).
	GreetingTimeout time.Duration
	// QuietFor overrides the driver's QuietFor for this turn.
	QuietFor time.Duration
}

// StartSession sends SessionStart (turn 1, advertising Capabilities) and, if
// the brain greets, plays out and finalizes that turn. It returns the greeting
// turn, or nil if the brain did not greet within the timeout.
func (d *VoqalizeDriver) StartSession(ctx context.Context, opts StartOptions) (*Turn, error) {
	greetingTimeout := opts.GreetingTimeout
	if greetingTimeout == 0 {
		greetingTimeout = defaultGreetingTimeout
	}
	d.mu.Lock()
	start := &wire.SessionStartFrame{
		SessionID:    d.sessionID,
		TurnID:       GreetingTurn,
		Init:         opts.Init,
		WireVersion:  wire.WireVersion,
		Capabilities: slices.Clone(d.Capabilities),
	}
	if start.Init == nil {
		start.Init = wire.JSON("{}")
	}
	if err := d.sendLocked(ctx, []wire.Frame{start}); err != nil {
		return nil, err
	}
	got, err := d.waitFor(ctx, func() bool {
		io := d.turns[GreetingTurn]
		if io == nil {
			return false
		}
		for _, u := range io.units {
			if u.Ended {
				return true
			}
		}
		return false
	}, greetingTimeout)
	if err != nil {
		return nil, err
	}
	if !got {
		return nil, nil
	}
	// Quiesce before finalizing, so nothing is still in flight.
	if err := d.quiesce(ctx, d.quiet(opts.QuietFor), greetingTimeout); err != nil {
		return nil, err
	}
	d.mu.Lock()
	io := d.turns[GreetingTurn]
	if io == nil || len(io.units) == 0 {
		d.mu.Unlock()
		return nil, nil
	}
	d.mu.Unlock()
	if !opts.NoFinalize {
		if err := d.finalizeCompleted(ctx, GreetingTurn); err != nil {
			return nil, err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.turnLocked(io, &Turn{TurnID: GreetingTurn, Completed: io.completed()}), nil
}

// TurnOptions configures UserSays; zero values are the defaults.
type TurnOptions struct {
	// Timeout bounds the wait for the turn (DefaultTimeout).
	Timeout time.Duration
	// NoFinalize leaves the turn's units unfinalized (Python finalize=False).
	NoFinalize bool
	// QuietFor overrides the driver's QuietFor for this turn.
	QuietFor time.Duration
	// Language is the tag the recognizer says it heard the turn in.
	Language string
}

// UserSays drives one user turn: it sends UserMessage, plays out the brain's
// response and finalizes each spoken unit with heard-truth text (what the
// brain sent).
func (d *VoqalizeDriver) UserSays(ctx context.Context, text string, opts TurnOptions) (*Turn, error) {
	timeout := d.orDefault(opts.Timeout)
	turnID := d.NextTurn()
	if err := d.send(ctx, &wire.UserMessageFrame{TurnID: turnID, Text: text, Language: opts.Language}); err != nil {
		return nil, err
	}
	return d.playOut(ctx, turnID, timeout, !opts.NoFinalize, opts.QuietFor)
}

// playOut plays out the brain's response to an already-opened turn, then
// finalizes each ended unit with heard-truth text. "The brain is done" is:
// every bracket it opened has closed, and it has then stayed quiet for
// QuietFor.
func (d *VoqalizeDriver) playOut(ctx context.Context, turnID uint64, timeout time.Duration, finalize bool, quietFor time.Duration) (*Turn, error) {
	if _, err := d.waitFor(ctx, func() bool {
		io := d.turns[turnID]
		return io != nil && io.completed()
	}, timeout); err != nil {
		return nil, err
	}
	if err := d.quiesce(ctx, d.quiet(quietFor), timeout); err != nil {
		return nil, err
	}
	d.mu.Lock()
	io := d.setdefaultLocked(turnID)
	d.mu.Unlock()
	if finalize {
		if err := d.finalizeCompleted(ctx, turnID); err != nil {
			return nil, err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.turnLocked(io, &Turn{TurnID: turnID, Completed: io.completed()}), nil
}

// turnLocked fills t's units from io: Units is a snapshot, and t keeps the
// live units (the same membership, Python's list(io.units)) for the
// scenarios that read a unit after a later wait, as Python's do.
func (d *VoqalizeDriver) turnLocked(io *turnState, t *Turn) *Turn {
	t.Units = io.unitsCopy()
	t.live = slices.Clone(io.units)
	t.mu = &d.mu
	return t
}

// setdefaultLocked is Python's turns.setdefault(turn_id, TurnObs(turn_id)):
// the turn is recorded even when the brain never spoke on it.
func (d *VoqalizeDriver) setdefaultLocked(turnID uint64) *turnState {
	io := d.turns[turnID]
	if io == nil {
		io = newTurnState(turnID)
		d.turns[turnID] = io
	}
	return io
}

// IdleOptions configures UserIdle; zero values are the defaults.
type IdleOptions struct {
	// Level is the escalation level (1).
	Level uint32
	// Idle is the silence reported (30 s).
	Idle time.Duration
	// Timeout bounds the wait for the turn (DefaultTimeout).
	Timeout time.Duration
	// NoFinalize leaves the turn's units unfinalized.
	NoFinalize bool
	// QuietFor overrides the driver's QuietFor for this turn.
	QuietFor time.Duration
}

// UserIdle drives an idle trigger: Voqalize opens a fresh turn because the user
// went silent (UserIdle). It plays out the brain's response like a spoken
// turn, or observes an empty turn if the brain stays silent.
func (d *VoqalizeDriver) UserIdle(ctx context.Context, opts IdleOptions) (*Turn, error) {
	level := opts.Level
	if level == 0 {
		level = 1
	}
	idle := opts.Idle
	if idle == 0 {
		idle = defaultIdle
	}
	timeout := d.orDefault(opts.Timeout)
	turnID := d.NextTurn()
	if err := d.send(ctx, &wire.UserIdleFrame{TurnID: turnID, Level: level, Idle: idle}); err != nil {
		return nil, err
	}
	return d.playOut(ctx, turnID, timeout, !opts.NoFinalize, opts.QuietFor)
}

// BargeInOptions configures BargeIn; zero values are the defaults.
type BargeInOptions struct {
	// SpeakDelay is how long to let the brain speak (or, with NoWaitForSpeech,
	// to wait) before barging (150 ms).
	SpeakDelay time.Duration
	// NoWaitForSpeech barges after SpeakDelay whether or not the brain has
	// spoken: a barge before any audio played (Python wait_for_speech=False).
	NoWaitForSpeech bool
	// WaitForComplete waits until the cut unit's bracket has closed before
	// barging its playout.
	WaitForComplete bool
	// HeardPrefix, when set, is the heard text the cut unit is finalized
	// with; nil means what arrived before the cut.
	HeardPrefix *string
	// Interrupts is how many Interruption frames to send back-to-back (1).
	Interrupts int
	// Timeout bounds each wait (DefaultTimeout).
	Timeout time.Duration
}

// BargeIn drives a user barge-in: it starts a turn, lets the brain begin
// speaking, raises the interruption watermark through that turn, waits for the
// brain to go quiet, then finalizes the cut unit with a partial heard-truth,
// returned as Turn.Heard. Nothing comes back for the watermark: it is state,
// not an event.
func (d *VoqalizeDriver) BargeIn(ctx context.Context, text string, opts BargeInOptions) (*Turn, error) {
	timeout := d.orDefault(opts.Timeout)
	// A negative SpeakDelay is Python's speak_delay=0 (no settle).
	speakDelay := opts.SpeakDelay
	if speakDelay == 0 {
		speakDelay = defaultSpeakDelay
	} else if speakDelay < 0 {
		speakDelay = 0
	}
	turnID := d.NextTurn()
	if err := d.send(ctx, &wire.UserMessageFrame{TurnID: turnID, Text: text}); err != nil {
		return nil, err
	}

	switch {
	case opts.WaitForComplete:
		// Let the reply fully generate (the bracket closes), then barge its
		// playout with a known heard prefix.
		if _, err := d.waitFor(ctx, func() bool {
			io := d.turns[turnID]
			if io == nil {
				return false
			}
			for _, u := range io.units {
				if u.Ended {
					return true
				}
			}
			return false
		}, timeout); err != nil {
			return nil, err
		}
		q := speakDelay
		if q <= 0 {
			q = 50 * time.Millisecond
		}
		if err := d.quiesce(ctx, q, timeout); err != nil {
			return nil, err
		}
	case !opts.NoWaitForSpeech:
		// Let the brain open a bracket and speak at least a little, then settle.
		if _, err := d.waitFor(ctx, func() bool {
			io := d.turns[turnID]
			if io == nil {
				return false
			}
			for _, u := range io.units {
				if u.Spoke() {
					return true
				}
			}
			return false
		}, timeout); err != nil {
			return nil, err
		}
		if speakDelay > 0 {
			if err := d.quiesce(ctx, speakDelay, speakDelay*2); err != nil {
				return nil, err
			}
		}
	default:
		// Barge before any audio can play: wait a fixed, short beat only.
		if err := d.sleep(ctx, speakDelay); err != nil {
			return nil, err
		}
	}

	d.mu.Lock()
	cut := d.cutUnitLocked(turnID)
	d.mu.Unlock()

	interrupts := max(1, opts.Interrupts)
	for range interrupts {
		if err := d.send(ctx, &wire.InterruptionFrame{ThroughTurn: turnID}); err != nil {
			return nil, err
		}
	}
	// The watermark is not acknowledged, so "the brain stopped" is the brain
	// going quiet, including the SpeechEnd that closes the cut bracket.
	if err := d.quiesce(ctx, d.quiet(0), timeout); err != nil {
		return nil, err
	}

	d.mu.Lock()
	io := d.setdefaultLocked(turnID)
	var heard *string
	if cut != nil {
		h := cut.Text()
		if opts.HeardPrefix != nil {
			h = *opts.HeardPrefix
		}
		heard = &h
		io.finalized[cut.SpeechID] = true
		if err := d.sendLocked(ctx, []wire.Frame{&wire.FinalizeFrame{SpeechID: cut.SpeechID, HeardText: h}}); err != nil {
			return nil, err
		}
		d.mu.Lock()
	}
	defer d.mu.Unlock()
	return d.turnLocked(io, &Turn{TurnID: turnID, Completed: io.completed(), Interrupted: true, Heard: heard}), nil
}

// cutUnitLocked is the unit in flight when the barge-in lands: the last one
// still open, else the last one observed.
func (d *VoqalizeDriver) cutUnitLocked(turnID uint64) *SpeechObs {
	io := d.turns[turnID]
	if io == nil || len(io.units) == 0 {
		return nil
	}
	for i := len(io.units) - 1; i >= 0; i-- {
		if !io.units[i].Ended {
			return io.units[i]
		}
	}
	return io.units[len(io.units)-1]
}

// finalizeCompleted finalizes every ended, not-yet-finalized unit of the
// turn with heard-truth = exactly what the brain emitted. A bracket that
// carried no text is answered too, with "": a brain is owed one Finalize per
// bracket it opened.
func (d *VoqalizeDriver) finalizeCompleted(ctx context.Context, turnID uint64) error {
	d.mu.Lock()
	io := d.turns[turnID]
	var out []wire.Frame
	if io != nil {
		for _, u := range io.units {
			if io.finalized[u.SpeechID] || !u.Ended {
				continue
			}
			out = append(out, &wire.FinalizeFrame{SpeechID: u.SpeechID, HeardText: u.Text()})
			io.finalized[u.SpeechID] = true
		}
	}
	return d.sendLocked(ctx, out)
}

// ─── the RTVI tunnel ─────────────────────────────────────────────────────────

// SendRTVI sends one app→brain RTVI message. data is any value wire.NewJSON
// accepts (nil sends null); id is the RTVI correlation id, or nil. Nothing is
// waited for: an app message opens no turn.
func (d *VoqalizeDriver) SendRTVI(ctx context.Context, typ wire.RTVIType, data any, id *string) error {
	var payload wire.JSON
	switch v := data.(type) {
	case nil:
	case wire.JSON:
		payload = v
	default:
		j, err := wire.NewJSON(data)
		if err != nil {
			return err
		}
		payload = j
	}
	return d.send(ctx, &wire.RTVIFrame{Type: typ, Data: payload, ID: id})
}

// SendUIEvent sends one app→brain ui-event, {"event": event, "payload":
// payload}: what client.sendUIEvent puts on the wire. A nil payload sends {}.
func (d *VoqalizeDriver) SendUIEvent(ctx context.Context, event string, payload any) error {
	p, err := orEmptyObject(payload)
	if err != nil {
		return err
	}
	return d.SendRTVI(ctx, wire.RTVITypeUIEvent, dumpValue(obj("event", event, "payload", p)), nil)
}

// SendClientMessage sends an RTVI client-message in the {"t": t, "d": d} shape
// a stock pipecat client sends. A nil d sends {}.
func (d *VoqalizeDriver) SendClientMessage(ctx context.Context, t string, data any) error {
	p, err := orEmptyObject(data)
	if err != nil {
		return err
	}
	return d.SendRTVI(ctx, wire.RTVITypeClientMessage, dumpValue(obj("t", t, "d", p)), nil)
}

// orEmptyObject is Python's `payload or {}` for a value about to be sent:
// nil (or any falsy value) becomes {}; anything else is its JSON value.
func orEmptyObject(v any) (any, error) {
	if v == nil {
		return pyjson.Object{}, nil
	}
	j, ok := v.(wire.JSON)
	if !ok {
		var err error
		if j, err = wire.NewJSON(v); err != nil {
			return nil, err
		}
	}
	tree, err := parseValue(j)
	if err != nil {
		return nil, err
	}
	if !pyTruthy(tree) {
		return pyjson.Object{}, nil
	}
	return tree, nil
}

// SendCancel sends Cancel with reason (nil for none).
func (d *VoqalizeDriver) SendCancel(ctx context.Context, reason *string) error {
	return d.send(ctx, &wire.CancelFrame{Reason: reason})
}

// EndSession sends End and waits (timeout, or DefaultTimeout when 0) for the
// brain to close the socket.
func (d *VoqalizeDriver) EndSession(ctx context.Context, timeout time.Duration) error {
	timeout = d.orDefault(timeout)
	if err := d.send(ctx, &wire.EndFrame{}); err != nil {
		return err
	}
	_, err := d.waitFor(ctx, func() bool { return d.closed }, timeout)
	return err
}

// WaitClosed waits (timeout, or DefaultTimeout when 0) for the brain to close
// the socket and returns the close code: 0 if it has not closed, or closed
// without one.
func (d *VoqalizeDriver) WaitClosed(ctx context.Context, timeout time.Duration) int {
	timeout = d.orDefault(timeout)
	_, _ = d.waitFor(ctx, func() bool { return d.closed }, timeout)
	return d.CloseCode()
}

// CollectUICommands waits (timeout, or DefaultTimeout when 0) until at least
// minCount UI commands have arrived, and returns them all: each is a
// ui-command's data, {"command": ..., "payload": {...}}.
func (d *VoqalizeDriver) CollectUICommands(ctx context.Context, minCount int, timeout time.Duration) []wire.JSON {
	timeout = d.orDefault(timeout)
	_, _ = d.waitFor(ctx, func() bool { return len(d.uiCommands) >= minCount }, timeout)
	return d.UICommands()
}

// collectUICommands is CollectUICommands returning the values.
func (d *VoqalizeDriver) collectUICommands(ctx context.Context, minCount int, timeout time.Duration) ([]pyjson.Object, error) {
	timeout = d.orDefault(timeout)
	if _, err := d.waitFor(ctx, func() bool { return len(d.uiCommands) >= minCount }, timeout); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]pyjson.Object, len(d.uiCommands))
	for i, c := range d.uiCommands {
		out[i] = c.value
	}
	return out, nil
}

// DumpConversation asks a cooperating brain to echo its committed state over
// the backchannel (it sends the ConformanceDumpEvent client message) and
// returns the payload of the ConformanceStateAction ui-command it answers
// with. It is an error if none arrives within timeout (or DefaultTimeout when
// 0).
func (d *VoqalizeDriver) DumpConversation(ctx context.Context, timeout time.Duration) (wire.JSON, error) {
	state, err := d.dumpConversation(ctx, timeout)
	if err != nil {
		return nil, err
	}
	return dumpValue(state), nil
}

// dumpConversation is DumpConversation returning the payload as a value. As
// in Python, a timeout still returns the latest state echoed earlier, if any.
func (d *VoqalizeDriver) dumpConversation(ctx context.Context, timeout time.Duration) (any, error) {
	timeout = d.orDefault(timeout)
	d.mu.Lock()
	before := len(d.uiCommands)
	d.mu.Unlock()
	if err := d.SendClientMessage(ctx, ConformanceDumpEvent, nil); err != nil {
		return nil, err
	}
	isState := func(c uiCommand) bool {
		cmd, _ := c.value.Get("command")
		return pyEqual(cmd, ConformanceStateAction)
	}
	if _, err := d.waitFor(ctx, func() bool {
		return slices.ContainsFunc(d.uiCommands[before:], isState)
	}, timeout); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := len(d.uiCommands) - 1; i >= 0; i-- {
		c := d.uiCommands[i]
		if isState(c) {
			payload, _ := c.value.Get("payload")
			if !pyTruthy(payload) {
				return pyjson.Object{}, nil
			}
			return payload, nil
		}
	}
	return nil, &pyError{"TimeoutError", "brain did not echo " + ConformanceStateAction}
}

// ─── recorded state ──────────────────────────────────────────────────────────

// CloseCode returns the code the brain closed the socket with; 0 while it is
// open or when it closed without one.
func (d *VoqalizeDriver) CloseCode() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closeCode
}

// Log returns every frame the brain sent, in arrival order.
func (d *VoqalizeDriver) Log() []Recorded {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.log)
}

// RTVI returns every RTVI frame the brain sent.
func (d *VoqalizeDriver) RTVI() []*wire.RTVIFrame {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.rtvi)
}

// UICommands returns the data of every ui-command the brain sent whose data is
// a JSON object.
func (d *VoqalizeDriver) UICommands() []wire.JSON {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]wire.JSON, len(d.uiCommands))
	for i, c := range d.uiCommands {
		out[i] = slices.Clone(c.raw)
	}
	return out
}

// Errors returns every Error frame the brain sent.
func (d *VoqalizeDriver) Errors() []*wire.ErrorFrame {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.errors)
}

// Requests returns every configure request the brain made, in wire order.
func (d *VoqalizeDriver) Requests() []*wire.ConfigureRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.requests)
}

// Cancels returns every SpeechCancel the brain sent, honoured or not.
func (d *VoqalizeDriver) Cancels() []*wire.SpeechCancelFrame {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.cancels)
}

// Steps returns every TurnStep the brain sent: recorded and never answered,
// as Voqalize does.
func (d *VoqalizeDriver) Steps() []*wire.TurnStepFrame {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.steps)
}

// Turns returns the driver's observation of every turn, by turn id.
func (d *VoqalizeDriver) Turns() map[uint64]TurnObs {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[uint64]TurnObs, len(d.turns))
	for id, io := range d.turns {
		out[id] = io.snapshot()
	}
	return out
}
