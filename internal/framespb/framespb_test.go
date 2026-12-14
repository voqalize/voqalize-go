package framespb

import (
	"testing"

	"google.golang.org/protobuf/proto"
)

// The stubs register the upstream package name and round-trip an envelope.
// Wire agreement with the Python SDK is checked by the parity bench's golden
// frames, not here.
func TestStubsRoundTrip(t *testing.T) {
	if got := File_voqalize_frames_frames_proto.Package(); got != "voqalize.frames" {
		t.Fatalf("proto package = %q, want voqalize.frames", got)
	}
	in := &Envelope{Body: &Envelope_SessionStart{SessionStart: &SessionStart{SessionId: "s-1", TurnId: 1}}}
	raw, err := proto.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out := &Envelope{}
	if err := proto.Unmarshal(raw, out); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(in, out) {
		t.Fatalf("round trip changed the envelope: %v", out)
	}
}
