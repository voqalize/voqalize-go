module github.com/voqalize/voqalize-go/parity

go 1.26.0

replace github.com/voqalize/voqalize-go => ../

require (
	github.com/coder/websocket v1.8.16
	golang.org/x/tools v0.54.0
	gopkg.in/yaml.v3 v3.0.1
)

require google.golang.org/protobuf v1.36.12 // indirect

require (
	github.com/voqalize/voqalize-go v0.0.0
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
)
