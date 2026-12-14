// Package fakesdk stands in for the SDK root package in tsgen's tests.
package fakesdk

type AppEvents struct{}

func NewAppEvents(events ...any) *AppEvents { return &AppEvents{} }

func ActionPayload(a any) ([]byte, error) { return nil, nil }
