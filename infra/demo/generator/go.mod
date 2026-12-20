module github.com/kubehero-io/platform/infra/demo/generator

go 1.26.2

toolchain go1.26.12

require (
	connectrpc.com/connect v1.20.0
	github.com/kubehero-io/platform/packages/proto v0.0.0-00010101000000-000000000000
)

require google.golang.org/protobuf v1.36.12 // indirect

replace github.com/kubehero-io/platform/packages/proto => ../../../packages/proto
