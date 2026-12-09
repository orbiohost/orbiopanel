module github.com/orbiopanel/orbiopanel/apps/agent

go 1.27.4

replace github.com/orbiopanel/orbiopanel/packages/proto => ../../packages/proto

require (
	github.com/orbiopanel/orbiopanel/packages/proto v0.0.0-00010101000000-000000000000
	golang.org/x/sys v0.50.0
	google.golang.org/grpc v1.85.0
	google.golang.org/protobuf v1.36.12
)

require (
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261110000943-09e21b237f2c // indirect
)
