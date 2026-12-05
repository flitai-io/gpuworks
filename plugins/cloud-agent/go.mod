module gpuworks.ai/cloud-agent

go 1.26.11

require (
	gpuworks.ai/gpuworks/pkg/extapi v0.0.0
	gpuworks.ai/gpuworks/pkg/pluginsdk v0.0.0
	github.com/coder/websocket v1.8.15
	github.com/glebarez/go-sqlite v1.21.2
	golang.org/x/crypto v0.56.0
)

require github.com/mattn/go-isatty v0.0.17 // indirect

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/google/uuid v1.3.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/tencentcloud/CubeSandbox/sdk/go v0.7.4-0.20261104035550-34c8bc15d582
	golang.org/x/sys v0.47.0 // indirect
	modernc.org/libc v1.22.5 // indirect
	modernc.org/mathutil v1.5.0 // indirect
	modernc.org/memory v1.5.0 // indirect
	modernc.org/sqlite v1.23.1 // indirect
)

replace gpuworks.ai/gpuworks/pkg/extapi => ../../pkg/extapi

replace gpuworks.ai/gpuworks/pkg/pluginsdk => ../../pkg/pluginsdk
