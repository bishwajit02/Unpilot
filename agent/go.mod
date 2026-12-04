module github.com/unpilot/unpilot/agent

go 1.23

require (
	github.com/creack/pty v1.1.24
	github.com/fsnotify/fsnotify v1.8.0
	github.com/unpilot/unpilot/packages/protocol/go v0.0.0
	golang.org/x/sys v0.13.0
)

require (
	github.com/vmihailenco/msgpack/v5 v5.4.1 // indirect
	github.com/vmihailenco/tagparser/v2 v2.0.0 // indirect
)

replace github.com/unpilot/unpilot/packages/protocol/go => ../packages/protocol/go
