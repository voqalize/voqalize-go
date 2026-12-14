package conformance

// ConformanceError says a MUST of the wire was violated by the brain under
// test. A scenario fails with one; the report shows it as
// "ConformanceError: <message>", as Python's does.
type ConformanceError struct {
	msg string
}

func (e *ConformanceError) Error() string { return e.msg }
