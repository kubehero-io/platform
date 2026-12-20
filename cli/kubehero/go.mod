module github.com/kubehero-io/platform/cli/kubehero

go 1.26.2

toolchain go1.26.12

require (
	github.com/spf13/cobra v1.10.2
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/google/jsonschema-go v0.4.3 // indirect
	github.com/kr/pretty v0.3.1 // indirect
	github.com/rogpeppe/go-internal v1.14.1 // indirect
	github.com/segmentio/asm v1.2.1 // indirect
	github.com/segmentio/encoding v0.5.4 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	golang.org/x/oauth2 v0.36.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/time v0.15.0 // indirect
	golang.org/x/tools v0.53.0 // indirect
	gopkg.in/check.v1 v1.0.0-20201130134442-10cb98267c6c // indirect
)

require (
	connectrpc.com/connect v1.20.0
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/kubehero-io/platform/packages/proto v0.0.0-20260526182454-514b669b0f0f
	github.com/modelcontextprotocol/go-sdk v1.8.0
	github.com/spf13/pflag v1.0.10 // indirect
	google.golang.org/protobuf v1.36.12
)

replace github.com/kubehero-io/platform/packages/proto => ../../packages/proto
