// Package calls marks its types at call sites.
package calls

import (
	"time"

	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/calls/other"
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/fakesdk"
)

type Base struct {
	Inner  string `json:"inner"`
	Shadow string `json:"shadow"`
}

type LocalAction struct {
	Base
	Outer  string    `json:"outer"`
	Shadow int       `json:"shadow"`
	Stamp  time.Time `json:"stamp"`
	Count  int       `json:"count,string"`
	hidden int
}

type Tapped struct {
	Depth int `json:"depth,omitempty"`
}

type SwipedLeft struct{}

var Events = fakesdk.NewAppEvents(Tapped{}, &SwipedLeft{})

func send() {
	_, _ = fakesdk.ActionPayload(LocalAction{})
	_, _ = fakesdk.ActionPayload(&other.ShowTable{})
}

var _ = send
