package runner

import (
	"context"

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
	panic("voqalize: not implemented")
}

// Serve runs one session over conn (Python's serve_channel, with no auth): a
// reader goroutine that Enqueues what conn receives, a writer goroutine that
// drains the outbound lanes into conn, and the runner's consumer. It returns
// when the session ends (End or Cancel handled), when conn's Recv fails (the
// socket closed), or when ctx is cancelled, after tearing the session down. It
// never closes conn: the caller owns it. The returned error is nil for a
// session that ended by End or Cancel or by the peer closing the socket.
func Serve(ctx context.Context, conn FrameConn, f Factory, opts Options) error {
	panic("voqalize: not implemented")
}
