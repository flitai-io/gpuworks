// The app itself (main.go, platform.go) uses the standard library only and is
// meant to be copied; only its tests use the sdk.
module gpuworks.ai/app-references/examples/hello

go @GO_VERSION@

require gpuworks.ai/app-references/sdk/go v0.0.0

require gopkg.in/yaml.v3 @YAML_VERSION@ // indirect

// The sdk is not tagged yet; see acceptance/go.mod.
replace gpuworks.ai/app-references/sdk/go => ../../sdk/go
