module github.com/germtb/gapp/docs/server

go 1.24

require (
	github.com/germtb/gapp v0.10.0
	google.golang.org/protobuf v1.36.5
)

require github.com/coder/websocket v1.8.14 // indirect

replace github.com/germtb/gapp => ../..
