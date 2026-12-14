package wire

// WireSerializer is the binary protobuf serializer for the wire: it transcodes
// between the frame structs and Envelope bytes, byte-for-byte as the Python
// SDK's WireSerializer does. Stateless; the zero value is ready to use and safe
// for concurrent use. (Python's methods are async for call-site symmetry; Go's
// are plain calls.)
type WireSerializer struct{}

// Serialize encodes one frame as Envelope bytes, deterministically (map entries
// in key order), so the same frame is the same bytes from every codec that
// encodes it the same way. A frame type it has no encoder for (a nil Frame) is
// an [*UnsupportedFrameError]; a value the wire cannot carry (a duration out of
// the uint32 millisecond range, an unknown enum value, JSON that Python's
// json.loads refuses) is a [*MalformedFrameError].
func (WireSerializer) Serialize(f Frame) ([]byte, error) {
	panic("voqalize: not implemented")
}

// Deserialize decodes Envelope bytes strictly: anything it cannot decode,
// including an envelope with no body or a body this build does not know, is a
// [*MalformedFrameError]. It never returns a nil Frame with a nil error.
func (WireSerializer) Deserialize(data []byte) (Frame, error) {
	panic("voqalize: not implemented")
}

// DeserializeMessage decodes Envelope bytes the forward-compatible way the
// read loops use: corrupt bytes are still a [*MalformedFrameError], but an
// envelope whose body this build does not know is skipped (logged), returning
// a nil Frame and a nil error, since a newer peer may send a frame added after
// this SDK shipped.
func (WireSerializer) DeserializeMessage(data []byte) (Frame, error) {
	panic("voqalize: not implemented")
}

// UnsupportedFrameError says Serialize was called with a frame type it has no
// encoder for.
type UnsupportedFrameError struct {
	msg string
}

func (e *UnsupportedFrameError) Error() string { return e.msg }

// MalformedFrameError says bytes do not parse into a known frame, or a frame
// holds a value the wire cannot carry. Unwrap returns the underlying cause,
// when there is one.
type MalformedFrameError struct {
	msg string
	err error
}

func (e *MalformedFrameError) Error() string { return e.msg }

// Unwrap returns the error that caused this one, or nil.
func (e *MalformedFrameError) Unwrap() error { return e.err }
