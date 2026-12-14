module github.com/voqalize/voqalize-go

go 1.26

tool google.golang.org/protobuf/cmd/protoc-gen-go

require google.golang.org/protobuf v1.36.12

require github.com/coder/websocket v1.8.16

// Published early, before Stage and conformance --fail-on-skip; use v0.2.0 or later.
retract v0.1.0
