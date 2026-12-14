// Package wire is internal: not listed itself.
package wire

type Envelope struct{ Body []byte }

func (e *Envelope) Size() int { return len(e.Body) }
