package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/voqalize/voqalize-go/wire"
)

// ByteConn is a connected binary message channel. voqalize.Channel has the
// same method set, so any Channel is a ByteConn.
type ByteConn interface {
	Send(ctx context.Context, data []byte) error
	Recv(ctx context.Context) ([]byte, error)
}

// FrameConn is a connected channel of frames: what Serve reads and writes.
// Recv returns a nil frame and a nil error for a message to skip (an empty
// message, a body this build does not know); any error ends the session.
type FrameConn interface {
	Send(ctx context.Context, f wire.Frame) error
	Recv(ctx context.Context) (wire.Frame, error)
}

// Codec turns a ByteConn into a FrameConn with wire.WireSerializer: Recv
// decodes with DeserializeMessage (lenient; an empty message is skipped; a
// MalformedFrameError is logged and skipped, as Python's reader does), Send
// encodes with Serialize (an encode error is logged and the frame dropped).
func Codec(c ByteConn) FrameConn {
	return codec{c: c}
}

type codec struct {
	c   ByteConn
	ser wire.WireSerializer
}

func (k codec) Recv(ctx context.Context) (wire.Frame, error) {
	data, err := k.c.Recv(ctx)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil
	}
	f, err := k.ser.DeserializeMessage(data)
	if err != nil {
		slog.ErrorContext(ctx, "voqalize: malformed payload; skipping", "err", err)
		return nil, nil
	}
	return f, nil // nil for a body this build does not know
}

func (k codec) Send(ctx context.Context, f wire.Frame) error {
	data, err := k.ser.Serialize(f)
	if err != nil {
		slog.ErrorContext(ctx, "voqalize: serialize failed; dropping frame", "frame", fmt.Sprintf("%T", f), "err", err)
		return nil
	}
	return k.c.Send(ctx, data)
}

// errPeerClosed is the cancel cause when conn's Recv fails: the socket closed.
var errPeerClosed = errors.New("voqalize: connection closed")

// Serve runs one session over conn (Python's serve_channel, with no auth): a
// reader goroutine that Enqueues what conn receives, a writer goroutine that
// drains the outbound lanes into conn, and the runner's consumer. It returns
// when the session ends (End or Cancel handled), when conn's Recv fails (the
// socket closed), or when ctx is cancelled, after tearing the session down. It
// never closes conn: the caller owns it. The returned error is nil for a
// session that ended by End or Cancel or by the peer closing the socket.
//
// Frames the session sent before it ended (including any OnSessionEnd sent)
// are still written before Serve returns, as Python's writer keeps draining
// until the socket closes; a send that fails stops the writer.
func Serve(ctx context.Context, conn FrameConn, f Factory, opts Options) error {
	if opts.LogContext == nil {
		opts.LogContext = ctx
	}
	r := New(f, opts)
	sctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			fr, err := conn.Recv(sctx)
			if err != nil {
				if sctx.Err() == nil {
					cancel(errPeerClosed) // socket closed / errored: end of connection
				}
				return
			}
			if fr == nil {
				continue // an empty message, or a body this build does not know
			}
			r.Enqueue(fr)
		}
	}()

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for {
			for {
				fr, ok := r.PopOut()
				if !ok {
					break
				}
				if err := conn.Send(ctx, fr); err != nil {
					return // socket gone
				}
			}
			select {
			case <-r.Ready():
			case <-r.Done():
				// Torn down: write what is left, then stop.
				for {
					fr, ok := r.PopOut()
					if !ok {
						return
					}
					if err := conn.Send(ctx, fr); err != nil {
						return
					}
				}
			}
		}
	}()

	err := r.Run(sctx)
	<-writerDone
	cancel(nil)
	<-readerDone
	if err != nil && errors.Is(context.Cause(sctx), errPeerClosed) && ctx.Err() == nil {
		return nil
	}
	return err
}
