package golden

import "testing"

// TestGoldenResults writes parity/golden/go-results.json when
// PARITY_WRITE_RESULTS=1 (parity/CONTRACT.md, "The test that writes it"). Until
// the codec exists it writes nothing, so every golden case stays pending.
func TestGoldenResults(t *testing.T) {
	t.Skip("phase 1 skeleton: the wire codec is not implemented yet")
}
